package firecrest

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Files. Paths are absolute: the API does not expand ~ or variables.

func (c *Client) ops(name string) string { return "/filesystem/" + c.config.System + "/ops/" + name }

// UserInfo returns the name of the user on the cluster, and of the user's
// primary group ("" if it is not known).
func (c *Client) UserInfo(ctx context.Context) (user, group string, err error) {
	var out struct {
		User struct {
			Name string `json:"name"`
		} `json:"user"`
		Groups []struct {
			Name    string `json:"name"`
			Default bool   `json:"default"`
		} `json:"groups"`
	}
	err = c.do(ctx, request{method: "GET", path: "/status/" + c.config.System + "/userinfo"}, &out)
	for _, g := range out.Groups {
		if g.Default {
			group = g.Name
		}
	}
	return out.User.Name, group, err
}

// Checksum returns the SHA-256 of a file.
func (c *Client) Checksum(ctx context.Context, path string) (string, error) {
	var out struct {
		Output struct {
			Checksum string `json:"checksum"`
		} `json:"output"`
	}
	err := c.do(ctx, request{method: "GET", path: c.ops("checksum"), query: url.Values{"path": {path}}}, &out)
	return out.Output.Checksum, err
}

// Tail returns the last lines of a file.
func (c *Client) Tail(ctx context.Context, path string, lines int) (string, error) {
	var out struct {
		Output struct {
			Content string `json:"content"`
		} `json:"output"`
	}
	err := c.do(ctx, request{method: "GET", path: c.ops("tail"),
		query: url.Values{"path": {path}, "lines": {strconv.Itoa(lines)}}}, &out)
	return out.Output.Content, err
}

// Mkdir creates a directory and its parents. It may exist already.
func (c *Client) Mkdir(ctx context.Context, path string) error {
	return c.do(ctx, request{method: "POST", path: c.ops("mkdir"),
		body: map[string]any{"sourcePath": path, "parent": true}}, nil)
}

// Chmod sets the mode of a file or directory, in octal.
func (c *Client) Chmod(ctx context.Context, path, mode string) error {
	return c.do(ctx, request{method: "PUT", path: c.ops("chmod"),
		body: map[string]any{"sourcePath": path, "mode": mode}}, nil)
}

// Remove deletes a file or a directory with its content. It may be missing.
func (c *Client) Remove(ctx context.Context, path string) error {
	err := c.do(ctx, request{method: "DELETE", path: c.ops("rm"), query: url.Values{"path": {path}}}, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// MaxUpload is the size of the largest file that can be uploaded. The gateway
// in front of FirecREST limits a request to 5 MiB, with everything around the
// file.
const MaxUpload = 5<<20 - 64<<10

// Upload writes a file of at most MaxUpload bytes, and replaces an existing
// one. A new file gets the default permissions.
func (c *Client) Upload(ctx context.Context, dir, name string, content []byte) error {
	return c.do(ctx, request{method: "POST", path: c.ops("upload"),
		query: url.Values{"path": {dir}}, fileName: name, file: content}, nil)
}

// Jobs.

// JobDescription is a job to submit. FirecREST makes sbatch options of the
// fields, and passes the script on standard input.
type JobDescription struct {
	Name             string `json:"name"`
	Account          string `json:"account,omitempty"`
	Partition        string `json:"partition"`
	TimeLimit        int    `json:"timeLimit"` // minutes
	WorkingDirectory string `json:"workingDirectory"`
	StandardOutput   string `json:"standardOutput"`
	Script           string `json:"script"`
}

// Job is a job that Slurm knows.
type Job struct {
	ID    string
	State string // as Slurm names it: PENDING, RUNNING, ...
}

func (c *Client) jobsPath() string { return "/compute/" + c.config.System + "/jobs" }

// SubmitJob submits a job and returns its id. If it fails with an *Error
// without NoEffect, the job may have been submitted: see Jobs.
func (c *Client) SubmitJob(ctx context.Context, job JobDescription) (string, error) {
	var out struct {
		JobID string `json:"jobId"`
	}
	err := c.do(ctx, request{method: "POST", path: c.jobsPath(), once: true,
		body: map[string]any{"job": job}}, &out)
	return out.JobID, err
}

// jobList is a response with jobs.
type jobList struct {
	Jobs []struct {
		JobID  string `json:"jobId"`
		Status struct {
			State string `json:"state"`
		} `json:"status"`
	} `json:"jobs"`
}

func (l jobList) jobs() []Job {
	var jobs []Job
	for _, j := range l.Jobs {
		// The state can have a detail, as in "CANCELLED by 1000".
		if state := strings.Fields(j.Status.State); len(state) > 0 {
			jobs = append(jobs, Job{ID: j.JobID, State: state[0]})
		}
	}
	return jobs
}

// Jobs returns the user's jobs with the given name: those that have not ended,
// and those of the last day.
func (c *Client) Jobs(ctx context.Context, name string) ([]Job, error) {
	var out jobList
	err := c.do(ctx, request{method: "GET", path: c.jobsPath(), query: url.Values{"name": {name}}}, &out)
	return out.jobs(), err
}

// Job returns a job. One that was submitted a moment ago may not be found yet.
func (c *Client) Job(ctx context.Context, id string) (Job, error) {
	var out jobList
	if err := c.do(ctx, request{method: "GET", path: c.jobsPath() + "/" + id}, &out); err != nil {
		return Job{}, err
	}
	for _, job := range out.jobs() {
		if job.ID == id {
			return job, nil
		}
	}
	return Job{}, &Error{System: c.config.System, Status: http.StatusNotFound, Message: "job " + id + " not found", NoEffect: true}
}

// CancelJob ends a job. It is an error if the job has ended already.
func (c *Client) CancelJob(ctx context.Context, id string) error {
	return c.do(ctx, request{method: "DELETE", path: c.jobsPath() + "/" + id}, nil)
}
