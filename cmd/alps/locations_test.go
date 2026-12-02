package main

import "testing"

func TestLocations(t *testing.T) {
	t.Setenv("HOME", "/home/alice")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "relative") // ignored
	if err := checkHome(); err != nil {
		t.Error(err)
	}
	for got, want := range map[string]string{
		files().config():             "/home/alice/.config/alps/sessions.yaml",
		files().authKey():            "/home/alice/.config/alps/auth-key",
		files().apiKeys("default"):   "/home/alice/.config/cscs/api-keys/default.env",
		files().userSSHConfig():      "/home/alice/.ssh/config",
		files().sshConfig():          "/home/alice/.local/state/alps/ssh_config",
		files().tailnetLogin():       "/home/alice/.local/state/alps/tsnet",
		files().sessionRecord("a"):   "/home/alice/.local/state/alps/sessions/a/session.json",
		files().resolve("~/x", "/d"): "/home/alice/x",
		files().resolve("/x", "/d"):  "/x",
		files().resolve("x/y", "/d"): "/d/x/y",
	} {
		if got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	t.Setenv("XDG_STATE_HOME", "/state")
	t.Setenv("XDG_CONFIG_HOME", "/config")
	if got := files().state(); got != "/state/alps" {
		t.Errorf("state is in %s", got)
	}
	if got := files().config(); got != "/config/alps/sessions.yaml" {
		t.Errorf("config is in %s", got)
	}

	// Private keys must not end up in the current directory.
	for _, home := range []string{"", "here"} {
		t.Setenv("HOME", home)
		if checkHome() == nil {
			t.Errorf("the home directory %q was accepted", home)
		}
	}
}
