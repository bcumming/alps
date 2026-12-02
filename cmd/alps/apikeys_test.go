package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadAPIKeys(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("CSCS_CLIENT_ID", "")
	t.Setenv("CSCS_CLIENT_SECRET", "")
	path := files().apiKeys("default")
	if _, err := loadAPIKeys(path); err == nil {
		t.Error("a missing key file was accepted")
	}
	os.MkdirAll(filepath.Dir(path), 0o700)
	write := func(content string) {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("# comment\nCSCS_CLIENT_ID=\nCSCS_CLIENT_SECRET=\n")
	if _, err := loadAPIKeys(path); err == nil {
		t.Error("empty keys were accepted")
	}
	write("# comment\nCSCS_CLIENT_ID=the-id\nexport CSCS_CLIENT_SECRET='a=b'\n")
	if k, err := loadAPIKeys(path); err != nil || k.id != "the-id" || k.secret != "a=b" {
		t.Errorf("loadAPIKeys: id %q, secret %q, %v", k.id, k.secret, err)
	}
	os.Chmod(path, 0o644)
	if _, err := loadAPIKeys(path); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Errorf("a key file that others can read: %v", err)
	}
	t.Setenv("CSCS_CLIENT_ID", "env-id")
	t.Setenv("CSCS_CLIENT_SECRET", "env-secret")
	if k, err := loadAPIKeys(path); err != nil || k.id != "env-id" {
		t.Errorf("keys in the environment: id %q, %v", k.id, err)
	}
}
