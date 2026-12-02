package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"golang.org/x/crypto/ssh"
)

// tailnetAccess is access to the nodes of the tailnet.
type tailnetAccess interface {
	// online reports whether the node with the given name is online.
	online(ctx context.Context, node string) (bool, error)
	// dial connects to the ssh server of a node. It waits at most the given
	// time for the node.
	dial(ctx context.Context, node string, wait time.Duration) (net.Conn, error)
}

// waitTimes are the times that matter while a job waits and starts.
type waitTimes struct {
	tailnetEvery    time.Duration // how often to look for the agent on the tailnet
	tailnetPatience time.Duration // how long the tailnet may fail
	loginPatience   time.Duration // how long the agent may refuse the login once it is online

	// How often to ask for the state of the job. While it is in the queue, the
	// time doubles, up to the second: the queue can be long, and the agent is
	// found on the tailnet anyway.
	jobEvery, jobEveryMax time.Duration
}

var defaultWaitTimes = waitTimes{
	tailnetEvery:    time.Second,
	tailnetPatience: 10 * time.Minute,
	loginPatience:   time.Minute,
	jobEvery:        15 * time.Second,
	jobEveryMax:     2 * time.Minute,
}

// waiter waits until the session of a submitted job can be used.
type waiter struct {
	remote    remote
	tailnet   tailnetAccess
	times     waitTimes
	session   sessionRecord
	keys      sessionKeys
	container bool

	tailnetFailed time.Time // since when the tailnet fails, or zero
	online        time.Time // since when the agent is online, or zero

	jobState string
	started  time.Time     // when the job was first seen running
	nextJob  time.Time     // when to ask for the state of the job
	jobEvery time.Duration // and how long after that to ask again
}

// wait returns the time at which the job started, as soon as the agent accepts
// the session's keys. It fails if the job ends first, or ctx.
//
// Only a failure that lasts is an error: the job can be in the queue for hours,
// and giving up would lose its place.
func (w *waiter) wait(ctx context.Context) (time.Time, error) {
	w.jobEvery = w.times.jobEvery
	for {
		ready, err := w.lookForAgent(ctx)
		if ready {
			if w.started.IsZero() {
				w.started = time.Now()
			}
			return w.started, nil
		}
		if err == nil && !time.Now().Before(w.nextJob) {
			err = w.lookAtJob(ctx)
		}
		if ctx.Err() != nil {
			return time.Time{}, waitEnded(ctx)
		}
		if err != nil {
			return time.Time{}, err
		}
		select {
		case <-ctx.Done():
		case <-time.After(w.times.tailnetEvery):
		}
	}
}

// waitEnded names the reason for which a wait was ended.
func waitEnded(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return errors.New("the session did not start within the time given with --wait")
	}
	return errors.New("interrupted")
}

// lookForAgent reports whether the agent is on the tailnet and accepts the
// session's keys.
func (w *waiter) lookForAgent(ctx context.Context) (bool, error) {
	online, err := w.tailnet.online(ctx, w.session.node())
	if err != nil {
		if w.tailnetFailed.IsZero() {
			w.tailnetFailed = time.Now()
			if ctx.Err() == nil {
				progress("the tailnet cannot be used: %v; trying again, for at most %v", err, w.times.tailnetPatience)
			}
		}
		if time.Since(w.tailnetFailed) < w.times.tailnetPatience {
			err = nil
		}
		return false, err
	}
	w.tailnetFailed = time.Time{}
	if !online {
		w.online = time.Time{}
		return false, nil
	}
	if w.online.IsZero() {
		w.online = time.Now()
		progress("connecting to %s", w.session.Name)
	}
	if err := checkLogin(ctx, w.tailnet, w.session.node(), w.keys); err != nil {
		// The node appears shortly before its ssh server listens.
		if time.Since(w.online) < w.times.loginPatience {
			return false, nil
		}
		return false, fmt.Errorf("the agent of %s is on the tailnet, but does not accept the login: %w", w.session.Name, err)
	}
	return true, nil
}

// lookAtJob fails if the job has ended. It reports the changes of its state.
func (w *waiter) lookAtJob(ctx context.Context) error {
	// The short timeout keeps it from holding up the session.
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	state, ended, err := w.remote.jobState(checkCtx, w.session.JobID)
	defer func() { w.nextJob = time.Now().Add(w.jobEvery) }()
	if err != nil {
		return nil // the cluster may be out of reach, or not know the job yet
	}
	if ended {
		return w.jobEnded(ctx, state)
	}
	if state == w.jobState {
		if state == "PENDING" {
			w.jobEvery = min(2*w.jobEvery, w.times.jobEveryMax)
		}
		return nil
	}
	progress("job %s is %s", w.session.JobID, state)
	w.jobState, w.jobEvery = state, w.times.jobEvery
	if state == "RUNNING" && w.started.IsZero() {
		w.started = time.Now()
		if w.container {
			progress("starting the container; the first time, this includes downloading the image")
		}
	}
	return nil
}

// jobEnded reports a job that ended too early, with what it printed: its output
// is removed from the cluster with the session.
func (w *waiter) jobEnded(ctx context.Context, state string) error {
	out, err := w.remote.jobOutput(ctx, w.session.Name, w.session.JobID)
	if err != nil {
		out = fmt.Sprintf("its output could not be read: %v", err)
	} else {
		out = "it printed:\n" + cmp.Or(out, "(nothing)")
	}
	return fmt.Errorf("job %s ended (%s) before its agent joined the tailnet; %s", w.session.JobID, state, out)
}

// checkLogin logs in to an agent with the session's keys and disconnects.
func checkLogin(ctx context.Context, tailnet tailnetAccess, node string, keys sessionKeys) error {
	clientKey, err := ssh.ParsePrivateKey([]byte(keys.clientPrivate))
	if err != nil {
		return err
	}
	hostKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(keys.hostPublic))
	if err != nil {
		return err
	}
	const timeout = 10 * time.Second
	conn, err := tailnet.dial(ctx, node, timeout)
	if err != nil {
		return err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	conn.SetDeadline(time.Now().Add(timeout))
	sshConn, _, _, err := ssh.NewClientConn(conn, node, &ssh.ClientConfig{
		User:            "alps",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(clientKey)},
		HostKeyCallback: ssh.FixedHostKey(hostKey),
	})
	if err != nil {
		return err
	}
	return sshConn.Close()
}
