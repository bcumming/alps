package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// agentBuild is an agent build to install. It holds the content and not the
// path: the file can be rebuilt while 'alps connect' waits for a login, and
// would then not match the checksum.
type agentBuild struct {
	data []byte
	sum  string // SHA-256
}

func readAgentBuild(path string) (*agentBuild, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	return &agentBuild{data: data, sum: hex.EncodeToString(sum[:])}, nil
}

func (a *agentBuild) compressed() []byte {
	var b bytes.Buffer
	z, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
	z.Write(a.data) // writing to a buffer does not fail
	z.Close()
	return b.Bytes()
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

// agentBuildPath is where the agent build for linux/<arch> is on this machine:
// this program itself if it is one, otherwise alps-linux-<arch> beside it.
func agentBuildPath(arch string) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "linux" && runtime.GOARCH == arch {
		return self, nil
	}
	return filepath.Join(filepath.Dir(self), "alps-linux-"+arch), nil
}

// findAgentBuild is agentBuildPath, and fails if there is no such file.
func findAgentBuild(arch string) (string, error) {
	path, err := agentBuildPath(arch)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("the cluster needs the agent build for linux/%s, and %s does not exist; build it with 'make server', "+
			"or give its location with --agent-binary", arch, path)
	}
	return path, nil
}

// agentToInstall returns the agent build to copy to the cluster, or nil if the
// cluster has it already. path is the build, or "" to find it.
func agentToInstall(ctx context.Context, r remote, arch, path string) (*agentBuild, error) {
	if path == "" {
		var err error
		if path, err = findAgentBuild(arch); err != nil {
			return nil, err
		}
	}
	agent, err := readAgentBuild(path)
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
