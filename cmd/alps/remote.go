package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

// The cluster is reached through FirecREST, which can work with files and
// jobs but not run commands. What needs a command is done by the job.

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

// homeRoot holds the home directories, on every cluster.
const homeRoot = "/users"

type remote struct {
	host string // name of the cluster
	arch string
	api  *firecrest

	// Once homeDir has found them:
	home  string // the user's home directory
	group string // the user's primary group
}

// newRemote prepares access to a cluster. It does not contact it.
func newRemote(cfg configFile, cluster string) (*remote, error) {
	if err := checkCluster(cluster); err != nil {
		return nil, err
	}
	keys, err := loadAPIKeys(cfg.APIKeys)
	if err != nil {
		return nil, err
	}
	info := clusters[cluster]
	base := apiBase + "/" + info.platform + "/firecrest/v2"
	return &remote{host: cluster, arch: info.arch, api: newFirecrest(base, tokenURL, cluster, keys)}, nil
}

var userNameRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)

func (r *remote) homeDir(ctx context.Context) (string, error) {
	if r.home == "" {
		user, group, err := r.api.userInfo(ctx)
		if err != nil {
			return "", err
		}
		// The name becomes part of the job script.
		if !userNameRE.MatchString(user) {
			return "", fmt.Errorf("FirecREST on %s: unexpected user name %q", r.host, user)
		}
		r.home, r.group = homeRoot+"/"+user, group
	}
	return r.home, nil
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

// installedAgent returns the SHA-256 of the agent build on the cluster, or ""
// if there is none.
func (r *remote) installedAgent(ctx context.Context) (string, error) {
	home, err := r.homeDir(ctx)
	if err != nil {
		return "", err
	}
	sum, err := r.api.checksum(ctx, agentPath(home, r.arch))
	if isNotFound(err) {
		return "", nil
	}
	return sum, err
}

type jobOptions struct {
	name      string // session name
	minutes   int
	partition string
	account   string
	uenv      string
	view      string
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

// submit writes the session's files to the cluster and submits the job that
// runs the agent. It returns the job id. If it fails, it leaves no files.
func (r *remote) submit(ctx context.Context, o jobOptions, agentFile []byte) (id string, err error) {
	home, err := r.homeDir(ctx)
	if err != nil {
		return "", err
	}
	if o.account == "" {
		// sbatch on Alps has no default. The primary group is the user's
		// primary project.
		o.account = r.group
	}
	dir := remoteSessionDir(home, o.name)
	defer func() {
		// If the job was submitted in spite of the error, it ends at once: it
		// does not find the session file.
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
			defer cancel()
			if rerr := r.api.rm(cleanup, dir); rerr != nil {
				err = fmt.Errorf("%w (and %s:%s, which can hold the auth key, was not removed: %v)", err, r.host, dir, rerr)
			}
		}
	}()
	if err := r.api.mkdir(ctx, dir); err != nil {
		return "", err
	}
	// Uploaded files can be readable by others, so close the directory first.
	if err := r.api.chmod(ctx, dir, "700"); err != nil {
		return "", err
	}
	if o.agent != nil {
		if err := r.uploadAgent(ctx, dir, o.agent); err != nil {
			return "", err
		}
	}
	// The secrets go in a file, not in the script: Slurm keeps job scripts.
	if err := r.api.upload(ctx, dir, "agent.json", agentFile); err != nil {
		return "", err
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	// Not interrupted by ctx: without the job id the job cannot be cancelled.
	submitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	id, err = r.api.submitJob(submitCtx, jobDescription{
		Name:             "alps-" + o.name,
		Account:          o.account,
		Partition:        o.partition,
		TimeLimit:        o.minutes,
		WorkingDirectory: home,
		StandardOutput:   dir + "/job-%j.out",
		Script:           jobScript(home, r.arch, o),
	})
	if err != nil {
		return "", err
	}
	if !jobIDRE.MatchString(id) {
		return "", fmt.Errorf("FirecREST on %s: the submission did not return a job id", r.host)
	}
	return id, nil
}

var jobIDRE = regexp.MustCompile(`^[0-9]+$`)

// cleanupTimeout is for work that must not be interrupted. It leaves time to
// wait for the limit of requests per minute.
const cleanupTimeout = 3 * time.Minute

// partPrefix is the name of the parts of the compressed agent build, without
// their numbers. It contains the checksum, so that the job does not mix them
// with parts that an earlier session left.
func (a *agentBuild) partPrefix() string { return "agent-" + a.sum + ".gz." }

// uploadAgent uploads an agent build, compressed and in parts that are small
// enough for a direct upload.
func (r *remote) uploadAgent(ctx context.Context, dir string, agent *agentBuild) error {
	var b bytes.Buffer
	z, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
	z.Write(agent.data)
	if err := z.Close(); err != nil {
		return err
	}
	parts := slices.Collect(slices.Chunk(b.Bytes(), maxUpload))
	for i, part := range parts {
		progress("copying the agent to %s (%d of %d)", r.host, i+1, len(parts))
		if err := r.api.upload(ctx, dir, fmt.Sprintf("%s%02d", agent.partPrefix(), i), part); err != nil {
			return err
		}
	}
	return nil
}

// Values that become part of the job script.
var uenvRE = regexp.MustCompile(`^[A-Za-z0-9/][A-Za-z0-9._/:@%,+=-]*$`)

// jobScript is the script of the job: it installs the agent build if that was
// uploaded, and runs it. The values in it need no quoting: see sessionNameRE,
// userNameRE and uenvRE.
func jobScript(home, arch string, o jobOptions) string {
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
	if o.agent != nil {
		fmt.Fprintf(&b, `new="$bin.new.$SLURM_JOB_ID"
mkdir -p "$(dirname "$bin")"
cat "$dir"/%s* | gunzip > "$new"
if [ "$(sha256sum < "$new" | cut -d' ' -f1)" != %s ]; then
    echo "alps: the agent build did not arrive intact" >&2
    rm -f "$new"
    exit 1
fi
chmod 755 "$new" && mv "$new" "$bin" || exit 1
rm -f "$dir"/agent-*.gz.*
`, o.agent.partPrefix(), o.agent.sum)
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

// jobState returns the job's state as Slurm names it (PENDING, RUNNING, ...),
// and whether the job has ended.
func (r *remote) jobState(ctx context.Context, id string) (state string, ended bool, err error) {
	state, err = r.api.jobStatus(ctx, id)
	return state, slices.Contains(endStates, state), err
}

// jobOutput returns the last lines that the job printed.
func (r *remote) jobOutput(ctx context.Context, name, id string) (string, error) {
	home, err := r.homeDir(ctx)
	if err != nil {
		return "", err
	}
	out, err := r.api.tail(ctx, remoteSessionDir(home, name)+"/job-"+id+".out", 20)
	return strings.TrimSpace(out), err
}

// cancel ends the job and removes the session's files from the cluster,
// including the agent's session file if the agent never read it.
func (r *remote) cancel(ctx context.Context, name, id string) error {
	home, err := r.homeDir(ctx)
	if err != nil {
		return err
	}
	err = r.api.cancelJob(ctx, id)
	if err != nil {
		// It is an error to cancel a job that has ended: that is fine here.
		if _, ended, serr := r.jobState(ctx, id); ended || isNotFound(serr) {
			err = nil
		}
	}
	return errors.Join(err, r.api.rm(ctx, remoteSessionDir(home, name)))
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
