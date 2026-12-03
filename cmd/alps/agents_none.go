//go:build !agents

package main

import "embed"

// agentFiles is empty: this is an agent, or a program built without 'make'.
var agentFiles embed.FS
