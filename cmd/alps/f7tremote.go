package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"alps/internal/firecrest"
)

const (
	apiBase  = "https://api.cscs.ch"
	tokenURL = "https://auth.cscs.ch/auth/realms/firecrest-clients/protocol/openid-connect/token"
)

// homeRoot holds the home directories, on every cluster.
const homeRoot = "/users"

// How to handle the failures of FirecREST, by what a request is for.
var (
	// stepPolicy is for the steps of a command that someone waits for, and
	// that would have to start again if one of them failed.
	stepPolicy = firecrest.Policy{
		Notify: notifyRetry,
		On: map[firecrest.Kind]firecrest.Rule{
			// The limit is for each minute, and can be as low as 10 requests. The
			// answer says how long to wait.
			firecrest.Throttled: {Retries: 4, Pause: 2 * time.Second},
			// The next check of the cluster is at most two minutes away.
			firecrest.Unhealthy:        {Retries: 11, Pause: 16 * time.Second, Max: 16 * time.Second},
			firecrest.SSHFailed:        {Retries: 6, Pause: 4 * time.Second, Max: 30 * time.Second},
			firecrest.TimedOut:         {Retries: 4, Pause: 4 * time.Second},
			firecrest.CommandFailed:    {Retries: 2, Pause: 2 * time.Second},
			firecrest.Unavailable:      {Retries: 4, Pause: 2 * time.Second},
			firecrest.Unreachable:      {Retries: 4, Pause: 2 * time.Second},
			firecrest.LoginUnavailable: {Retries: 4, Pause: 2 * time.Second},
		},
	}

	// cancelPolicy is for ending a job. scancel fails for a job that has ended,
	// so look at the job before trying again.
	cancelPolicy = stepPolicy.With(firecrest.CommandFailed, firecrest.Rule{})

	// checkPolicy is for a question that is asked again soon anyway.
	checkPolicy = firecrest.Policy{}
)

// notifyRetry tells the user why a command takes long.
func notifyRetry(r firecrest.Retry) {
	switch {
	case r.Err.Kind == firecrest.Throttled:
		progress("waiting %v: the limit of requests per minute of the API keys is reached", r.Wait.Round(time.Second))
	case r.Count == 1:
		progress("%v; trying again, for at most %v", r.Err, r.Total.Round(time.Second))
	}
}

// f7tRemote reaches a cluster through FirecREST, which can work with files and
// jobs but not run commands. What needs a command is done by the job.
type f7tRemote struct {
	host string // name of the cluster
	arch string

	// The same client, with a policy for each use.
	steps, cancels, checks *firecrest.Client

	lookAgain time.Duration // before looking for a job that may have been submitted

	// Once homeDir has found them:
	home  string // the user's home directory
	group string // the user's primary group
}

func newF7TRemote(host, arch string, api *firecrest.Client) *f7tRemote {
	return &f7tRemote{
		host:      host,
		arch:      arch,
		steps:     api.With(stepPolicy),
		cancels:   api.With(cancelPolicy),
		checks:    api.With(checkPolicy),
		lookAgain: 10 * time.Second,
	}
}

// suggestSSH adds to the error of a step that FirecREST did not get through
// that there is another way.
func suggestSSH(err error) error {
	if kind, ok := firecrest.KindOf(err); !ok || kind == firecrest.Rejected {
		return err
	}
	return fmt.Errorf("%w; you can use --via %s instead", err, viaSSH)
}

var userNameRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)

