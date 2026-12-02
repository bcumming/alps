package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strings"
)

// apiKeys are the keys of an application of the CSCS Developer Portal.
type apiKeys struct {
	id, secret string
	source     string // where they come from, for messages
}

var apiKeysNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// The variables with the keys, in the environment or a key file.
const apiIDVar, apiSecretVar = "CSCS_CLIENT_ID", "CSCS_CLIENT_SECRET"

// apiKeysInEnvironment returns the keys in the environment, if both are there.
// They are used instead of a key file.
func apiKeysInEnvironment() (apiKeys, bool) {
	k := apiKeys{id: os.Getenv(apiIDVar), secret: os.Getenv(apiSecretVar), source: "the environment"}
	return k, k.id != "" && k.secret != ""
}

// loadAPIKeys returns the keys in the environment, or else those in a key file.
func loadAPIKeys(path string) (apiKeys, error) {
	if k, ok := apiKeysInEnvironment(); ok {
		return k, nil
	}
	data, err := readPrivate(path)
	if errors.Is(err, fs.ErrNotExist) {
		return apiKeys{}, fmt.Errorf("the CSCS API keys: %w (create keys at https://developer.cscs.ch)", err)
	}
	if err != nil {
		return apiKeys{}, fmt.Errorf("the CSCS API keys: %w", err)
	}
	k := apiKeys{source: path}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		switch strings.TrimSpace(strings.TrimPrefix(key, "export ")) {
		case apiIDVar:
			k.id = value
		case apiSecretVar:
			k.secret = value
		}
	}
	if k.id == "" || k.secret == "" {
		return apiKeys{}, fmt.Errorf("the CSCS API keys: %s must set %s and %s", path, apiIDVar, apiSecretVar)
	}
	return k, nil
}
