package main

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
)

func cmdConfig(args []string) error {
	fs := newFlags("config", `usage: alps config

prints where alps has its files: the configuration, the keys and what it keeps
from one run to the next. it does not print their content.
`)
	if err := fs.parse(args); err != nil {
		return err
	}
	cfg, err := loadConfig()
	fmt.Print(formatPlaces(places(cfg, err)))
	return err
}

// place is a file or directory that alps uses.
type place struct {
	what string
	path string
	note string // "" if there is nothing to say
}

type placeGroup struct {
	title  string
	places []place
}

// places lists the files of alps, with the functions that the other commands
// use to find them. cfgErr is the error of loadConfig, or nil.
func places(cfg userConfig, cfgErr error) []placeGroup {
	l := files()

	config := place{"configuration file", cfg.path, missing(cfg.path, "optional")}
	authKey := place{"Tailscale auth key", cfg.authKeyFile(), secret(cfg.authKeyFile(), "needed for 'alps connect'")}
	apiKeys := place{"CSCS API keys", cfg.apiKeyFile(), secret(cfg.apiKeyFile(), "needed with --via="+viaF7T)}
	if cfgErr != nil {
		config.note = "cannot be used: see below"
		authKey = place{what: authKey.what, note: "not known: it can be set in the file above"}
		apiKeys = place{what: apiKeys.what, note: authKey.note}
	}
	if _, ok := apiKeysInEnvironment(); ok {
		apiKeys.path, apiKeys.note = "$"+apiIDVar+" and $"+apiSecretVar, "used instead of a key file"
	}
	ssh := place{what: "your ssh configuration", path: l.userSSHConfig()}
	if included, err := includesFile(l.userSSHConfig(), l.sshConfig()); err != nil || !included {
		ssh.note = "does not include the sessions: see 'alps setup-ssh'"
	}

	agents := placeGroup{title: "agent builds, to copy to the clusters"}
	remote := placeGroup{title: "on the clusters"}
	byArch := map[string][]string{}
	for _, name := range slices.Sorted(maps.Keys(clusters)) {
		arch := clusters[name].arch
		byArch[arch] = append(byArch[arch], name)
	}
	for _, arch := range slices.Sorted(maps.Keys(byArch)) {
		names := strings.Join(byArch[arch], ", ")
		path, err := agentBuildPath(arch)
		if err != nil {
			path = err.Error()
		}
		agents.places = append(agents.places, place{names, path, missing(path, "build it with 'make server'")})
		remote.places = append(remote.places, place{"agent on " + names, agentPath("~", arch), ""})
	}
	remote.places = append(remote.places, place{"sessions", remoteSessionDir("~", "<session>"), ""})

	return []placeGroup{
		{"configuration", []place{config, authKey, apiKeys, ssh}},
		{"state", []place{
			{"tailnet login of this machine", l.tailnetLogin(), missing(l.tailnetLogin(), "made by the first 'alps connect'")},
			{"sessions and their keys", l.sessions(), missing(l.sessions(), "no sessions yet")},
			{"ssh configuration of sessions", l.sshConfig(), missing(l.sshConfig(), "no sessions yet")},
			{"log of 'alps tailnet'", l.tailnetLog(), missing(l.tailnetLog(), "not started yet")},
			{"socket of 'alps tailnet'", l.tailnetSocket(), missing(l.tailnetSocket(), "not running")},
			{"lock of 'alps tailnet'", l.tailnetLock(), missing(l.tailnetLock(), "not started yet")},
		}},
		agents,
		remote,
	}
}

// missing returns a note if a file does not exist, with what that means.
func missing(path, meaning string) string {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return "does not exist: " + meaning
	} else if err != nil {
		return err.Error()
	}
	return ""
}

// secret is missing for a file with secrets, which must also be private. It
// does not read the file.
func secret(path, meaning string) string {
	if note := missing(path, meaning); note != "" {
		return note
	}
	if err := checkPrivate(path); err != nil {
		return err.Error()
	}
	return ""
}

func formatPlaces(groups []placeGroup) string {
	width := 0
	for _, g := range groups {
		for _, p := range g.places {
			width = max(width, len(p.what))
		}
	}
	var b strings.Builder
	for i, g := range groups {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(g.title + ":\n")
		for _, p := range g.places {
			rest := p.path
			if p.note != "" {
				rest = strings.TrimSpace(rest + "  (" + p.note + ")")
			}
			fmt.Fprintf(&b, "  %-*s  %s\n", width, p.what, rest)
		}
	}
	return b.String()
}
