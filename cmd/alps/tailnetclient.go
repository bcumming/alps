package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// tailnetClient sends requests to the process.
type tailnetClient struct {
	socket string
	start  func() error // starts the process
}

func newTailnetClient() *tailnetClient {
	return &tailnetClient{socket: files().tailnetSocket(), start: startTailnet}
}

// startTailnet starts the process in the background. If one is running, the new
// one exits.
func startTailnet() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(self, "tailnet", "--background")
	cmd.Dir = "/"
	// A session of its own, so that it does not end with the terminal. Its
	// standard streams are /dev/null: ssh waits until those of 'alps proxy'
	// are closed.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

// errNoAnswer is returned if the process closed the connection without an
// answer, which it does if it was about to exit.
var errNoAnswer = errors.New("the connection was closed")

// call sends a request and waits for the answer. It starts the process if it
// is not running. The caller closes the connection.
func (c *tailnetClient) call(ctx context.Context, req tailnetRequest) (*tailnetConn, tailnetReply, error) {
	const (
		startTimeout  = 20 * time.Second
		startInterval = 2 * time.Second
	)
	begin := time.Now()
	var started time.Time
	for {
		conn, err := net.Dial("unix", c.socket)
		if err == nil {
			var reply tailnetReply
			sc := &tailnetConn{Conn: conn, in: bufio.NewReader(conn)}
			if reply, err = sc.exchange(ctx, req); err == nil {
				return sc, reply, nil
			}
			conn.Close()
			if !errors.Is(err, errNoAnswer) {
				return nil, reply, err
			}
		} else if time.Since(started) > startInterval {
			if err := c.start(); err != nil {
				return nil, tailnetReply{}, fmt.Errorf("starting 'alps tailnet': %w", err)
			}
			started = time.Now()
		}
		if time.Since(begin) > startTimeout {
			return nil, tailnetReply{}, fmt.Errorf("'alps tailnet' does not answer (%w); its log is in %s", err, files().tailnetLog())
		}
		select {
		case <-ctx.Done():
			return nil, tailnetReply{}, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// tailnetConn is a connection to the process. Data that came with the answer is
// in the buffer, so it must be read from there.
type tailnetConn struct {
	net.Conn
	in *bufio.Reader
}

func (c *tailnetConn) Read(b []byte) (int, error) { return c.in.Read(b) }

func (c *tailnetConn) exchange(ctx context.Context, req tailnetRequest) (tailnetReply, error) {
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	answered := false
	failed := func(err error) (tailnetReply, error) {
		switch {
		case ctx.Err() != nil:
			return tailnetReply{}, ctx.Err()
		case answered:
			return tailnetReply{}, fmt.Errorf("'alps tailnet' stopped; its log is in %s", files().tailnetLog())
		}
		return tailnetReply{}, errNoAnswer
	}
	if err := json.NewEncoder(c.Conn).Encode(req); err != nil {
		return failed(err)
	}
	for {
		line, err := c.in.ReadBytes('\n')
		if err != nil {
			return failed(err)
		}
		answered = true
		var reply tailnetReply
		if err := json.Unmarshal(line, &reply); err != nil {
			return reply, fmt.Errorf("'alps tailnet': unexpected answer: %w", err)
		}
		switch {
		case reply.Error != "":
			return reply, errors.New(reply.Error)
		case reply.Login != "":
			printLogin(reply.Login)
		case reply.Done:
			if !stop() { // ctx ended, and the connection is closed
				return reply, ctx.Err()
			}
			return reply, nil
		}
	}
}

// join joins the tailnet. If this machine is not logged in, it shows where to
// log in and waits for that.
func (c *tailnetClient) join(ctx context.Context, authKey string) error {
	conn, _, err := c.call(ctx, tailnetRequest{Op: "join", AuthKey: authKey})
	if err != nil {
		return err
	}
	return conn.Close()
}

// online reports whether the node with the given name is online.
func (c *tailnetClient) online(ctx context.Context, name string) (bool, error) {
	conn, reply, err := c.call(ctx, tailnetRequest{Op: "online", Name: name})
	if err != nil {
		return false, err
	}
	return reply.Online, conn.Close()
}

// dial connects to the ssh server of a session's agent. It waits at most the
// given time for the agent to be online and to accept the connection.
func (c *tailnetClient) dial(ctx context.Context, name string, wait time.Duration) (net.Conn, error) {
	conn, _, err := c.call(ctx, tailnetRequest{Op: "dial", Name: name, Wait: wait})
	if err != nil {
		return nil, err
	}
	return conn, nil
}

func stopTailnet() error {
	conn, err := net.Dial("unix", files().tailnetSocket())
	if err != nil {
		fmt.Println("'alps tailnet' is not running")
		return nil
	}
	sc := &tailnetConn{Conn: conn, in: bufio.NewReader(conn)}
	defer sc.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := sc.exchange(ctx, tailnetRequest{Op: "stop"}); err != nil {
		return err
	}
	fmt.Println("'alps tailnet' stopped")
	return nil
}
