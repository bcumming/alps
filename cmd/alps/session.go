package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// A session is one agent, running in a job, and the one client key allowed to
// log in to it. The keys are made on the user's machine by 'alps connect'. The
// agent gets a file with its own private key and the client's public key; the
// client keeps its private key and the agent's public key, so each side can
// check the other without relying on the tailnet's access rules.

// agentSession is the file given to the agent. It holds secrets.
type agentSession struct {
	Hostname        string `json:"hostname"`          // name to join the tailnet under
	AuthKey         string `json:"auth_key"`          // tailnet auth key
	ClientPublicKey string `json:"client_public_key"` // the only key allowed to log in
	HostPrivateKey  string `json:"host_private_key"`  // the agent's ssh host key
}

// sessionKeys are the secrets of one session, as made by newSession.
type sessionKeys struct {
	clientPrivate string // OpenSSH private key (PEM), kept by the client
	hostPublic    string // authorized_keys line, kept by the client
	agent         agentSession
}

// sessionState is what the client records about a running session, in
// session.json in the session's directory.
type sessionState struct {
	Name      string    `json:"name"` // also the agent's name on the tailnet
	Cluster   string    `json:"cluster"`
	Via       string    `json:"via,omitempty"` // how the job was submitted
	Partition string    `json:"partition"`
	JobID     string    `json:"job_id"`
	Started   time.Time `json:"started"`
	Ends      time.Time `json:"ends"` // when the job reaches its time limit
}

// A session name becomes a tailnet host name and part of file paths and shell
// commands, so it is restricted to a DNS label.
var sessionNameRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func checkSessionName(name string) error {
	if !sessionNameRE.MatchString(name) {
		return fmt.Errorf("invalid session name %q: use lower-case letters, digits and '-', at most 63 characters", name)
	}
	return nil
}

func sessionDir(name string) string     { return filepath.Join(stateDir(), "sessions", name) }
func sessionKeyPath(name string) string { return filepath.Join(sessionDir(name), "key") }
func sessionKnownHostsPath(name string) string {
	return filepath.Join(sessionDir(name), "known_hosts")
}

func (s sessionState) expired() bool { return !time.Now().Before(s.Ends) }

// saveSession writes the client's side of a session: its state, its private
// key and a known_hosts file that holds the agent's host key.
func saveSession(st sessionState, keys sessionKeys) error {
	dir := sessionDir(st.Name)
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(sessionKeyPath(st.Name), []byte(keys.clientPrivate), 0o600); err != nil {
		return err
	}
	knownHosts := st.Name + " " + strings.TrimSpace(keys.hostPublic) + "\n"
	if err := os.WriteFile(sessionKnownHostsPath(st.Name), []byte(knownHosts), 0o600); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, "session.json"), append(data, '\n'), 0o600)
}

func removeSession(name string) error { return os.RemoveAll(sessionDir(name)) }

// loadSession reads the state of a session, whether or not it has expired.
func loadSession(name string) (sessionState, error) {
	var st sessionState
	if err := checkSessionName(name); err != nil {
		return st, err
	}
	err := readPrivateJSON(filepath.Join(sessionDir(name), "session.json"), &st)
	return st, err
}

// liveSessions returns the sessions that have not reached their time limit,
// ordered by name, and deletes the records of those that have.
func liveSessions() ([]sessionState, error) {
	entries, err := os.ReadDir(filepath.Join(stateDir(), "sessions"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var live []sessionState
	for _, e := range entries {
		st, err := loadSession(e.Name())
		if err != nil {
			continue // not a session directory
		}
		if st.expired() {
			removeSession(st.Name)
			continue
		}
		live = append(live, st)
	}
	sort.Slice(live, func(i, j int) bool { return live[i].Name < live[j].Name })
	return live, nil
}

// liveSession returns a running session by name, with an error that tells the
// user what is running if there is none.
func liveSession(name string) (sessionState, error) {
	live, err := liveSessions()
	if err != nil {
		return sessionState{}, err
	}
	var names []string
	for _, st := range live {
		if st.Name == name {
			return st, nil
		}
		names = append(names, st.Name)
	}
	if len(names) == 0 {
		return sessionState{}, fmt.Errorf("no session named %q: no sessions are running (start one with 'alps connect')", name)
	}
	return sessionState{}, fmt.Errorf("no session named %q: the running sessions are: %s", name, strings.Join(names, ", "))
}

// newKeyPair returns a new ed25519 key as an OpenSSH private key (PEM) and an
// authorized_keys line.
func newKeyPair(comment string) (private, public string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	block, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return "", "", err
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return "", "", err
	}
	return string(pem.EncodeToMemory(block)), string(ssh.MarshalAuthorizedKey(sshPub)), nil
}

// newSession creates the key pairs for a session.
func newSession(hostname, authKey string) (sessionKeys, error) {
	clientPriv, clientPub, err := newKeyPair("alps client " + hostname)
	if err != nil {
		return sessionKeys{}, err
	}
	hostPriv, hostPub, err := newKeyPair("alps agent " + hostname)
	if err != nil {
		return sessionKeys{}, err
	}
	return sessionKeys{
		clientPrivate: clientPriv,
		hostPublic:    hostPub,
		agent: agentSession{
			Hostname:        hostname,
			AuthKey:         authKey,
			ClientPublicKey: clientPub,
			HostPrivateKey:  hostPriv,
		},
	}, nil
}

// readAuthKey reads a tailnet auth key from a file.
func readAuthKey(path string) (string, error) {
	data, err := readPrivate(path)
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(string(data))
	if key == "" {
		return "", fmt.Errorf("%s is empty", path)
	}
	return key, nil
}
