package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/pflag"
	"golang.org/x/crypto/ssh"
	"tailscale.com/tsnet"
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
	limit     time.Duration
	partition string
	account   string
	uenv      string
	view      string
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
	o.partition = pick("partition", preset.Partition, defaultPartition)
	o.account = pick("account", preset.Account, "")
	o.uenv = pick("uenv", preset.Uenv.Name, "")
	o.view = pick("view", preset.Uenv.View, "")
	// A session started from a configuration takes its name, so that
	// 'alps connect --config daint-debug' is followed by 'alps ssh daint-debug'.
	o.session = pick("session", preset.Name, "")

	if o.cluster == "" {
		return o, errors.New("no cluster: give --cluster, or --config with a configuration that names one")
	}
	if !clusterNameRE.MatchString(o.cluster) {
		return o, fmt.Errorf("invalid cluster name %q", o.cluster)
	}
	if o.view != "" && o.uenv == "" {
		return o, errors.New("--view needs --uenv")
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

// connectFlags defines the flags of 'alps connect'.
func connectFlags() *pflag.FlagSet {
	fs := pflag.NewFlagSet("alps connect", pflag.ExitOnError)
	fs.StringP("cluster", "c", "", "cluster to start the session on; 'ssh <cluster>' must work")
	fs.StringP("time", "t", "", "time limit, such as 10m or 3h (default "+defaultTimeLimit+")")
	fs.StringP("partition", "p", "", "Slurm partition (default "+defaultPartition+")")
	fs.StringP("session", "s", "", "name of the session (default: the configuration's name, or a generated name)")
	fs.String("config", "", "take the options from this entry of "+configPath())
	fs.String("uenv", "", "uenv to start in the session")
	fs.String("view", "", "uenv view; needs --uenv")
	fs.StringP("account", "A", "", "Slurm account to charge")
	fs.StringP("auth-key-file", "k", "", "file with the tailnet auth key for the job (default: 'auth-key-file' in the configuration, or "+defaultAuthKeyPath()+")")
	fs.String("client-auth-key-file", "", "join this machine to the tailnet with this auth key instead of a browser login")
	fs.String("agent-binary", "", "agent build to copy to the cluster (default: found beside this program)")
	fs.DurationP("wait", "w", 0, "give up, and cancel the job, if the session has not started after this long (default: wait until it starts)")
	fs.BoolP("verbose", "v", false, "print the tailnet backend's log")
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
	agentPath, _ := fs.GetString("agent-binary")
	wait, _ := fs.GetDuration("wait")
	verbose, _ := fs.GetBool("verbose")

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
		return fmt.Errorf("the tailnet auth key for the job: %w", err)
	}
	clientAuthKey := ""
	if clientKeyFile != "" {
		if clientAuthKey, err = readAuthKey(clientKeyFile); err != nil {
			return err
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Join the tailnet first: a first run needs a browser login, and that
	// should not happen while a job waits.
	progress("joining the tailnet")
	ts, err := joinClient(ctx, clientAuthKey, verbose)
	if err != nil {
		return err
	}
	defer ts.Close()

	r := remote{host: o.cluster}
	progress("checking the agent on %s", o.cluster)
	if err := ensureAgent(ctx, r, agentPath); err != nil {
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
	}, agentFile)
	if err != nil {
		return err
	}
	progress("submitted job %s", job)

	started, err := waitForSession(ctx, ts, r, o.session, job, keys, wait)
	if err != nil {
		// Do not leave a job, or the session file with its auth key, behind.
		progress("cancelling job %s", job)
		cleanup, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if cerr := r.cancel(cleanup, o.session, job); cerr != nil {
			progress("could not cancel job %s on %s: %v", job, o.cluster, cerr)
		}
		return err
	}

	st := sessionState{
		Name:      o.session,
		Cluster:   o.cluster,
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

// joinClient joins this machine to the tailnet with its stored identity.
func joinClient(ctx context.Context, authKey string, verbose bool) (*tsnet.Server, error) {
	machine, _ := os.Hostname()
	return joinTailnet(ctx, tailnetOptions{
		hostname: "alps-client-" + machine,
		dir:      clientTailnetDir(),
		authKey:  authKey,
		verbose:  verbose,
	})
}

// ensureAgent copies the agent build to the cluster if the one there is
// missing or differs from the local one.
func ensureAgent(ctx context.Context, r remote, path string) error {
	machine, remoteSum, err := r.probe(ctx)
	if err != nil {
		return err
	}
	if path == "" {
		arch, err := goArch(machine)
		if err != nil {
			return err
		}
		if path, err = agentBinary(arch); err != nil {
			return err
		}
	}
	localSum, err := fileSHA256(path)
	if err != nil {
		return err
	}
	if localSum == remoteSum {
		return nil
	}
	progress("copying the agent to %s", r.host)
	return r.install(ctx, path)
}

// waitForSession waits until the job's agent is on the tailnet and accepts
// the session key, and returns the time at which it did. It fails if the job
// leaves the queue first.
func waitForSession(ctx context.Context, ts *tsnet.Server, r remote, name, job string, keys sessionKeys, limit time.Duration) (time.Time, error) {
	if limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	lc, err := ts.LocalClient()
	if err != nil {
		return time.Time{}, err
	}
	const queueCheckInterval = 15 * time.Second
	lastState := ""
	nextQueueCheck := time.Now() // check at once: reports the job as pending
	for {
		st, err := lc.Status(ctx)
		if err != nil {
			return time.Time{}, waitError(ctx, err)
		}
		for _, p := range st.Peer {
			if p.HostName == name && p.Online && len(p.TailscaleIPs) > 0 {
				progress("connecting to %s", name)
				if err := checkSession(ctx, ts, name, p.TailscaleIPs[0].String(), keys); err != nil {
					return time.Time{}, waitError(ctx, err)
				}
				return time.Now(), nil
			}
		}
		if !time.Now().Before(nextQueueCheck) {
			// A failed check is not an error: the login node may be briefly
			// out of reach while the job is fine.
			if state, err := r.jobState(ctx, job); err == nil {
				if state == "" {
					return time.Time{}, fmt.Errorf("job %s ended before its agent joined the tailnet; its output is in %s:~/.local/state/alps/sessions/%s/job-%s.out", job, r.host, name, job)
				}
				if state != lastState {
					progress("job %s is %s", job, state)
					lastState = state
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
func checkSession(ctx context.Context, ts *tsnet.Server, name, addr string, keys sessionKeys) error {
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
			dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			conn, err := ts.Dial(dialCtx, "tcp", net.JoinHostPort(addr, sessionPort))
			if err != nil {
				return err
			}
			defer conn.Close()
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
