package main

import (
	"context"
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
	"github.com/spf13/pflag"
	"golang.org/x/crypto/ssh"
)

func cmdAgent(args []string) error {
	fs := pflag.NewFlagSet("alps agent", pflag.ExitOnError)
	sessionPath := fs.StringP("session", "s", "", "agent session file written by 'alps connect' (required)")
	keep := fs.Bool("keep-session-file", false, "do not delete the session file after reading it")
	verbose := fs.BoolP("verbose", "v", false, "print the tailnet backend's log")
	fs.Parse(args)
	if *sessionPath == "" {
		return errors.New("agent: --session is required")
	}

	var sess agentSession
	if err := readPrivate(*sessionPath, &sess); err != nil {
		return err
	}
	// The file holds the auth key, so it should not outlive its one use.
	if !*keep {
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
		return err
	}
	defer os.RemoveAll(stateDir)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	ts, err := joinTailnet(ctx, tailnetOptions{
		hostname:  sess.Hostname,
		dir:       stateDir,
		authKey:   sess.AuthKey,
		ephemeral: true,
		verbose:   *verbose,
		login:     printLogin,
	})
	if err != nil {
		return err
	}
	defer leaveTailnet(ts)

	ln, err := ts.Listen("tcp", ":"+sessionPort)
	if err != nil {
		return err
	}
	srv := newAgentServer(hostKey, clientKey)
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
func newAgentServer(hostKey ssh.Signer, clientKey ssh.PublicKey) *gssh.Server {
	return &gssh.Server{
		Handler:     serveSession,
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

// serveSession runs the user's shell, or one command, for a client.
func serveSession(s gssh.Session) {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/bash"
	}
	var cmd *exec.Cmd
	if raw := s.RawCommand(); raw != "" {
		cmd = exec.Command(shell, "-c", raw)
	} else {
		cmd = exec.Command(shell, "-l")
	}
	// Start from the agent's own environment, so the session sees what the
	// job sees, including the SLURM_* variables.
	cmd.Env = append(os.Environ(), s.Environ()...)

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
