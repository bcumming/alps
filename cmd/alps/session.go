package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// sessionRecord is what this machine knows about a session. It is in
// session.json in the session's directory, beside the keys.
type sessionRecord struct {
	Name    string    `json:"name"` // also the agent's name on the tailnet
	Cluster string    `json:"cluster"`
	Via     string    `json:"via,omitempty"` // how the job was submitted
	JobID   string    `json:"job_id"`
	Ends    time.Time `json:"ends"` // when the job reaches its time limit
}

func (r sessionRecord) expired() bool { return !time.Now().Before(r.Ends) }

// A session name becomes a tailnet host name and part of file paths and shell
// commands, so it is restricted to a DNS label.
var sessionNameRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func checkSessionName(name string) error {
	if !sessionNameRE.MatchString(name) {
		return fmt.Errorf("invalid session name %q: use lower-case letters, digits and '-', at most 63 characters", name)
	}
	return nil
}

func sessionsDir() string               { return filepath.Join(stateDir(), "sessions") }
func sessionDir(name string) string     { return filepath.Join(sessionsDir(), name) }
func sessionKeyPath(name string) string { return filepath.Join(sessionDir(name), "key") }
func sessionKnownHostsPath(name string) string {
	return filepath.Join(sessionDir(name), "known_hosts")
}
func sessionRecordPath(name string) string { return filepath.Join(sessionDir(name), "session.json") }

// createSession records a new session, with this machine's side of its keys.
// It is an error if there is a session with the name.
func createSession(r sessionRecord, keys sessionKeys) error {
	if err := checkSessionName(r.Name); err != nil {
		return err
	}
	if err := os.MkdirAll(sessionsDir(), 0o700); err != nil {
		return err
	}
	// Make the directory under another name: it appears complete, and only if
	// the name is not taken.
	tmp, err := os.MkdirTemp(sessionsDir(), ".new-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp) // if it was not renamed
	record, err := encodeRecord(r)
	if err != nil {
		return err
	}
	for path, content := range map[string][]byte{
		sessionKeyPath(r.Name):        []byte(keys.clientPrivate),
		sessionKnownHostsPath(r.Name): []byte(r.Name + " " + strings.TrimSpace(keys.hostPublic) + "\n"),
		sessionRecordPath(r.Name):     record,
	} {
		if err := os.WriteFile(filepath.Join(tmp, filepath.Base(path)), content, 0o600); err != nil {
			return err
		}
	}
	if err := os.Rename(tmp, sessionDir(r.Name)); errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("there is a session named %q already", r.Name)
	} else if err != nil {
		return err
	}
	return nil
}

func encodeRecord(r sessionRecord) ([]byte, error) {
	data, err := json.MarshalIndent(r, "", "  ")
	return append(data, '\n'), err
}

func removeSession(name string) error { return os.RemoveAll(sessionDir(name)) }

// loadSession reads the record of a session, whether or not it has expired. It
// is fs.ErrNotExist if there is no such session.
func loadSession(name string) (sessionRecord, error) {
	var r sessionRecord
	if err := checkSessionName(name); err != nil {
		return r, err
	}
	if _, err := os.Stat(sessionDir(name)); err != nil {
		return r, err
	}
	if err := readPrivateJSON(sessionRecordPath(name), &r); err != nil {
		// Not %w: the session exists, so this must not look like ErrNotExist.
		return r, fmt.Errorf("the record of session %s cannot be read: %v ('alps stop --local %s' removes it, without ending the job)", name, err, name)
	}
	return r, nil
}

// sessions returns the sessions that have not reached their time limit, ordered
// by name. The error is about records that cannot be read, or the directory;
// the sessions are valid in spite of it.
func sessions() ([]sessionRecord, error) {
	entries, err := os.ReadDir(sessionsDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var live []sessionRecord
	var damaged []error
	for _, e := range entries {
		if checkSessionName(e.Name()) != nil {
			continue // one that is being created, or not ours
		}
		r, err := loadSession(e.Name())
		switch {
		case errors.Is(err, fs.ErrNotExist): // removed just now
		case err != nil:
			damaged = append(damaged, err)
		case !r.expired():
			live = append(live, r)
		}
	}
	slices.SortFunc(live, func(a, b sessionRecord) int { return cmp.Compare(a.Name, b.Name) })
	return live, errors.Join(damaged...)
}

// removeExpired removes the records of the sessions that have reached their
// time limit.
func removeExpired() {
	entries, _ := os.ReadDir(sessionsDir())
	for _, e := range entries {
		if r, err := loadSession(e.Name()); err == nil && r.expired() {
			removeSession(e.Name()) // if it fails, it is not listed anyway
		}
	}
}

// findSession returns a session that has not reached its time limit, or an
// error that tells the user which ones there are.
func findSession(name string) (sessionRecord, error) {
	r, err := loadSession(name)
	if err == nil && !r.expired() {
		return r, nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return sessionRecord{}, err
	}
	live, _ := sessions()
	if len(live) == 0 {
		return sessionRecord{}, fmt.Errorf("no session named %q: no sessions are running (start one with 'alps connect')", name)
	}
	var names []string
	for _, r := range live {
		names = append(names, r.Name)
	}
	return sessionRecord{}, fmt.Errorf("no session named %q: the running sessions are: %s", name, strings.Join(names, ", "))
}
