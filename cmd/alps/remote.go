package main

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"alps/internal/firecrest"
)

// remote is access to a cluster, to install the agent and to work with the job
// that runs it. There are two ways: see the via constants.
type remote interface {
	// installedAgent returns the SHA-256 of the agent build on the cluster, or
	// "" if there is none.
	installedAgent(ctx context.Context) (string, error)

	// submit installs the agent build, if not nil, writes the session file, and
	// submits the job that runs the agent. It returns the job id. If it fails,
	// it leaves no files with secrets.
	submit(ctx context.Context, job jobSpec, agent *agentBuild, sessionFile []byte) (id string, err error)

	// jobState returns the job's state as Slurm names it (PENDING, RUNNING,
	// ...), and whether the job has ended. It is an error if the job is not
	// known, which can be so for a moment after the submission.
	jobState(ctx context.Context, id string) (state string, ended bool, err error)

	// jobOutput returns the last lines that the job printed.
	jobOutput(ctx context.Context, name, id string) (string, error)

	// cancel ends the job, if it has not ended, and removes the session's files
	// from the cluster, including the session file if the agent never read it.
	// id is "" if it is not known. A job then ends by itself when it starts,
	// because it does not find the session file.
	cancel(ctx context.Context, name, id string) error
}

// The ways to reach a cluster.
const (
	viaF7T     = "f7t" // FirecREST, with API keys
	viaSSH     = "ssh" // the login node, with the user's own ssh configuration
	defaultVia = viaF7T
)

func checkVia(via string) error {
	if via != viaF7T && via != viaSSH {
		return fmt.Errorf("invalid way to reach the cluster %q: use %s or %s", via, viaF7T, viaSSH)
	}
	return nil
}

// newRemote prepares access to a cluster. It does not contact it.
func newRemote(cfg userConfig, cluster, via string) (remote, error) {
	if err := checkCluster(cluster); err != nil {
		return nil, err
	}
	if err := checkVia(via); err != nil {
		return nil, err
	}
	info := clusters[cluster]
	if via == viaSSH {
		return &sshRemote{host: cluster, arch: info.arch}, nil
	}
	keys, err := loadAPIKeys(cfg.apiKeyFile())
	if err != nil {
		return nil, fmt.Errorf("%w; or use --via %s", err, viaSSH)
	}
	return newF7TRemote(cluster, info.arch, firecrest.New(firecrest.Config{
		BaseURL:      apiBase + "/" + info.platform + "/firecrest/v2",
		TokenURL:     tokenURL,
		System:       cluster,
		ClientID:     keys.id,
		ClientSecret: keys.secret,
		KeySource:    keys.source,
	})), nil
}

// clusterInfo is what cannot be asked of a cluster through FirecREST.
type clusterInfo struct {
	platform string // each platform has a FirecREST of its own
	arch     string // of the compute nodes, as Go names it
}

var clusters = map[string]clusterInfo{
	"clariden": {"ml", "arm64"},
	"daint":    {"hpc", "arm64"},
	"eiger":    {"hpc", "amd64"},
	"santis":   {"cw", "arm64"},
}

func checkCluster(name string) error {
	if _, ok := clusters[name]; !ok {
		return fmt.Errorf("unknown cluster %q: use one of %s", name, strings.Join(slices.Sorted(maps.Keys(clusters)), ", "))
	}
	return nil
}

var jobIDRE = regexp.MustCompile(`^[0-9]+$`)
