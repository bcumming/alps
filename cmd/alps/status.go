package main

import (
	"fmt"
	"strings"
)

func cmdStatus(args []string) error {
	if err := newFlags("status", "usage: alps status\n\nlists the running sessions.\n").parse(args); err != nil {
		return err
	}
	removeExpired()
	live, err := sessions()
	if err != nil {
		progress("%v", err) // the others can still be listed
	}
	updateSSHConfig()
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
		rows[i] = fmt.Sprintf("%-*s  %-14s  %s", width, st.Name, st.remaining(), st.Cluster)
		lineWidth = max(lineWidth, len(rows[i]))
	}
	fmt.Println(header)
	fmt.Println(strings.Repeat("-", lineWidth))
	for _, row := range rows {
		fmt.Println(row)
	}
	return nil
}
