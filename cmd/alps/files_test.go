package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDirectories(t *testing.T) {
	t.Setenv("HOME", "/home/alice")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "relative") // ignored
	if err := checkHome(); err != nil {
		t.Error(err)
	}
	if got := stateDir(); got != "/home/alice/.local/state/alps" {
		t.Errorf("stateDir = %s", got)
	}
	if got := configDir(); got != "/home/alice/.config/alps" {
		t.Errorf("configDir = %s", got)
	}
	if got := expandHome("~/x"); got != "/home/alice/x" {
		t.Errorf("expandHome = %s", got)
	}
	t.Setenv("XDG_STATE_HOME", "/state")
	if got := stateDir(); got != "/state/alps" {
		t.Errorf("stateDir = %s", got)
	}

	// Private keys must not end up in the current directory.
	for _, home := range []string{"", "here"} {
		t.Setenv("HOME", home)
		if checkHome() == nil {
			t.Errorf("the home directory %q was accepted", home)
		}
	}
}

func TestReadPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth-key")
	if _, err := readAuthKey(path); !os.IsNotExist(err) {
		t.Errorf("a missing file: %v", err)
	}
	os.WriteFile(path, []byte(" tskey-1\n"), 0o600)
	if key, err := readAuthKey(path); err != nil || key != "tskey-1" {
		t.Errorf("readAuthKey = %q, %v", key, err)
	}
	for _, mode := range []os.FileMode{0o640, 0o604, 0o620} {
		os.Chmod(path, mode)
		if _, err := readAuthKey(path); err == nil || !strings.Contains(err.Error(), "chmod 600") {
			t.Errorf("mode %o: %v", mode, err)
		}
	}
}

func TestWriteFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f")
	for _, content := range []string{"one", "two"} {
		if err := writeFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if data, _ := os.ReadFile(path); string(data) != content {
			t.Errorf("content is %q, want %q", data, content)
		}
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode %o", info.Mode().Perm())
	}
	// A failure leaves nothing behind.
	os.Mkdir(filepath.Join(dir, "d"), 0o700)
	os.WriteFile(filepath.Join(dir, "d", "x"), nil, 0o600)
	if err := writeFile(filepath.Join(dir, "d"), nil, 0o600); err == nil {
		t.Error("a directory was replaced")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Errorf("files left: %v", entries)
	}
}
