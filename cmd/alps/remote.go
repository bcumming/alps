package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"alps/internal/firecrest"
)

// remote is access to a cluster, to install the agent and to work with the job
// that runs it. There are two ways: see the via constants.
type remote interface {
	// installedAgent returns the SHA-256 of the agent build on the cluster, or
	// "" if there is none.
	installedAgent(ctx context.Context) (string, error)

	// submit installs the agent build in the options, if any, writes the
	// session file, and submits the job that runs the agent. It returns the job
	// id. If it fails, it leaves no files with secrets.
	submit(ctx context.Context, o jobOptions, agentFile []byte) (id string, err error)

	// jobState returns the job's state as Slurm names it (PENDING, RUNNING,
	// ...), and whether the job has ended. It is an error if the job is not
	// known, which can be so for a moment after the submission.
	jobState(ctx context.Context, id string) (state string, ended bool, err error)

	// jobOutput returns the last lines that the job printed.
	jobOutput(ctx context.Context, name, id string) (string, error)

	// cancel ends the job, if it has not ended, and removes the session's files
	// from the cluster, including the session file if the agent never read it.
	cancel(ctx context.Context, name, id string) error
}

// The ways to reach a cluster.
const (
	viaF7T     = "f7t" // FirecREST, with API keys
	viaSSH     = "ssh" // the login node, with the user's own ssh configuration
	defaultVia = viaF7T
)

func checkVia(via string) error {
	if via != viaF7T && via != viaSSH {
		return fmt.Errorf("invalid way to reach the cluster %q: use %s or %s", via, viaF7T, viaSSH)
	}
	return nil
}

// newRemote prepares access to a cluster. It does not contact it.
func newRemote(cfg configFile, cluster, via string) (remote, error) {
	if err := checkCluster(cluster); err != nil {
		return nil, err
	}
	if err := checkVia(via); err != nil {
		return nil, err
	}
	info := clusters[cluster]
	if via == viaSSH {
		return &sshRemote{host: cluster, arch: info.arch}, nil
	}
	keys, err := loadAPIKeys(cfg.APIKeys)
	if err != nil {
		return nil, fmt.Errorf("%w; or use --via %s", err, viaSSH)
	}
	return newF7TRemote(cluster, info.arch, firecrest.New(firecrest.Config{
		BaseURL:      apiBase + "/" + info.platform + "/firecrest/v2",
		TokenURL:     tokenURL,
		System:       cluster,
		ClientID:     keys.id,
		ClientSecret: keys.secret,
		KeySource:    keys.source,
	})), nil
}

// clusterInfo is what cannot be asked of a cluster through FirecREST.
type clusterInfo struct {
	platform string // each platform has a FirecREST of its own
	arch     string // of the compute nodes, as Go names it
}

var clusters = map[string]clusterInfo{
	"clariden": {"ml", "arm64"},
	"daint":    {"hpc", "arm64"},
	"eiger":    {"hpc", "amd64"},
	"santis":   {"cw", "arm64"},
}

func checkCluster(name string) error {
	if _, ok := clusters[name]; !ok {
		return fmt.Errorf("unknown cluster %q: use one of %s", name, strings.Join(slices.Sorted(maps.Keys(clusters)), ", "))
	}
	return nil
}

// Paths on the cluster, below the home directory. The home directory is shared
// between clusters of different architectures, so the agent build is named
// after the machine type.

func agentPath(home, arch string) string {
	machine := map[string]string{"arm64": "aarch64", "amd64": "x86_64"}[arch]
	return home + "/.local/share/alps/alps-" + machine
}

func remoteSessionDir(home, name string) string {
	return home + "/.local/state/alps/sessions/" + name
}

type jobOptions struct {
	name      string // session name
	minutes   int
	partition string
	account   string
	uenv      string
	view      string
	container *container  // nil for none
	agent     *agentBuild // the agent build to install, or nil if it is there
}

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

var jobIDRE = regexp.MustCompile(`^[0-9]+$`)

// cleanupTimeout is for work that must not be interrupted. It leaves time to
// wait for FirecREST.
const cleanupTimeout = 5 * time.Minute

// Values that become part of the job script.
var uenvRE = regexp.MustCompile(`^[A-Za-z0-9/][A-Za-z0-9._/:@%,+=-]*$`)

// jobScript is the script of the job: it runs the agent. If install is set, it
// first installs the agent build in the options, if any, from the parts in the
// session's directory. The values in it need no quoting: see sessionNameRE,
// userNameRE and uenvRE. home can be $HOME.
func jobScript(home, arch string, o jobOptions, install bool) string {
	var b strings.Builder
	// Not a login shell: its start-up files could undo the uenv's settings.
	b.WriteString("#!/bin/sh\n")
	// Options of the uenv Slurm plugin: the environment is set for the whole
	// job, so every shell the agent starts inherits it.
	if o.uenv != "" {
		fmt.Fprintf(&b, "#SBATCH --uenv=%s\n", o.uenv)
		if o.view != "" {
			fmt.Fprintf(&b, "#SBATCH --view=%s\n", o.view)
		}
	}
	fmt.Fprintf(&b, "bin=%s\ndir=%s\n", agentPath(home, arch), remoteSessionDir(home, o.name))
	if install && o.agent != nil {
		b.WriteString(o.agent.installScript(`cat "$dir"/`+o.agent.partPrefix()+`* | `, "$SLURM_JOB_ID"))
		b.WriteString(`rm -f "$dir"/agent-*.gz.*` + "\n")
	}
	if o.container != nil {
		b.WriteString(o.container.startScript())
		return b.String()
	}
	// The agent refuses a session file that others can read. An uploaded file
	// can be such; until now the mode of the directory protected it.
	b.WriteString(`chmod 600 "$dir/agent.json"` + "\n")
	// exec, so that the agent gets the signal when the job ends and leaves
	// the tailnet.
	b.WriteString(`exec "$bin" agent --session "$dir/agent.json"` + "\n")
	return b.String()
}

// The states of a job that has ended.
var endStates = []string{
	"BOOT_FAIL", "CANCELLED", "COMPLETED", "DEADLINE", "FAILED", "LAUNCH_FAILED",
	"NODE_FAIL", "OUT_OF_MEMORY", "PREEMPTED", "REVOKED", "TIMEOUT",
}

// agentBinary finds the agent build for linux/<arch> on this machine: this
// program itself if it is one, otherwise alps-linux-<arch> beside it.
func agentBinary(arch string) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "linux" && runtime.GOARCH == arch {
		return self, nil
	}
	path := filepath.Join(filepath.Dir(self), "alps-linux-"+arch)
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("the cluster needs the agent build for linux/%s, and %s does not exist; build it with 'make server', "+
			"or give its location with --agent-binary", arch, path)
	}
	return path, nil
}
