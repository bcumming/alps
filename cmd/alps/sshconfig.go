package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// sshConfigPath is the ssh configuration file that alps maintains, with one
// Host block for each running session.
func sshConfigPath() string { return filepath.Join(stateDir(), "ssh_config") }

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
	live, _ := sessions() // the others cannot be used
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
	return writeFile(sshConfigPath(), []byte(b.String()), 0o600)
}

// updateSSHConfig is writeSSHConfig for the commands whose own work is done
// without it.
func updateSSHConfig() {
	if err := writeSSHConfig(); err != nil {
		progress("the ssh configuration for sessions was not updated: %v", err)
	}
}

func cmdSSHConfig(args []string) error {
	fs := newFlags("ssh-config", "usage: alps ssh-config <session>\n\nprints the ssh configuration entry for a running session.\n")
	if err := fs.parse(args, "session"); err != nil {
		return err
	}
	st, err := findSession(fs.Arg(0))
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
	fs := newFlags("setup-ssh", "usage: alps setup-ssh\n\nadds an Include line to ~/.ssh/config, so that 'ssh <session>' and editors\ncan reach running sessions by name. run it once.\n")
	if err := fs.parse(args); err != nil {
		return err
	}
	if err := writeSSHConfig(); err != nil {
		return err
	}
	changed, err := addInclude(filepath.Join(homeDir(), ".ssh", "config"), sshConfigPath())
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
	if err := writeFile(config, []byte(content), mode); err != nil {
		return false, err
	}
	return true, nil
}
