package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAddInclude(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "dotfiles", "ssh_config")
	os.MkdirAll(filepath.Dir(real), 0o700)
	os.WriteFile(real, []byte("Host daint\n    User me\n"), 0o640)
	link := filepath.Join(dir, "config")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}

	changed, err := addInclude(link, "/state/alps/ssh_config")
	if err != nil || !changed {
		t.Fatalf("first call: changed=%v err=%v", changed, err)
	}
	data, _ := os.ReadFile(real)
	lines := strings.Split(string(data), "\n")
	if lines[1] != `Include "/state/alps/ssh_config"` || !strings.HasSuffix(string(data), "Host daint\n    User me\n") {
		t.Errorf("unexpected content:\n%s", data)
	}
	if info, _ := os.Lstat(link); info.Mode()&os.ModeSymlink == 0 {
		t.Error("the symbolic link was replaced by a file")
	}
	if info, _ := os.Stat(real); info.Mode().Perm() != 0o640 {
		t.Errorf("mode changed to %o", info.Mode().Perm())
	}
	if changed, err := addInclude(link, "/state/alps/ssh_config"); err != nil || changed {
		t.Errorf("second call: changed=%v err=%v", changed, err)
	}

	// A configuration file that does not exist yet.
	fresh := filepath.Join(dir, "new", "config")
	if changed, err := addInclude(fresh, "/x"); err != nil || !changed {
		t.Fatalf("new file: changed=%v err=%v", changed, err)
	}
}
