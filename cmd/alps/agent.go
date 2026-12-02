package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	gssh "github.com/gliderlabs/ssh"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// agentJoinLimit is how long the agent tries to join the tailnet.
const agentJoinLimit = 3 * time.Minute

func cmdAgent(args []string) error {
	fs := newFlags("agent", "usage: alps agent --session <file>\n\nserves a session. the job that 'alps connect' submits runs this.\n")
	sessionPath := fs.StringP("session", "s", "", "agent session file written by 'alps connect', or - for standard input (required)")
	inContainer := fs.Bool("container", false, "the agent runs in a container")
	verbose := fs.BoolP("verbose", "v", false, "print the tailnet backend's log")
	if err := fs.parse(args); err != nil {
		return err
	}
	if *sessionPath == "" {
		return usageErrorf("agent", "--session is required")
	}

	var sess agentConfig
	if *sessionPath == "-" {
		if err := json.NewDecoder(os.Stdin).Decode(&sess); err != nil {
			return fmt.Errorf("the session on standard input: %w", err)
		}
	} else {
		if err := readPrivateJSON(*sessionPath, &sess); err != nil {
			return err
		}
		// The file holds the auth key, so it should not outlive its one use.
		if err := os.Remove(*sessionPath); err != nil {
			return err
		}
	}
	hostKey, err := ssh.ParsePrivateKey([]byte(sess.HostPrivateKey))
	if err != nil {
		return fmt.Errorf("host key: %w", err)
	}
	clientKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(sess.ClientPublicKey))
	if err != nil {
		return fmt.Errorf("client key: %w", err)
	}

	// The node's identity is used for this run only: keep it on node-local
	// storage and remove it at exit.
	stateDir, err := os.MkdirTemp("", "alps-agent-")
	if err != nil {
		// $TMPDIR of the host need not exist in a container.
		stateDir, err = os.MkdirTemp("/tmp", "alps-agent-")
	}
	if err != nil {
		return err
	}
	defer os.RemoveAll(stateDir)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// The job costs something while it waits, and nobody can help the agent.
	joinCtx, cancel := context.WithTimeout(ctx, agentJoinLimit)
	defer cancel()
	ts, err := joinTailnet(joinCtx, tailnetOptions{
		hostname:  sess.Hostname,
		dir:       stateDir,
		authKey:   sess.AuthKey,
		ephemeral: true,
		verbose:   *verbose,
		login:     printLogin,
	})
	if errors.Is(joinCtx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("the agent did not join the tailnet within %v: check the auth key, and whether the tailnet asks for approval of new machines", agentJoinLimit)
	}
	if err != nil {
		return err
	}
	defer leaveTailnet(ts)

	ln, err := ts.Listen("tcp", ":"+sessionPort)
	if err != nil {
		return err
	}
	srv := newAgentServer(hostKey, clientKey, findShell(*inContainer, os.Getenv("SHELL"), "/bin/bash", "/bin/sh"))
	go func() {
		<-ctx.Done()
		srv.Close()
	}()

	node, _ := os.Hostname()
	ip4, _ := ts.TailscaleIPs()
	fmt.Printf("alps agent: %s is on the tailnet as %s (%s)\n", node, sess.Hostname, ip4)

	if err := srv.Serve(ln); err != nil && !errors.Is(err, gssh.ErrServerClosed) {
		return err
	}
	fmt.Println("alps agent: stopped")
	return nil
}

// newAgentServer returns the agent's ssh server: it presents hostKey and lets
// in only the holder of clientKey.
func newAgentServer(hostKey ssh.Signer, clientKey ssh.PublicKey, sh userShell) *gssh.Server {
	return &gssh.Server{
		Handler:     sh.serveSession,
		HostSigners: []gssh.Signer{hostKey},
		PublicKeyHandler: func(_ gssh.Context, key gssh.PublicKey) bool {
			return gssh.KeysEqual(key, clientKey)
		},
		// Let the client reach ports on this node, such as a web server.
		LocalPortForwardingCallback: func(gssh.Context, string, uint32) bool { return true },
		ChannelHandlers: map[string]gssh.ChannelHandler{
			"session":      gssh.DefaultSessionHandler,
			"direct-tcpip": gssh.DirectTCPIPHandler,
		},
		// File transfer for scp and sftp.
		SubsystemHandlers: map[string]gssh.SubsystemHandler{
			"sftp": serveSFTP,
		},
	}
}

// serveSFTP serves the files of the user the agent runs as.
func serveSFTP(s gssh.Session) {
	srv, err := sftp.NewServer(s)
	if err != nil {
		fmt.Fprintf(s.Stderr(), "alps agent: %v\n", err)
		s.Exit(1)
		return
	}
	defer srv.Close()
	if err := srv.Serve(); err != nil && !errors.Is(err, io.EOF) {
		s.Exit(1)
		return
	}
	s.Exit(0)
}

// userShell is the shell that the agent starts for a client.
type userShell struct {
	path  string
	login bool // start it as a login shell if it is interactive
}

// findShell chooses the shell: the user's own if it exists, or else the first
// of the others that does.
func findShell(inContainer bool, own string, others ...string) userShell {
	// Not a login shell in a container: /etc/profile of many images sets PATH
	// again, and so undoes what the image or the EDF set.
	sh := userShell{login: !inContainer}
	candidates := append([]string{own}, others...)
	if inContainer && own == "/bin/sh" {
		// The Container Engine's default, for an image that does not set one.
		candidates = others
	}
	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			sh.path = path
			return sh
		}
	}
	sh.path = "/bin/sh"
	return sh
}

