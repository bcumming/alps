package main

import (
	"context"
	"fmt"
	"log"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"tailscale.com/envknob"
	"tailscale.com/tsnet"
)

// sessionPort is the tailnet port the agent's ssh server listens on.
const sessionPort = "22"

type tailnetOptions struct {
	hostname  string // name to join under
	dir       string // where the node's identity is stored
	authKey   string // optional; without it a new node logs in through a browser
	ephemeral bool   // remove the node from the tailnet when it goes offline
	verbose   bool   // print the tailnet backend's log
}

// joinTailnet starts an in-process tailnet node and waits until it is
// connected. A node with no stored identity and no auth key prints a login
// URL and waits for the user to complete the login.
func joinTailnet(ctx context.Context, o tailnetOptions) (*tsnet.Server, error) {
	// Do not upload this node's logs to Tailscale: they contain the names and
	// addresses of the machines it runs on.
	envknob.SetNoLogsNoSupport()

	if err := os.MkdirAll(o.dir, 0o700); err != nil {
		return nil, err
	}
	s := &tsnet.Server{
		Dir:       o.dir,
		Hostname:  o.hostname,
		AuthKey:   o.authKey,
		Ephemeral: o.ephemeral,
		UserLogf:  loginURLPrinter(o.verbose),
	}
	if o.verbose {
		s.Logf = log.Printf
	}
	if _, err := s.Up(ctx); err != nil {
		s.Close()
		return nil, fmt.Errorf("joining the tailnet: %w", err)
	}
	return s, nil
}

// loginURLPrinter returns a logger for tsnet's user-facing messages. Unless
// verbose, it prints only the login URL, and prints each URL once.
func loginURLPrinter(verbose bool) func(format string, args ...any) {
	var mu sync.Mutex
	seen := ""
	return func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		if verbose {
			log.Print(msg)
		}
		_, url, found := strings.Cut(msg, "go to: ")
		if !found {
			return
		}
		url = strings.TrimSpace(url)
		mu.Lock()
		defer mu.Unlock()
		if url != seen {
			seen = url
			fmt.Fprintf(os.Stderr, "To add this machine to your tailnet, log in at:\n\n    %s\n\n", url)
		}
	}
}

// leaveTailnet removes the node from the tailnet at once and stops it.
// Without the logout, an ephemeral node is removed only some time after it
// goes offline.
func leaveTailnet(s *tsnet.Server) {
	if lc, err := s.LocalClient(); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		lc.Logout(ctx)
		cancel()
	}
	s.Close()
}

// waitForPeer waits until a node with the given name is online on the tailnet
// and returns its address.
func waitForPeer(ctx context.Context, s *tsnet.Server, hostname string) (netip.Addr, error) {
	lc, err := s.LocalClient()
	if err != nil {
		return netip.Addr{}, err
	}
	for {
		st, err := lc.Status(ctx)
		if err != nil {
			return netip.Addr{}, err
		}
		for _, p := range st.Peer {
			if p.HostName == hostname && p.Online && len(p.TailscaleIPs) > 0 {
				return p.TailscaleIPs[0], nil
			}
		}
		select {
		case <-ctx.Done():
			return netip.Addr{}, fmt.Errorf("no node named %q came online on the tailnet", hostname)
		case <-time.After(time.Second):
		}
	}
}
