package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
)

// agentBuild is an agent build to install. It holds the content and not the
// path: a file can be rebuilt while 'alps connect' waits for a login, and would
// then not match the checksum.
type agentBuild struct {
	compressed []byte // with gzip
	sum        string // SHA-256 of the program, not compressed
}

// includedAgent returns the agent build for linux/<arch> that this program
// contains. files is agentFiles, which is empty without the build tag 'agents'.
func includedAgent(files fs.FS, arch string) (*agentBuild, error) {
	compressed, err := fs.ReadFile(files, "agents/alps-linux-"+arch+".gz")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New("this alps was built without the agents for the clusters: build it with 'make', or give an agent with --agent-binary")
	} else if err != nil {
		return nil, err
	}
	z, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, err
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, z); err != nil {
		return nil, err
	}
	return &agentBuild{compressed, hex.EncodeToString(hash.Sum(nil))}, nil
}

// readAgentBuild returns the agent build in a file, which is not compressed.
func readAgentBuild(path string) (*agentBuild, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	z.Write(data) // writing to a buffer does not fail
	z.Close()
	sum := sha256.Sum256(data)
	return &agentBuild{b.Bytes(), hex.EncodeToString(sum[:])}, nil
}

// installScript is shell text that installs a compressed agent build as $bin.
// source is a command that prints it, with a pipe, or "" for standard input.
// unique is part of the name of the file while it is incomplete.
func (a *agentBuild) installScript(source, unique string) string {
	return fmt.Sprintf(`new="$bin.new.%s"
mkdir -p "$(dirname "$bin")"
%sgunzip > "$new"
if [ "$(sha256sum < "$new" | cut -d' ' -f1)" != %s ]; then
    echo "alps: the agent build did not arrive intact" >&2
    rm -f "$new"
    exit 1
fi
chmod 755 "$new" && mv "$new" "$bin" || exit 1
`, unique, source, a.sum)
}

// partPrefix is the name of the parts of the compressed agent build, without
// their numbers. It contains the checksum, so that the job does not mix them
// with parts that an earlier session left.
func (a *agentBuild) partPrefix() string { return "agent-" + a.sum + ".gz." }

// agentToInstall returns the agent build to copy to the cluster, or nil if the
// cluster has it already. path is the build, or "" for the one in this program.
func agentToInstall(ctx context.Context, r remote, arch, path string) (*agentBuild, error) {
	var agent *agentBuild
	var err error
	if path == "" {
		agent, err = includedAgent(agentFiles, arch)
	} else {
		agent, err = readAgentBuild(path)
	}
	if err != nil {
		return nil, err
	}
	installed, err := r.installedAgent(ctx)
	if err != nil {
		return nil, err
	}
	if installed == agent.sum {
		return nil, nil
	}
	return agent, nil
}
