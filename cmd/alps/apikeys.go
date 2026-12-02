package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// apiKeys are the keys of an application of the CSCS Developer Portal.
type apiKeys struct {
	id, secret string
	source     string // where they come from, for messages
}

var apiKeysNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// apiKeysPath is the key file with the given name. The place and format are
// those of the cscs-api-keys agent skill, so that one file serves every tool.
func apiKeysPath(name string) string {
	return filepath.Join(userConfigDir(), "cscs", "api-keys", name+".env")
}

// loadAPIKeys returns the keys in the environment, or else those in the key
// file with the given name ("" is "default").
func loadAPIKeys(name string) (apiKeys, error) {
	const idVar, secretVar = "CSCS_CLIENT_ID", "CSCS_CLIENT_SECRET"
	k := apiKeys{id: os.Getenv(idVar), secret: os.Getenv(secretVar), source: "the environment"}
	if k.id != "" && k.secret != "" {
		return k, nil
	}
	if name == "" {
		name = "default"
	}
	if !apiKeysNameRE.MatchString(name) {
		return apiKeys{}, fmt.Errorf("invalid name of an API key file: %q", name)
	}
	path := apiKeysPath(name)
	data, err := readPrivate(path)
	if errors.Is(err, fs.ErrNotExist) {
		return apiKeys{}, fmt.Errorf("the CSCS API keys: %w (create keys at https://developer.cscs.ch)", err)
	}
	if err != nil {
		return apiKeys{}, fmt.Errorf("the CSCS API keys: %w", err)
	}
	k = apiKeys{source: path}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		switch strings.TrimSpace(strings.TrimPrefix(key, "export ")) {
		case idVar:
			k.id = value
		case secretVar:
			k.secret = value
		}
	}
	if k.id == "" || k.secret == "" {
		return apiKeys{}, fmt.Errorf("the CSCS API keys: %s must set %s and %s", path, idVar, secretVar)
	}
	return k, nil
}
