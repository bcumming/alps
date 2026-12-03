//go:build agents

package main

import "embed"

// agentFiles has the agents for the clusters, compressed. The makefile builds
// them first, without the tag 'agents', so that they contain no agents.
//
//go:embed agents/alps-linux-arm64.gz agents/alps-linux-amd64.gz
var agentFiles embed.FS
