package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"alps/internal/firecrest"
)

// fakeFirecrest is a FirecREST server for the cluster daint and the user
// alice. The files are real files, in a temporary directory.
type fakeFirecrest struct {
	*httptest.Server
	root      string // stands for / on the cluster
	expires   int    // lifetime of a token, in seconds
	tokens    int    // number of tokens given out
	requests  []string
	job       firecrest.JobDescription // the last job submitted
	state     string                   // its state; "" if it is not known
	canceled  bool
	submitted int // number of jobs submitted

	// fail returns the status and body to fail a request with, or 0.
	fail func(r *http.Request) (int, string)
	// lose returns the status and body to answer with after a request was
	// carried out, or 0.
	lose func(r *http.Request) (int, string)
}

func newFakeFirecrest(t *testing.T) (*fakeFirecrest, *f7tRemote) {
	t.Helper()
	f := &fakeFirecrest{root: t.TempDir(), expires: 300}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	if err := os.MkdirAll(f.local("/users/alice"), 0o700); err != nil {
		t.Fatal(err)
	}
	return f, f.remote()
}

func quick(p firecrest.Policy) firecrest.Policy {
	for kind, rule := range p.On {
		p = p.With(kind, firecrest.Rule{Retries: rule.Retries, Pause: time.Millisecond, Max: time.Millisecond})
	}
	return p
}

func (f *fakeFirecrest) remote() *f7tRemote {
	api := firecrest.New(firecrest.Config{BaseURL: f.URL + "/api", TokenURL: f.URL + "/token", System: "daint",
		ClientID: "id", ClientSecret: "secret", KeySource: "test"})
	r := newF7TRemote("daint", "arm64", api)
	// The same policies, without the long pauses.
	r.steps, r.cancels, r.lookAgain = api.With(quick(stepPolicy)), api.With(quick(cancelPolicy)), time.Millisecond
	return r
}

func (f *fakeFirecrest) local(path string) string { return filepath.Join(f.root, path) }

