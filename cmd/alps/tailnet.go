package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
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
	hostname  string           // name to join under
	dir       string           // where the node's identity is stored
	authKey   string           // optional; without it a new node logs in through a browser
	ephemeral bool             // remove the node from the tailnet when it goes offline
	verbose   bool             // print the tailnet backend's log
	login     func(url string) // called if the user must log in at a URL
}

// joinTailnet starts an in-process tailnet node and waits until it is
// connected. A node with no stored identity and no auth key reports a login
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
		UserLogf:  loginURLFinder(o.verbose, o.login),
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

// loginURLFinder returns a logger for tsnet's user-facing messages. It calls
// login once for each login URL in them, and prints the messages if verbose.
func loginURLFinder(verbose bool, login func(url string)) func(format string, args ...any) {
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
			login(url)
		}
	}
}

func printLogin(url string) {
	fmt.Fprintf(os.Stderr, "To add this machine to your tailnet, log in at:\n\n    %s\n\n", url)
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

// tsnetNode is the tailnet node of this machine.
type tsnetNode struct{ *tsnet.Server }

// address returns the address of the node with the given name, if it is online.
func (n tsnetNode) address(ctx context.Context, name string) (addr netip.Addr, online bool, err error) {
	lc, err := n.LocalClient()
	if err != nil {
		return addr, false, err
	}
	st, err := lc.Status(ctx)
	if err != nil {
		return addr, false, err
	}
	if st.BackendState == "NeedsLogin" {
		return addr, false, errors.New("this machine's login to the tailnet has ended; run 'alps tailnet --stop' and try again to log in")
	}
	for _, p := range st.Peer {
		if p.HostName == name && p.Online && len(p.TailscaleIPs) > 0 {
			return p.TailscaleIPs[0], true, nil
		}
	}
	return addr, false, nil
}

func (n tsnetNode) online(ctx context.Context, name string) (bool, error) {
	_, online, err := n.address(ctx, name)
	return online, err
}

func (n tsnetNode) dial(ctx context.Context, name string) (net.Conn, error) {
	for {
		addr, online, err := n.address(ctx, name)
		if online {
			return n.Dial(ctx, "tcp", net.JoinHostPort(addr.String(), sessionPort))
		}
		if err != nil && ctx.Err() == nil {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("no node named %q came online on the tailnet", name)
		case <-time.After(time.Second):
		}
	}
}
