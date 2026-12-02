package main

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// userConfig is the user's configuration: the content of sessions.yaml, and the
// rules for what is not set there.
type userConfig struct {
	// AuthKeyFile is the file that holds the tailnet auth key for jobs.
	AuthKeyFile string `yaml:"auth-key-file"`
	// APIKeys is the name of the file with the CSCS API keys.
	APIKeys string `yaml:"api-keys"`
	// Via is how to reach the cluster, for sessions that do not set it.
	Via      string          `yaml:"via"`
	Sessions []configSession `yaml:"sessions"`

	path string // of the file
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

var unknownFieldRE = regexp.MustCompile(`field (\S+) not found in type \S+( \{.*\})?`)

// loadConfig reads sessions.yaml. Without the file, everything has its default.
func loadConfig() (userConfig, error) {
	c := userConfig{path: files().config()}
	data, err := os.ReadFile(c.path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true) // a misspelled option is an error, not ignored
	if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		// The message names the Go type, which means nothing to the user.
		return c, fmt.Errorf("%s: %s", c.path, unknownFieldRE.ReplaceAllString(err.Error(), `unknown key "$1"`))
	}
	if err := c.check(); err != nil {
		return c, fmt.Errorf("%s: %w", c.path, err)
	}
	return c, nil
}

// check finds mistakes that would otherwise be ignored, or lead to another file
// than the user meant. The options of a session are checked when it is started.
func (c userConfig) check() error {
	if c.APIKeys != "" && !apiKeysNameRE.MatchString(c.APIKeys) {
		return fmt.Errorf("api-keys: %q is not the name of a key file, without directory and .env", c.APIKeys)
	}
	if c.Via != "" {
		if err := checkVia(c.Via); err != nil {
			return fmt.Errorf("via: %w", err)
		}
	}
	seen := map[string]bool{}
	for i, s := range c.Sessions {
		if s.Name == "" {
			return fmt.Errorf("sessions: entry %d has no name", i+1)
		}
		if seen[s.Name] {
			return fmt.Errorf("sessions: there are two entries named %q", s.Name)
		}
		seen[s.Name] = true
	}
	return nil
}

// resolve returns a path in the file, which can be relative to the file.
func (c userConfig) resolve(path string) string {
	return files().resolve(path, filepath.Dir(c.path))
}

// authKeyFile is the file with the tailnet auth key for jobs.
func (c userConfig) authKeyFile() string {
	if c.AuthKeyFile != "" {
		return c.resolve(c.AuthKeyFile)
	}
	return files().authKey()
}

// apiKeyFile is the file with the CSCS API keys. They can also be in the
// environment: see loadAPIKeys.
func (c userConfig) apiKeyFile() string { return files().apiKeys(cmp.Or(c.APIKeys, "default")) }

// defaultVia is how to reach the cluster for a session that does not say.
func (c userConfig) defaultVia() string { return cmp.Or(c.Via, defaultVia) }

// session returns the options with the given name.
func (c userConfig) session(name string) (configSession, error) {
	var names []string
	for _, s := range c.Sessions {
		if s.Name == name {
			return s, nil
		}
		names = append(names, s.Name)
	}
	if len(names) == 0 {
		return configSession{}, fmt.Errorf("no configuration named %q: %s defines none", name, c.path)
	}
	return configSession{}, fmt.Errorf("no configuration named %q in %s: it defines %s", name, c.path, strings.Join(names, ", "))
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