func (f *fakeFirecrest) serve(w http.ResponseWriter, r *http.Request) {
	reply := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if v != nil {
			json.NewEncoder(w).Encode(v)
		}
	}
	type obj = map[string]any
	if r.URL.Path == "/token" {
		if id, secret, _ := r.BasicAuth(); id != "id" || secret != "secret" {
			reply(401, obj{"error": "invalid_client", "error_description": "Invalid client or Invalid client credentials"})
			return
		}
		f.tokens++
		reply(200, obj{"access_token": fmt.Sprintf("token%d", f.tokens), "token_type": "Bearer", "expires_in": f.expires})
		return
	}
	call := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api")
	f.requests = append(f.requests, call)
	if r.Header.Get("Authorization") != fmt.Sprintf("Bearer token%d", f.tokens) {
		reply(401, obj{"message": "bad token"})
		return
	}
	if f.fail != nil {
		if status, body := f.fail(r); status != 0 {
			w.WriteHeader(status)
			io.WriteString(w, body)
			return
		}
	}
	if f.lose != nil {
		if status, body := f.lose(r); status != 0 {
			done := reply
			reply = func(int, any) { done(status, json.RawMessage(body)) }
		}
	}
	// The result of a file operation, with the errors of FirecREST.
	result := func(status int, v any, err error) {
		switch {
		case os.IsNotExist(err):
			reply(404, obj{"errorType": "error", "message": "No such file or directory"})
		case err != nil:
			reply(500, obj{"errorType": "error", "message": err.Error()})
		default:
			reply(status, v)
		}
	}
	// The gateway limits the size of the whole request.
	if r.ContentLength > 5<<20 {
		w.WriteHeader(413)
		return
	}
	path := f.local(r.URL.Query().Get("path"))
	var body struct {
		SourcePath string
		Mode       string
		Parent     bool
		Job        firecrest.JobDescription
	}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		json.NewDecoder(r.Body).Decode(&body)
	}
	switch call {
	case "GET /status/daint/userinfo":
		reply(200, obj{"user": obj{"name": "alice", "id": "1000"}, "groups": []obj{
			{"name": "other", "id": "1", "default": false}, {"name": "g123", "id": "2", "default": true}}})
	case "GET /filesystem/daint/ops/checksum":
		data, err := os.ReadFile(path)
		if err != nil {
			result(0, nil, err)
			return
		}
		reply(200, obj{"output": obj{"algorithm": "SHA256", "checksum": fmt.Sprintf("%x", sha256.Sum256(data))}})
	case "GET /filesystem/daint/ops/tail":
		data, err := os.ReadFile(path)
		result(200, obj{"output": obj{"content": string(data)}}, err)
	case "POST /filesystem/daint/ops/mkdir":
		result(201, obj{}, os.MkdirAll(f.local(body.SourcePath), 0o755))
	case "PUT /filesystem/daint/ops/chmod":
		var mode os.FileMode
		fmt.Sscanf(body.Mode, "%o", &mode)
		result(200, obj{}, os.Chmod(f.local(body.SourcePath), mode))
	case "DELETE /filesystem/daint/ops/rm":
		_, err := os.Stat(path)
		if err == nil {
			err = os.RemoveAll(path)
		}
		result(204, nil, err)
	case "POST /filesystem/daint/ops/upload":
		file, header, err := r.FormFile("file")
		if err != nil {
			reply(422, obj{"message": err.Error()})
			return
		}
		data, _ := io.ReadAll(file)
		result(204, nil, os.WriteFile(filepath.Join(path, header.Filename), data, 0o644))
	case "POST /compute/daint/jobs":
		f.job = body.Job
		f.submitted++
		reply(201, obj{"jobId": "4242"})
	case "GET /compute/daint/jobs":
		jobs := []obj{{"jobId": "17", "status": obj{"state": "COMPLETED"}}} // an earlier one
		if f.submitted > 0 && r.URL.Query().Get("name") == f.job.Name {
			jobs = append(jobs, obj{"jobId": "4242", "status": obj{"state": "PENDING"}})
		}
		reply(200, obj{"jobs": jobs})
	case "GET /compute/daint/jobs/4242":
		if f.state == "" {
			reply(404, obj{"message": "Job not found."})
			return
		}
		reply(200, obj{"jobs": []obj{{"jobId": "4242", "status": obj{"state": f.state}}}})
	case "DELETE /compute/daint/jobs/4242":
		if f.state == "COMPLETED" {
			reply(500, obj{"message": "Job/step already completing or completed"})
			return
		}
		f.canceled = true
		reply(204, nil)
	default:
		reply(404, obj{"message": "no such endpoint: " + call})
	}
}

const testSessionDir = "/users/alice/.local/state/alps/sessions/test"

