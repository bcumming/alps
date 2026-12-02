package main

import (
	"os"
	"path/filepath"
	"testing"
)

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
