// alps starts interactive sessions on Alps compute nodes over a tailnet.
// See docs/design.
package main

import (
	"errors"
	"fmt"
	"os"
)

const usage = `usage: alps <command> [flags]

on your machine:
  connect      start a session: submit a job on a cluster and wait until it runs
  ssh          run ssh in a session: a shell, a command, or port forwarding
  exec         run a command in a session, with exactly the arguments given
  status       list the running sessions
  stop         end a session and cancel its job
  ssh-config   print the ssh configuration entry for a session
  setup-ssh    let plain 'ssh <session>' and editors reach sessions (run once)

used by alps itself:
  proxy        ssh ProxyCommand: connect stdin and stdout to a session
  tailnet      connect this machine to the tailnet, in the background
  agent        run in the job on the compute node and serve the session

run 'alps <command> -h' for the flags of a command.
`

// exitCode is returned by a command to exit with a status and no message,
// used to pass on the exit status of the remote shell.
type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	// The agent keeps no files in the home directory.
	if os.Args[1] != "agent" {
		if err := checkHome(); err != nil {
			fmt.Fprintf(os.Stderr, "alps: %v\n", err)
			os.Exit(1)
		}
	}
	var err error
	switch cmd, args := os.Args[1], os.Args[2:]; cmd {
	case "connect":
		err = cmdConnect(args)
	case "ssh":
		err = cmdSSH(args)
	case "exec":
		err = cmdExec(args)
	case "status":
		err = cmdStatus(args)
	case "stop":
		err = cmdStop(args)
	case "ssh-config":
		err = cmdSSHConfig(args)
	case "setup-ssh":
		err = cmdSetupSSH(args)
	case "proxy":
		err = cmdProxy(args)
	case "tailnet":
		err = cmdTailnet(args)
	case "agent":
		err = cmdAgent(args)
	case "-h", "--help", "help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "alps: unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
	var code exitCode
	if errors.As(err, &code) {
		os.Exit(int(code))
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "alps: %v\n", err)
		os.Exit(1)
	}
}
