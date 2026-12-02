package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// configFile is sessions.yaml: named sets of connection options.
type configFile struct {
	// AuthKeyFile is the file that holds the tailnet auth key for jobs.
	AuthKeyFile string `yaml:"auth-key-file"`
	// APIKeys is the name of the file with the CSCS API keys: see apiKeysPath.
	APIKeys string `yaml:"api-keys"`
	// Via is how to reach the cluster, for sessions that do not set it.
	Via      string          `yaml:"via"`
	Sessions []configSession `yaml:"sessions"`
}

type configSession struct {
	Name      string `yaml:"name"`
	Cluster   string `yaml:"cluster"`
	Via       string `yaml:"via"`
	Time      string `yaml:"time"`
	Partition string `yaml:"partition"`
	Account   string `yaml:"account"`
	Uenv      struct {
		Name string `yaml:"name"`
		View string `yaml:"view"`
	} `yaml:"uenv"`
	// Container has one of the two.
	Container struct {
		EDF   string `yaml:"edf"`   // as for --edf; a path is relative to this file
		Image string `yaml:"image"` // as for --image
	} `yaml:"container"`
}

func configDir() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "alps")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "alps")
}

func configPath() string         { return filepath.Join(configDir(), "sessions.yaml") }
func defaultAuthKeyPath() string { return filepath.Join(configDir(), "auth-key") }

// loadConfig reads sessions.yaml. A missing file is an empty configuration.
func loadConfig(path string) (configFile, error) {
	var c configFile
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true) // a misspelled option is an error, not ignored
	if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

func (c configFile) session(name string) (configSession, error) {
	var names []string
	for _, s := range c.Sessions {
		if s.Name == name {
			return s, nil
		}
		names = append(names, s.Name)
	}
	if len(names) == 0 {
		return configSession{}, fmt.Errorf("no configuration named %q: %s defines none", name, configPath())
	}
	return configSession{}, fmt.Errorf("no configuration named %q in %s: it defines %s", name, configPath(), strings.Join(names, ", "))
}

// expandHome replaces a leading "~/" with the user's home directory.
func expandHome(path string) string {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, rest)
	}
	return path
}

// parseTimeLimit reads a time limit such as 10m, 3h, 1h30m or 2d.
func parseTimeLimit(s string) (time.Duration, error) {
	var d time.Duration
	var err error
	if days, ok := strings.CutSuffix(s, "d"); ok {
		var n float64
		n, err = strconv.ParseFloat(days, 64)
		d = time.Duration(n * 24 * float64(time.Hour))
	} else {
		d, err = time.ParseDuration(s)
	}
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid time limit %q: use a form such as 10m, 3h, 1h30m or 2d", s)
	}
	return d, nil
}

// slurmMinutes is a time limit in the unit sbatch takes, rounded up.
func slurmMinutes(d time.Duration) int {
	return int(math.Ceil(d.Minutes()))
}
