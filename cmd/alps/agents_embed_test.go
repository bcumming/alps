//go:build agents

package main

import (
	"bytes"
	"compress/gzip"
	"debug/elf"
	"io"
	"testing"
)

// TestAgentFiles checks that this program contains an agent for every cluster,
// built for the right machine. It needs 'make server', and -tags agents.
func TestAgentFiles(t *testing.T) {
	machines := map[string]elf.Machine{"arm64": elf.EM_AARCH64, "amd64": elf.EM_X86_64}
	for name, c := range clusters {
		agent, err := includedAgent(agentFiles, c.arch)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		z, err := gzip.NewReader(bytes.NewReader(agent.compressed))
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(z)
		if err != nil {
			t.Fatal(err)
		}
		program, err := elf.NewFile(bytes.NewReader(data))
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if program.Machine != machines[c.arch] {
			t.Errorf("%s: the agent is for %v, want %v", name, program.Machine, machines[c.arch])
		}
	}
}
