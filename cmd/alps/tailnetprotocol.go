package main

import (
	"path/filepath"
	"time"
)

// A command connects to 'alps tailnet' through a unix socket, one connection for
// each request. The request is one line of JSON. The answer is one or more
// lines of JSON, of which the last has Done or Error set. After the answer to a
// dial request, the connection carries the data.

type tailnetRequest struct {
	Op      string        `json:"op"`                 // join, online, dial or stop
	Name    string        `json:"name,omitempty"`     // online, dial: the node
	Wait    time.Duration `json:"wait,omitempty"`     // how long to wait for this machine to join, and then for the node
	AuthKey string        `json:"auth_key,omitempty"` // join: instead of a browser login
}

type tailnetReply struct {
	Login  string `json:"login,omitempty"`  // the user must log in at this URL
	Online bool   `json:"online,omitempty"` // the answer to online
	Done   bool   `json:"done,omitempty"`
	Error  string `json:"error,omitempty"`
}

func tailnetSocketPath() string { return filepath.Join(stateDir(), "tailnet.sock") }
func tailnetLockPath() string   { return filepath.Join(stateDir(), "tailnet.lock") }
func tailnetLogPath() string    { return filepath.Join(stateDir(), "tailnet.log") }
