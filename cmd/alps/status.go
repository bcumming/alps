package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

func cmdStatus(args []string) error {
	fs := newFlags("status", "usage: alps status [flags]\n\nlists the running sessions.\n")
	asJSON := fs.Bool("json", false, "print the sessions as JSON")
	if err := fs.parse(args); err != nil {
		return err
	}
	removeExpired()
	live, err := sessions()
	if err != nil {
		progress("%v", err) // the others can still be listed
	}
	updateSSHConfig()
	if *asJSON {
		data, err := statusJSON(live, time.Now())
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(data)
		return err
	}
	fmt.Print(statusTable(live))
	return nil
}

func statusTable(live []sessionRecord) string {
	if len(live) == 0 {
		return "no sessions are running\n"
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
	return header + "\n" + strings.Repeat("-", lineWidth) + "\n" + strings.Join(rows, "\n") + "\n"
}

// sessionStatus is a session in the output of 'alps status --json'. Scripts
// depend on it: add fields, but do not change or remove them. A field is always
// there, and null if it is not known.
type sessionStatus struct {
	Name             string     `json:"name"`
	State            string     `json:"state"` // starting or running
	Cluster          string     `json:"cluster"`
	JobID            *string    `json:"job_id"`
	Via              string     `json:"via"`
	Ends             *time.Time `json:"ends"`
	RemainingSeconds *int       `json:"remaining_seconds"`
}

func statusJSON(live []sessionRecord, now time.Time) ([]byte, error) {
	list := make([]sessionStatus, 0, len(live)) // not nil, which would be null
	for _, r := range live {
		s := sessionStatus{Name: r.Name, State: "starting", Cluster: r.Cluster, Via: cmp.Or(r.Via, defaultVia)}
		if r.JobID != "" {
			s.JobID = &r.JobID
		}
		if !r.Ends.IsZero() {
			ends := r.Ends.UTC().Truncate(time.Second)
			remaining := max(0, int(ends.Sub(now).Seconds()))
			s.State, s.Ends, s.RemainingSeconds = "running", &ends, &remaining
		}
		list = append(list, s)
	}
	data, err := json.MarshalIndent(map[string]any{"sessions": list}, "", "  ")
	return append(data, '\n'), err
}
