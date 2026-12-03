package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestIncludedAgent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(path, []byte("an agent"), 0o600); err != nil {
		t.Fatal(err)
	}
	want, err := readAgentBuild(path)
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{
		"agents/alps-linux-arm64.gz": {Data: want.compressed},
		"agents/alps-linux-amd64.gz": {Data: want.compressed[:len(want.compressed)-1]},
	}
	// The same program has the same checksum, wherever it comes from.
	if got, err := includedAgent(files, "arm64"); err != nil || got.sum != want.sum {
		t.Errorf("includedAgent = %v, %v; want the checksum %s", got, err, want.sum)
	}
	if _, err := includedAgent(files, "amd64"); err == nil {
		t.Error("an incomplete agent is accepted")
	}
	if _, err := includedAgent(fstest.MapFS{}, "arm64"); err == nil || !strings.Contains(err.Error(), "build it with 'make'") {
		t.Errorf("without agents: %v", err)
	}
}
