package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestStop runs 'alps stop' and 'alps status' with a stand-in for the cluster.
func TestStop(t *testing.T) {
	home := fakeLoginNode(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir()) // not the one of the cluster
	t.Setenv("XDG_CONFIG_HOME", "")
	alps := func(args ...string) (int, string) {
		var stderr bytes.Buffer
		status := run(args, &stderr)
		return status, stderr.String()
	}
	put := func(name string) {
		if err := os.WriteFile(filepath.Join(home, name), []byte("RUNNING\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	add := func(name, job string, ends time.Time) {
		keys, _, err := newSessionKeys(name, "k")
		if err != nil {
			t.Fatal(err)
		}
		if err := createSession(sessionRecord{Name: name, Cluster: "daint", Via: viaSSH, JobID: job, Ends: ends}, keys); err != nil {
			t.Fatal(err)
		}
	}
	add("running", "42", time.Now().Add(time.Hour))
	add("queued", "43", time.Time{})
	add("unsubmitted", "", time.Time{})
	add("over", "41", time.Now().Add(-time.Hour))

	// A cancellation that fails keeps the record.
	put("scancel.fail")
	put("squeue.out")
	if status, msg := alps("stop", "running"); status != 1 || !strings.Contains(msg, "the session is kept") {
		t.Errorf("failed stop: %d %s", status, msg)
	}
	os.Remove(filepath.Join(home, "scancel.fail"))

	// Looking at the sessions removes those that are over.
	if status, msg := alps("status"); status != 0 || msg != "" {
		t.Errorf("status: %d %s", status, msg)
	}
	if live, err := sessions(); err != nil || names(live) != "queued running unsubmitted" {
		t.Errorf("sessions after status: %v %v", live, err)
	}
	if config, _ := os.ReadFile(files().sshConfig()); !strings.Contains(string(config), "Host running\n") || strings.Contains(string(config), "Host over\n") {
		t.Errorf("ssh configuration after status:\n%s", config)
	}

	for name, job := range map[string]string{"running": "42", "queued": "43", "unsubmitted": ""} {
		os.Remove(filepath.Join(home, "scancel.args"))
		dir := remoteSessionDir(home, name)
		os.MkdirAll(dir, 0o700)
		if status, msg := alps("stop", name); status != 0 {
			t.Errorf("stop %s: %d %s", name, status, msg)
		}
		if args, _ := os.ReadFile(filepath.Join(home, "scancel.args")); strings.TrimSpace(string(args)) != job {
			t.Errorf("stop %s cancelled %q", name, args)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("stop %s left files on the cluster", name)
		}
	}
	if live, _ := sessions(); len(live) != 0 {
		t.Errorf("sessions left: %v", live)
	}
}
