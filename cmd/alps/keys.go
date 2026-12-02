package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"strings"

	"golang.org/x/crypto/ssh"
)

// A session has two key pairs, which 'alps connect' makes on the user's
// machine. The agent gets its own private key and the client's public key; the
// client keeps its private key and the agent's public key. So each side can
// check the other without relying on the tailnet's access rules.

// agentConfig is the content of the session file, which the agent gets. It
// holds secrets.
type agentConfig struct {
	Hostname        string `json:"hostname"`          // name to join the tailnet under
	AuthKey         string `json:"auth_key"`          // tailnet auth key
	ClientPublicKey string `json:"client_public_key"` // the only key allowed to log in
	HostPrivateKey  string `json:"host_private_key"`  // the agent's ssh host key
}

// sessionKeys are the client's side of the keys.
type sessionKeys struct {
	clientPrivate string // OpenSSH private key (PEM)
	hostPublic    string // authorized_keys line
}

// newSessionKeys makes the keys for a session, and the agent's configuration
// with its side of them.
func newSessionKeys(hostname, authKey string) (sessionKeys, agentConfig, error) {
	clientPriv, clientPub, err := newKeyPair("alps client " + hostname)
	if err != nil {
		return sessionKeys{}, agentConfig{}, err
	}
	hostPriv, hostPub, err := newKeyPair("alps agent " + hostname)
	if err != nil {
		return sessionKeys{}, agentConfig{}, err
	}
	return sessionKeys{clientPrivate: clientPriv, hostPublic: hostPub},
		agentConfig{Hostname: hostname, AuthKey: authKey, ClientPublicKey: clientPub, HostPrivateKey: hostPriv}, nil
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
