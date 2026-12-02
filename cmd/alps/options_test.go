package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

const testConfig = `
auth-key-file: ~/keys/ts.key
sessions:
    - name: daint-debug
      time: 30m
      cluster: daint
      partition: debug
      uenv:
        name: prgenv-gnu/25.6:v2
        view: default
    - name: eiger-long
      cluster: eiger
      time: 3h
      account: csstaff
`

func TestResolveOptions(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(configDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath(), []byte(testConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(configPath())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AuthKeyFile != "~/keys/ts.key" {
		t.Errorf("auth-key-file = %q", cfg.AuthKeyFile)
	}
	resolve := func(args ...string) (connectOptions, error) {
		fs := connectFlags()
		fs.Parse(args)
		return resolveOptions(fs, cfg)
	}

	// Everything from the configuration, including the session's name.
	o, err := resolve("--config", "daint-debug")
	if err != nil {
		t.Fatal(err)
	}
	want := connectOptions{cluster: "daint", via: "f7t", jobSpec: jobSpec{
		session: "daint-debug", limit: 30 * time.Minute, partition: "debug",
		environment: environment{uenv: "prgenv-gnu/25.6:v2", view: "default"},
	}}
	if o != want {
		t.Errorf("from config: got %+v, want %+v", o, want)
	}

	// Flags win over the configuration; defaults fill the rest.
	o, err = resolve("--config", "eiger-long", "--time", "10m", "--session", "mine")
	if err != nil {
		t.Fatal(err)
	}
	want = connectOptions{cluster: "eiger", via: "f7t", jobSpec: jobSpec{
		session: "mine", limit: 10 * time.Minute, partition: "normal", account: "csstaff",
	}}
	if o != want {
		t.Errorf("flags over config: got %+v, want %+v", o, want)
	}

	// No configuration: a generated name and the defaults.
	o, err = resolve("--cluster", "daint")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(o.session, "daint-") || o.limit != 30*time.Minute || o.partition != "normal" {
		t.Errorf("defaults: got %+v", o)
	}

	// The way to the cluster: flag, configuration, general setting, default.
	via := func(args ...string) string {
		t.Helper()
		o, err := resolve(args...)
		if err != nil {
			t.Fatal(err)
		}
		return o.via
	}
	if got := via("--cluster", "daint", "--via=ssh"); got != "ssh" {
		t.Errorf("--via=ssh: %q", got)
	}
	cfg.Via = "ssh"
	if got := via("--cluster", "daint"); got != "ssh" {
		t.Errorf("via: ssh in general: %q", got)
	}
	cfg.Sessions[0].Via = "f7t"
	if got := via("--config", cfg.Sessions[0].Name); got != "f7t" {
		t.Errorf("via: f7t in the named configuration: %q", got)
	}

	for _, bad := range [][]string{
		{"--cluster", "daint", "--via", "http"},
		{},                                    // no cluster
		{"--config", "nope"},                  // unknown configuration
		{"--cluster", "daint", "--view", "v"}, // view without uenv
		{"--cluster", "daint", "--session", "daint"},
		{"--cluster", "daint", "--session", "Bad_Name"},
		{"--cluster", "daint", "--time", "30"},
		{"--cluster", "nope"},
		{"--cluster", "daint", "--uenv", "a\n#SBATCH --nodes=9"},
		{"--cluster", "daint", "--uenv", "a", "--view", "b c"},
	} {
		if _, err := resolve(bad...); err == nil {
			t.Errorf("resolve(%q) did not fail", bad)
		}
	}
}
