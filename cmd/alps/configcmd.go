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
	fs := newFlags("config", `usage: alps config [flags]

prints where alps has its files on this machine: the configuration, the keys and
what it keeps from one run to the next. it does not print their content.
`)
	asJSON := fs.Bool("json", false, "print the places as JSON")
	if err := fs.parse(args); err != nil {
		return err
	}
	cfg, cfgErr := loadConfig()
	groups := places(cfg, cfgErr)
	if *asJSON {
		data, err := placesJSON(groups)
		if err != nil {
			return err
		}
		if _, err := os.Stdout.Write(data); err != nil {
			return err
		}
	} else {
		fmt.Print(formatPlaces(groups))
	}
	return cfgErr
}

// place is a file or directory that alps uses.
type place struct {
	key    string // in the output of --json; scripts depend on it
	what   string
	path   string // "" if there is none, or it is not known
	exists bool
	note   string // what is missing or wrong, or ""
}

type placeGroup struct {
	title  string
	places []place
}

// newPlace returns a file or directory. meaning is what it means if it does not
// exist.
func newPlace(key, what, path, meaning string) place {
	p := place{key: key, what: what, path: path}
	_, err := os.Stat(path)
	p.exists = err == nil
	if errors.Is(err, fs.ErrNotExist) {
		p.note = "does not exist: " + meaning
	} else if err != nil {
		p.note = err.Error()
	}
	return p
}

// newSecret is newPlace for a file with secrets, which must also be private. It
// does not read the file.
func newSecret(key, what, path, meaning string) place {
	p := newPlace(key, what, path, meaning)
	if p.exists {
		if err := checkPrivate(path); err != nil {
			p.note = err.Error()
		}
	}
	return p
}

// places lists the files of alps on this machine, with the functions that the
// other commands use to find them. cfgErr is the error of loadConfig, or nil.
func places(cfg userConfig, cfgErr error) []placeGroup {
	l := files()

	config := newPlace("config", "configuration file", cfg.path, "optional")
	authKey := newSecret("auth_key", "Tailscale auth key", cfg.authKeyFile(), "needed for 'alps connect'")
	apiKeys := newSecret("api_keys", "CSCS API keys", cfg.apiKeyFile(), "needed with --via="+viaF7T)
	if cfgErr != nil {
		const unknown = "not known: it can be set in the configuration file"
		config.note = "cannot be used: see the error" // which cmdConfig returns
		authKey = place{key: authKey.key, what: authKey.what, note: unknown}
		apiKeys = place{key: apiKeys.key, what: apiKeys.what, note: unknown}
	}
	if _, ok := apiKeysInEnvironment(); ok {
		apiKeys = place{key: apiKeys.key, what: apiKeys.what, note: "from $" + apiIDVar + " and $" + apiSecretVar + ", and not a file"}
	}
	ssh := newPlace("user_ssh_config", "your ssh configuration", l.userSSHConfig(), "")
	if included, err := includesFile(l.userSSHConfig(), l.sshConfig()); err != nil || !included {
		ssh.note = "does not include the sessions: see 'alps setup-ssh'"
	}

	agents := placeGroup{title: "agent builds, to copy to the clusters"}
	byArch := map[string][]string{}
	for _, name := range slices.Sorted(maps.Keys(clusters)) {
		byArch[clusters[name].arch] = append(byArch[clusters[name].arch], name)
	}
	for _, arch := range slices.Sorted(maps.Keys(byArch)) {
		key, what := "agent_"+arch, "for "+strings.Join(byArch[arch], ", ")
		if path, err := agentBuildPath(arch); err != nil {
			agents.places = append(agents.places, place{key: key, what: what, note: err.Error()})
		} else {
			agents.places = append(agents.places, newPlace(key, what, path, "build it with 'make server'"))
		}
	}

	return []placeGroup{
		{"configuration", []place{config, authKey, apiKeys, ssh}},
		{"state", []place{
			newPlace("tailnet_login", "tailnet login of this machine", l.tailnetLogin(), "made by the first 'alps connect'"),
			newPlace("sessions", "sessions and their keys", l.sessions(), "no sessions yet"),
			newPlace("ssh_config", "ssh configuration of sessions", l.sshConfig(), "no sessions yet"),
			newPlace("tailnet_log", "log of 'alps tailnet'", l.tailnetLog(), "not started yet"),
			newPlace("tailnet_socket", "socket of 'alps tailnet'", l.tailnetSocket(), "not running"),
			newPlace("tailnet_lock", "lock of 'alps tailnet'", l.tailnetLock(), "not started yet"),
		}},
		agents,
	}
}

// placesJSON is the output of --json. Scripts depend on it: add places and
// fields, but do not change or remove them.
func placesJSON(groups []placeGroup) ([]byte, error) {
	type entry struct {
		Path   *string `json:"path"` // null if there is none, or it is not known
		Exists bool    `json:"exists"`
		Note   *string `json:"note"` // for people; null if there is nothing to say
	}
	orNull := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	all := map[string]entry{}
	for _, g := range groups {
		for _, p := range g.places {
			all[p.key] = entry{orNull(p.path), p.exists, orNull(p.note)}
		}
	}
	return encodeJSON(map[string]any{"files": all})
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