func TestF7TRemote(t *testing.T) {
	f, r := newFakeFirecrest(t)
	ctx := context.Background()
	if sum, err := r.installedAgent(ctx); err != nil || sum != "" {
		t.Fatalf("installedAgent before the installation: %q %v", sum, err)
	}

	// A stand-in for the agent that does not compress, and so needs several
	// parts. The shell stops reading it at the exit.
	build := filepath.Join(t.TempDir(), "agent")
	noise := make([]byte, 2*firecrest.MaxUpload+1000)
	rand.New(rand.NewSource(1)).Read(noise)
	os.WriteFile(build, append([]byte("#!/bin/sh\necho \"agent: $*\"\nexit 0\n"), noise...), 0o600)
	agent, err := agentToInstall(ctx, r, r.arch, build)
	if err != nil || agent == nil {
		t.Fatalf("agentToInstall = %v, %v", agent, err)
	}

	// The file changes before the upload, as when it is rebuilt while 'alps
	// connect' waits for a login. The build that was checked is installed.
	original, _ := os.ReadFile(build)
	os.WriteFile(build, []byte("another build"), 0o600)

	// A part that an earlier session with the same name left is not used.
	old := f.local(testSessionDir + "/agent-0000.gz.00")
	os.MkdirAll(filepath.Dir(old), 0o755)
	os.WriteFile(old, []byte("old"), 0o644)

	options := jobSpec{
		session: "test", node: "alps-test-1", limit: 30 * time.Minute, partition: "debug", account: "csstaff",
		environment: environment{uenv: "prgenv-gnu/25.6:v2", view: "default"},
	}
	job, err := r.submit(ctx, options, agent, []byte(`{"auth_key":"tskey"}`))
	if err != nil || job != "4242" {
		t.Fatalf("submit = %q, %v", job, err)
	}
	dir := f.local(testSessionDir)
	if data, _ := os.ReadFile(dir + "/agent.json"); string(data) != `{"auth_key":"tskey"}` {
		t.Errorf("agent.json = %q", data)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("session directory: %v %v, want mode 700", info, err)
	}
	// The mode of the directory must be set before there is a secret in it.
	if chmod, upload := slices.Index(f.requests, "PUT /filesystem/daint/ops/chmod"), slices.Index(f.requests, "POST /filesystem/daint/ops/upload"); chmod < 0 || chmod > upload {
		t.Errorf("chmod is request %d, the first upload is request %d", chmod, upload)
	}
	if parts, _ := filepath.Glob(dir + "/" + agent.partPrefix() + "*"); len(parts) != 3 {
		t.Errorf("parts of the agent: %q", parts)
	}
	script := f.job.Script
	f.job.Script = ""
	want := firecrest.JobDescription{
		Name: "alps-test-1", Account: "csstaff", Partition: "debug", TimeLimit: 30,
		WorkingDirectory: "/users/alice", StandardOutput: testSessionDir + "/job-%j.out",
	}
	if f.job != want {
		t.Errorf("job = %+v, want %+v", f.job, want)
	}
	if !strings.HasPrefix(script, "#!/bin/sh\n#SBATCH --uenv=prgenv-gnu/25.6:v2\n#SBATCH --view=default\n") {
		t.Errorf("script:\n%s", script)
	}
	if strings.Contains(script, "tskey") {
		t.Error("the auth key is in the job script")
	}

	// The job installs the agent build and runs it.
	run := func(script string) (string, error) {
		cmd := exec.Command("/bin/sh")
		cmd.Stdin = strings.NewReader(strings.ReplaceAll(script, "/users/alice", f.local("/users/alice")))
		cmd.Env = append(os.Environ(), "SLURM_JOB_ID=4242")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	// A damaged part is noticed, and nothing is installed.
	part := dir + "/" + agent.partPrefix() + "01"
	good, _ := os.ReadFile(part)
	bad := bytes.Clone(good)
	bad[1000] ^= 1
	os.WriteFile(part, bad, 0o644)
	if out, err := run(script); err == nil || !strings.Contains(out, "did not arrive intact") {
		t.Errorf("job with a damaged part: %q, %v", out, err)
	}
	if left, _ := filepath.Glob(f.local("/users/alice/.local/share/alps/*")); len(left) != 0 {
		t.Errorf("job with a damaged part left %q", left)
	}
	os.WriteFile(part, good, 0o644)
	if out, err := run(script); err != nil || out != "agent: agent --session "+dir+"/agent.json\n" {
		t.Errorf("job: %q, %v", out, err)
	}
	if info, err := os.Stat(f.local("/users/alice/.local/share/alps/alps-aarch64")); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("installed build: %v %v", info, err)
	}
	if parts, _ := filepath.Glob(dir + "/agent-*"); len(parts) != 0 {
		t.Errorf("parts left after the installation: %q", parts)
	}
	if info, err := os.Stat(dir + "/agent.json"); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("agent.json when the agent starts: %v %v, want mode 600", info, err)
	}

	// The next session finds the build in place.
	os.WriteFile(build, original, 0o600)
	if agent, err := agentToInstall(ctx, r, r.arch, build); err != nil || agent != nil {
		t.Errorf("agentToInstall after the installation = %v, %v", agent, err)
	}
	if out, err := run(jobScript("/users/alice", "arm64", options, nil)); err != nil || !strings.HasPrefix(out, "agent: ") {
		t.Errorf("job without an installation: %q, %v", out, err)
	}

	// Without an account, the job is charged to the primary group.
	options.account = ""
	if _, err := r.submit(ctx, options, nil, nil); err != nil || f.job.Account != "g123" {
		t.Errorf("submit without an account: account %q, %v", f.job.Account, err)
	}

	// Job state: a new job may not be known yet, which is not its end.
	if _, ended, err := r.jobState(ctx, job); err == nil || ended {
		t.Errorf("jobState of an unknown job: ended=%v err=%v", ended, err)
	}
	for state, wantEnded := range map[string]bool{"PENDING": false, "RUNNING": false, "FAILED": true, "CANCELLED by 1000": true} {
		f.state = state
		got, ended, err := r.jobState(ctx, job)
		if err != nil || got != strings.Fields(state)[0] || ended != wantEnded {
			t.Errorf("jobState(%s) = %q, %v, %v", state, got, ended, err)
		}
	}

	// The end of the job's output.
	os.WriteFile(dir+"/job-4242.out", []byte("no such file\n"), 0o600)
	if out, err := r.jobOutput(ctx, "test", job); err != nil || out != "no such file" {
		t.Errorf("jobOutput = %q, %v", out, err)
	}

	// Cancel removes the session's files, also if the job has ended or the
	// files are gone.
	f.state = "RUNNING"
	if err := r.cancel(ctx, "test", job); err != nil || !f.canceled {
		t.Errorf("cancel: %v, canceled=%v", err, f.canceled)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("the session directory is still on the cluster")
	}
	f.state = "COMPLETED"
	if err := r.cancel(ctx, "test", job); err != nil {
		t.Errorf("cancel of a job that has ended: %v", err)
	}
	// Without a job id, it removes the files.
	os.MkdirAll(dir, 0o700)
	f.requests = nil
	if err := r.cancel(ctx, "test", ""); err != nil || len(f.requests) != 1 {
		t.Errorf("cancel without a job: %v, requests %q", err, f.requests)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("the session directory is still on the cluster")
	}
}

