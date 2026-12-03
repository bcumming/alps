package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeLoginNode makes "ssh <host> <command>" run the command on this machine,
// with a home directory of its own and stand-ins for the Slurm commands. It
// returns that home directory. The files in it control the commands.
func fakeLoginNode(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	home := t.TempDir()
	script := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// ssh -T [-o BatchMode=yes] -- <host> <command>
	script("ssh", `while [ "$1" != -- ]; do shift; done
[ "$2" = daint ] || exit 97
[ -f "$HOME/ssh.fail" ] && { echo "Permission denied" >&2; exit 255; }
echo "motd: welcome"
exec /bin/sh -c "$3"
`)
	script("sbatch", `printf '%s\n' "$@" > "$HOME/sbatch.args"
cat > "$HOME/sbatch.script"
[ -f "$HOME/sbatch.fail" ] && { echo "sbatch: error" >&2; exit 1; }
echo "4242;daint"
`)
	script("squeue", `cat "$HOME/squeue.out" 2>/dev/null
`)
	script("sacct", `cat "$HOME/sacct.out" 2>/dev/null
`)
	script("scancel", `echo "$@" > "$HOME/scancel.args"
# As if the user pressed Ctrl-C, or closed the terminal, now.
[ -f "$HOME/interrupt" ] && kill -INT $$ $PPID && kill -HUP $$ $PPID
echo done > "$HOME/scancel.done"
[ ! -f "$HOME/scancel.fail" ]
`)
	script("id", `[ "$1" = -gn ] && echo g123
`)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("HOME", home)
	return home
}

