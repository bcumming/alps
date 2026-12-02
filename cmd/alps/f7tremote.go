package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// homeRoot holds the home directories, on every cluster.
const homeRoot = "/users"

// f7tRemote reaches a cluster through FirecREST, which can work with files and
// jobs but not run commands. What needs a command is done by the job.
type f7tRemote struct {
	host string // name of the cluster
	arch string
	api  *firecrest

	// Once homeDir has found them:
	home  string // the user's home directory
	group string // the user's primary group
}

var userNameRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)

func (r *f7tRemote) homeDir(ctx context.Context) (string, error) {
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

// installedAgent returns the SHA-256 of the agent build on the cluster, or ""
// if there is none.
func (r *f7tRemote) installedAgent(ctx context.Context) (string, error) {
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

// submit writes the session's files to the cluster and submits the job that
// runs the agent. It returns the job id. If it fails, it leaves no files.
func (r *f7tRemote) submit(ctx context.Context, o jobOptions, agentFile []byte) (id string, err error) {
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
	if o.container != nil && o.container.file != nil {
		if err := r.api.upload(ctx, dir, edfFileName, o.container.file); err != nil {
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

// partPrefix is the name of the parts of the compressed agent build, without
// their numbers. It contains the checksum, so that the job does not mix them
// with parts that an earlier session left.
func (a *agentBuild) partPrefix() string { return "agent-" + a.sum + ".gz." }

// uploadAgent uploads an agent build, compressed and in parts that are small
// enough for a direct upload.
func (r *f7tRemote) uploadAgent(ctx context.Context, dir string, agent *agentBuild) error {
	parts := slices.Collect(slices.Chunk(agent.compressed(), maxUpload))
	for i, part := range parts {
		progress("copying the agent to %s (%d of %d)", r.host, i+1, len(parts))
		if err := r.api.upload(ctx, dir, fmt.Sprintf("%s%02d", agent.partPrefix(), i), part); err != nil {
			return err
		}
	}
	return nil
}

// jobState returns the job's state as Slurm names it (PENDING, RUNNING, ...),
// and whether the job has ended.
func (r *f7tRemote) jobState(ctx context.Context, id string) (state string, ended bool, err error) {
	state, err = r.api.jobStatus(ctx, id)
	return state, slices.Contains(endStates, state), err
}

// jobOutput returns the last lines that the job printed.
func (r *f7tRemote) jobOutput(ctx context.Context, name, id string) (string, error) {
	home, err := r.homeDir(ctx)
	if err != nil {
		return "", err
	}
	out, err := r.api.tail(ctx, remoteSessionDir(home, name)+"/job-"+id+".out", 20)
	return strings.TrimSpace(out), err
}

// cancel ends the job and removes the session's files from the cluster,
// including the agent's session file if the agent never read it.
func (r *f7tRemote) cancel(ctx context.Context, name, id string) error {
	home, err := r.homeDir(ctx)
	if err != nil {
		return err
	}
	for attempt := 1; ; attempt++ {
		if err = r.api.cancelJob(ctx, id); err == nil {
			break
		}
		// It is an error to cancel a job that has ended: that is fine here.
		if _, ended, serr := r.jobState(ctx, id); ended || isNotFound(serr) {
			err = nil
			break
		}
		if attempt == 3 || ctx.Err() != nil {
			break
		}
	}
	return errors.Join(err, r.api.rm(ctx, remoteSessionDir(home, name)))
}
