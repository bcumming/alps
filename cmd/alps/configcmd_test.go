package main

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// TestPlaces checks that 'alps config' shows what the other commands use, and
// what is wrong with it, but no secrets.
func TestPlaces(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("CSCS_CLIENT_ID", "")
	t.Setenv("CSCS_CLIENT_SECRET", "")
	show := func() string {
		cfg, err := loadConfig()
		return formatPlaces(places(cfg, err))
	}
	// line returns the line about something, without the name.
	line := func(out, what string) string {
		for _, l := range strings.Split(out, "\n") {
			if rest, ok := strings.CutPrefix(l, "  "+what+" "); ok {
				return strings.TrimSpace(rest)
			}
		}
		t.Errorf("nothing about %q in:\n%s", what, out)
		return ""
	}
	expect := func(out, what, want string) {
		t.Helper()
		if got := line(out, what); got != want {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}

	t.Setenv("XDG_CONFIG_HOME", "")
	out := show()
	expect(out, "configuration file", files().config()+"  (does not exist: optional)")
	expect(out, "Tailscale auth key", files().authKey()+"  (does not exist: needed for 'alps connect')")
	expect(out, "CSCS API keys", files().apiKeys("default")+"  (does not exist: needed with --via=f7t)")

	// What sessions.yaml changes.
	writeConfig(t, "auth-key-file: my-key\napi-keys: work\n")
	key := filepath.Join(filepath.Dir(files().config()), "my-key")
	os.WriteFile(key, []byte("tskey-secret"), 0o644)
	os.MkdirAll(filepath.Dir(files().apiKeys("work")), 0o700)
	os.WriteFile(files().apiKeys("work"), []byte("CSCS_CLIENT_SECRET=api-secret"), 0o600)
	os.MkdirAll(files().state(), 0o700)
	if _, err := addInclude(files().userSSHConfig(), files().sshConfig()); err != nil {
		t.Fatal(err)
	}
	out = show()
	expect(out, "configuration file", files().config())
	if got := line(out, "Tailscale auth key"); !strings.HasPrefix(got, key+"  (other users have access") {
		t.Errorf("an auth key that others can read: %q", got)
	}
	expect(out, "CSCS API keys", files().apiKeys("work"))
	expect(out, "your ssh configuration", files().userSSHConfig())
	expect(out, "sessions and their keys", files().sessions()+"  (does not exist: no sessions yet)")

	t.Setenv("CSCS_CLIENT_ID", "env-id")
	t.Setenv("CSCS_CLIENT_SECRET", "env-secret")
	out = show()
	expect(out, "CSCS API keys", "(from $CSCS_CLIENT_ID and $CSCS_CLIENT_SECRET, and not a file)")
	if strings.Contains(out, "secret") {
		t.Errorf("a secret is shown:\n%s", out)
	}

	// A file that cannot be used does not hide where everything is.
	writeConfig(t, "auth-key-fil: x\n")
	out = show()
	expect(out, "configuration file", files().config()+"  (cannot be used: see the error)")
	expect(out, "Tailscale auth key", "(not known: it can be set in the configuration file)")
	expect(out, "log of 'alps tailnet'", files().tailnetLog()+"  (does not exist: not started yet)")
}

// TestPlacesJSON checks the keys and the form of the output: scripts depend on it.
func TestPlacesJSON(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("CSCS_CLIENT_ID", "id")
	t.Setenv("CSCS_CLIENT_SECRET", "secret")
	writeConfig(t, "")
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	data, err := placesJSON(places(cfg, nil))
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Files map[string]map[string]any `json:"files"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(slices.Sorted(maps.Keys(out.Files)), " ")
	if want := "agent_amd64 agent_arm64 api_keys auth_key config sessions ssh_config tailnet_lock tailnet_log tailnet_login tailnet_socket user_ssh_config"; got != want {
		t.Errorf("keys: %s, want %s", got, want)
	}
	for key, want := range map[string]map[string]any{
		"config":   {"path": files().config(), "exists": true, "note": nil},
		"auth_key": {"path": files().authKey(), "exists": false, "note": "does not exist: needed for 'alps connect'"},
		"api_keys": {"path": nil, "exists": false, "note": "from $CSCS_CLIENT_ID and $CSCS_CLIENT_SECRET, and not a file"},
	} {
		if !reflect.DeepEqual(out.Files[key], want) {
			t.Errorf("%s: %v, want %v", key, out.Files[key], want)
		}
	}
}

// The documentation of the configuration.
const configDocs = "../../docs/configuration.md"

// TestConfigDocs checks that the documentation has every key of sessions.yaml
// and no others, and that its example works.
func TestConfigDocs(t *testing.T) {
	data, err := os.ReadFile(configDocs)
	if err != nil {
		t.Fatal(err)
	}
	docs := string(data)

	documented := map[string]bool{}
	for _, l := range strings.Split(docs, "\n") {
		if rest, ok := strings.CutPrefix(l, "| `"); ok {
			key, _, _ := strings.Cut(rest, "`")
			documented[key] = true
		}
	}
	keys := yamlKeys(userConfig{})
	for _, key := range keys {
		if !documented[key] {
			t.Errorf("the key %s is not documented", key)
		}
	}
	for key := range documented {
		if !slices.Contains(keys, key) && !strings.HasPrefix(key, "$") && !strings.ContainsAny(key, "/<") {
			t.Errorf("the documentation has a key %s, and the program does not", key)
		}
	}

	_, example, ok := strings.Cut(docs, "```yaml title=\"~/.config/alps/sessions.yaml\"\n")
	if !ok {
		t.Fatal("no example")
	}
	example, _, _ = strings.Cut(example, "```")
	writeConfig(t, example)
	os.WriteFile(filepath.Join(filepath.Dir(files().config()), "pytorch.toml"), []byte(`image = "x"`), 0o600)
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Sessions) < 3 {
		t.Errorf("%d sessions in the example", len(cfg.Sessions))
	}
	for _, s := range cfg.Sessions {
		fs := connectFlags()
		fs.Parse([]string{"--config", s.Name})
		if _, err := resolveOptions(fs, cfg); err != nil {
			t.Errorf("the example %s: %v", s.Name, err)
		}
	}
}

// yamlKeys returns the keys of a configuration, as the documentation writes
// them: those of a session without "sessions", and nested ones with a dot.
func yamlKeys(v any) []string {
	var keys []string
	var walk func(t reflect.Type, prefix string)
	walk = func(t reflect.Type, prefix string) {
		for i := range t.NumField() {
			f := t.Field(i)
			name := f.Tag.Get("yaml")
			if name == "" {
				continue // not from the file
			}
			keys = append(keys, prefix+name)
			switch f.Type.Kind() {
			case reflect.Struct:
				walk(f.Type, prefix+name+".")
			case reflect.Slice:
				walk(f.Type.Elem(), "")
			}
		}
	}
	walk(reflect.TypeOf(v), "")
	return keys
}
