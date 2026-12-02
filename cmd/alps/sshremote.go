package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
)

// sshRemote reaches a cluster with the system ssh, under the cluster's name, so
// the user's own ssh configuration (jump hosts, signed keys, connection
// sharing) applies. Each call runs one /bin/sh script on the login node.
type sshRemote struct {
	host string // name of the cluster
	arch string
}

// sshHome is the home directory in the paths on the cluster. They are shell
// text, for use inside double quotes.
const sshHome = "$HOME"

// run runs a script on the login node with stdin as its input, and returns
// the values it printed as lines of the form "alps-<key>=<value>". Other
// output, such as text printed by the user's shell start-up files, is ignored.
func (r *sshRemote) run(ctx context.Context, script string, stdin io.Reader) (map[string]string, error) {
	cmd := exec.CommandContext(ctx, "ssh", r.args(script)...)
	cmd.Stdin = stdin
	cmd.Stderr = os.Stderr
	return r.values(ctx, cmd)
}

func (r *sshRemote) args(script string, options ...string) []string {
	return append(append([]string{"-T"}, options...), "--", r.host, "/bin/sh -c "+shQuote(script))
}

// runToEnd is run for what has to be completed. The terminal sends Ctrl-C to
// ssh too, and its end when the window is closed; here ssh ignores both. It
// does so if they are ignored when it starts.
func (r *sshRemote) runToEnd(ctx context.Context, script string, stdin io.Reader) (map[string]string, error) {
	cmd := exec.CommandContext(ctx, "/bin/sh", append([]string{"-c", `trap "" INT HUP; exec ssh "$@"`, "ssh"}, r.args(script)...)...)
	cmd.Stdin = stdin
	cmd.Stderr = os.Stderr
	return r.values(ctx, cmd)
}

// runQuiet is run for a check that is repeated: ssh does not ask for anything,
// and its messages are part of the error.
func (r *sshRemote) runQuiet(ctx context.Context, script string) (map[string]string, error) {
	cmd := exec.CommandContext(ctx, "ssh", r.args(script, "-o", "BatchMode=yes")...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	v, err := r.values(ctx, cmd)
	if msg := strings.TrimSpace(stderr.String()); err != nil && msg != "" {
		err = fmt.Errorf("%w: %s", err, msg)
	}
	return v, err
}

func (r *sshRemote) values(ctx context.Context, cmd *exec.Cmd) (map[string]string, error) {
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
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		if rest, ok := strings.CutPrefix(sc.Text(), "alps-"); ok {
			if k, v, ok := strings.Cut(rest, "="); ok {
				values[k] = strings.TrimSpace(v)
			}
		}
	}
	return values, sc.Err()
}

func (r *sshRemote) installedAgent(ctx context.Context) (string, error) {
	v, err := r.run(ctx, `echo "alps-sum=$(sha256sum "`+agentPath(sshHome, r.arch)+`" 2>/dev/null | cut -d' ' -f1)"`, nil)
	if err != nil {
		return "", err
	}
	sum, ok := v["sum"]
	if !ok {
		return "", fmt.Errorf("ssh %s: the login node did not answer as expected", r.host)
	}
	return sum, nil
}

