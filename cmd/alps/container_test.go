package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

func TestImageContainer(t *testing.T) {
	for value, want := range map[string]string{
		"ubuntu":                                 "ubuntu",
		"ubuntu:latest":                          "ubuntu:latest",
		"library/ubuntu:24.04":                   "library/ubuntu:24.04",
		"docker://ubuntu:24.04":                  "ubuntu:24.04",
		"nvcr.io/nvidia/pytorch:24.01-py3":       "nvcr.io#nvidia/pytorch:24.01-py3",
		"nvcr.io#nvidia/pytorch:24.01-py3":       "nvcr.io#nvidia/pytorch:24.01-py3",
		"docker://ghcr.io/a/b/c:1":               "ghcr.io#a/b/c:1",
		"localhost/x:1":                          "localhost#x:1",
		"registry:5000/x:1":                      "registry:5000#x:1",
		"jfrog.svc.cscs.ch/docker-group/a/b:1.2": "jfrog.svc.cscs.ch#docker-group/a/b:1.2",
	} {
		if c, err := imageContainer(value); err != nil || c.image != want {
			t.Errorf("%s: got %+v, %v, want %s", value, c, err, want)
		}
	}
	for _, bad := range []string{
		"", "docker://", "/capstor/x.sqsh", "x.sqsh", "ubuntu@sha256:0000", "user@nvcr.io#x", "a b", "a\"b",
		"a'b", "$SCRATCH/x", "a\nb", "a`b`", "-x",
	} {
		if c, err := imageContainer(bad); err == nil {
			t.Errorf("%q was accepted as %+v", bad, c)
		}
	}
}

func TestEDFContainer(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	good := map[string]string{
		"image.toml": `image = "ubuntu:24.04"`,
		"base.toml":  `base_environment = "cpe-gnu-26.03"`,
		"bases.toml": "base_environment = [\"a\", \"/capstor/b.toml\", \"${HOME}/c.toml\"]\n[env]\nX = \"1\"\n[annotations]\ncom.hooks.cxi.enabled = \"false\"\n",
	}
	for name, content := range good {
		write(name, content)
		if c, err := edfContainer("./"+name, dir); err != nil || string(c.file) != content {
			t.Errorf("%s: %+v, %v", name, c, err)
		}
		if _, err := edfContainer(filepath.Join(dir, name), "/elsewhere"); err != nil {
			t.Errorf("absolute path: %v", err)
		}
		if _, err := edfContainer(name, dir); err != nil {
			t.Errorf("no slash: %v", err)
		}
	}
	for content, want := range map[string]string{
		``:                      "no image",
		`image = ""`:            "no image",
		`base_environment = []`: "no image",
		`workdir = "/x"`:        "no image",
		`image = ubuntu`:        "",
		`image = 3`:             "",
		`base_environment = 3`:  "has to be a string",
		`base_environment = ["a", "./common.toml"]`:      "relative path",
		"image = \"a\"\nbase_environment = \"x/y.toml\"": "relative path",
	} {
		write("bad.toml", content)
		if _, err := edfContainer("./bad.toml", dir); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got error %v, want %q", content, err, want)
		}
	}

	if c, err := edfContainer("cpe-gnu-26.03", dir); err != nil || c.name != "cpe-gnu-26.03" {
		t.Errorf("name: %+v, %v", c, err)
	}
	for _, bad := range []string{"a b", `a"`, "$x", "a\nb", "-x", "missing.toml", "./missing"} {
		if _, err := edfContainer(bad, dir); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestResolveContainer(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	os.MkdirAll(configDir(), 0o700)
	os.WriteFile(configPath(), []byte(`
sessions:
    - name: uenv
      cluster: daint
      uenv: {name: "prgenv-gnu/25.6:v2", view: default}
    - name: file
      cluster: daint
      container: {edf: ./own.toml}
    - name: image
      cluster: daint
      container: {image: "ubuntu:latest"}
    - name: both
      cluster: daint
      container: {image: "ubuntu:latest", edf: x}
    - name: mixed
      cluster: daint
      uenv: {name: a}
      container: {edf: x}
`), 0o600)
	own := `image = "own"`
	os.WriteFile(filepath.Join(configDir(), "own.toml"), []byte(own), 0o600)
	cfg, err := loadConfig(configPath())
	if err != nil {
		t.Fatal(err)
	}
	resolve := func(args string) (connectOptions, error) {
		fs := connectFlags()
		fs.Parse(strings.Fields(args))
		return resolveOptions(fs, cfg)
	}
	for args, want := range map[string]connectOptions{
		"--config uenv":                    {uenv: "prgenv-gnu/25.6:v2", view: "default"},
		"--config uenv --view modules":     {uenv: "prgenv-gnu/25.6:v2", view: "modules"},
		"--config uenv --uenv other":       {uenv: "other"},
		"--config uenv --image x:1":        {container: &container{image: "x:1"}},
		"--config uenv --edf y":            {container: &container{name: "y"}},
		"--config file":                    {container: &container{file: []byte(own)}},
		"--config file --image x:1":        {container: &container{image: "x:1"}},
		"--config image":                   {container: &container{image: "ubuntu:latest"}},
		"--config image --uenv u --view v": {uenv: "u", view: "v"},
		"--config image --image=":          {}, // none
		"-c daint --edf cpe-gnu-26.03":     {container: &container{name: "cpe-gnu-26.03"}},
	} {
		o, err := resolve(args)
		got := connectOptions{uenv: o.uenv, view: o.view, container: o.container}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v %+v, %v", args, got, got.container, err)
		}
	}
	for args, want := range map[string]string{
		"-c daint --edf a --image b":     "exclude each other",
		"-c daint --uenv a --edf b":      "exclude each other",
		"-c daint --image b --view v":    "--view needs",
		"--config image --view v":        "--view needs",
		"--config both":                  "more than one",
		"--config mixed":                 "more than one",
		"-c daint --edf ./does-not.toml": "on this machine",
	} {
		if _, err := resolve(args); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got error %v, want %q", args, err, want)
		}
	}
}

