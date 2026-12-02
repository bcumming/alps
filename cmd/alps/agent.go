package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	gssh "github.com/gliderlabs/ssh"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// agentJoinLimit is how long the agent tries to join the tailnet.
const agentJoinLimit = 3 * time.Minute

func cmdAgent(args []string) error {
	fs := newFlags("agent", "usage: alps agent --session <file>\n\nserves a session. the job that 'alps connect' submits runs this.\n")
	sessionPath := fs.StringP("session", "s", "", "agent session file written by 'alps connect', or - for standard input (required)")
	inContainer := fs.Bool("container", false, "the agent runs in a container")
	verbose := fs.BoolP("verbose", "v", false, "print the tailnet backend's log")
	if err := fs.parse(args); err != nil {
		return err
	}
	if *sessionPath == "" {
		return usageErrorf("agent", "--session is required")
	}

	var sess agentConfig
	if *sessionPath == "-" {
		if err := json.NewDecoder(os.Stdin).Decode(&sess); err != nil {
			return fmt.Errorf("the session on standard input: %w", err)
		}
	} else {
		if err := readPrivateJSON(*sessionPath, &sess); err != nil {
			return err
		}
		// The file holds the auth key, so it should not outlive its one use.
		if err := os.Remove(*sessionPath); err != nil {
			return err
		}
	}
	hostKey, err := ssh.ParsePrivateKey([]byte(sess.HostPrivateKey))
	if err != nil {
		return fmt.Errorf("host key: %w", err)
	}
	clientKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(sess.ClientPublicKey))
	if err != nil {
		return fmt.Errorf("client key: %w", err)
	}

	// The node's identity is used for this run only: keep it on node-local
	// storage and remove it at exit.
	stateDir, err := os.MkdirTemp("", "alps-agent-")
	if err != nil {
		// $TMPDIR of the host need not exist in a container.
		stateDir, err = os.MkdirTemp("/tmp", "alps-agent-")
	}
	if err != nil {
		return err
	}
	defer os.RemoveAll(stateDir)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// The job costs something while it waits, and nobody can help the agent.
	joinCtx, cancel := context.WithTimeout(ctx, agentJoinLimit)
	defer cancel()
	ts, err := joinTailnet(joinCtx, tailnetOptions{
		hostname:  sess.Hostname,
		dir:       stateDir,
		authKey:   sess.AuthKey,
		ephemeral: true,
		verbose:   *verbose,
		login:     printLogin,
	})
	if errors.Is(joinCtx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("the agent did not join the tailnet within %v: check the auth key, and whether the tailnet asks for approval of new machines", agentJoinLimit)
	}
	if err != nil {
		return err
	}
	defer leaveTailnet(ts)

	ln, err := ts.Listen("tcp", ":"+sessionPort)
	if err != nil {
		return err
	}
	srv := newAgentServer(hostKey, clientKey, findShell(*inContainer, os.Getenv("SHELL"), "/bin/bash", "/bin/sh"))
	go func() {
		<-ctx.Done()
		srv.Close()
	}()

	node, _ := os.Hostname()
	ip4, _ := ts.TailscaleIPs()
	fmt.Printf("alps agent: %s is on the tailnet as %s (%s)\n", node, sess.Hostname, ip4)

	if err := srv.Serve(ln); err != nil && !errors.Is(err, gssh.ErrServerClosed) {
		return err
	}
	fmt.Println("alps agent: stopped")
	return nil
}

// newAgentServer returns the agent's ssh server: it presents hostKey and lets
// in only the holder of clientKey.
func newAgentServer(hostKey ssh.Signer, clientKey ssh.PublicKey, sh userShell) *gssh.Server {
	return &gssh.Server{
		Handler:     sh.serveSession,
		HostSigners: []gssh.Signer{hostKey},
		PublicKeyHandler: func(_ gssh.Context, key gssh.PublicKey) bool {
			return gssh.KeysEqual(key, clientKey)
		},
		// Let the client reach ports on this node, such as a web server.
		LocalPortForwardingCallback: func(gssh.Context, string, uint32) bool { return true },
		ChannelHandlers: map[string]gssh.ChannelHandler{
			"session":      gssh.DefaultSessionHandler,
			"direct-tcpip": gssh.DirectTCPIPHandler,
		},
		// File transfer for scp and sftp.
		SubsystemHandlers: map[string]gssh.SubsystemHandler{
			"sftp": serveSFTP,
		},
	}
}

// serveSFTP serves the files of the user the agent runs as.
func serveSFTP(s gssh.Session) {
	srv, err := sftp.NewServer(s)
	if err != nil {
		fmt.Fprintf(s.Stderr(), "alps agent: %v\n", err)
		s.Exit(1)
		return
	}
	defer srv.Close()
	if err := srv.Serve(); err != nil && !errors.Is(err, io.EOF) {
		s.Exit(1)
		return
	}
	s.Exit(0)
}
