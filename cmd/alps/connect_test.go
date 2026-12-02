package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// fakeCluster is a cluster and a tailnet. A job that is submitted runs the
// agent's ssh server, with the configuration it gets, and the agent joins the
// tailnet when the test says so.
type fakeCluster struct {
	t *testing.T

	mu        sync.Mutex
	states    []string // of the job, one for each question; the last one stays
	asked     int      // how often the state was asked for
	canceled  []string // the arguments of cancel
	cancelErr error
	submitErr error
	onSubmit  func(job jobSpec)

	nodes     map[string]string // addresses of the nodes that are online
	agent     string            // address of the agent
	agentNode string
	looks     int                  // how often the tailnet was asked
	onLook    func(look int) error // called each time
}

func newFakeCluster(t *testing.T) *fakeCluster {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	return &fakeCluster{t: t, states: []string{"PENDING"}, nodes: map[string]string{}}
}

func (f *fakeCluster) installedAgent(context.Context) (string, error) { return "", nil }

func (f *fakeCluster) submit(_ context.Context, job jobSpec, _ *agentBuild, sessionFile []byte) (string, error) {
	if f.onSubmit != nil {
		f.onSubmit(job)
	}
	if f.submitErr != nil {
		return "", f.submitErr
	}
	var conf agentConfig
	if err := json.Unmarshal(sessionFile, &conf); err != nil {
		return "", err
	}
	if conf.Hostname != job.node {
		f.t.Errorf("the agent joins as %s, the job says %s", conf.Hostname, job.node)
	}
	f.agent, f.agentNode = serveTestAgent(f.t, conf), conf.Hostname
	return "42", nil
}

func (f *fakeCluster) jobState(context.Context, string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	state := f.states[min(f.asked, len(f.states)-1)]
	f.asked++
	if state == "" {
		return "", false, errJobUnknown
	}
	return state, state == "FAILED", nil
}

func (f *fakeCluster) jobOutput(context.Context, string, string) (string, error) {
	return "no such image", nil
}

func (f *fakeCluster) cancel(_ context.Context, name, id string) error {
	f.canceled = append(f.canceled, name+" "+id)
	return f.cancelErr
}

// startAgent puts the agent on the tailnet.
func (f *fakeCluster) startAgent() { f.nodes[f.agentNode] = f.agent }

func (f *fakeCluster) online(ctx context.Context, node string) (bool, error) {
	f.looks++
	if f.onLook != nil {
		if err := f.onLook(f.looks); err != nil {
			return false, err
		}
	}
	return f.nodes[node] != "", ctx.Err()
}

func (f *fakeCluster) dial(_ context.Context, node string, _ time.Duration) (net.Conn, error) {
	return net.Dial("tcp", f.nodes[node])
}

func (f *fakeCluster) start(ctx context.Context, limit time.Duration) error {
	l := launch{remote: f, tailnet: f, limit: limit, times: waitTimes{
		tailnetEvery: time.Millisecond, tailnetPatience: 100 * time.Millisecond, loginPatience: 100 * time.Millisecond,
		jobEvery: 2 * time.Millisecond, jobEveryMax: 8 * time.Millisecond,
	}}
	o := connectOptions{cluster: "daint", via: viaSSH, jobSpec: testJob}
	return l.start(ctx, o, nil, "tskey")
}

// recorded returns the record of the session test, or nil.
func recorded(t *testing.T) *sessionRecord {
	t.Helper()
	r, err := loadSession("test")
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return &r
}

