package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeNode is a tailnet on which the node "up" is online. It greets, and then
// returns what it gets.
type fakeNode struct{ closed atomic.Bool }

func (n *fakeNode) online(_ context.Context, name string) (bool, error) { return name == "up", nil }
func (n *fakeNode) Close() error                                        { n.closed.Store(true); return nil }
func (n *fakeNode) dial(ctx context.Context, name string) (net.Conn, error) {
	if name != "up" {
		<-ctx.Done()
		return nil, fmt.Errorf("no node named %q", name)
	}
	ours, theirs := net.Pipe()
	go func() {
		defer theirs.Close()
		io.WriteString(theirs, "hello\n")
		io.Copy(theirs, theirs)
	}()
	return ours, nil
}

type tailnetTest struct {
	client *tailnetClient
	server *tailnetServer
	starts atomic.Int32
	joins  atomic.Int32
	nodes  chan *fakeNode
	done   chan struct{} // closed when the last process has ended
}

// newTailnetTest returns a client that starts a server in this process instead
// of 'alps tailnet'. join runs before the server has joined.
func newTailnetTest(t *testing.T, idle time.Duration, join func(ctx context.Context, login func(string)) error) *tailnetTest {
	t.Helper()
	// Not t.TempDir: the path of a socket must be short.
	dir, err := os.MkdirTemp("/tmp", "alps")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	ctx, cancel := context.WithCancel(context.Background())
	st := &tailnetTest{nodes: make(chan *fakeNode, 10)}
	st.client = &tailnetClient{socket: filepath.Join(dir, "s"), start: func() error {
		ln, err := net.Listen("unix", st.client.socket)
		if err != nil {
			return err
		}
		st.starts.Add(1)
		st.server = &tailnetServer{idle: idle, join: func(ctx context.Context, _ string, login func(string)) (tailnetNode, error) {
			st.joins.Add(1)
			if join != nil {
				if err := join(ctx, login); err != nil {
					return nil, err
				}
			}
			n := &fakeNode{}
			st.nodes <- n
			return n, nil
		}}
		st.done = make(chan struct{})
		go func(done chan struct{}) { st.server.serve(ctx, ln); close(done) }(st.done)
		return nil
	}}
	t.Cleanup(func() {
		cancel()
		if st.done != nil {
			<-st.done
		}
	})
	return st
}

func (st *tailnetTest) waitEnd(t *testing.T) {
	t.Helper()
	select {
	case <-st.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the process did not end")
	}
}

// echo sends text through a connection and checks that it comes back.
func echo(conn net.Conn, text string) error {
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(conn, text); err != nil {
		return err
	}
	got := make([]byte, len(text))
	if _, err := io.ReadFull(conn, got); err != nil {
		return err
	}
	if string(got) != text {
		return fmt.Errorf("got %q, want %q", got, text)
	}
	return nil
}

