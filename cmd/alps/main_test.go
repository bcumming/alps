package main

import (
	"bytes"
	"strings"
	"testing"
)

// TestUsageErrors checks that all commands treat mistakes on the command line
// in the same way.
func TestUsageErrors(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	for _, tc := range []struct {
		args   string
		status int
		want   string // in the message
	}{
		{"", 2, "usage: alps <command>"},
		{"nope", 2, `unknown command "nope"`},
		{"connect extra", 2, `connect: unexpected argument "extra"; see 'alps connect --help'`},
		{"connect --nope", 2, "connect: unknown flag: --nope; see 'alps connect --help'"},
		{"connect", 1, "no cluster"},
		{"status extra", 2, "status: unexpected argument"},
		{"stop", 2, "stop: no session given"},
		{"stop a b", 2, "stop: unexpected argument"},
		{"stop a", 1, `no session named "a"`},
		{"ssh", 2, "ssh: no session given"},
		{"ssh -v", 2, "ssh: no session given"},
		{"ssh-config", 2, "ssh-config: no session given"},
		{"setup-ssh x", 2, "setup-ssh: unexpected argument"},
		{"proxy", 2, "proxy: no session given"},
		{"tailnet x", 2, "tailnet: unexpected argument"},
		{"agent", 2, "agent: --session is required"},
		// 255 for every failure of exec: the others can come from the command.
		{"exec", 255, "has to follow '--'"},
		{"exec a -- true", 255, `no session named "a"`},
	} {
		var stderr bytes.Buffer
		if status := run(strings.Fields(tc.args), &stderr); status != tc.status || !strings.Contains(stderr.String(), tc.want) {
			t.Errorf("alps %s: status %d, message %q; want %d, %q", tc.args, status, stderr.String(), tc.status, tc.want)
		}
	}
	for _, c := range commands() {
		var stderr bytes.Buffer
		if status := run([]string{c.name, "--help"}, &stderr); status != 0 || stderr.Len() > 0 {
			t.Errorf("alps %s --help: status %d, %q", c.name, status, stderr.String())
		}
	}

	t.Setenv("HOME", "")
	if status := run([]string{"status"}, &bytes.Buffer{}); status != 1 {
		t.Errorf("without a home directory: status %d", status)
	}
}