func (r *sshRemote) submit(ctx context.Context, job jobSpec, agent *agentBuild, sessionFile []byte) (id string, err error) {
	if agent != nil {
		progress("copying the agent to %s", r.host)
		script := `bin="` + agentPath(sshHome, r.arch) + `"` + "\n" + agent.installScript("", "$$")
		if _, err := r.run(ctx, script, bytes.NewReader(agent.compressed())); err != nil {
			return "", err
		}
	}
	dir := remoteSessionDir(sshHome, job.session)
	defer func() {
		// ssh can fail after the job was submitted.
		if err != nil {
			err = abandon(ctx, err, r.host+":"+dir, func(ctx context.Context) error {
				_, err := r.runToEnd(ctx, `rm -rf "`+dir+`"`, nil)
				return err
			})
		}
	}()
	if job.container != nil && job.container.file != nil {
		// In a file and not in the job script, which Slurm keeps: an EDF can
		// set variables that are secret.
		if _, err := r.run(ctx, `
umask 077
d="`+dir+`"
mkdir -p "$d" && chmod 700 "$d" && cat > "$d/`+edfFileName+`"
`, bytes.NewReader(job.container.file)); err != nil {
			return "", err
		}
	}
	// sbatch on Alps has no default account. The primary group is the user's
	// primary project.
	account := `"$(id -gn)"`
	if job.account != "" {
		account = shQuote(job.account)
	}
	args := []string{
		"--parsable",
		"--job-name=" + shQuote(job.node),
		fmt.Sprintf("--time=%d", slurmMinutes(job.limit)),
		"--partition=" + shQuote(job.partition),
		"--account=" + account,
		`--output="$d/` + jobOutputName("%j") + `"`,
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	// Not interrupted by ctx: without the job id the job cannot be cancelled.
	submitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	// The session file comes on standard input, so that its secrets never
	// appear on a command line. The job script has none.
	v, err := r.runToEnd(submitCtx, `
umask 077
d="`+dir+`"
mkdir -p "$d" && chmod 700 "$d" || exit 1
cat > "$d/`+sessionFileName+`" || exit 1
job=$(printf %s `+shQuote(jobScript(sshHome, r.arch, job, nil))+` | sbatch `+strings.Join(args, " ")+`) || exit 1
echo "alps-job=$job"
`, bytes.NewReader(sessionFile))
	if err != nil {
		return "", err
	}
	// --parsable prints "<id>" or "<id>;<cluster>".
	id, _, _ = strings.Cut(v["job"], ";")
	if !jobIDRE.MatchString(id) {
		return "", fmt.Errorf("ssh %s: sbatch did not return a job id", r.host)
	}
	return id, nil
}

// errJobUnknown is returned for a job that Slurm does not know.
var errJobUnknown = errors.New("the job is not known")

func (r *sshRemote) jobState(ctx context.Context, id string) (state string, ended bool, err error) {
	// squeue does not know a job that has ended, or only for a short time.
	v, err := r.runQuiet(ctx, `
s=$(squeue -h -j `+id+` -o %T 2>/dev/null | head -n1)
[ -n "$s" ] || s=$(sacct -X -n -P -j `+id+` -o State 2>/dev/null | head -n1)
echo "alps-state=$s"
`)
	if err != nil {
		return "", false, err
	}
	// The state can have a detail, as in "CANCELLED by 1000".
	fields := strings.Fields(v["state"])
	if len(fields) == 0 {
		return "", false, errJobUnknown
	}
	return fields[0], slices.Contains(endStates, fields[0]), nil
}

func (r *sshRemote) jobOutput(ctx context.Context, name, id string) (string, error) {
	// Encoded, to tell it from other output.
	v, err := r.run(ctx, `
f="`+remoteSessionDir(sshHome, name)+`/`+jobOutputName(id)+`"
[ -r "$f" ] || { echo "alps: $f does not exist" >&2; exit 1; }
echo "alps-output=$(tail -n 20 "$f" | base64 | tr -d '\n')"
`, nil)
	if err != nil {
		return "", err
	}
	out, err := base64.StdEncoding.DecodeString(v["output"])
	return strings.TrimSpace(string(out)), err
}

func (r *sshRemote) cancel(ctx context.Context, name, id string) error {
	remove := `rm -rf "` + remoteSessionDir(sshHome, name) + `"`
	if id == "" {
		_, err := r.runToEnd(ctx, remove, nil)
		return err
	}
	v, err := r.runToEnd(ctx, `
scancel `+id+`
echo "alps-scancel=$?"
`+remove, nil)
	if err != nil {
		return err
	}
	if v["scancel"] != "0" {
		// It can be an error to cancel a job that has ended: that is fine here.
		if state, ended, err := r.jobState(ctx, id); !ended && !errors.Is(err, errJobUnknown) {
			return fmt.Errorf("ssh %s: scancel failed, and the job is %s", r.host, cmp.Or(state, "in an unknown state"))
		}
	}
	return nil
}
