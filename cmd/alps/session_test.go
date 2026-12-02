package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"
)

// createTestSession records a session that ends after the given time.
func createTestSession(t *testing.T, name string, left time.Duration) (sessionKeys, agentConfig) {
	t.Helper()
	keys, conf, err := newSessionKeys(name, "tskey-test")
	if err != nil {
		t.Fatal(err)
	}
	if err := createSession(sessionRecord{Name: name, Cluster: "daint", JobID: "1", Ends: time.Now().Add(left)}, keys); err != nil {
		t.Fatal(err)
	}
	return keys, conf
}

func names(live []sessionRecord) string {
	var s []string
	for _, r := range live {
		s = append(s, r.Name)
	}
	return strings.Join(s, " ")
}

func TestSessions(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if live, err := sessions(); err != nil || len(live) != 0 {
		t.Errorf("without a directory: %v, %v", live, err)
	}
	createTestSession(t, "bravo", time.Hour)
	createTestSession(t, "alpha", time.Hour)
	createTestSession(t, "old", -time.Minute)

	if live, err := sessions(); err != nil || names(live) != "alpha bravo" {
		t.Errorf("sessions: %v, %v", live, err)
	}
	if _, err := findSession("old"); err == nil || !strings.Contains(err.Error(), "alpha, bravo") {
		t.Errorf("findSession(old) = %v", err)
	}
	// Looking does not change anything; removeExpired does.
	if _, err := loadSession("old"); err != nil {
		t.Errorf("the expired session was removed: %v", err)
	}
	removeExpired()
	if _, err := loadSession("old"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the expired session was not removed: %v", err)
	}

	// A name is used once.
	keys, _, _ := newSessionKeys("alpha", "k")
	before, _ := os.ReadFile(files().sessionKey("alpha"))
	if err := createSession(sessionRecord{Name: "alpha"}, keys); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("a second session with the same name: %v", err)
	}
	if after, _ := os.ReadFile(files().sessionKey("alpha")); !bytes.Equal(before, after) {
		t.Error("the key of the first session was replaced")
	}
	if entries, _ := os.ReadDir(files().sessions()); len(entries) != 2 {
		t.Errorf("files left: %v", entries)
	}
	if info, err := os.Stat(files().sessionKey("alpha")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("key file: %v %v", info, err)
	}

	if err := writeSSHConfig(); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(files().sshConfig())
	for _, want := range []string{"Host alpha\n", "Host bravo\n", " proxy alpha\n", "IdentityFile \"" + files().sessionKey("alpha") + "\""} {
		if !strings.Contains(string(data), want) {
			t.Errorf("ssh_config lacks %q:\n%s", want, data)
		}
	}
}

// TestDamagedRecord checks that a session whose record cannot be read is
// reported, and not treated as if it did not exist.
func TestDamagedRecord(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	damages := map[string]func(path string) error{
		"readable": func(path string) error { return os.Chmod(path, 0o644) },
		"cut":      func(path string) error { return os.WriteFile(path, []byte(`{"name":`), 0o600) },
		"missing":  os.Remove,
	}
	for name, damage := range damages {
		createTestSession(t, name, time.Hour)
		if err := damage(files().sessionRecord(name)); err != nil {
			t.Fatal(err)
		}
	}
	createTestSession(t, "good", time.Hour)
	live, err := sessions()
	if names(live) != "good" {
		t.Errorf("sessions: %v", live)
	}
	for name := range damages {
		if err == nil || !strings.Contains(err.Error(), "record of session "+name) {
			t.Errorf("%s is not reported: %v", name, err)
		}
		if _, err := findSession(name); err == nil || !strings.Contains(err.Error(), "alps stop --local "+name) {
			t.Errorf("findSession(%s) = %v", name, err)
		}
		var stderr bytes.Buffer
		if status := run([]string{"stop", name}, &stderr); status != 1 || !strings.Contains(stderr.String(), "cannot be read") {
			t.Errorf("stop %s: %d %s", name, status, stderr.String())
		}
		if status := run([]string{"stop", "--local", name}, &stderr); status != 0 {
			t.Errorf("stop --local %s: %s", name, stderr.String())
		}
		if _, err := os.Stat(files().session(name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s was not removed", name)
		}
	}
	for _, name := range []string{"gone", "../good"} {
		if status := run([]string{"stop", "--local", name}, &bytes.Buffer{}); status != 1 {
			t.Errorf("stop --local %s: status %d", name, status)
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
