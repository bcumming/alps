package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
)

func TestParseExec(t *testing.T) {
	good := []struct {
		args string
		want execRequest
	}{
		{"test -- hostname", execRequest{session: "test", command: []string{"hostname"}}},
		{"--tty test -- bash -l", execRequest{session: "test", command: []string{"bash", "-l"}, tty: true}},
		{"test --no-stdin -- cmd --tty", execRequest{session: "test", command: []string{"cmd", "--tty"}, noStdin: true}},
		{"--no-tty test -- git log -- file", execRequest{session: "test", command: []string{"git", "log", "--", "file"}, noTTY: true}},
	}
	for _, c := range good {
		got, err := parseExec(strings.Fields(c.args))
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: got %+v, %v", c.args, got, err)
		}
	}
	bad := []struct{ args, want string }{
		{"test hostname", "has to follow '--'"},
		{"test ls -l", "has to follow '--'"},
		{"test", "has to follow '--'"},
		{"-- hostname", "no session name"},
		{"test hostname -- -f", "only flags and one session"},
		{"test --", "alps ssh test"},
		{"--tty --no-tty test -- bash", "exclude"},
		{"--tty --no-stdin test -- bash", "exclude"},
		{"-t test -- bash", "unknown shorthand"},
	}
	for _, c := range bad {
		if _, err := parseExec(strings.Fields(c.args)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: got error %v, want %q", c.args, err, c.want)
		}
	}
}

func TestExecTerminal(t *testing.T) {
	cases := []struct {
		r             execRequest
		stdin, stdout bool // are terminals
		want          string
	}{
		{execRequest{}, true, true, "-t"},
		{execRequest{}, true, false, "-T"},
		{execRequest{}, false, true, "-T"},
		{execRequest{}, false, false, "-T"},
		{execRequest{noTTY: true}, true, true, "-T"},
		{execRequest{noStdin: true}, true, true, "-T -n"},
		{execRequest{tty: true}, true, false, "-t"},
		{execRequest{tty: true}, false, true, ""},
	}
	for _, c := range cases {
		c.r.session, c.r.command = "test", []string{"true"}
		args, err := c.r.sshArgs(c.stdin, c.stdout)
		if c.want == "" {
			if err == nil {
				t.Errorf("%+v: no error", c)
			}
			continue
		}
		if err != nil {
			t.Errorf("%+v: %v", c, err)
			continue
		}
		var flags []string
		for _, a := range args {
			if slices.Contains([]string{"-t", "-T", "-n"}, a) {
				flags = append(flags, a)
			}
		}
		if got := strings.Join(flags, " "); got != c.want {
			t.Errorf("%+v: got %q", c, got)
		}
	}
}

// execTest returns a command that does what 'alps exec' does, against a test
// agent.
func execTest(t *testing.T) func(r execRequest, tty bool, command ...string) *exec.Cmd {
	sshPath, options := startTestAgent(t)
	return func(r execRequest, tty bool, command ...string) *exec.Cmd {
		r.session, r.command = "test", command
		args, err := r.sshArgs(tty, tty)
		if err != nil {
			t.Fatal(err)
		}
		return exec.Command(sshPath, append(options("test"), args...)...)
	}
}

