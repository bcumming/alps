package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	gssh "github.com/gliderlabs/ssh"
)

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

// onDisconnect calls f if the client goes away. The caller calls the function
// that it returns when the command has ended: its process id can be used again.
func onDisconnect(s gssh.Session, f func()) (ended func() bool) {
	return context.AfterFunc(s.Context(), f)
}

// runWithPty runs a command on a pseudo-terminal.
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
	defer onDisconnect(s, func() { syscall.Kill(-cmd.Process.Pid, syscall.SIGHUP) })()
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

// runWithPipes runs a command without a terminal.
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
	defer onDisconnect(s, func() { stopGroup(cmd.Process.Pid, stopGrace) })()
	return cmd.Wait()
}
