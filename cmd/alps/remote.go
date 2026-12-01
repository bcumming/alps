package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// The cluster is reached with the system ssh, under the cluster's name, so the
// user's own ssh configuration (jump hosts, signed keys, connection sharing)
// applies. Each call runs one /bin/sh script on the login node.

// Paths on the cluster, as shell text for use inside double quotes. The home
// directory is shared between clusters of different architectures, so the
// agent build is named after the machine type.
const (
	remoteBin         = `$HOME/.local/share/alps/alps-$(uname -m)`
	remoteSessionsDir = `$HOME/.local/state/alps/sessions`
)

var clusterNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

type remote struct {
	host string
}

// shQuote quotes s as one word for a POSIX shell.
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// run runs a script on the login node with stdin as its input, and returns
// the values it printed as lines of the form "alps-<key>=<value>". Other
// output, such as text printed by the user's shell start-up files, is ignored.
func (r remote) run(ctx context.Context, script string, stdin io.Reader) (map[string]string, error) {
	cmd := exec.CommandContext(ctx, "ssh", "-T", "--", r.host, "/bin/sh -c "+shQuote(script))
	cmd.Stdin = stdin
	cmd.Stderr = os.Stderr
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("ssh %s: %w", r.host, err)
	}
	values := map[string]string{}
	sc := bufio.NewScanner(&out)
	for sc.Scan() {
		if rest, ok := strings.CutPrefix(sc.Text(), "alps-"); ok {
			if k, v, ok := strings.Cut(rest, "="); ok {
				values[k] = strings.TrimSpace(v)
			}
		}
	}
	return values, nil
}

// probe returns the cluster's machine type (as uname prints it) and the
// SHA-256 of the agent build installed there, or "" if there is none.
func (r remote) probe(ctx context.Context) (machine, sum string, err error) {
	v, err := r.run(ctx, `
echo "alps-machine=$(uname -m)"
echo "alps-sum=$(sha256sum "`+remoteBin+`" 2>/dev/null | cut -d' ' -f1)"
`, nil)
	if err != nil {
		return "", "", err
	}
	if v["machine"] == "" {
		return "", "", fmt.Errorf("ssh %s: could not find the machine type", r.host)
	}
	return v["machine"], v["sum"], nil
}

// install copies an agent build to the cluster.
func (r remote) install(ctx context.Context, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = r.run(ctx, `
set -e
bin="`+remoteBin+`"
mkdir -p "$(dirname "$bin")"
cat > "$bin.new.$$"
chmod 755 "$bin.new.$$"
mv "$bin.new.$$" "$bin"
`, f)
	return err
}

type jobOptions struct {
	name      string // session name
	minutes   int
	partition string
	account   string
	uenv      string
	view      string
}

// submit writes the agent's session file to the cluster and submits the job
// that runs the agent. The file is passed on stdin, so that its secrets never
// appear on a command line. It returns the job id.
func (r remote) submit(ctx context.Context, o jobOptions, agentFile []byte) (string, error) {
	args := []string{
		"--parsable",
		"--job-name=" + shQuote("alps-"+o.name),
		fmt.Sprintf("--time=%d", o.minutes),
		"--partition=" + shQuote(o.partition),
	}
	if o.account != "" {
		args = append(args, "--account="+shQuote(o.account))
	}
	if o.uenv != "" {
		// Options of the uenv Slurm plugin: the environment is set for the
		// whole job, so every shell the agent starts inherits it.
		args = append(args, "--uenv="+shQuote(o.uenv))
		if o.view != "" {
			args = append(args, "--view="+shQuote(o.view))
		}
	}
	// exec, so that the agent gets the signal when the job ends and leaves
	// the tailnet.
	v, err := r.run(ctx, `
umask 077
d="`+remoteSessionsDir+`/`+o.name+`"
bin="`+remoteBin+`"
mkdir -p "$d" || exit 1
rm -f "$d/agent.json"
cat > "$d/agent.json" || exit 1
job=$(sbatch `+strings.Join(args, " ")+` --output="$d/job-%j.out" --wrap "exec $bin agent --session $d/agent.json")
if [ -z "$job" ]; then
    rm -f "$d/agent.json"
    exit 1
fi
echo "alps-job=$job"
`, bytes.NewReader(agentFile))
	if err != nil {
		return "", err
	}
	// --parsable prints "<id>" or "<id>;<cluster>".
	id, _, _ := strings.Cut(v["job"], ";")
	if !jobIDRE.MatchString(id) {
		return "", fmt.Errorf("ssh %s: sbatch did not return a job id", r.host)
	}
	return id, nil
}

var jobIDRE = regexp.MustCompile(`^[0-9]+$`)

// jobState returns the job's state as squeue prints it (PENDING, RUNNING,
// ...), or "" if the job is no longer in the queue.
func (r remote) jobState(ctx context.Context, id string) (string, error) {
	v, err := r.run(ctx, `echo "alps-state=$(squeue -h -j `+id+` -o %T 2>/dev/null | head -n1)"`, nil)
	if err != nil {
		return "", err
	}
	state, ok := v["state"]
	if !ok {
		return "", fmt.Errorf("ssh %s: squeue printed nothing", r.host)
	}
	return state, nil
}

// cancel ends the job and removes the session's files from the cluster,
// including the agent's session file if the agent never read it.
func (r remote) cancel(ctx context.Context, name, id string) error {
	_, err := r.run(ctx, `
scancel `+id+`
rm -rf "`+remoteSessionsDir+`/`+name+`"
`, nil)
	return err
}

// goArch maps a machine type from uname to the name Go uses.
func goArch(machine string) (string, error) {
	switch machine {
	case "aarch64", "arm64":
		return "arm64", nil
	case "x86_64", "amd64":
		return "amd64", nil
	}
	return "", fmt.Errorf("no agent build for machine type %q", machine)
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
		return "", fmt.Errorf("the cluster needs the agent build for linux/%s, and %s does not exist; build it with\n"+
			"    GOOS=linux GOARCH=%s CGO_ENABLED=0 go build -o %s ./cmd/alps\n"+
			"or give its location with --agent-binary", arch, path, arch, path)
	}
	return path, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
