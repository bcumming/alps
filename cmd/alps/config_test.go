package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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

// writeConfig makes a sessions.yaml in a directory of its own.
func writeConfig(t *testing.T, content string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Dir(files().config()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files().config(), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadConfig(t *testing.T) {
	t.Setenv("HOME", "/home/alice")

	// Without the file, everything has its default.
	t.Setenv("XDG_CONFIG_HOME", "/config")
	c, err := loadConfig()
	if err != nil || c.authKeyFile() != "/config/alps/auth-key" || c.apiKeyFile() != "/config/cscs/api-keys/default.env" || c.defaultVia() != viaF7T {
		t.Errorf("no file: %+v, %v", c, err)
	}

	for value, want := range map[string]string{
		"~/ts.key": "/home/alice/ts.key",
		"/ts.key":  "/ts.key",
		"keys/ts":  "<config>/keys/ts", // relative to the file
	} {
		writeConfig(t, "auth-key-file: "+value)
		want = strings.Replace(want, "<config>", filepath.Dir(files().config()), 1)
		if c, err := loadConfig(); err != nil || c.authKeyFile() != want {
			t.Errorf("auth-key-file %s: %s, %v, want %s", value, c.authKeyFile(), err, want)
		}
	}
	writeConfig(t, "api-keys: work\nvia: ssh\n")
	if c, err := loadConfig(); err != nil || filepath.Base(c.apiKeyFile()) != "work.env" || c.defaultVia() != viaSSH {
		t.Errorf("got %+v, %v", c, err)
	}

	for content, want := range map[string]string{
		"sessions:\n  - name: a\n    partitoin: debug\n": `line 3: unknown key "partitoin"`,
		"sessions:\n  - cluster: daint\n":                "entry 1 has no name",
		"sessions: [{name: a}, {name: b}, {name: a}]":    `two entries named "a"`,
		"api-keys: ../work":                              "not the name of a key file",
		"via: http":                                      "via: invalid way",
		"sessions: [{name: a, uenv: {image: b}}]":        `unknown key "image"`,
		"sessions: {name: a}":                            "cannot unmarshal",
	} {
		writeConfig(t, content)
		if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), files().config()) {
			t.Errorf("%q: got error %v, want %q", content, err, want)
		}
	}
}
