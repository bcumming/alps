package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The directories for the files of alps on the user's machine, and how to read
// and write files that must be private or complete.

// checkHome makes sure that there is a home directory. Without one, the paths
// below would be relative to the current directory, and so private keys would
// be written there.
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

// homeDir is the user's home directory: see checkHome.
func homeDir() string {
	home, _ := os.UserHomeDir()
	return home
}

// xdgDir returns the directory that an XDG variable names, or else one below
// the home directory. As the specification says, a relative path is ignored.
func xdgDir(variable, fallback string) string {
	if dir := os.Getenv(variable); filepath.IsAbs(dir) {
		return dir
	}
	return filepath.Join(homeDir(), fallback)
}

func userConfigDir() string { return xdgDir("XDG_CONFIG_HOME", ".config") }

// configDir is where the user's configuration is.
func configDir() string { return filepath.Join(userConfigDir(), "alps") }

// stateDir is where alps keeps its tailnet identity and its sessions.
func stateDir() string { return filepath.Join(xdgDir("XDG_STATE_HOME", ".local/state"), "alps") }

// expandHome replaces a leading "~/" with the user's home directory.
func expandHome(path string) string {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return filepath.Join(homeDir(), rest)
	}
	return path
}

// readPrivate reads a file with secrets, and refuses one that others can read.
func readPrivate(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if mode := info.Mode().Perm(); mode&0o077 != 0 {
		return nil, fmt.Errorf("other users have access to %s (mode %o); fix it with 'chmod 600 %s'", path, mode, path)
	}
	return os.ReadFile(path)
}

// readPrivateJSON reads a file with secrets in JSON.
func readPrivateJSON(path string, v any) error {
	data, err := readPrivate(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// writeFile writes a file so that others see the old content or the new, and
// never a part of it.
func writeFile(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	err = errors.Join(err, f.Chmod(mode), f.Close())
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}
