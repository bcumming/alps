package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/pflag"
	"golang.org/x/crypto/ssh"
)

const (
	defaultPartition = "normal"
	defaultTimeLimit = "30m"
)

// connectOptions are the options of one session after the command line, the
// configuration file and the defaults are combined.
type connectOptions struct {
	session   string
	cluster   string
	via       string
	limit     time.Duration
	partition string
	account   string
	uenv      string
	view      string
	container *container // nil for none
}

// resolveOptions combines the sources of the session's options. A flag given
// on the command line wins over the named configuration, which wins over the
// default.
func resolveOptions(fs *pflag.FlagSet, cfg configFile) (connectOptions, error) {
	var o connectOptions
	var preset configSession
	if name, _ := fs.GetString("config"); name != "" {
		var err error
		if preset, err = cfg.session(name); err != nil {
			return o, err
		}
	}
	pick := func(flag, fromConfig, def string) string {
		if fs.Changed(flag) {
			v, _ := fs.GetString(flag)
			return v
		}
		if fromConfig != "" {
			return fromConfig
		}
		return def
	}
	o.cluster = pick("cluster", preset.Cluster, "")
	o.via = pick("via", cmp.Or(preset.Via, cfg.Via), defaultVia)
	o.partition = pick("partition", preset.Partition, defaultPartition)
	o.account = pick("account", preset.Account, "")
	if err := o.resolveEnvironment(fs, preset); err != nil {
		return o, err
	}
	// A session started from a configuration takes its name, so that
	// 'alps connect --config daint-debug' is followed by 'alps ssh daint-debug'.
	o.session = pick("session", preset.Name, "")

	if o.cluster == "" {
		return o, errors.New("no cluster: give --cluster, or --config with a configuration that names one")
	}
	if err := checkCluster(o.cluster); err != nil {
		return o, err
	}
	if err := checkVia(o.via); err != nil {
		return o, err
	}
	var err error
	if o.limit, err = parseTimeLimit(pick("time", preset.Time, defaultTimeLimit)); err != nil {
		return o, err
	}
	if o.session == "" {
		suffix := make([]byte, 2)
		rand.Read(suffix)
		o.session = o.cluster + "-" + hex.EncodeToString(suffix)
	}
	if err := checkSessionName(o.session); err != nil {
		return o, err
	}
	if o.session == o.cluster {
		// With 'alps setup-ssh', 'ssh <session>' reaches the session: a
		// session with the cluster's name would hide the cluster itself.
		return o, fmt.Errorf("the session cannot have the same name as the cluster (%s)", o.cluster)
	}
	return o, nil
}

// resolveEnvironment sets the uenv or the container of the session. They
// exclude each other, so one of them on the command line replaces whichever the
// named configuration has.
func (o *connectOptions) resolveEnvironment(fs *pflag.FlagSet, preset configSession) error {
	o.uenv, o.view = preset.Uenv.Name, preset.Uenv.View
	edf, image := preset.Container.EDF, preset.Container.Image
	edfDir := filepath.Dir(configPath())
	given := 0
	for _, flag := range []string{"uenv", "edf", "image"} {
		if fs.Changed(flag) {
			given++
		}
	}
	if given > 0 {
		o.uenv, _ = fs.GetString("uenv")
		edf, _ = fs.GetString("edf")
		image, _ = fs.GetString("image")
		o.view, edfDir = "", ""
	}
	if fs.Changed("view") {
		o.view, _ = fs.GetString("view")
	}

	set := 0
	for _, v := range []string{o.uenv, edf, image} {
		if v != "" {
			set++
		}
	}
	switch {
	case given > 1:
		return errors.New("--uenv, --edf and --image exclude each other")
	case set > 1:
		return fmt.Errorf("the configuration %s has more than one of a uenv, an EDF and an image", preset.Name)
	case o.view != "" && o.uenv == "":
		return errors.New("--view needs --uenv")
	}
	for _, v := range []string{o.uenv, o.view} {
		if v != "" && !uenvRE.MatchString(v) {
			return fmt.Errorf("invalid name of a uenv or view: %q", v)
		}
	}
	var err error
	if edf != "" {
		o.container, err = edfContainer(edf, edfDir)
	} else if image != "" {
		o.container, err = imageContainer(image)
	}
	return err
}

