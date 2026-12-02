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

	"golang.org/x/crypto/ssh"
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

func TestParseTimeLimit(t *testing.T) {
	tests := []struct {
		in      string
		minutes int
	}{
		{"10m", 10}, {"3h", 180}, {"1h30m", 90}, {"2d", 2880}, {"90s", 2},
	}
	for _, tt := range tests {
		d, err := parseTimeLimit(tt.in)
		if err != nil {
			t.Errorf("parseTimeLimit(%q): %v", tt.in, err)
		} else if got := slurmMinutes(d); got != tt.minutes {
			t.Errorf("parseTimeLimit(%q) = %d minutes, want %d", tt.in, got, tt.minutes)
		}
	}
	for _, bad := range []string{"", "30", "-5m", "0m", "soon"} {
		if _, err := parseTimeLimit(bad); err == nil {
			t.Errorf("parseTimeLimit(%q) did not fail", bad)
		}
	}
}

func TestFormatRemaining(t *testing.T) {
	for d, want := range map[time.Duration]string{
		21 * time.Minute:  "21min",
		125 * time.Minute: "2h05min",
		20 * time.Second:  "0min",
	} {
		if got := formatRemaining(d); got != want {
			t.Errorf("formatRemaining(%v) = %q, want %q", d, got, want)
		}
	}
}

const testConfig = `
auth-key-file: ~/keys/ts.key
sessions:
    - name: daint-debug
      time: 30m
      cluster: daint
      partition: debug
      uenv:
        name: prgenv-gnu/25.6:v2
        view: default
    - name: eiger-long
      cluster: eiger
      time: 3h
      account: csstaff
`

func TestResolveOptions(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(configDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath(), []byte(testConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(configPath())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AuthKeyFile != "~/keys/ts.key" {
		t.Errorf("auth-key-file = %q", cfg.AuthKeyFile)
	}
	resolve := func(args ...string) (connectOptions, error) {
		fs := connectFlags()
		fs.Parse(args)
		return resolveOptions(fs, cfg)
	}

	// Everything from the configuration, including the session's name.
	o, err := resolve("--config", "daint-debug")
	if err != nil {
		t.Fatal(err)
	}
	want := connectOptions{cluster: "daint", via: "f7t", jobSpec: jobSpec{
		session: "daint-debug", limit: 30 * time.Minute, partition: "debug",
		environment: environment{uenv: "prgenv-gnu/25.6:v2", view: "default"},
	}}
	if o != want {
		t.Errorf("from config: got %+v, want %+v", o, want)
	}

	// Flags win over the configuration; defaults fill the rest.
	o, err = resolve("--config", "eiger-long", "--time", "10m", "--session", "mine")
	if err != nil {
		t.Fatal(err)
	}
	want = connectOptions{cluster: "eiger", via: "f7t", jobSpec: jobSpec{
		session: "mine", limit: 10 * time.Minute, partition: "normal", account: "csstaff",
	}}
	if o != want {
		t.Errorf("flags over config: got %+v, want %+v", o, want)
	}

	// No configuration: a generated name and the defaults.
	o, err = resolve("--cluster", "daint")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(o.session, "daint-") || o.limit != 30*time.Minute || o.partition != "normal" {
		t.Errorf("defaults: got %+v", o)
	}

	// The way to the cluster: flag, configuration, general setting, default.
	via := func(args ...string) string {
		t.Helper()
		o, err := resolve(args...)
		if err != nil {
			t.Fatal(err)
		}
		return o.via
	}
	if got := via("--cluster", "daint", "--via=ssh"); got != "ssh" {
		t.Errorf("--via=ssh: %q", got)
	}
	cfg.Via = "ssh"
	if got := via("--cluster", "daint"); got != "ssh" {
		t.Errorf("via: ssh in general: %q", got)
	}
	cfg.Sessions[0].Via = "f7t"
	if got := via("--config", cfg.Sessions[0].Name); got != "f7t" {
		t.Errorf("via: f7t in the named configuration: %q", got)
	}

	for _, bad := range [][]string{
		{"--cluster", "daint", "--via", "http"},
		{},                                    // no cluster
		{"--config", "nope"},                  // unknown configuration
		{"--cluster", "daint", "--view", "v"}, // view without uenv
		{"--cluster", "daint", "--session", "daint"},
		{"--cluster", "daint", "--session", "Bad_Name"},
		{"--cluster", "daint", "--time", "30"},
		{"--cluster", "nope"},
		{"--cluster", "daint", "--uenv", "a\n#SBATCH --nodes=9"},
		{"--cluster", "daint", "--uenv", "a", "--view", "b c"},
	} {
		if _, err := resolve(bad...); err == nil {
			t.Errorf("resolve(%q) did not fail", bad)
		}
	}
}

func TestConfigRejectsUnknownOption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.yaml")
	os.WriteFile(path, []byte("sessions:\n  - name: a\n    cluster: daint\n    partitoin: debug\n"), 0o600)
	if _, err := loadConfig(path); err == nil {
		t.Error("a misspelled option was accepted")
	}
	if c, err := loadConfig(filepath.Join(t.TempDir(), "missing.yaml")); err != nil || len(c.Sessions) != 0 {
		t.Errorf("a missing file should be an empty configuration: %v", err)
	}
}

// saveTestSession stores a session that ends after the given time.
func saveTestSession(t *testing.T, name string, left time.Duration) sessionKeys {
	t.Helper()
	keys, err := newSession(name, "tskey-test")
	if err != nil {
		t.Fatal(err)
	}
	st := sessionState{Name: name, Cluster: "daint", JobID: "1", Started: time.Now(), Ends: time.Now().Add(left)}
	if err := saveSession(st, keys); err != nil {
		t.Fatal(err)
	}
	return keys
}

func TestSessionStore(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	saveTestSession(t, "bravo", time.Hour)
	saveTestSession(t, "alpha", time.Hour)
	saveTestSession(t, "old", -time.Minute)

	live, err := liveSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(live) != 2 || live[0].Name != "alpha" || live[1].Name != "bravo" {
		t.Errorf("liveSessions = %+v", live)
	}
	if _, err := os.Stat(sessionDir("old")); !os.IsNotExist(err) {
		t.Error("the expired session was not removed")
	}
	if _, err := liveSession("old"); err == nil || !strings.Contains(err.Error(), "alpha, bravo") {
		t.Errorf("liveSession(old) = %v", err)
	}
	if info, err := os.Stat(sessionKeyPath("alpha")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("key file: %v %v", info, err)
	}

	if err := writeSSHConfig(); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(sshConfigPath())
	for _, want := range []string{"Host alpha\n", "Host bravo\n", " proxy alpha\n", "IdentityFile \"" + sessionKeyPath("alpha") + "\""} {
		if !strings.Contains(string(data), want) {
			t.Errorf("ssh_config lacks %q:\n%s", want, data)
		}
	}
	if strings.Contains(string(data), "Host old") {
		t.Error("ssh_config lists the expired session")
	}
}

func TestAddInclude(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "dotfiles", "ssh_config")
	os.MkdirAll(filepath.Dir(real), 0o700)
	os.WriteFile(real, []byte("Host daint\n    User me\n"), 0o640)
	link := filepath.Join(dir, "config")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}

	changed, err := addInclude(link, "/state/alps/ssh_config")
	if err != nil || !changed {
		t.Fatalf("first call: changed=%v err=%v", changed, err)
	}
	data, _ := os.ReadFile(real)
	lines := strings.Split(string(data), "\n")
	if lines[1] != `Include "/state/alps/ssh_config"` || !strings.HasSuffix(string(data), "Host daint\n    User me\n") {
		t.Errorf("unexpected content:\n%s", data)
	}
	if info, _ := os.Lstat(link); info.Mode()&os.ModeSymlink == 0 {
		t.Error("the symbolic link was replaced by a file")
	}
	if info, _ := os.Stat(real); info.Mode().Perm() != 0o640 {
		t.Errorf("mode changed to %o", info.Mode().Perm())
	}
	if changed, err := addInclude(link, "/state/alps/ssh_config"); err != nil || changed {
		t.Errorf("second call: changed=%v err=%v", changed, err)
	}

	// A configuration file that does not exist yet.
	fresh := filepath.Join(dir, "new", "config")
	if changed, err := addInclude(fresh, "/x"); err != nil || !changed {
		t.Fatalf("new file: changed=%v err=%v", changed, err)
	}
}