func TestSSHRemote(t *testing.T) {
	home := fakeLoginNode(t)
	ctx := context.Background()
	r := &sshRemote{host: "daint", arch: "arm64"}
	put := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	get := func(name string) string {
		data, _ := os.ReadFile(filepath.Join(home, name))
		return string(data)
	}

	if sum, err := r.installedAgent(ctx); err != nil || sum != "" {
		t.Fatalf("installedAgent before the installation: %q %v", sum, err)
	}
	build := filepath.Join(t.TempDir(), "agent")
	os.WriteFile(build, []byte("#!/bin/sh\necho \"agent: $*\"\n"), 0o600)
	agent, err := agentToInstall(ctx, r, r.arch, build)
	if err != nil || agent == nil {
		t.Fatalf("agentToInstall = %v, %v", agent, err)
	}

	options := jobSpec{
		session: "test", node: "alps-test-1", limit: 30 * time.Minute, partition: "debug", account: "csstaff",
		environment: environment{uenv: "prgenv-gnu/25.6:v2", view: "default"},
	}
	job, err := r.submit(ctx, options, agent, []byte(`{"auth_key":"tskey"}`))
	if err != nil || job != "4242" {
		t.Fatalf("submit = %q, %v", job, err)
	}
	// The agent is installed before the job runs.
	installed := filepath.Join(home, ".local/share/alps/alps-aarch64")
	if info, err := os.Stat(installed); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("installed build: %v %v", info, err)
	}
	if agent, err := agentToInstall(ctx, r, r.arch, build); err != nil || agent != nil {
		t.Errorf("agentToInstall after the installation = %v, %v", agent, err)
	}
	dir := filepath.Join(home, ".local/state/alps/sessions/test")
	if got := get(".local/state/alps/sessions/test/agent.json"); got != `{"auth_key":"tskey"}` {
		t.Errorf("agent.json = %q", got)
	}
	for path, want := range map[string]os.FileMode{dir: 0o700, dir + "/agent.json": 0o600} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want mode %o", path, info, err, want)
		}
	}
	want := "--parsable\n--job-name=alps-test-1\n--time=30\n--partition=debug\n--account=csstaff\n--output=" + dir + "/job-%j.out\n"
	if got := get("sbatch.args"); got != want {
		t.Errorf("sbatch arguments:\n%swant:\n%s", got, want)
	}
	script := get("sbatch.script")
	if !strings.HasPrefix(script, "#!/bin/sh\n#SBATCH --uenv=prgenv-gnu/25.6:v2\n#SBATCH --view=default\n") {
		t.Errorf("script:\n%s", script)
	}
	if strings.Contains(script, "tskey") || strings.Contains(script, "gunzip") {
		t.Errorf("the script has the auth key, or installs the agent:\n%s", script)
	}
	cmd := exec.Command("/bin/sh")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "agent: agent --session "+dir+"/agent.json\n" {
		t.Errorf("job: %q, %v", out, err)
	}

	// Without an account, the job is charged to the primary group.
	options.account = ""
	if _, err := r.submit(ctx, options, nil, nil); err != nil || !strings.Contains(get("sbatch.args"), "--account=g123\n") {
		t.Errorf("submit without an account: %v\n%s", err, get("sbatch.args"))
	}

	// Job state: from squeue while the job is there, and then from sacct.
	if _, ended, err := r.jobState(ctx, job); err != errJobUnknown || ended {
		t.Errorf("jobState of an unknown job: ended=%v err=%v", ended, err)
	}
	put("sacct.out", "CANCELLED by 1000\n")
	if state, ended, err := r.jobState(ctx, job); err != nil || state != "CANCELLED" || !ended {
		t.Errorf("jobState of a cancelled job = %q, %v, %v", state, ended, err)
	}
	put("squeue.out", "RUNNING\n")
	if state, ended, err := r.jobState(ctx, job); err != nil || state != "RUNNING" || ended {
		t.Errorf("jobState of a running job = %q, %v, %v", state, ended, err)
	}

	// Output that looks like an answer, and has several lines, arrives as it is.
	put(".local/state/alps/sessions/test/job-4242.out", "line 1\nalps-state=x\n")
	if out, err := r.jobOutput(ctx, "test", job); err != nil || out != "line 1\nalps-state=x" {
		t.Errorf("jobOutput = %q, %v", out, err)
	}

	// scancel can fail for a job that has ended, but not for one that runs.
	put("scancel.fail", "")
	if err := r.cancel(ctx, "test", job); err == nil || !strings.Contains(err.Error(), "RUNNING") {
		t.Errorf("failed cancel of a running job: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("the session directory is still on the cluster")
	}
	os.Remove(filepath.Join(home, "squeue.out"))
	if err := r.cancel(ctx, "test", job); err != nil || strings.TrimSpace(get("scancel.args")) != "4242" {
		t.Errorf("cancel of a job that has ended: %v, arguments %q", err, get("scancel.args"))
	}

	// Ctrl-C and the end of the terminal do not stop a cancellation.
	put("interrupt", "")
	os.Remove(filepath.Join(home, "scancel.done"))
	os.Remove(filepath.Join(home, "scancel.fail"))
	if err := r.cancel(ctx, "test", job); err != nil || get("scancel.done") == "" {
		t.Errorf("interrupted cancel: %v, done: %q", err, get("scancel.done"))
	}

	// Without a job id, cancel removes the files.
	os.MkdirAll(dir, 0o700)
	os.Remove(filepath.Join(home, "scancel.args"))
	if err := r.cancel(ctx, "test", ""); err != nil || get("scancel.args") != "" {
		t.Errorf("cancel without a job: %v, scancel %q", err, get("scancel.args"))
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("the session directory is still on the cluster")
	}

	// A failed submission leaves no session file, with its auth key, behind.
	put("sbatch.fail", "")
	if _, err := r.submit(ctx, options, nil, []byte("tskey")); err == nil {
		t.Error("submit did not fail")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("the session directory was left behind after a failed submission")
	}

	put("ssh.fail", "")
	if _, err := r.installedAgent(ctx); err == nil {
		t.Error("installedAgent without ssh access did not fail")
	}
	if _, _, err := r.jobState(ctx, job); err == nil || !strings.Contains(err.Error(), "Permission denied") {
		t.Errorf("jobState without ssh access: %v", err)
	}
}

// TestSSHInstallInterrupted checks that an incomplete copy of the agent does
// not replace the one that is there.
func TestSSHInstallInterrupted(t *testing.T) {
	home := fakeLoginNode(t)
	r := &sshRemote{host: "daint", arch: "arm64"}
	installed := filepath.Join(home, ".local/share/alps/alps-aarch64")
	os.MkdirAll(filepath.Dir(installed), 0o755)
	os.WriteFile(installed, []byte("old"), 0o755)
	build := filepath.Join(t.TempDir(), "agent")
	os.WriteFile(build, []byte("new build"), 0o600)
	agent, err := readAgentBuild(build)
	if err != nil {
		t.Fatal(err)
	}
	agent.sum = "0000" // does not match, as if cut short
	if _, err := r.submit(context.Background(), testJob, agent, nil); err == nil {
		t.Error("submit did not fail")
	}
	if files, _ := filepath.Glob(installed + "*"); len(files) != 1 {
		t.Errorf("files: %q", files)
	}
	if data, _ := os.ReadFile(installed); string(data) != "old" {
		t.Errorf("the installed build is %q", data)
	}
	if _, err := os.Stat(filepath.Join(home, "sbatch.args")); err == nil {
		t.Error("the job was submitted")
	}
}
