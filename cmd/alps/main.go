// alps starts interactive sessions on Alps compute nodes over a tailnet.
// See docs/design.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/pflag"

	"alps"
)

// command is one of the commands of alps.
type command struct {
	name     string
	summary  string
	run      func(args []string) error
	internal bool // used by alps itself
}

func commands() []command {
	return []command{
		{name: "connect", run: cmdConnect, summary: "start a session: submit a job on a cluster and wait until it runs"},
		{name: "ssh", run: cmdSSH, summary: "run ssh in a session: a shell, a command, or port forwarding"},
		{name: "exec", run: cmdExec, summary: "run a command in a session, with exactly the arguments given"},
		{name: "status", run: cmdStatus, summary: "list the running sessions"},
		{name: "stop", run: cmdStop, summary: "end a session and cancel its job"},
		{name: "config", run: cmdConfig, summary: "print where the configuration, the keys and other files are"},
		{name: "ssh-config", run: cmdSSHConfig, summary: "print the ssh configuration entry for a session"},
		{name: "setup-ssh", run: cmdSetupSSH, summary: "let plain 'ssh <session>' and editors reach sessions (run once)"},

		{name: "proxy", run: cmdProxy, internal: true, summary: "ssh ProxyCommand: connect stdin and stdout to a session"},
		{name: "tailnet", run: cmdTailnet, internal: true, summary: "connect this machine to the tailnet, in the background"},
		{name: "agent", run: cmdAgent, internal: true, summary: "run in the job on the compute node and serve the session"},
	}
}

func usage() string {
	var own, internal strings.Builder
	for _, c := range commands() {
		b := &own
		if c.internal {
			b = &internal
		}
		fmt.Fprintf(b, "  %-12s %s\n", c.name, c.summary)
	}
	return "usage: alps <command> [flags]\n\non your machine:\n" + own.String() +
		"\nused by alps itself:\n" + internal.String() +
		"\nrun 'alps <command> --help' for the flags of a command,\nand 'alps --version' for the version of alps.\n"
}

// exitError is an error that ends the program with a status other than 1.
type exitError struct {
	status int
	err    error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

// usageErrorf is an error for a mistake on the command line.
func usageErrorf(command, format string, args ...any) error {
	return &exitError{2, fmt.Errorf("%s: %w; see 'alps %s --help'", command, fmt.Errorf(format, args...), command)}
}

// flags are the flags of a command.
type flags struct {
	*pflag.FlagSet
	command string
}

// newFlags returns the flags of a command, to which the caller adds. usage is
// the help text above the list of flags.
func newFlags(command, usage string) *flags {
	fs := pflag.NewFlagSet("alps "+command, pflag.ContinueOnError)
	fs.Usage = func() {
		fmt.Print(usage)
		if list := fs.FlagUsages(); list != "" {
			fmt.Print("\n" + list)
		}
	}
	return &flags{fs, command}
}

// parse parses the arguments of a command. Besides the flags there have to be
// arguments with the given names, and no others. The error is pflag.ErrHelp if
// the user asked for help, and got it.
func (f *flags) parse(args []string, names ...string) error {
	if err := f.Parse(args); errors.Is(err, pflag.ErrHelp) {
		return err
	} else if err != nil {
		return usageErrorf(f.command, "%w", err)
	}
	if f.NArg() < len(names) {
		return usageErrorf(f.command, "no %s given", names[f.NArg()])
	}
	if f.NArg() > len(names) {
		return usageErrorf(f.command, "unexpected argument %q", f.Arg(len(names)))
	}
	return nil
}

// run runs a command, and returns the exit status of the program.
func run(args []string, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage())
		return 2
	}
	err := runCommand(args[0], args[1:])
	if err == nil || errors.Is(err, pflag.ErrHelp) {
		return 0
	}
	fmt.Fprintf(stderr, "alps: %v\n", err)
	var exit *exitError
	if errors.As(err, &exit) {
		return exit.status
	}
	return 1
}

func runCommand(name string, args []string) error {
	switch name {
	case "-h", "--help", "help":
		fmt.Print(usage())
		return nil
	case "--version":
		fmt.Println("alps " + alps.Version())
		return nil
	case "agent":
		// It keeps no files in the home directory.
	default:
		if err := checkHome(); err != nil {
			return err
		}
	}
	for _, c := range commands() {
		if c.name == name {
			return c.run(args)
		}
	}
	return &exitError{2, fmt.Errorf("unknown command %q; see 'alps --help'", name)}
}

func main() { os.Exit(run(os.Args[1:], os.Stderr)) }