func TestUsableTerm(t *testing.T) {
	dir := t.TempDir()
	for _, file := range []string{"x/xterm-256color", "73/screen"} {
		path := filepath.Join(dir, file)
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, nil, 0o644)
	}
	dirs := []string{"/nonexistent", dir}
	for term, want := range map[string]string{
		"xterm-256color":   "xterm-256color",
		"screen":           "screen",
		"xterm-ghostty":    "xterm-256color",
		"":                 "xterm-256color",
		"../x/xterm-color": "xterm-256color",
	} {
		if got := usableTerm(term, dirs); got != want {
			t.Errorf("usableTerm(%q) = %q, want %q", term, got, want)
		}
	}
	// Without a terminfo database there is nothing better than the original.
	if got := usableTerm("xterm-ghostty", nil); got != "xterm-ghostty" {
		t.Errorf("without a database: %q", got)
	}
}

// startTestAgent serves a session called "test" on a local TCP port, which
// replaces the tailnet; everything else is as in a real session. It returns
// the system ssh, and the options of 'alps ssh' to connect to a session there.
func startTestAgent(t *testing.T) (sshPath string, options func(name string) []string) {
	t.Helper()
	sshPath, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("no ssh on this machine")
	}
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	keys := saveTestSession(t, "test", time.Hour)

	hostKey, err := ssh.ParsePrivateKey([]byte(keys.agent.HostPrivateKey))
	if err != nil {
		t.Fatal(err)
	}
	clientKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(keys.agent.ClientPublicKey))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := newAgentServer(hostKey, clientKey, findShell(false, os.Getenv("SHELL"), "/bin/bash", "/bin/sh"))
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	_, port, _ := net.SplitHostPort(ln.Addr().String())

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
	other := saveTestSession(t, "other", time.Hour)
	wrongKey := options("test")
	for i, a := range wrongKey {
		if strings.HasPrefix(a, "IdentityFile=") {
			wrongKey[i] = "IdentityFile=" + sshQuote(sessionKeyPath("other"))
		}
	}
	if _, err := run(sshPath, append(wrongKey, "test", "true")...); err == nil {
		t.Error("the agent accepted a key of another session")
	}
	_ = other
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