// TestSubmitFailure checks that a failure at any step leaves no files.
func TestSubmitFailure(t *testing.T) {
	for failing, wantSubmissions := range map[string]int{"ops/chmod": 0, "ops/upload": 0, "/jobs": 3} {
		f, r := newFakeFirecrest(t)
		f.fail = func(r *http.Request) (int, string) {
			if r.Method != "GET" && strings.HasSuffix(r.URL.Path, failing) {
				return 504, `{"message":"timeout"}`
			}
			return 0, ""
		}
		_, err := r.submit(context.Background(), testJob, nil, []byte("tskey"))
		if err == nil || !strings.Contains(err.Error(), "timeout") || !strings.Contains(err.Error(), "--via ssh") {
			t.Errorf("%s fails: submit returned %v", failing, err)
		}
		if _, err := os.Stat(f.local(testSessionDir)); !os.IsNotExist(err) {
			t.Errorf("%s fails: the session directory was left behind", failing)
		}
		if got := f.count("POST /compute/daint/jobs"); got != wantSubmissions {
			t.Errorf("%s fails: %d submissions, want %d", failing, got, wantSubmissions)
		}
	}
}

func (f *fakeFirecrest) count(call string) int {
	n := 0
	for _, c := range f.requests {
		if c == call {
			n++
		}
	}
	return n
}

