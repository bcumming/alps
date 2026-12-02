package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// locations is where the files of alps are on the user's machine. All commands
// get the places from here, and 'alps config' prints them. The user can change
// some in sessions.yaml: see userConfig, which has the rules for that.
//
// The files on the cluster are in job.go.
type locations struct {
	home       string // the home directory
	configHome string // where programs have their configuration
	stateHome  string // where programs keep what they need from one run to the next
}

// files returns the locations, as the environment determines them.
func files() locations {
	home, _ := os.UserHomeDir() // see checkHome
	l := locations{home: home, configHome: filepath.Join(home, ".config"), stateHome: filepath.Join(home, ".local", "state")}
	// As the XDG specification says, a relative path is ignored.
	if dir := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(dir) {
		l.configHome = dir
	}
	if dir := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(dir) {
		l.stateHome = dir
	}
	return l
}

// checkHome makes sure that there is a home directory. Without one, locations
// would be relative to the current directory, and so private keys would be
// written there.
func checkHome() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if !filepath.IsAbs(home) {
		return fmt.Errorf("the home directory %q is not an absolute path", home)
	}
	return nil
}

// The user's configuration.

// config is the configuration file.
func (l locations) config() string { return filepath.Join(l.configHome, "alps", "sessions.yaml") }

// authKey is the tailnet auth key for jobs, unless the user chose another file.
func (l locations) authKey() string { return filepath.Join(l.configHome, "alps", "auth-key") }

// apiKeys is the file with the CSCS API keys of the given name. The place and
// format are those of the cscs-api-keys agent skill, so that one file serves
// every tool.
func (l locations) apiKeys(name string) string {
	return filepath.Join(l.configHome, "cscs", "api-keys", name+".env")
}

// userSSHConfig is the user's own ssh configuration.
func (l locations) userSSHConfig() string { return filepath.Join(l.home, ".ssh", "config") }

// The state of alps.

func (l locations) state() string { return filepath.Join(l.stateHome, "alps") }

// tailnetLogin has this machine's identity on the tailnet.
func (l locations) tailnetLogin() string { return filepath.Join(l.state(), "tsnet") }

// The files of the background process, 'alps tailnet'.
func (l locations) tailnetSocket() string { return filepath.Join(l.state(), "tailnet.sock") }
func (l locations) tailnetLock() string   { return filepath.Join(l.state(), "tailnet.lock") }
func (l locations) tailnetLog() string    { return filepath.Join(l.state(), "tailnet.log") }

// sshConfig is the ssh configuration that alps maintains, with one Host block
// for each session.
func (l locations) sshConfig() string { return filepath.Join(l.state(), "ssh_config") }

// sessions has a directory for each session, with its record and its keys.
func (l locations) sessions() string           { return filepath.Join(l.state(), "sessions") }
func (l locations) session(name string) string { return filepath.Join(l.sessions(), name) }
func (l locations) sessionRecord(name string) string {
	return filepath.Join(l.session(name), "session.json")
}
func (l locations) sessionKey(name string) string { return filepath.Join(l.session(name), "key") }
func (l locations) sessionKnownHosts(name string) string {
	return filepath.Join(l.session(name), "known_hosts")
}

// resolve returns the path that the user wrote in a file in the given directory:
// it can start with ~/, or be relative to that directory.
func (l locations) resolve(path, dir string) string {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return filepath.Join(l.home, rest)
	}
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(dir, path)
}
