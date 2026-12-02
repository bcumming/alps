package main

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"runtime/debug"
	"sync"
	"syscall"
	"time"
)

// This machine has one identity on the tailnet, and only one process can use
// it at a time: with two, the traffic for both goes to one of them. So all
// commands share one background process, 'alps tailnet', which holds the
// tailnet node. The first command that needs it starts it, and it exits when
// it has not been used for a while.
// See tailnetRequest for how they talk to it.

// tailnetIdle is how long the process stays when nothing uses it.
const tailnetIdle = 10 * time.Minute

// joinLimit is how long a request waits until this machine has joined the
// tailnet, if it does not say. It does not include the time for a login.
const joinLimit = time.Minute

// tailnetNode is this machine's node on the tailnet.
type tailnetNode interface {
	// online reports whether the node with the given name is online.
	online(ctx context.Context, name string) (bool, error)
	// dial waits for the node to be online and connects to its session port.
	dial(ctx context.Context, name string) (net.Conn, error)
	Close() error
}

type tailnetServer struct {
	// join joins the tailnet. It calls login with a URL if the user must log
	// in there.
	join func(ctx context.Context, authKey string, login func(url string)) (tailnetNode, error)
	idle time.Duration

	ctx    context.Context // ends when the process must stop
	cancel context.CancelFunc
	ln     net.Listener

	mu      sync.Mutex
	active  int         // connections
	timer   *time.Timer // runs while active is 0
	closing bool        // set when the timer has run out
	joined  *joinAttempt
}

// joinAttempt is an attempt to join the tailnet, shared by the requests that
// need it. The fields are protected by the server's mutex.
type joinAttempt struct {
	url     string
	changed chan struct{} // closed, and replaced, when url changes
	done    chan struct{} // closed when node or err is set
	node    tailnetNode
	err     error
}

// serve answers requests until nothing has used the server for a while, or
// ctx ends, or a request tells it to stop.
func (s *tailnetServer) serve(ctx context.Context, ln net.Listener) {
	s.ctx, s.cancel = context.WithCancel(ctx)
	defer s.cancel()
	s.ln = ln
	defer ln.Close()
	defer context.AfterFunc(s.ctx, func() { ln.Close() })()
	s.timer = time.AfterFunc(s.idle, s.stopIfIdle)
	defer s.timer.Stop()

	var handlers sync.WaitGroup
	for {
		conn, err := ln.Accept()
		if err != nil {
			break
		}
		s.mu.Lock()
		if s.closing {
			// Without an answer: the command starts a new process.
			s.mu.Unlock()
			conn.Close()
			continue
		}
		s.active++
		s.timer.Stop()
		s.mu.Unlock()
		handlers.Go(func() {
			s.handle(conn)
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.active--; s.active == 0 {
				s.timer.Reset(s.idle)
			}
		})
	}
	handlers.Wait()

	s.cancel()
	s.mu.Lock()
	a := s.joined
	s.mu.Unlock()
	if a != nil {
		<-a.done
		if a.node != nil {
			a.node.Close()
		}
	}
}

func (s *tailnetServer) stopIfIdle() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == 0 {
		s.closing = true
		s.ln.Close()
	}
}

