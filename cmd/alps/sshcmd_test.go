package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSSHHostIndex(t *testing.T) {
	tests := []struct {
		args string
		want int
	}{
		{"test", 0},
		{"test hostname -f", 0},
		{"-N -L 8000:localhost:8000 test", 3},
		{"-NL 8000:localhost:8000 test", 2},
		{"-p22 test", 1},
		{"-o SendEnv=GIT_PROTOCOL test git-upload-pack 'repo'", 2},
		{"-l user -v test rsync --server", 3},
		{"-v -- test", 2},
		{"-v", -1},
		{"-o", -1},
	}
	for _, tt := range tests {
		if got := sshHostIndex(strings.Fields(tt.args)); got != tt.want {
			t.Errorf("sshHostIndex(%q) = %d, want %d", tt.args, got, tt.want)
		}
	}
}

// startTestAgent serves a session called "test". It returns the system ssh, and
// the options of 'alps ssh' to connect to a session there.
func startTestAgent(t *testing.T) (sshPath string, options func(name string) []string) {
	t.Helper()
	sshPath, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("no ssh on this machine")
	}
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	_, conf := createTestSession(t, "test", time.Hour)
	_, port, _ := net.SplitHostPort(serveTestAgent(t, conf))

	return sshPath, func(name string) []string {
		args := []string{"-F", "/dev/null", "-o", "BatchMode=yes", "-o", "HostName=127.0.0.1", "-o", "Port=" + port}
		for _, s := range sshSettings(name, "none") {
			args = append(args, "-o", s.key+"="+s.value)
		}
		return args
	}
}

// TestSystemSSH runs the system ssh and sftp, with the options alps gives
// them, against the agent's ssh server.
func TestSystemSSH(t *testing.T) {
	sshPath, options := startTestAgent(t)
	run := func(path string, args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var out, stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Stdout, cmd.Stderr = &out, &stderr
		err := cmd.Run()
		if err != nil {
			t.Logf("%s: %v\n%s", filepath.Base(path), err, stderr.String())
		}
		return out.String(), err
	}

	out, err := run(sshPath, append(options("test"), "test", "echo hello; exit 7")...)
	if out != "hello\n" {
		t.Errorf("command output = %q", out)
	}
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 7 {
		t.Errorf("exit status not passed on: %v", err)
	}

	// A different session's key is refused, and a different host key is
	// rejected by ssh.
	createTestSession(t, "other", time.Hour)
	wrongKey := options("test")
	for i, a := range wrongKey {
		if strings.HasPrefix(a, "IdentityFile=") {
			wrongKey[i] = "IdentityFile=" + sshQuote(files().sessionKey("other"))
		}
	}
	if _, err := run(sshPath, append(wrongKey, "test", "true")...); err == nil {
		t.Error("the agent accepted a key of another session")
	}
	if _, err := run(sshPath, append(options("other"), "other", "true")...); err == nil {
		t.Error("ssh accepted a host key of another session")
	}

	if sftpPath, err := exec.LookPath("sftp"); err == nil {
		dir := t.TempDir()
		src := filepath.Join(dir, "src.txt")
		os.WriteFile(src, []byte("file content\n"), 0o600)
		batch := filepath.Join(dir, "batch")
		os.WriteFile(batch, []byte("put "+src+" "+filepath.Join(dir, "dst.txt")+"\n"), 0o600)
		if _, err := run(sftpPath, append(options("test"), "-b", batch, "test")...); err != nil {
			t.Errorf("sftp failed: %v", err)
		}
		if data, _ := os.ReadFile(filepath.Join(dir, "dst.txt")); string(data) != "file content\n" {
			t.Errorf("file copied by sftp = %q", data)
		}
	}
}
