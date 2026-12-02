package main

import (
	"os"
	"path/filepath"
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