// node returns the tailnet node, and joins the tailnet first if needed. It
// waits for that at most the given time, unless the user has to log in. The
// attempt goes on for later requests.
func (s *tailnetServer) node(ctx context.Context, authKey string, limit time.Duration, login func(url string)) (tailnetNode, error) {
	s.mu.Lock()
	a := s.joined
	if a == nil {
		a = &joinAttempt{changed: make(chan struct{}), done: make(chan struct{})}
		s.joined = a
		go func() {
			node, err := s.join(s.ctx, authKey, func(url string) {
				s.mu.Lock()
				defer s.mu.Unlock()
				a.url = url
				close(a.changed)
				a.changed = make(chan struct{})
			})
			s.mu.Lock()
			defer s.mu.Unlock()
			if a.node, a.err = node, err; err != nil {
				s.joined = nil // the next request tries again
			}
			close(a.done)
		}()
	}
	s.mu.Unlock()

	tooLong := time.After(limit)
	shown := ""
	for {
		s.mu.Lock()
		url, changed := a.url, a.changed
		s.mu.Unlock()
		select {
		case <-a.done:
			return a.node, a.err
		default:
		}
		if url != shown {
			login(url)
			shown = url
		}
		select {
		case <-a.done:
		case <-changed:
		case <-tooLong:
			if shown == "" {
				return nil, fmt.Errorf("this machine did not connect to the tailnet within %v: check its network", limit)
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (s *tailnetServer) handle(conn net.Conn) {
	defer conn.Close()
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	// The stop request is answered after the server's context has ended, so
	// this must not close that connection at once.
	defer context.AfterFunc(s.ctx, func() { time.AfterFunc(time.Second, func() { conn.Close() }) })()

	out := json.NewEncoder(conn)
	in := bufio.NewReader(conn)
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	line, err := in.ReadBytes('\n')
	if err != nil {
		return
	}
	conn.SetReadDeadline(time.Time{})
	var req tailnetRequest
	if err := json.Unmarshal(line, &req); err != nil {
		out.Encode(tailnetReply{Error: "invalid request: " + err.Error()})
		return
	}
	if req.Op == "stop" {
		s.cancel()
		out.Encode(tailnetReply{Done: true})
		return
	}

	// The command sends nothing more until it has the answer. If it goes away
	// before that, give up.
	watching := make(chan struct{})
	go func() {
		defer close(watching)
		if _, err := in.Peek(1); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			cancel()
		}
	}()

	node, err := s.node(ctx, req.AuthKey, cmp.Or(req.Wait, joinLimit), func(url string) { out.Encode(tailnetReply{Login: url}) })
	if err != nil {
		out.Encode(tailnetReply{Error: err.Error()})
		return
	}
	switch req.Op {
	case "join":
		out.Encode(tailnetReply{Done: true})
	case "online":
		online, err := node.online(ctx, req.Name)
		if err != nil {
			out.Encode(tailnetReply{Error: err.Error()})
			return
		}
		out.Encode(tailnetReply{Done: true, Online: online})
	case "dial":
		dialCtx, stop := context.WithTimeout(ctx, req.Wait)
		peer, err := node.dial(dialCtx, req.Name)
		stop()
		if err != nil {
			out.Encode(tailnetReply{Error: err.Error()})
			return
		}
		defer peer.Close()
		// Stop watching, so that the data can be read here.
		conn.SetReadDeadline(time.Now())
		<-watching
		conn.SetReadDeadline(time.Time{})
		if ctx.Err() != nil || out.Encode(tailnetReply{Done: true}) != nil {
			return
		}
		splice(ctx, peer, peer, conn, in)
	default:
		out.Encode(tailnetReply{Error: fmt.Sprintf("unknown request %q", req.Op)})
	}
}

// splice copies in both directions until either side closes or ctx ends.
func splice(ctx context.Context, aw io.Writer, ar io.Reader, bw io.Writer, br io.Reader) {
	done := make(chan struct{}, 2)
	go func() { io.Copy(aw, br); done <- struct{}{} }()
	go func() { io.Copy(bw, ar); done <- struct{}{} }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func cmdTailnet(args []string) error {
	fs := newFlags("tailnet", fmt.Sprintf(`usage: alps tailnet [flags]

connects this machine to the tailnet for all other alps commands. they start it
in the background when they need it, and it exits when it is not used for %v.
run it yourself with --verbose to look for a problem.
`, tailnetIdle))
	verbose := fs.BoolP("verbose", "v", false, "print the tailnet backend's log")
	stop := fs.Bool("stop", false, "stop the running process; this closes all connections to sessions")
	background := fs.Bool("background", false, "write to "+files().tailnetLog()+" (used by alps itself)")
	if err := fs.parse(args); err != nil {
		return err
	}
	if *stop {
		return stopTailnet()
	}

	if err := os.MkdirAll(files().state(), 0o700); err != nil {
		return err
	}
	// The lock is held until the process ends, and so until the tailnet node
	// is closed.
	lock, err := os.OpenFile(files().tailnetLock(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("'alps tailnet' is running already; end it with 'alps tailnet --stop'")
	}
	if *background {
		f, err := os.OpenFile(files().tailnetLog(), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		log.SetOutput(f)
		debug.SetCrashOutput(f, debug.CrashOptions{})
	}
	err = serveTailnet(*verbose)
	if err != nil {
		log.Print(err)
	}
	return err
}

func serveTailnet(verbose bool) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	// With the lock held, a socket that exists was left by a process that was
	// killed.
	path := files().tailnetSocket()
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return err
	}
	log.Printf("started, process %d", os.Getpid())
	s := &tailnetServer{
		idle: tailnetIdle,
		join: func(ctx context.Context, authKey string, login func(string)) (tailnetNode, error) {
			machine, _ := os.Hostname()
			ts, err := joinTailnet(ctx, tailnetOptions{
				hostname: "alps-client-" + machine,
				dir:      files().tailnetLogin(),
				authKey:  authKey,
				verbose:  verbose,
				login:    login,
			})
			if err != nil {
				log.Print(err)
				return nil, err
			}
			log.Print("joined the tailnet")
			return tsnetNode{ts}, nil
		},
	}
	s.serve(ctx, ln)
	log.Print("stopped")
	return nil
}