func (r *f7tRemote) homeDir(ctx context.Context) (string, error) {
	if r.home == "" {
		user, group, err := r.steps.UserInfo(ctx)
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

// installedAgent returns the SHA-256 of the agent build on the cluster, or ""
// if there is none.
func (r *f7tRemote) installedAgent(ctx context.Context) (string, error) {
	home, err := r.homeDir(ctx)
	if err != nil {
		return "", suggestSSH(err)
	}
	sum, err := r.steps.Checksum(ctx, agentPath(home, r.arch))
	if firecrest.IsNotFound(err) {
		return "", nil
	}
	return sum, suggestSSH(err)
}

// submit writes the session's files to the cluster and submits the job that
// runs the agent. It returns the job id. If it fails, it leaves no files.
func (r *f7tRemote) submit(ctx context.Context, o jobOptions, agentFile []byte) (id string, err error) {
	home, err := r.homeDir(ctx)
	if err != nil {
		return "", suggestSSH(err)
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
			err = suggestSSH(err)
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
			defer cancel()
			if rerr := r.steps.Remove(cleanup, dir); rerr != nil {
				err = fmt.Errorf("%w (and %s:%s, which can hold the auth key, was not removed: %v)", err, r.host, dir, rerr)
			}
		}
	}()
	if err := r.steps.Mkdir(ctx, dir); err != nil {
		return "", err
	}
	// Uploaded files can be readable by others, so close the directory first.
	if err := r.steps.Chmod(ctx, dir, "700"); err != nil {
		return "", err
	}
	if o.agent != nil {
		if err := r.uploadAgent(ctx, dir, o.agent); err != nil {
			return "", err
		}
	}
	if o.container != nil && o.container.file != nil {
		if err := r.steps.Upload(ctx, dir, edfFileName, o.container.file); err != nil {
			return "", err
		}
	}
	// The secrets go in a file, not in the script: Slurm keeps job scripts.
	if err := r.steps.Upload(ctx, dir, "agent.json", agentFile); err != nil {
		return "", err
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	// Not interrupted by ctx: without the job id the job cannot be cancelled.
	submitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	id, err = r.submitJob(submitCtx, firecrest.JobDescription{
		Name:             "alps-" + o.name,
		Account:          o.account,
		Partition:        o.partition,
		TimeLimit:        o.minutes,
		WorkingDirectory: home,
		StandardOutput:   dir + "/job-%j.out",
		Script:           jobScript(home, r.arch, o, true),
	})
	if err != nil {
		return "", err
	}
	if !jobIDRE.MatchString(id) {
		return "", fmt.Errorf("FirecREST on %s: the submission did not return a job id", r.host)
	}
	return id, nil
}

// submitJob submits a job. The client does not repeat a submission that may
// have reached Slurm, as that could give two jobs. So after such a failure,
// look for the job, by its name.
func (r *f7tRemote) submitJob(ctx context.Context, job firecrest.JobDescription) (string, error) {
	const attempts = 3
	for attempt := 1; ; attempt++ {
		id, err := r.steps.SubmitJob(ctx, job)
		var failure *firecrest.Error
		if !errors.As(err, &failure) || failure.NoEffect {
			return id, err
		}
		progress("%v; looking for the job", err)
		select {
		case <-ctx.Done():
			return "", err
		case <-time.After(r.lookAgain):
		}
		jobs, lerr := r.steps.Jobs(ctx, job.Name)
		if lerr != nil {
			return "", err
		}
		for _, j := range jobs {
			if !slices.Contains(endStates, j.State) {
				return j.ID, nil
			}
		}
		// If sbatch itself failed, it would fail again.
		if attempt == attempts || failure.Kind == firecrest.CommandFailed {
			return "", err
		}
		progress("the job was not submitted; trying again")
	}
}

// partPrefix is the name of the parts of the compressed agent build, without
// their numbers. It contains the checksum, so that the job does not mix them
// with parts that an earlier session left.
func (a *agentBuild) partPrefix() string { return "agent-" + a.sum + ".gz." }

// uploadAgent uploads an agent build, compressed and in parts that are small
// enough for a direct upload.
func (r *f7tRemote) uploadAgent(ctx context.Context, dir string, agent *agentBuild) error {
	parts := slices.Collect(slices.Chunk(agent.compressed(), firecrest.MaxUpload))
	for i, part := range parts {
		progress("copying the agent to %s (%d of %d)", r.host, i+1, len(parts))
		if err := r.steps.Upload(ctx, dir, fmt.Sprintf("%s%02d", agent.partPrefix(), i), part); err != nil {
			return err
		}
	}
	return nil
}

// jobState returns the job's state as Slurm names it (PENDING, RUNNING, ...),
// and whether the job has ended.
func (r *f7tRemote) jobState(ctx context.Context, id string) (state string, ended bool, err error) {
	job, err := r.checks.Job(ctx, id)
	return job.State, slices.Contains(endStates, job.State), err
}

// jobOutput returns the last lines that the job printed.
func (r *f7tRemote) jobOutput(ctx context.Context, name, id string) (string, error) {
	home, err := r.homeDir(ctx)
	if err != nil {
		return "", err
	}
	out, err := r.steps.Tail(ctx, remoteSessionDir(home, name)+"/job-"+id+".out", 20)
	return strings.TrimSpace(out), err
}

// cancel ends the job and removes the session's files from the cluster,
// including the agent's session file if the agent never read it.
func (r *f7tRemote) cancel(ctx context.Context, name, id string) error {
	// The job first: it is what costs something.
	err := r.cancelJob(ctx, id)
	home, herr := r.homeDir(ctx)
	if herr == nil {
		herr = r.steps.Remove(ctx, remoteSessionDir(home, name))
	}
	return suggestSSH(errors.Join(err, herr))
}

func (r *f7tRemote) cancelJob(ctx context.Context, id string) error {
	const attempts = 3
	for attempt := 1; ; attempt++ {
		err := r.cancels.CancelJob(ctx, id)
		if err == nil {
			return nil
		}
		// It is an error to cancel a job that has ended: that is fine here.
		job, jerr := r.steps.Job(ctx, id)
		if slices.Contains(endStates, job.State) || firecrest.IsNotFound(jerr) {
			return nil
		}
		if attempt == attempts || ctx.Err() != nil {
			return err
		}
	}
}
