package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func cmdConnect(args []string) error {
	opts := connectFlags()
	if err := opts.parse(args); err != nil {
		return err
	}
	keyFile, _ := opts.GetString("auth-key-file")
	clientKeyFile, _ := opts.GetString("client-auth-key-file")
	agentFile, _ := opts.GetString("agent-binary")
	limit, _ := opts.GetDuration("wait")

	cfg, err := loadConfig(configPath())
	if err != nil {
		return err
	}
	o, err := resolveOptions(opts, cfg)
	if err != nil {
		return err
	}
	removeExpired()
	if s, err := loadSession(o.session); err == nil {
		return fmt.Errorf("there is a session %s already, on %s (%s): use 'alps ssh %s', or end it with 'alps stop %s'",
			s.Name, s.Cluster, s.remaining(), s.Name, s.Name)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	if keyFile == "" {
		keyFile = expandHome(cfg.AuthKeyFile)
	}
	if keyFile == "" {
		keyFile = defaultAuthKeyPath()
	}
	authKey, err := readAuthKey(keyFile)
	if err != nil {
		return authKeyError(err)
	}
	clientAuthKey := ""
	if clientKeyFile != "" {
		if clientAuthKey, err = readAuthKey(clientKeyFile); err != nil {
			return err
		}
	}

	// A closed terminal interrupts too: SIGHUP, or SIGPIPE if the output goes to
	// a program that has ended.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGPIPE)
	defer stop()

	// Check the access to the cluster and the agent first, to fail early.
	r, err := newRemote(cfg, o.cluster, o.via)
	if err != nil {
		return err
	}
	progress("checking the agent on %s", o.cluster)
	agent, err := agentToInstall(ctx, r, clusters[o.cluster].arch, agentFile)
	if err != nil {
		return err
	}

	// Join the tailnet before submitting: a first run needs a browser login,
	// and that should not happen while a job waits.
	progress("joining the tailnet")
	tailnet := newTailnetClient()
	if err := tailnet.join(ctx, clientAuthKey); err != nil {
		return err
	}

	l := launch{remote: r, tailnet: tailnet, times: defaultWaitTimes, limit: limit}
	if err := l.start(ctx, o, agent, authKey); err != nil {
		return err
	}
	updateSSHConfig()
	fmt.Printf("connection %s established\n\n    alps ssh %s\n\n", o.session, o.session)
	return nil
}

// launch starts sessions.
type launch struct {
	remote  remote
	tailnet tailnetAccess
	times   waitTimes
	limit   time.Duration // how long to wait for the session, or 0
}

// start submits the job of a session and waits until the session can be used.
//
// The session is recorded before the job is submitted, and the record follows
// the job. So 'alps stop' can end it at any time, even if this process is
// killed. If start fails, it leaves no job and no record, or else it says what
// to do about them.
func (l launch) start(ctx context.Context, o connectOptions, agent *agentBuild, authKey string) (err error) {
	o.node = newNodeName(o.session)
	keys, conf, err := newSessionKeys(o.node, authKey)
	if err != nil {
		return err
	}
	sessionFile, err := json.Marshal(conf)
	if err != nil {
		return err
	}
	rec := sessionRecord{Name: o.session, Node: o.node, Cluster: o.cluster, Via: o.via}
	if err := createSession(rec, keys); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = l.rollBack(rec, err)
		}
	}()

	if rec.JobID, err = l.remote.submit(ctx, o.jobSpec, agent, sessionFile); err != nil {
		return err
	}
	if err := updateSession(rec); err != nil {
		return err
	}
	progress("submitted job %s", rec.JobID)

	if l.limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, l.limit)
		defer cancel()
	}
	w := waiter{remote: l.remote, tailnet: l.tailnet, times: l.times, session: rec, keys: keys, container: o.container != nil}
	started, err := w.wait(ctx)
	if err != nil {
		return err
	}
	rec.Ends = started.Add(time.Duration(slurmMinutes(o.limit)) * time.Minute)
	return updateSession(rec)
}

// rollBack ends a session that could not be started because of err. It returns
// err, and what is left.
func (l launch) rollBack(rec sessionRecord, err error) error {
	if rec.JobID != "" {
		progress("cancelling job %s", rec.JobID)
		ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
		defer cancel()
		if cerr := l.remote.cancel(ctx, rec.Name, rec.JobID); cerr != nil {
			return fmt.Errorf("%w\njob %s could not be cancelled: %v\nend it with 'alps stop %s'", err, rec.JobID, cerr, rec.Name)
		}
	} else if errors.Is(err, errFilesLeft) {
		return fmt.Errorf("%w\nremove them with 'alps stop %s'", err, rec.Name)
	}
	if rerr := removeSession(rec.Name); rerr != nil {
		return fmt.Errorf("%w (and the record of the session was not removed: %v)", err, rerr)
	}
	return err
}

// authKeyError explains what the auth key for the job is for: a new user has
// none yet.
func authKeyError(err error) error {
	if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the Tailscale auth key for the job: %w", err)
	}
	return fmt.Errorf(`no Tailscale auth key for the job: %w

The job joins your tailnet with this key, because nobody can log in through a
browser there. Create a reusable and ephemeral key at

    https://login.tailscale.com/admin/settings/keys

and save it in that file, or give another file with --auth-key-file. See
https://bcumming.github.io/alps/quickstart/#tailscale-auth-key`, err)
}

func progress(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "alps: "+format+"\n", args...)
}