// connectFlags defines the flags of 'alps connect'.
func connectFlags() *pflag.FlagSet {
	fs := pflag.NewFlagSet("alps connect", pflag.ExitOnError)
	fs.StringP("cluster", "c", "", "cluster to start the session on: "+strings.Join(slices.Sorted(maps.Keys(clusters)), ", "))
	fs.String("via", "", "how to reach the cluster: "+viaF7T+" (FirecREST, with API keys) or "+viaSSH+" ('ssh <cluster>' must work) (default "+defaultVia+")")
	fs.StringP("time", "t", "", "time limit, such as 10m or 3h (default "+defaultTimeLimit+")")
	fs.StringP("partition", "p", "", "Slurm partition (default "+defaultPartition+")")
	fs.StringP("session", "s", "", "name of the session (default: the configuration's name, or a generated name)")
	fs.String("config", "", "take the options from this entry of "+configPath())
	fs.String("uenv", "", "uenv to start in the session")
	fs.String("view", "", "uenv view; needs --uenv")
	fs.String("edf", "", "run the session in the container that this EDF describes: a file on this machine (with a '/', or ending in .toml), or the name of an EDF on the cluster")
	fs.String("image", "", "run the session in a container with this image, such as ubuntu:24.04, with $SCRATCH and $STORE mounted")
	fs.StringP("account", "A", "", "Slurm account to charge (default: your primary project)")
	fs.StringP("auth-key-file", "k", "", "file with the tailnet auth key for the job (default: 'auth-key-file' in the configuration, or "+defaultAuthKeyPath()+")")
	fs.String("client-auth-key-file", "", "join this machine to the tailnet with this auth key instead of a browser login")
	fs.String("agent-binary", "", "agent build to copy to the cluster (default: found beside this program)")
	fs.DurationP("wait", "w", 0, "give up, and cancel the job, if the session has not started after this long (default: wait until it starts)")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: alps connect [flags]\n\nstarts a session: submits a job, waits until it runs, and exits.\nuse the session with 'alps ssh <session>'.\n\n%s", fs.FlagUsages())
	}
	return fs
}