func TestTailnetConnections(t *testing.T) {
	st := newTailnetTest(t, time.Minute, nil)
	ctx := context.Background()
	for name, want := range map[string]bool{"up": true, "down": false} {
		if online, err := st.client.online(ctx, name); err != nil || online != want {
			t.Errorf("online(%s) = %v, %v", name, online, err)
		}
	}
	if _, err := st.client.dial(ctx, "down", 50*time.Millisecond); err == nil || !strings.Contains(err.Error(), "no node") {
		t.Errorf("dial(down) = %v", err)
	}

	// Many connections work at the same time, through one node.
	var wg sync.WaitGroup
	var open []net.Conn
	for range 5 {
		conn, err := st.client.dial(ctx, "up", time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		open = append(open, conn)
	}
	for i, conn := range open {
		wg.Go(func() {
			// The greeting can arrive together with the answer.
			greeting := make([]byte, 6)
			conn.SetDeadline(time.Now().Add(5 * time.Second))
			if _, err := io.ReadFull(conn, greeting); err != nil || string(greeting) != "hello\n" {
				t.Errorf("connection %d: greeting %q, %v", i, greeting, err)
			}
			for j := range 20 {
				if err := echo(conn, strings.Repeat(fmt.Sprintf("%d-%d ", i, j), 1000)); err != nil {
					t.Errorf("connection %d: %v", i, err)
					return
				}
			}
		})
	}
	wg.Wait()
	if st.starts.Load() != 1 || st.joins.Load() != 1 {
		t.Errorf("%d processes and %d joins, want 1 and 1", st.starts.Load(), st.joins.Load())
	}
}

func TestTailnetIdle(t *testing.T) {
	st := newTailnetTest(t, 100*time.Millisecond, nil)
	ctx := context.Background()
	conn, err := st.client.dial(ctx, "up", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	// An open connection keeps the process, also when it is quiet.
	time.Sleep(400 * time.Millisecond)
	if err := echo(conn, ""); err != nil {
		t.Error(err)
	}
	select {
	case <-st.done:
		t.Fatal("the process ended with an open connection")
	default:
	}
	conn.Close()
	st.waitEnd(t)
	if n := <-st.nodes; !n.closed.Load() {
		t.Error("the node was not closed")
	}
	// The next request starts a new one.
	if online, err := st.client.online(ctx, "up"); err != nil || !online || st.starts.Load() != 2 {
		t.Errorf("after the end: online=%v err=%v, %d processes", online, err, st.starts.Load())
	}
}

func TestTailnetLogin(t *testing.T) {
	loggedIn := make(chan struct{})
	st := newTailnetTest(t, 200*time.Millisecond, func(ctx context.Context, login func(string)) error {
		login("https://login.example/1")
		select {
		case <-loggedIn:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	// Ctrl-C while it waits for the login ends the request, and not the login.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := st.client.join(ctx, ""); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("interrupted join: %v", err)
	}
	result := make(chan error)
	for range 2 {
		go func() { result <- st.client.join(context.Background(), "") }()
	}
	time.Sleep(50 * time.Millisecond)
	close(loggedIn)
	for range 2 {
		if err := <-result; err != nil {
			t.Error(err)
		}
	}
	if st.joins.Load() != 1 {
		t.Errorf("%d joins, want 1", st.joins.Load())
	}
	st.waitEnd(t)
}

// TestTailnetLoginAbandoned checks that the process does not wait forever for a
// login that nobody wants any more.
func TestTailnetLoginAbandoned(t *testing.T) {
	st := newTailnetTest(t, 100*time.Millisecond, func(ctx context.Context, login func(string)) error {
		login("https://login.example/1")
		<-ctx.Done()
		return ctx.Err()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	st.client.join(ctx, "")
	st.waitEnd(t)
}

// TestTailnetJoinLimit checks that a request does not wait forever for a machine
// that cannot join, but does wait for the user to log in.
func TestTailnetJoinLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const limit = 50 * time.Millisecond

	network := make(chan struct{})
	st := newTailnetTest(t, time.Minute, func(context.Context, func(string)) error { <-network; return nil })
	if _, err := st.client.dial(ctx, "up", limit); err == nil || !strings.Contains(err.Error(), "check its network") {
		t.Errorf("dial without a network: %v", err)
	}
	// The attempt goes on, and the next request uses it.
	close(network)
	if conn, err := st.client.dial(ctx, "up", limit); err != nil || st.joins.Load() != 1 {
		t.Errorf("dial with a network: %v after %d joins", err, st.joins.Load())
	} else {
		conn.Close()
	}

	st = newTailnetTest(t, time.Minute, func(_ context.Context, login func(string)) error {
		login("https://login.example/1")
		time.Sleep(4 * limit)
		return nil
	})
	if conn, err := st.client.dial(ctx, "up", limit); err != nil {
		t.Errorf("dial with a login that takes long: %v", err)
	} else {
		conn.Close()
	}
}

func TestTailnetErrors(t *testing.T) {
	fail := true
	st := newTailnetTest(t, time.Minute, func(context.Context, func(string)) error {
		if fail {
			return errors.New("no network")
		}
		return nil
	})
	ctx := context.Background()
	if err := st.client.join(ctx, ""); err == nil || err.Error() != "no network" {
		t.Errorf("join = %v", err)
	}
	fail = false
	if err := st.client.join(ctx, ""); err != nil {
		t.Errorf("join after a failure: %v", err)
	}
	if _, _, err := st.client.call(ctx, tailnetRequest{Op: "nonsense"}); err == nil || !strings.Contains(err.Error(), "unknown request") {
		t.Errorf("unknown request: %v", err)
	}

	// Stop closes the open connections.
	conn, err := st.client.dial(ctx, "up", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.client.call(ctx, tailnetRequest{Op: "stop"}); err != nil {
		t.Errorf("stop: %v", err)
	}
	st.waitEnd(t)
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.Copy(io.Discard, conn); err != nil && errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error("the connection is open after stop")
	}
}
