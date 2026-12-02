package main

import (
	"errors"
	"os"
	"slices"
	"strings"

	"github.com/spf13/pflag"
	"golang.org/x/term"
)

const execUsage = `usage: alps exec [flags] <session> -- <command> [args...]

runs a command in a running session, with exactly the arguments given: no shell
on the node interprets them.

    alps exec test -- hostname
    alps exec test -- bash                      interactive shell
    alps exec test -- bash -c 'ls *.txt | wc'   use a shell for pipes and wildcards
    alps exec test -- cat a.bin > a.bin         copy output to a local file

the command gets a terminal if standard input and output are both terminals.
the exit status is that of the command, or 255 if it could not be run.
`

// execRequest is a parsed 'alps exec' command line.
type execRequest struct {
	session string
	command []string
	tty     bool // use a terminal even if the output is not one
	noTTY   bool
	noStdin bool
}

// parseExec parses the arguments of 'alps exec'. It returns pflag.ErrHelp,
// after printing the usage, if they ask for help.
func parseExec(args []string) (execRequest, error) {
	var r execRequest
	fs := newFlags("exec", execUsage)
	fs.BoolVar(&r.tty, "tty", false, "use a terminal, even if the output is redirected")
	fs.BoolVar(&r.noTTY, "no-tty", false, "do not use a terminal")
	fs.BoolVar(&r.noStdin, "no-stdin", false, "do not read standard input")

	// Split before parsing: without the "--", the flags of the command would
	// be reported as unknown flags of alps.
	dash := slices.Index(args, "--")
	if dash < 0 {
		if slices.Contains(args, "-h") || slices.Contains(args, "--help") {
			fs.Usage()
			return r, pflag.ErrHelp
		}
		return r, usageErrorf("exec", "the command has to follow '--', as in: alps exec <session> -- hostname")
	}
	if err := fs.parse(args[:dash], "session"); err != nil {
		return r, err
	}
	r.command = args[dash+1:]
	switch {
	case len(r.command) == 0:
		return r, usageErrorf("exec", "no command given after '--'; for a login shell, use 'alps ssh %s'", fs.Arg(0))
	case r.tty && r.noTTY:
		return r, usageErrorf("exec", "--tty and --no-tty exclude each other")
	case r.tty && r.noStdin:
		return r, usageErrorf("exec", "--tty and --no-stdin exclude each other")
	}
	r.session = fs.Arg(0)
	return r, nil
}

// sshArgs returns the arguments that make ssh run the request, after those
// that select the session. stdinTTY and stdoutTTY say whether the standard
// input and output of alps are terminals.
func (r execRequest) sshArgs(stdinTTY, stdoutTTY bool) ([]string, error) {
	// Closing a pipe does not end the input of a terminal, so a command that
	// reads from a pipe through a terminal would wait forever.
	if r.tty && !stdinTTY {
		return nil, errors.New("--tty needs standard input to be a terminal")
	}
	// The user's ssh configuration must not change how the command runs. The
	// log level leaves out "Connection to <session> closed."
	args := []string{"-o", "RemoteCommand=none", "-o", "LogLevel=ERROR"}
	if r.tty || stdinTTY && stdoutTTY && !r.noTTY && !r.noStdin {
		args = append(args, "-t")
	} else {
		args = append(args, "-T")
	}
	if r.noStdin {
		args = append(args, "-n")
	}
	return append(args, r.session, remoteCommand(r.command)), nil
}

// remoteCommand returns the command line for the shell that the agent starts.
// The shell replaces itself with the command, so that the command gets the
// signals and its exit status is the one that the agent sees.
func remoteCommand(command []string) string {
	var b strings.Builder
	b.WriteString("exec")
	for _, arg := range command {
		b.WriteString(" " + shQuote(arg))
	}
	return b.String()
}

func cmdExec(args []string) error {
	err := func() error {
		r, err := parseExec(args)
		if err != nil {
			return err
		}
		sshArgs, err := r.sshArgs(term.IsTerminal(int(os.Stdin.Fd())), term.IsTerminal(int(os.Stdout.Fd())))
		if err != nil {
			return err
		}
		return execSSH(r.session, sshArgs)
	}()
	if errors.Is(err, pflag.ErrHelp) {
		return err
	}
	// Not 1 or 2, which could be the status of the command. ssh does the same.
	return &exitError{255, err}
}
