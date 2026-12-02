package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/pflag"
)

// clientTailnetDir is where this machine's tailnet identity is stored.
func clientTailnetDir() string { return filepath.Join(stateDir(), "tsnet") }

// sshConfigPath is the ssh configuration file that alps maintains, with one
// Host block for each running session.
func sshConfigPath() string { return filepath.Join(stateDir(), "ssh_config") }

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

// hostBlock is the ssh configuration entry for a session.
func hostBlock(name string) (string, error) {
	proxy, err := proxyCommand(name)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Host %s\n", name)
	for _, s := range sshSettings(name, proxy) {
		fmt.Fprintf(&b, "    %s %s\n", s.key, s.value)
	}
	return b.String(), nil
}

// writeSSHConfig rewrites the ssh configuration file that alps maintains.
func writeSSHConfig() error {
	live, err := liveSessions()
	if err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("# Written by alps: one entry for each running session. Do not edit.\n")
	for _, st := range live {
		block, err := hostBlock(st.Name)
		if err != nil {
			return err
		}
		b.WriteString("\n" + block)
	}
	if err := os.MkdirAll(stateDir(), 0o700); err != nil {
		return err
	}
	return os.WriteFile(sshConfigPath(), []byte(b.String()), 0o600)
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
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(os.Stderr, sshUsage)
		if len(args) == 0 {
			os.Exit(2)
		}
		return nil
	}
	// Tools such as git and rsync put ssh options before the host.
	i := sshHostIndex(args)
	if i < 0 {
		return errors.New("ssh: no session name given")
	}
	name := args[i]
	if at := strings.LastIndexByte(name, '@'); at >= 0 {
		name = name[at+1:] // the agent ignores the user name
	}
	if _, err := liveSession(name); err != nil {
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
	fs := pflag.NewFlagSet("alps proxy", pflag.ExitOnError)
	wait := fs.DurationP("wait", "w", 30*time.Second, "how long to wait for the session's agent to be reachable")
	verbose := fs.BoolP("verbose", "v", false, "print the tailnet backend's log")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: alps proxy [flags] <session>\n\nconnects stdin and stdout to the ssh server of a session's agent.\nssh runs this as its ProxyCommand; see 'alps ssh'.\n\n%s", fs.FlagUsages())
	}
	fs.Parse(args)
	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(2)
	}
	st, err := liveSession(fs.Arg(0))
	if err != nil {
		return err
	}

	// Standard output carries the connection: messages go to standard error.
	ctx := context.Background()
	ts, err := joinClient(ctx, "", *verbose)
	if err != nil {
		return err
	}
	defer ts.Close()

	waitCtx, cancel := context.WithTimeout(ctx, *wait)
	addr, err := waitForPeer(waitCtx, ts, st.Name)
	cancel()
	if err != nil {
		return fmt.Errorf("%w; job %s on %s may have ended ('alps stop %s' removes the session)", err, st.JobID, st.Cluster, st.Name)
	}
	dialCtx, cancel := context.WithTimeout(ctx, *wait)
	conn, err := ts.Dial(dialCtx, "tcp", net.JoinHostPort(addr.String(), sessionPort))
	cancel()
	if err != nil {
		return err
	}
	defer conn.Close()

	// Copy until either side closes.
	done := make(chan struct{}, 2)
	go func() { io.Copy(conn, os.Stdin); done <- struct{}{} }()
	go func() { io.Copy(os.Stdout, conn); done <- struct{}{} }()
	<-done
	return nil
}

func cmdSSHConfig(args []string) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		fmt.Fprint(os.Stderr, "usage: alps ssh-config <session>\n\nprints the ssh configuration entry for a running session.\n")
		if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
			return nil
		}
		os.Exit(2)
	}
	st, err := liveSession(args[0])
	if err != nil {
		return err
	}
	block, err := hostBlock(st.Name)
	if err != nil {
		return err
	}
	fmt.Print(block)
	return nil
}

func cmdSetupSSH(args []string) error {
	fs := pflag.NewFlagSet("alps setup-ssh", pflag.ExitOnError)
	fs.Usage = func() {
		fmt.Fprint(os.Stderr, "usage: alps setup-ssh\n\nadds an Include line to ~/.ssh/config, so that 'ssh <session>' and editors\ncan reach running sessions by name. run it once.\n")
	}
	fs.Parse(args)
	if fs.NArg() > 0 {
		fs.Usage()
		os.Exit(2)
	}
	if err := writeSSHConfig(); err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	changed, err := addInclude(filepath.Join(home, ".ssh", "config"), sshConfigPath())
	if err != nil {
		return err
	}
	if changed {
		fmt.Printf("added an Include line for %s to ~/.ssh/config\n", sshConfigPath())
	} else {
		fmt.Println("~/.ssh/config already includes " + sshConfigPath())
	}
	return nil
}

// addInclude puts an Include line for target at the top of an ssh
// configuration file, unless it has one. It reports whether it changed the
// file. The line goes first because an Include after a Host line applies to
// that host only.
func addInclude(config, target string) (bool, error) {
	// Write through a symbolic link, as used by dotfile managers.
	if resolved, err := filepath.EvalSymlinks(config); err == nil {
		config = resolved
	}
	old, err := os.ReadFile(config)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	line := "Include " + sshQuote(target)
	for _, l := range strings.Split(string(old), "\n") {
		if strings.TrimSpace(l) == line {
			return false, nil
		}
	}
	mode := os.FileMode(0o600)
	if info, err := os.Stat(config); err == nil {
		mode = info.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(config), 0o700); err != nil {
		return false, err
	}
	content := "# sessions on Alps compute nodes, see 'alps status'\n" + line + "\n"
	if len(old) > 0 {
		content += "\n" + string(old)
	}
	tmp := config + ".alps-new"
	if err := os.WriteFile(tmp, []byte(content), mode); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, config); err != nil {
		os.Remove(tmp)
		return false, err
	}
	return true, nil
}