// TestSubmitUncertain checks that a submission with an unclear result gives one
// job, whether or not it reached Slurm.
func TestSubmitUncertain(t *testing.T) {
	o := testJob
	once := func(status int, message string) func(*http.Request) (int, string) {
		done := false
		return func(r *http.Request) (int, string) {
			if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/jobs") && !done {
				done = true
				return status, `{"message":"` + message + `"}`
			}
			return 0, ""
		}
	}

	// The job was submitted, but the answer was lost.
	f, r := newFakeFirecrest(t)
	f.lose = once(424, "Unable to establish SSH connection.")
	if id, err := r.submit(context.Background(), o, nil, nil); err != nil || id != "4242" || f.submitted != 1 {
		t.Errorf("answer lost: submit = %q, %v, %d jobs", id, err, f.submitted)
	}

	// The submission did not get through.
	f, r = newFakeFirecrest(t)
	f.fail = once(424, "Unable to establish SSH connection.")
	if id, err := r.submit(context.Background(), o, nil, nil); err != nil || id != "4242" || f.submitted != 1 {
		t.Errorf("request lost: submit = %q, %v, %d jobs", id, err, f.submitted)
	}

	// sbatch refused the job: that is final.
	f, r = newFakeFirecrest(t)
	f.fail = once(500, "sbatch: error: invalid partition")
	if _, err := r.submit(context.Background(), o, nil, nil); err == nil || !strings.Contains(err.Error(), "invalid partition") || f.count("POST /compute/daint/jobs") != 1 {
		t.Errorf("job refused: %v after %d submissions", err, f.count("POST /compute/daint/jobs"))
	}
}

// TestFlaky checks that steps get past the failures of FirecREST that pass by
// themselves, and that a job is cancelled in spite of them.
func TestFlaky(t *testing.T) {
	f, r := newFakeFirecrest(t)
	refused := 0
	f.fail = func(r *http.Request) (int, string) {
		if strings.HasSuffix(r.URL.Path, "/jobs") && refused < 3 {
			refused++
			return 503, `{"message":"The scheduler service for the requested system (daint) is unhealthy."}`
		}
		return 0, ""
	}
	if id, err := r.submit(context.Background(), testJob, nil, nil); err != nil || id != "4242" || refused != 3 {
		t.Errorf("submit = %q, %v after %d refusals", id, err, refused)
	}
	// A cancellation that fails while the job runs is tried again.
	f.state = "RUNNING"
	failed := 0
	f.fail = func(r *http.Request) (int, string) {
		if r.Method == "DELETE" && strings.HasSuffix(r.URL.Path, "/4242") && failed < 2 {
			failed++
			return 500, `{"message":"Error executing Slurm command."}`
		}
		return 0, ""
	}
	if err := r.cancel(context.Background(), "test", "4242"); err != nil || !f.canceled {
		t.Errorf("cancel: %v, canceled=%v", err, f.canceled)
	}

	// The job is cancelled even if the files cannot be removed.
	f, r = newFakeFirecrest(t)
	f.state = "RUNNING"
	f.fail = func(r *http.Request) (int, string) {
		if strings.HasSuffix(r.URL.Path, "/userinfo") {
			return 424, `{"message":"Unable to establish SSH connection."}`
		}
		return 0, ""
	}
	if err := r.cancel(context.Background(), "test", "4242"); err == nil || !f.canceled {
		t.Errorf("cancel without a home directory: %v, canceled=%v", err, f.canceled)
	}
}

// TestSubmitInterrupted checks that Ctrl-C while the files are copied leaves
// no files and no job.
func TestSubmitInterrupted(t *testing.T) {
	f, r := newFakeFirecrest(t)
	ctx, cancel := context.WithCancel(context.Background())
	f.fail = func(r *http.Request) (int, string) {
		if strings.HasSuffix(r.URL.Path, "ops/upload") {
			cancel()
		}
		return 0, ""
	}
	if _, err := r.submit(ctx, testJob, nil, []byte("tskey")); err == nil {
		t.Error("submit did not fail")
	}
	if slices.Contains(f.requests, "POST /compute/daint/jobs") {
		t.Error("the job was submitted")
	}
	// The server may still be writing the upload that was interrupted.
	if _, err := os.Stat(f.local(testSessionDir + "/agent.json")); err == nil {
		t.Error("agent.json was left behind")
	}
}
