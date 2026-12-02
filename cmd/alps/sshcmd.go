package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// clientTailnetDir is where this machine's tailnet identity is stored.
func clientTailnetDir() string { return filepath.Join(stateDir(), "tsnet") }

// sshSetting is one ssh option of a session, as a keyword and its value.
type sshSetting struct{ key, value string }

// shQuote quotes s as one word for a POSIX shell.
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// sshQuote quotes a file name for an ssh configuration value.
func sshQuote(path string) string { return `"` + path + `"` }

// proxyCommand is the command ssh runs to reach a session's agent.
func proxyCommand(name string) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	return shQuote(self) + " proxy " + name, nil
}

// sshSettings returns the ssh options that connect to a session: the route
// (proxy), the key to log in with, and the one host key to accept.
func sshSettings(name, proxy string) []sshSetting {
	return []sshSetting{
		{"ProxyCommand", proxy},
		{"IdentityFile", sshQuote(sessionKeyPath(name))},
		{"IdentitiesOnly", "yes"},
		{"UserKnownHostsFile", sshQuote(sessionKnownHostsPath(name))},
		{"GlobalKnownHostsFile", "/dev/null"},
		{"StrictHostKeyChecking", "yes"},
		{"HostKeyAlias", name},
	}
}

// Options of ssh that take a value, from ssh(1). The value is either the rest
// of the argument or the next argument.
const sshValueFlags = "BbcDEeFIiJLlmOoPpQRSWw"

// sshHostIndex returns the position of the host in the arguments of an ssh
// command (without the leading "ssh"), or -1 if there is none.
func sshHostIndex(args []string) int {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			if i+1 < len(args) {
				return i + 1
			}
			return -1
		}
		if len(a) < 2 || a[0] != '-' {
			return i
		}
		for j := 1; j < len(a); j++ {
			if strings.IndexByte(sshValueFlags, a[j]) >= 0 {
				if j == len(a)-1 {
					i++ // the value is the next argument
				}
				break
			}
		}
	}
	return -1
}

const sshUsage = `usage: alps ssh <session> [ssh arguments...]

runs ssh in a running session. everything is passed on to the system ssh:

    alps ssh test                               interactive shell
    alps ssh test hostname                      one command
    alps ssh test -N -L 8000:localhost:8000     forward a port

'alps status' lists the running sessions.
`

func cmdSSH(args []string) error {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Print(sshUsage)
		return nil
	}
	// Tools such as git and rsync put ssh options before the host.
	i := sshHostIndex(args)
	if i < 0 {
		return usageErrorf("ssh", "no session given")
	}
	name := args[i]
	if at := strings.LastIndexByte(name, '@'); at >= 0 {
		name = name[at+1:] // the agent ignores the user name
	}
	return execSSH(name, args)
}

// execSSH replaces this process with the system ssh, connecting to a running
// session. args are the arguments of ssh, with the session as the host.
func execSSH(name string, args []string) error {
	if _, err := findSession(name); err != nil {
		return err
	}
	proxy, err := proxyCommand(name)
	if err != nil {
		return err
	}
	sshPath, err := exec.LookPath("ssh")
	if err != nil {
		return err
	}
	argv := []string{"ssh"}
	// ssh uses the first value it gets for an option, so these win over any
	// the caller passes.
	for _, s := range sshSettings(name, proxy) {
		argv = append(argv, "-o", s.key+"="+s.value)
	}
	argv = append(argv, args...)
	return syscall.Exec(sshPath, argv, os.Environ())
}

func cmdProxy(args []string) error {
	fs := newFlags("proxy", "usage: alps proxy [flags] <session>\n\nconnects stdin and stdout to the ssh server of a session's agent.\nssh runs this as its ProxyCommand; see 'alps ssh'.\n")
	wait := fs.DurationP("wait", "w", 30*time.Second, "how long to wait for the session's agent to be reachable")
	if err := fs.parse(args, "session"); err != nil {
		return err
	}
	st, err := findSession(fs.Arg(0))
	if err != nil {
		return err
	}

	// Standard output carries the connection: messages go to standard error.
	ctx := context.Background()
	conn, err := newTailnetClient().dial(ctx, st.node(), *wait)
	if err != nil {
		if st.Ends.IsZero() {
			return fmt.Errorf("%w; the session may not have started", err)
		}
		return fmt.Errorf("%w; job %s on %s may have ended ('alps stop %s' removes the session)", err, st.JobID, st.Cluster, st.Name)
	}
	defer conn.Close()
	splice(ctx, conn, conn, os.Stdout, os.Stdin)
	return nil
}