// serveSession runs the user's shell, or one command, for a client.
func (sh userShell) serveSession(s gssh.Session) {
	var cmd *exec.Cmd
	if raw := s.RawCommand(); raw != "" {
		cmd = exec.Command(sh.path, "-c", raw)
	} else if sh.login {
		cmd = exec.Command(sh.path, "-l")
	} else {
		cmd = exec.Command(sh.path)
	}
	// Start from the agent's own environment, so the session sees what the
	// job sees, including the SLURM_* variables.
	cmd.Env = append(os.Environ(), "SHELL="+sh.path)
	cmd.Env = append(cmd.Env, s.Environ()...)

	ptyReq, winCh, isPty := s.Pty()
	var err error
	if isPty {
		err = runWithPty(s, cmd, ptyReq, winCh)
	} else {
		err = runWithPipes(s, cmd)
	}

	var exitErr *exec.ExitError
	switch {
	case err == nil:
		s.Exit(0)
	case errors.As(err, &exitErr):
		s.Exit(exitStatus(exitErr))
	default:
		fmt.Fprintf(s.Stderr(), "alps agent: %v\n", err)
		s.Exit(255)
	}
}

// exitStatus returns the status of a command as a shell reports it: 128 plus
// the signal number if a signal ended it. 255 would look like a failure of ssh.
func exitStatus(err *exec.ExitError) int {
	if ws, ok := err.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return err.ExitCode()
}

// usableTerm returns the client's terminal type if this machine knows it. If
// not, programs would not work, or ask for another type, so it returns
// xterm-256color: the terminals that are too new for the clusters, such as
// Ghostty and kitty, are compatible with it.
func usableTerm(term string, dirs []string) string {
	const fallback = "xterm-256color"
	if !hasTerminfo(term, dirs) && hasTerminfo(fallback, dirs) {
		return fallback
	}
	return term
}

// hasTerminfo reports whether one of the terminfo directories describes a
// terminal type. The file is in a directory named after the first letter, or
// after its code on some systems.
func hasTerminfo(term string, dirs []string) bool {
	if term == "" || strings.ContainsAny(term, "/\x00") {
		return false
	}
	for _, dir := range dirs {
		for _, sub := range []string{term[:1], fmt.Sprintf("%x", term[0])} {
			if _, err := os.Stat(filepath.Join(dir, sub, term)); err == nil {
				return true
			}
		}
	}
	return false
}

// terminfoDirs returns the directories that ncurses searches: see terminfo(5).
func terminfoDirs() []string {
	var dirs []string
	if dir := os.Getenv("TERMINFO"); dir != "" {
		dirs = append(dirs, dir)
	}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".terminfo"))
	}
	for _, dir := range filepath.SplitList(os.Getenv("TERMINFO_DIRS")) {
		if dir != "" {
			dirs = append(dirs, dir)
		}
	}
	return append(dirs, "/etc/terminfo", "/lib/terminfo", "/usr/share/terminfo")
}

func runWithPty(s gssh.Session, cmd *exec.Cmd, req gssh.Pty, winCh <-chan gssh.Window) error {
	cmd.Env = append(cmd.Env, "TERM="+usableTerm(req.Term, terminfoDirs()))
	f, err := pty.StartWithSize(cmd, &pty.Winsize{
		Rows: uint16(req.Window.Height),
		Cols: uint16(req.Window.Width),
	})
	if err != nil {
		return err
	}
	var mu sync.Mutex // guards closed, and f against a resize while it closes
	closed := false
	defer func() {
		mu.Lock()
		defer mu.Unlock()
		closed = true
		f.Close()
	}()

	go func() {
		for win := range winCh {
			mu.Lock()
			if !closed {
				pty.Setsize(f, &pty.Winsize{Rows: uint16(win.Height), Cols: uint16(win.Width)})
			}
			mu.Unlock()
		}
	}()
	// When the client goes away, hang up. Closing the terminal would do that
	// too, but it has no effect while the copy below waits for output.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-s.Context().Done():
			syscall.Kill(-cmd.Process.Pid, syscall.SIGHUP)
		case <-done:
		}
	}()
	go io.Copy(f, s)
	io.Copy(s, f) // ends when the shell exits and the terminal closes
	return cmd.Wait()
}

// stopGrace is how long the processes of a command have to stop after the
// client has gone away, before they are killed.
const stopGrace = 5 * time.Second

// stopGroup ends all processes of a process group.
func stopGroup(pgid int, grace time.Duration) {
	syscall.Kill(-pgid, syscall.SIGTERM)
	for end := time.Now().Add(grace); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if syscall.Kill(-pgid, 0) != nil {
			return // none left
		}
	}
	syscall.Kill(-pgid, syscall.SIGKILL)
}

func runWithPipes(s gssh.Session, cmd *exec.Cmd) error {
	// A process group of its own, to be able to stop the command's children too.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	cmd.Stdout = s
	cmd.Stderr = s.Stderr()
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		io.Copy(stdin, s)
		stdin.Close()
	}()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-s.Context().Done():
			stopGroup(cmd.Process.Pid, stopGrace)
		case <-done:
		}
	}()
	return cmd.Wait()
}