// runContainerJob runs a job script with a stand-in for srun, which reports
// how it was started. It returns the EDF and the output.
func runContainerJob(t *testing.T, script string, env ...string) (edf map[string]any, out string) {
	t.Helper()
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "srun"), []byte(`#!/bin/sh
for a in "$@"; do
    case $a in
    --environment=*) cp "${a#--environment=}" "$EDF_COPY" ;;
    --session) ;;
    *) printf '%s\n' "arg $a" ;;
    esac
done
[ -e "$SESSION_DIR/agent.json" ] && echo "agent.json is still there"
printf "stdin "; cat
`), 0o755)
	edfCopy := filepath.Join(bin, "edf")
	cmd := exec.Command("/bin/sh")
	cmd.Stdin = strings.NewReader(script)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "EDF_COPY="+edfCopy, "SLURM_JOB_ID=4242")
	cmd.Env = append(cmd.Env, env...)
	data, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("job: %v\n%s\nscript:\n%s", err, data, script)
	}
	if _, err := toml.DecodeFile(edfCopy, &edf); err != nil {
		t.Fatalf("the EDF of the job: %v", err)
	}
	return edf, string(data)
}

func TestContainerJob(t *testing.T) {
	home := t.TempDir()
	scratch, store := t.TempDir(), t.TempDir()
	dir := remoteSessionDir(home, "test")
	agent := agentPath(home, "arm64")
	agentMount := agent + ":" + agent + ":ro"
	const session = `{"key":"a\n$HOME ` + "`id`" + ` $(id) \\"}` // the shell must not interpret it
	all := []string{"SCRATCH=" + scratch, "STORE=" + store, "SESSION_DIR=" + dir}

	for _, c := range []struct {
		name      string
		container container
		env       []string
		want      map[string]any
	}{
		{"image", container{image: "nvcr.io#nvidia/pytorch:24.01-py3"}, all, map[string]any{
			"image": "nvcr.io#nvidia/pytorch:24.01-py3", "workdir": scratch,
			"mounts": []any{agentMount, scratch + ":" + scratch, store + ":" + store},
		}},
		{"image, no store", container{image: "ubuntu"}, append(all, "STORE="), map[string]any{
			"image": "ubuntu", "workdir": scratch, "mounts": []any{agentMount, scratch + ":" + scratch},
		}},
		{"image, store does not exist", container{image: "ubuntu"}, append(all, "STORE=/no/such"), map[string]any{
			"image": "ubuntu", "workdir": scratch, "mounts": []any{agentMount, scratch + ":" + scratch},
		}},
		{"image, nothing", container{image: "ubuntu"}, append(all, "STORE=", "SCRATCH="), map[string]any{
			"image": "ubuntu", "mounts": []any{agentMount},
		}},
		{"name", container{name: "cpe-gnu-26.03"}, all, map[string]any{
			"base_environment": "cpe-gnu-26.03", "mounts": []any{agentMount},
		}},
		{"file", container{file: []byte("image = \"x\"")}, all, map[string]any{
			"base_environment": dir + "/user.toml", "mounts": []any{agentMount},
		}},
	} {
		os.MkdirAll(dir, 0o700)
		os.WriteFile(dir+"/agent.json", []byte(session), 0o600)
		script := jobScript(home, "arm64", jobOptions{name: "test", container: &c.container}, true)
		if strings.Contains(script, "#SBATCH") || strings.Contains(script, "image = \"x\"") {
			t.Errorf("%s: script:\n%s", c.name, script)
		}
		edf, out := runContainerJob(t, script, c.env...)
		if !reflect.DeepEqual(edf, c.want) {
			t.Errorf("%s: EDF %v, want %v", c.name, edf, c.want)
		}
		if strings.Contains(out, "still there") || !strings.HasSuffix(out, "arg "+agent+"\narg agent\narg --container\narg -\nstdin "+session+"\n") {
			t.Errorf("%s: srun reports\n%s", c.name, out)
		}
	}
}