func cmdConnect(args []string) error {
	fs := connectFlags()
	fs.Parse(args)
	if fs.NArg() > 0 {
		return fmt.Errorf("connect: unexpected argument %q", fs.Arg(0))
	}
	keyFile, _ := fs.GetString("auth-key-file")
	clientKeyFile, _ := fs.GetString("client-auth-key-file")
	agentFlag, _ := fs.GetString("agent-binary")
	wait, _ := fs.GetDuration("wait")

	cfg, err := loadConfig(configPath())
	if err != nil {
		return err
	}
	o, err := resolveOptions(fs, cfg)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	if st, err := loadSession(o.session); err == nil && !st.expired() {
		return fmt.Errorf("session %s is already running on %s (%s left): use 'alps ssh %s', or end it with 'alps stop %s'",
			st.Name, st.Cluster, formatRemaining(time.Until(st.Ends)), st.Name, st.Name)
	}

	authKeyPath := defaultAuthKeyPath()
	if keyFile != "" {
		authKeyPath = keyFile
	} else if cfg.AuthKeyFile != "" {
		authKeyPath = expandHome(cfg.AuthKeyFile)
	}
	authKey, err := readAuthKey(authKeyPath)
	if err != nil {
		return authKeyError(err)
	}
	clientAuthKey := ""
	if clientKeyFile != "" {
		if clientAuthKey, err = readAuthKey(clientKeyFile); err != nil {
			return err
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Check the access to the cluster and the agent first, to fail early.
	r, err := newRemote(cfg, o.cluster, o.via)
	if err != nil {
		return err
	}
	progress("checking the agent on %s", o.cluster)
	agent, err := agentToInstall(ctx, r, clusters[o.cluster].arch, agentFlag)
	if err != nil {
		return err
	}

	// Join the tailnet before submitting: a first run needs a browser login,
	// and that should not happen while a job waits.
	progress("joining the tailnet")
	tailnet := newSharedClient()
	if err := tailnet.join(ctx, clientAuthKey); err != nil {
		return err
	}

	keys, err := newSession(o.session, authKey)
	if err != nil {
		return err
	}
	agentFile, err := json.Marshal(keys.agent)
	if err != nil {
		return err
	}
	job, err := r.submit(ctx, jobOptions{
		name:      o.session,
		minutes:   slurmMinutes(o.limit),
		partition: o.partition,
		account:   o.account,
		uenv:      o.uenv,
		view:      o.view,
		container: o.container,
		agent:     agent,
	}, agentFile)
	if err != nil {
		return err
	}
	progress("submitted job %s", job)

	started, err := waitForSession(ctx, tailnet, r, o, job, keys, wait)
	if err != nil {
		// Do not leave a job, or the session file with its auth key, behind.
		progress("cancelling job %s", job)
		cleanup, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
		defer cancel()
		if cerr := r.cancel(cleanup, o.session, job); cerr != nil {
			progress("could not cancel job %s on %s: %v", job, o.cluster, cerr)
		}
		return err
	}

	st := sessionState{
		Name:      o.session,
		Cluster:   o.cluster,
		Via:       o.via,
		Partition: o.partition,
		JobID:     job,
		Started:   started,
		Ends:      started.Add(time.Duration(slurmMinutes(o.limit)) * time.Minute),
	}
	if err := saveSession(st, keys); err != nil {
		return err
	}
	if err := writeSSHConfig(); err != nil {
		return err
	}
	fmt.Printf("connection %s established\n\n    alps ssh %s\n\n", st.Name, st.Name)
	return nil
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

// agentToInstall returns the agent build to copy to the cluster, or nil if the
// cluster has it already. path is the build, or "" to find it.
func agentToInstall(ctx context.Context, r remote, arch, path string) (*agentBuild, error) {
	if path == "" {
		var err error
		if path, err = agentBinary(arch); err != nil {
			return nil, err
		}
	}
	agent, err := readAgentBuild(path)
	if err != nil {
		return nil, err
	}
	installed, err := r.installedAgent(ctx)
	if err != nil {
		return nil, err
	}
	if installed == agent.sum {
		return nil, nil
	}
	return agent, nil
}

// waitForSession waits until the job's agent is on the tailnet and accepts
// the session key, and returns the time at which the job started. It fails if
// the job leaves the queue first.
func waitForSession(ctx context.Context, tailnet *sharedClient, r remote, o connectOptions, job string, keys sessionKeys, limit time.Duration) (time.Time, error) {
	if limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	const queueCheckInterval = 15 * time.Second
	name := o.session
	lastState := ""
	var started time.Time        // when the job was first seen running
	nextQueueCheck := time.Now() // check at once: reports the job as pending
	for {
		online, err := tailnet.online(ctx, name)
		if err != nil {
			return time.Time{}, waitError(ctx, err)
		}
		if online {
			progress("connecting to %s", name)
			if err := checkSession(ctx, tailnet, name, keys); err != nil {
				return time.Time{}, waitError(ctx, err)
			}
			if started.IsZero() {
				started = time.Now()
			}
			return started, nil
		}
		if !time.Now().Before(nextQueueCheck) {
			// A failed check is not an error: the cluster may be briefly out of
			// reach, or not know the job yet, while the job is fine.
			// The short timeout keeps it from holding up the session.
			checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			state, ended, err := r.jobState(checkCtx, job)
			cancel()
			if err == nil {
				if ended {
					return time.Time{}, jobEndedError(ctx, r, name, job, state)
				}
				if state != lastState {
					progress("job %s is %s", job, state)
					lastState = state
					if state == "RUNNING" && started.IsZero() {
						started = time.Now()
						if o.container != nil {
							progress("starting the container; the first time, this includes downloading the image")
						}
					}
				}
			}
			nextQueueCheck = time.Now().Add(queueCheckInterval)
		}
		select {
		case <-ctx.Done():
			return time.Time{}, waitError(ctx, ctx.Err())
		case <-time.After(time.Second):
		}
	}
}

// jobEndedError reports a job that ended too early, with what it printed: its
// output is removed from the cluster with the session.
func jobEndedError(ctx context.Context, r remote, name, job, state string) error {
	printed := "it printed nothing"
	if out, err := r.jobOutput(ctx, name, job); err != nil {
		printed = fmt.Sprintf("its output could not be read: %v", err)
	} else if out != "" {
		printed = "it printed:\n" + out
	}
	return fmt.Errorf("job %s ended (%s) before its agent joined the tailnet; %s", job, state, printed)
}

// waitError names the reason a wait ended.
func waitError(ctx context.Context, err error) error {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return errors.New("the session did not start within the time given with --wait")
	case ctx.Err() != nil:
		return errors.New("interrupted")
	}
	return err
}

// checkSession logs in to the agent with the session's keys and disconnects,
// to confirm that the session is usable. The agent's node appears on the
// tailnet shortly before its ssh server listens, so a refused connection is
// retried.
func checkSession(ctx context.Context, tailnet *sharedClient, name string, keys sessionKeys) error {
	clientKey, err := ssh.ParsePrivateKey([]byte(keys.clientPrivate))
	if err != nil {
		return err
	}
	hostKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(keys.hostPublic))
	if err != nil {
		return err
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		err := func() error {
			conn, err := tailnet.dial(ctx, name, 10*time.Second)
			if err != nil {
				return err
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(10 * time.Second))
			sshConn, _, _, err := ssh.NewClientConn(conn, name, &ssh.ClientConfig{
				User:            "alps",
				Auth:            []ssh.AuthMethod{ssh.PublicKeys(clientKey)},
				HostKeyCallback: ssh.FixedHostKey(hostKey),
				Timeout:         10 * time.Second,
			})
			if err != nil {
				return err
			}
			return sshConn.Close()
		}()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return fmt.Errorf("the agent of %s is on the tailnet, but the session check failed: %w", name, err)
		}
		time.Sleep(time.Second)
	}
}

func progress(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "alps: "+format+"\n", args...)
}
