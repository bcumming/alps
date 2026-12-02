package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// usableTerm returns the client's terminal type if this machine knows it. If
// not, programs would not work, or ask for another type, so it returns
// xterm-256color: the terminals that are too new for the clusters, such as
// Ghostty and kitty, are compatible with it.
func usableTerm(term string, dirs []string) string {
	const fallback = "xterm-256color"
	if !hasTerminfo(term, dirs) && hasTerminfo(fallback, dirs) {
		return fallback
	}
	return term
}

// hasTerminfo reports whether one of the terminfo directories describes a
// terminal type. The file is in a directory named after the first letter, or
// after its code on some systems.
func hasTerminfo(term string, dirs []string) bool {
	if term == "" || strings.ContainsAny(term, "/\x00") {
		return false
	}
	for _, dir := range dirs {
		for _, sub := range []string{term[:1], fmt.Sprintf("%x", term[0])} {
			if _, err := os.Stat(filepath.Join(dir, sub, term)); err == nil {
				return true
			}
		}
	}
	return false
}

// terminfoDirs returns the directories that ncurses searches: see terminfo(5).
func terminfoDirs() []string {
	var dirs []string
	if dir := os.Getenv("TERMINFO"); dir != "" {
		dirs = append(dirs, dir)
	}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".terminfo"))
	}
	for _, dir := range filepath.SplitList(os.Getenv("TERMINFO_DIRS")) {
		if dir != "" {
			dirs = append(dirs, dir)
		}
	}
	return append(dirs, "/etc/terminfo", "/lib/terminfo", "/usr/share/terminfo")
}