// TestContainerFile checks that both remotes copy the user's EDF, and remove it
// if the submission fails.
func TestContainerFile(t *testing.T) {
	const edf = "image = \"x\"\n[env]\nTOKEN = \"hidden\"\n"
	o := jobOptions{name: "test", minutes: 5, partition: "debug", container: &container{file: []byte(edf)}}
	check := func(t *testing.T, dir, script string) {
		t.Helper()
		if data, _ := os.ReadFile(dir + "/user.toml"); string(data) != edf {
			t.Errorf("user.toml = %q", data)
		}
		if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("session directory: %v %v, want mode 700", info, err)
		}
		if !strings.Contains(script, "--environment") || strings.Contains(script, "hidden") {
			t.Errorf("script:\n%s", script)
		}
	}
	t.Run("ssh", func(t *testing.T) {
		home := fakeLoginNode(t)
		r := &sshRemote{host: "daint", arch: "arm64"}
		dir := remoteSessionDir(home, "test")
		if _, err := r.submit(context.Background(), o, []byte("tskey")); err != nil {
			t.Fatal(err)
		}
		script, _ := os.ReadFile(home + "/sbatch.script")
		check(t, dir, string(script))
		os.WriteFile(home+"/sbatch.fail", nil, 0o600)
		if _, err := r.submit(context.Background(), o, []byte("tskey")); err == nil {
			t.Error("submit did not fail")
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Error("the session directory was left behind")
		}
	})
	t.Run("f7t", func(t *testing.T) {
		f, r := newFakeFirecrest(t)
		if _, err := r.submit(context.Background(), o, []byte("tskey")); err != nil {
			t.Fatal(err)
		}
		check(t, f.local(testSessionDir), f.job.Script)
	})
}

func TestFindShell(t *testing.T) {
	dir := t.TempDir()
	zsh, bash := filepath.Join(dir, "zsh"), filepath.Join(dir, "bash")
	os.WriteFile(zsh, nil, 0o755)
	os.WriteFile(bash, nil, 0o755)
	gone := filepath.Join(dir, "gone")
	for _, c := range []struct {
		inContainer bool
		own         string
		others      []string
		want        userShell
	}{
		{false, zsh, []string{bash}, userShell{zsh, true}},
		{false, "", []string{bash}, userShell{bash, true}},
		{false, "/bin/sh", []string{bash}, userShell{"/bin/sh", true}},
		{true, zsh, []string{bash}, userShell{zsh, false}},
		{true, gone, []string{bash}, userShell{bash, false}},
		{true, gone, []string{gone, zsh}, userShell{zsh, false}},
		{true, "/bin/sh", []string{bash}, userShell{bash, false}},
		{true, "/bin/sh", []string{gone, "/bin/sh"}, userShell{"/bin/sh", false}},
		{true, dir, []string{bash}, userShell{bash, false}}, // a directory
	} {
		if got := findShell(c.inContainer, c.own, c.others...); got != c.want {
			t.Errorf("%+v: got %+v", c, got)
		}
	}
}
