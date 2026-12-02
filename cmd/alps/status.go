package main

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/pflag"
)

// formatRemaining prints a time remaining as 21min or 2h05min.
func formatRemaining(d time.Duration) string {
	minutes := int(d.Round(time.Minute).Minutes())
	if minutes < 60 {
		return fmt.Sprintf("%dmin", minutes)
	}
	return fmt.Sprintf("%dh%02dmin", minutes/60, minutes%60)
}

func cmdStatus(args []string) error {
	fs := pflag.NewFlagSet("alps status", pflag.ExitOnError)
	fs.Usage = func() {
		fmt.Fprint(os.Stderr, "usage: alps status\n\nlists the running sessions.\n")
	}
	fs.Parse(args)
	if fs.NArg() > 0 {
		fs.Usage()
		os.Exit(2)
	}
	// Sessions past their time limit are removed here.
	live, err := liveSessions()
	if err != nil {
		return err
	}
	if err := writeSSHConfig(); err != nil {
		return err
	}
	if len(live) == 0 {
		fmt.Println("no sessions are running")
		return nil
	}
	width := len("session")
	for _, st := range live {
		width = max(width, len(st.Name))
	}
	header := fmt.Sprintf("%-*s  %-14s  %s", width, "session", "time-remaining", "cluster")
	lineWidth := len(header)
	rows := make([]string, len(live))
	for i, st := range live {
		rows[i] = fmt.Sprintf("%-*s  %-14s  %s", width, st.Name, formatRemaining(time.Until(st.Ends)), st.Cluster)
		lineWidth = max(lineWidth, len(rows[i]))
	}
	fmt.Println(header)
	fmt.Println(strings.Repeat("-", lineWidth))
	for _, row := range rows {
		fmt.Println(row)
	}
	return nil
}

// cancelSession ends a session on its cluster. via is how to reach the cluster,
// or "" for the way in which the session was started.
func cancelSession(ctx context.Context, st sessionState, via string) error {
	cfg, err := loadConfig(configPath())
	if err != nil {
		return err
	}
	r, err := newRemote(cfg, st.Cluster, cmp.Or(via, st.Via, defaultVia))
	if err != nil {
		return err
	}
	return r.cancel(ctx, st.Name, st.JobID)
}

func cmdStop(args []string) error {
	fs := pflag.NewFlagSet("alps stop", pflag.ExitOnError)
	via := fs.String("via", "", "how to reach the cluster: "+viaF7T+" or "+viaSSH+" (default: as when the session was started)")
	localOnly := fs.Bool("local", false, "only remove this machine's record of the session; do not contact the cluster")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: alps stop [flags] <session>\n\nends a session: cancels its job and removes its files.\n\n%s", fs.FlagUsages())
	}
	fs.Parse(args)
	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(2)
	}
	st, err := liveSession(fs.Arg(0))
	if err != nil {
		return err
	}
	if !*localOnly {
		ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
		defer cancel()
		if err := cancelSession(ctx, st, *via); err != nil {
			return fmt.Errorf("could not cancel job %s: %w (the session is kept; 'alps stop --local %s' removes it from this machine only)", st.JobID, err, st.Name)
		}
	}
	if err := removeSession(st.Name); err != nil {
		return err
	}
	if err := writeSSHConfig(); err != nil {
		return err
	}
	fmt.Printf("session %s stopped\n", st.Name)
	return nil
}
