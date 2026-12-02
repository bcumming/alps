package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// jobSpec describes the job of a session.
type jobSpec struct {
	session   string // name of the session
	node      string // name of its agent on the tailnet, and of the job; used only once
	limit     time.Duration
	partition string
	account   string // "" for the user's primary project
	environment
}

// environment is the software that a session starts with: a uenv, or a
// container, or neither.
type environment struct {
	uenv      string
	view      string // of the uenv
	container *container
}

// newNodeName returns a name for the agent of a session. It is different each
// time, so that the agent is not taken for another machine on the tailnet, or
// for the agent of an earlier session, which can still be listed there.
func newNodeName(session string) string {
	suffix := make([]byte, 3)
	rand.Read(suffix)
	return "alps-" + session + "-" + hex.EncodeToString(suffix)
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

// The files in a session's directory on the cluster.
const (
	sessionFileName = "agent.json" // for the agent; has secrets
	edfFileName     = "user.toml"  // the user's own EDF
	jobEDFName      = "alps.toml"  // the EDF that the job makes
)

// jobOutputName is the file that a job prints to. For sbatch, the id is "%j".
func jobOutputName(id string) string { return "job-" + id + ".out" }

// The states of a job that has ended.
var endStates = []string{
	"BOOT_FAIL", "CANCELLED", "COMPLETED", "DEADLINE", "FAILED", "LAUNCH_FAILED",
	"NODE_FAIL", "OUT_OF_MEMORY", "PREEMPTED", "REVOKED", "TIMEOUT",
}

// Values that become part of the job script.
var uenvRE = regexp.MustCompile(`^[A-Za-z0-9/][A-Za-z0-9._/:@%,+=-]*$`)

// jobScript is the script of the job: it runs the agent. If agent is not nil, it
// first installs that build from the parts in the session's directory. The
// values in it need no quoting: see sessionNameRE, userNameRE and uenvRE. home
// can be $HOME.
func jobScript(home, arch string, job jobSpec, agent *agentBuild) string {
	var b strings.Builder
	// Not a login shell: its start-up files could undo the uenv's settings.
	b.WriteString("#!/bin/sh\n")
	// Options of the uenv Slurm plugin: the environment is set for the whole
	// job, so every shell the agent starts inherits it.
	if job.uenv != "" {
		fmt.Fprintf(&b, "#SBATCH --uenv=%s\n", job.uenv)
		if job.view != "" {
			fmt.Fprintf(&b, "#SBATCH --view=%s\n", job.view)
		}
	}
	fmt.Fprintf(&b, "bin=%s\ndir=%s\n", agentPath(home, arch), remoteSessionDir(home, job.session))
	if agent != nil {
		b.WriteString(agent.installScript(`cat "$dir"/`+agent.partPrefix()+`* | `, "$SLURM_JOB_ID"))
		b.WriteString(`rm -f "$dir"/agent-*.gz.*` + "\n")
	}
	if job.container != nil {
		b.WriteString(job.container.startScript())
		return b.String()
	}
	// The agent refuses a session file that others can read. An uploaded file
	// can be such; until now the mode of the directory protected it.
	b.WriteString(`chmod 600 "$dir/` + sessionFileName + `"` + "\n")
	// exec, so that the agent gets the signal when the job ends and leaves
	// the tailnet.
	b.WriteString(`exec "$bin" agent --session "$dir/` + sessionFileName + `"` + "\n")
	return b.String()
}

// cleanupTimeout is for work that must not be interrupted. It leaves time to
// wait for FirecREST.
const cleanupTimeout = 5 * time.Minute

// errFilesLeft is part of the error of a failed submission if the session's
// files are still on the cluster.
var errFilesLeft = errors.New("the files of the session, which can hold the auth key, were not removed")

// abandon removes the files of a session whose job could not be submitted, even
// if ctx has ended. It returns err, and what went wrong with the removal. If
// the job was submitted in spite of err, it ends at once: it does not find the
// session file.
func abandon(ctx context.Context, err error, where string, remove func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	if rerr := remove(ctx); rerr != nil {
		return fmt.Errorf("%w\n%w from %s: %v", err, errFilesLeft, where, rerr)
	}
	return err
}