func TestStart(t *testing.T) {
	f := newFakeCluster(t)
	// Another machine on the tailnet has the name of the session.
	f.nodes["test"] = serveTestAgent(t, otherAgent(t))
	f.states = []string{"", "PENDING", "PENDING", "RUNNING"}
	f.onSubmit = func(job jobSpec) {
		if r := recorded(t); r == nil || r.JobID != "" || r.remaining() != "not started" {
			t.Errorf("record when the job is submitted: %+v", r)
		}
	}
	f.onLook = func(look int) error {
		switch {
		case look == 1:
			if r := recorded(t); r == nil || r.JobID != "42" || !r.Ends.IsZero() || r.Node != f.agentNode {
				t.Errorf("record while the job waits: %+v", r)
			}
		case look > 10 && look < 20:
			return errors.New("the tailnet is away for a moment")
		case f.asked > 4:
			f.startAgent()
		}
		return nil
	}
	if err := f.start(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	r := recorded(t)
	if r == nil || r.JobID != "42" || r.Cluster != "daint" || r.Via != viaSSH || time.Until(r.Ends) < 29*time.Minute || time.Until(r.Ends) > 30*time.Minute {
		t.Errorf("record of the session: %+v", r)
	}
	if len(f.canceled) != 0 {
		t.Errorf("cancelled: %q", f.canceled)
	}
	// The name is taken now, and the second attempt does not touch the first.
	if err := f.start(context.Background(), 0); err == nil || !strings.Contains(err.Error(), "already") || len(f.canceled) != 0 {
		t.Errorf("second session with the same name: %v, cancelled %q", err, f.canceled)
	}
	if recorded(t) == nil {
		t.Error("the record of the first session is gone")
	}
}

// TestStartFails checks that a session that cannot be started leaves neither a
// job nor a record, or else that the record stays for 'alps stop'.
func TestStartFails(t *testing.T) {
	const cancelled, kept = true, true
	for _, tc := range []struct {
		name      string
		prepare   func(f *fakeCluster, interrupt func())
		limit     time.Duration
		want      string // in the error
		cancelled bool
		kept      bool
	}{
		{"submission", func(f *fakeCluster, _ func()) { f.submitErr = errors.New("no such partition") }, 0, "no such partition", !cancelled, !kept},
		{"submission, files left", func(f *fakeCluster, _ func()) {
			f.submitErr = fmt.Errorf("timeout\n%w", errFilesLeft)
		}, 0, "alps stop test", !cancelled, kept},
		{"job fails", func(f *fakeCluster, _ func()) { f.states = []string{"PENDING", "FAILED"} }, 0, "ended (FAILED) before its agent joined the tailnet; it printed:\nno such image", cancelled, !kept},
		{"interrupted", func(f *fakeCluster, interrupt func()) {
			f.onLook = func(look int) error {
				if look == 5 {
					interrupt()
				}
				return nil
			}
		}, 0, "interrupted", cancelled, !kept},
		{"limit", func(*fakeCluster, func()) {}, 20 * time.Millisecond, "--wait", cancelled, !kept},
		{"tailnet", func(f *fakeCluster, _ func()) {
			f.onLook = func(int) error { return errors.New("not logged in") }
		}, 0, "not logged in", cancelled, !kept},
		{"login", func(f *fakeCluster, _ func()) {
			other := serveTestAgent(f.t, otherAgent(f.t))
			f.onLook = func(int) error { f.nodes[f.agentNode] = other; return nil }
		}, 0, "does not accept the login", cancelled, !kept},
		{"job fails, and cannot be cancelled", func(f *fakeCluster, interrupt func()) {
			f.cancelErr = errors.New("FirecREST is away")
			f.onLook = func(int) error { interrupt(); return nil }
		}, 0, "FirecREST is away\nend it with 'alps stop test'", cancelled, kept},
		{"record cannot be written", func(f *fakeCluster, _ func()) {
			f.onSubmit = func(jobSpec) { os.RemoveAll(files().session("test")) }
		}, 0, "session.json", cancelled, !kept},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeCluster(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			tc.prepare(f, cancel)
			err := f.start(ctx, tc.limit)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want %q", err, tc.want)
			}
			if got := strings.Join(f.canceled, ","); tc.cancelled != (got == "test 42") || !tc.cancelled && got != "" {
				t.Errorf("cancelled: %q", got)
			}
			if r := recorded(t); tc.kept != (r != nil) {
				t.Errorf("record: %+v", r)
			}
		})
	}
}

// TestJobQuestions checks that the cluster is asked less often the longer a job
// is in the queue.
func TestJobQuestions(t *testing.T) {
	f := newFakeCluster(t)
	w := waiter{remote: f, times: defaultWaitTimes, jobEvery: defaultWaitTimes.jobEvery}
	var every []string
	f.states = []string{"PENDING", "PENDING", "PENDING", "PENDING", "PENDING", "RUNNING", "RUNNING"}
	for range f.states {
		if err := w.lookAtJob(context.Background()); err != nil {
			t.Fatal(err)
		}
		every = append(every, time.Until(w.nextJob).Round(time.Second).String())
	}
	if got := strings.Join(every, " "); got != "15s 30s 1m0s 2m0s 2m0s 15s 15s" {
		t.Errorf("times between questions: %s", got)
	}
}

func otherAgent(t *testing.T) agentConfig {
	_, conf, err := newSessionKeys("other", "k")
	if err != nil {
		t.Fatal(err)
	}
	return conf
}

// serveTestAgent serves an agent on a local TCP port, which replaces the
// tailnet; everything else is as in a real session. It returns the address.
func serveTestAgent(t *testing.T, conf agentConfig) string {
	t.Helper()
	hostKey, err := ssh.ParsePrivateKey([]byte(conf.HostPrivateKey))
	if err != nil {
		t.Fatal(err)
	}
	clientKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(conf.ClientPublicKey))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := newAgentServer(hostKey, clientKey, findShell(false, os.Getenv("SHELL"), "/bin/bash", "/bin/sh"))
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return ln.Addr().String()
}