func TestExec(t *testing.T) {
	command := execTest(t)

	// Arguments arrive unchanged.
	words := []string{"a b", "", "*", "$HOME", `'"\`, "`id`", "x;y|z&", "new\nline", "-n", "~", "é"}
	out, err := command(execRequest{}, false, append([]string{"printf", `<%s>`}, words...)...).Output()
	if want := "<" + strings.Join(words, "><") + ">"; err != nil || string(out) != want {
		t.Errorf("arguments: got %q, %v, want %q", out, err, want)
	}

	// Input and output are passed on byte for byte, and the end of the input too.
	data := make([]byte, 3<<20)
	for i := range data {
		data[i] = byte(i * 7 >> 3)
	}
	cmd := command(execRequest{}, false, "cat")
	cmd.Stdin = bytes.NewReader(data)
	if out, err := cmd.Output(); err != nil || !bytes.Equal(out, data) {
		t.Errorf("cat: %d bytes, %v", len(out), err)
	}

	// Standard error is separate.
	var stdout, stderr bytes.Buffer
	cmd = command(execRequest{}, false, "sh", "-c", "echo out; echo err >&2")
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil || stdout.String() != "out\n" || stderr.String() != "err\n" {
		t.Errorf("output %q, error %q, %v", stdout.String(), stderr.String(), err)
	}

	// With --no-stdin the input is left alone.
	cmd = command(execRequest{noStdin: true}, false, "cat")
	in := strings.NewReader("for someone else")
	cmd.Stdin = in
	if out, err := cmd.Output(); err != nil || len(out) != 0 {
		t.Errorf("--no-stdin: got %q, %v", out, err)
	}

	for _, c := range []struct {
		command []string
		want    int
	}{
		{[]string{"true"}, 0},
		{[]string{"sh", "-c", "exit 7"}, 7},
		{[]string{"alps-no-such-command"}, 127},
		{[]string{"sh", "-c", "kill -KILL $$"}, 128 + 9},
		{[]string{"sh", "-c", "kill -TERM $$"}, 128 + 15},
	} {
		cmd := command(execRequest{}, false, c.command...)
		cmd.Run()
		if got := cmd.ProcessState.ExitCode(); got != c.want {
			t.Errorf("%q: exit status %d, want %d", c.command, got, c.want)
		}
	}
}

// TestExecTTY uses an interactive program through a terminal.
func TestExecTTY(t *testing.T) {
	command := execTest(t)
	cmd := command(execRequest{}, true, "sh", "-c", `test -t 0 && test -t 1 && echo ready; stty size; read line; echo "got $line"; exit 3`)
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 33, Cols: 77})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.WriteString("hello\n")
	timer := time.AfterFunc(20*time.Second, func() { cmd.Process.Kill() })
	defer timer.Stop()
	out, _ := io.ReadAll(f) // ends with an error on Linux when the program exits
	cmd.Wait()
	for _, want := range []string{"ready", "33 77", "got hello"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("no %q in the output %q", want, out)
		}
	}
	if strings.Contains(string(out), "closed") {
		t.Errorf("ssh added a message: %q", out)
	}
	if got := cmd.ProcessState.ExitCode(); got != 3 {
		t.Errorf("exit status %d, want 3", got)
	}
}

// TestExecDisconnect checks that nothing of a command is left when the client
// goes away.
func TestExecDisconnect(t *testing.T) {
	command := execTest(t)
	for _, tty := range []bool{false, true} {
		pidFile := filepath.Join(t.TempDir(), "pids")
		cmd := command(execRequest{}, tty, "sh", "-c", `sleep 300 & echo $$ $! > "$0.new"; mv "$0.new" "$0"; wait`, pidFile)
		if tty {
			f, err := pty.Start(cmd)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			go io.Copy(io.Discard, f)
		} else if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		var pids []string
		waitFor(t, "the command to start", func() bool {
			data, err := os.ReadFile(pidFile)
			pids = strings.Fields(string(data))
			return err == nil
		})
		cmd.Process.Kill()
		cmd.Wait()
		for _, p := range pids {
			pid, err := strconv.Atoi(p)
			if err != nil {
				t.Fatal(err)
			}
			defer syscall.Kill(pid, syscall.SIGKILL)
			waitFor(t, "process "+p+" to end", func() bool {
				return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
			})
		}
	}
}

func TestStopGroup(t *testing.T) {
	// A process that ignores SIGTERM is killed.
	cmd := exec.Command("sh", "-c", `trap "" TERM; echo; while :; do sleep 0.1; done`)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	out.Read(make([]byte, 1)) // the trap is set
	stopGroup(cmd.Process.Pid, 300*time.Millisecond)
	var exit *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &exit) || exitStatus(exit) != 128+9 {
		t.Errorf("got %v", err)
	}
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("waited too long for %s", what)
		}
	}
}
