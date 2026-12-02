package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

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
	if err := os.MkdirAll(files().state(), 0o700); err != nil {
		return err
	}
	return writeFile(files().sshConfig(), []byte(b.String()), 0o600)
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
	own, ours := files().userSSHConfig(), files().sshConfig()
	changed, err := addInclude(own, ours)
	if err != nil {
		return err
	}
	if changed {
		fmt.Printf("added an Include line for %s to %s\n", ours, own)
	} else {
		fmt.Printf("%s already includes %s\n", own, ours)
	}
	return nil
}

func includeLine(target string) string { return "Include " + sshQuote(target) }

// includesFile reports whether an ssh configuration file has the line that
// addInclude adds.
func includesFile(config, target string) (bool, error) {
	data, err := os.ReadFile(config)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, l := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(l) == includeLine(target) {
			return true, nil
		}
	}
	return false, nil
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
	if included, err := includesFile(config, target); err != nil || included {
		return false, err
	}
	old, err := os.ReadFile(config)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	mode := os.FileMode(0o600)
	if info, err := os.Stat(config); err == nil {
		mode = info.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(config), 0o700); err != nil {
		return false, err
	}
	content := "# sessions on Alps compute nodes, see 'alps status'\n" + includeLine(target) + "\n"
	if len(old) > 0 {
		content += "\n" + string(old)
	}
	if err := writeFile(config, []byte(content), mode); err != nil {
		return false, err
	}
	return true, nil
}
