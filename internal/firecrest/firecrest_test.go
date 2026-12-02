package firecrest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// server answers requests for tokens, and the others as the test says.
type server struct {
	*httptest.Server
	mu       sync.Mutex
	answer   func(w http.ResponseWriter, n int) // to request n, counted from 1
	login    func(w http.ResponseWriter, n int) bool
	expires  int
	tokens   int
	requests int
}

func newServer(t *testing.T) *server {
	s := &server{expires: 300}
	s.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if r.URL.Path != "/token" {
			s.requests++
			if got, want := r.Header.Get("Authorization"), fmt.Sprintf("Bearer token%d", s.tokens); got != want {
				t.Errorf("Authorization is %q, want %q", got, want)
			}
			s.answer(w, s.requests)
			return
		}
		s.tokens++
		if s.login != nil && !s.login(w, s.tokens) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, secret, _ := r.BasicAuth(); secret != "secret" {
			w.WriteHeader(401)
			io.WriteString(w, `{"error":"invalid_client","error_description":"Invalid client credentials"}`)
			return
		}
		fmt.Fprintf(w, `{"access_token":"token%d","token_type":"Bearer","expires_in":%d}`, s.tokens, s.expires)
	}))
	// net/http itself repeats a GET if a connection that it uses again is lost.
	s.Config.SetKeepAlivesEnabled(false)
	s.Start()
	t.Cleanup(s.Close)
	return s
}

// sent returns the number of requests since the last call, without those for
// tokens.
func (s *server) sent() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.requests
	s.requests = 0
	return n
}

func (s *server) client(secret string) *Client {
	return New(Config{BaseURL: s.URL, TokenURL: s.URL + "/token", System: "daint", ClientID: "id", ClientSecret: secret, KeySource: "the-key-file"})
}

func fail(status int, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) { w.WriteHeader(status); io.WriteString(w, body) }
}

func hangUp(w http.ResponseWriter) {
	conn, _, _ := w.(http.Hijacker).Hijack()
	conn.Close()
}

// TestKinds checks how each failure is classified, that a policy repeats the
// request for that kind and no other, and that a request that must not be done
// twice is repeated only if it had no effect.
func TestKinds(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name     string
		fail     func(http.ResponseWriter)
		kind     Kind
		noEffect bool
		message  string
	}{
		{"throttled", fail(429, `{"message":"Message throttled out"}`), Throttled, true, "too many requests"},
		{"unhealthy", fail(503, `{"message":"The ssh service for the requested system (daint) is unhealthy."}`), Unhealthy, true, "is unhealthy. (HTTP 503)"},
		{"ssh", fail(424, `{"message":"Unable to establish SSH connection."}`), SSHFailed, false, "Unable to establish SSH"},
		{"command time", fail(504, `{"message":"Command execution timeout limit exceeded."}`), TimedOut, false, "timeout limit"},
		{"command", fail(500, `{"message":"Remote process failed"}`), CommandFailed, false, "Remote process failed"},
		{"gateway", fail(502, `not json`), Unavailable, false, "Bad Gateway"},
		{"other 503", fail(503, ``), Unavailable, false, "Service Unavailable"},
		{"no JSON", fail(200, `<html>`), Unavailable, false, "unexpected response"},
		{"connection lost", hangUp, Unreachable, false, "EOF"},
		{"not subscribed", fail(403, `{"code":"900908","message":"Resource forbidden "}`), Rejected, true, "not subscribed"},
		{"token refused", fail(401, `{"message":"Invalid token"}`), Rejected, true, "keys in the-key-file were not accepted"},
		{"redirect", fail(302, ``), Rejected, true, "Found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newServer(t)
			s.answer = func(w http.ResponseWriter, n int) {
				if n <= 2 {
					tc.fail(w)
					return
				}
				io.WriteString(w, `{"jobId":"1"}`)
			}
			c := s.client("secret")
			_, err := c.Checksum(ctx, "/x")
			var e *Error
			if !errors.As(err, &e) || e.Kind != tc.kind || e.NoEffect != tc.noEffect || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("got %#v", err)
			}
			if n := s.sent(); n != 1 {
				t.Errorf("%d requests without a policy", n)
			}

			// A policy for this kind of failure, and none for the others.
			var told []Retry
			p := Policy{Notify: func(r Retry) { told = append(told, r) }}.With(tc.kind, Rule{Retries: 3, Pause: time.Millisecond})
			_, err = c.With(p).Checksum(ctx, "/x")
			if n := s.sent(); err != nil || n != 3 {
				t.Errorf("with a policy: %v after %d requests", err, n)
			}
			if len(told) != 2 || told[0].Count != 1 || told[1].Count != 2 || told[0].Total != 7*time.Millisecond {
				t.Errorf("notified of %+v", told)
			}
			_, err = c.With(p.With(tc.kind, Rule{Retries: 1})).Checksum(ctx, "/x")
			if n := s.sent(); err == nil || n != 2 {
				t.Errorf("with one repetition: %v after %d requests", err, n)
			}

			c.With(p).SubmitJob(ctx, JobDescription{})
			if n, want := s.sent(), map[bool]int{true: 3, false: 1}[tc.noEffect]; n != want {
				t.Errorf("a submission was sent %d times, want %d", n, want)
			}
		})
	}
}

// TestCountedSeparately checks that failures of one kind do not use up the
// repetitions for another.
func TestCountedSeparately(t *testing.T) {
	s := newServer(t)
	s.answer = func(w http.ResponseWriter, n int) {
		if n <= 6 {
			w.WriteHeader([]int{502, 424}[n%2])
		}
		io.WriteString(w, `{}`)
	}
	p := Policy{}.With(SSHFailed, Rule{Retries: 3}).With(Unavailable, Rule{Retries: 3})
	if _, err := s.client("secret").With(p).Checksum(context.Background(), "/x"); err != nil {
		t.Error(err)
	}
}

func TestUnreachable(t *testing.T) {
	s := newServer(t)
	s.answer = func(w http.ResponseWriter, _ int) { io.WriteString(w, `{}`) }
	c := s.client("secret")
	if err := c.Mkdir(context.Background(), "/x"); err != nil { // get a token
		t.Fatal(err)
	}
	s.Close()
	err := c.Mkdir(context.Background(), "/x")
	var e *Error
	if !errors.As(err, &e) || e.Kind != Unreachable || !e.NoEffect {
		t.Errorf("no server: %#v", err)
	}
}

func TestLogin(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	s.answer = func(w http.ResponseWriter, _ int) { io.WriteString(w, `{}`) }

	// Tokens are used again, and replaced when they expire.
	c := s.client("secret")
	for range 3 {
		if err := c.With(Policy{}).Mkdir(ctx, "/x"); err != nil {
			t.Fatal(err)
		}
	}
	if s.tokens != 1 {
		t.Errorf("%d tokens for 3 requests", s.tokens)
	}
	s.expires = 1
	c = s.client("secret")
	for range 3 {
		if err := c.Mkdir(ctx, "/x"); err != nil {
			t.Fatal(err)
		}
	}
	if s.tokens != 4 {
		t.Errorf("%d tokens, want one for each request", s.tokens-1)
	}

	// Wrong keys: the message names their source and not the secret.
	err := s.client("wrong-secret").Mkdir(ctx, "/x")
	if kind, _ := KindOf(err); kind != Rejected || !strings.Contains(err.Error(), "the-key-file: Invalid client") || strings.Contains(err.Error(), "wrong-secret") {
		t.Errorf("wrong keys: %v", err)
	}

	// A login server that does not work is not the fault of the keys, and even
	// a submission can be repeated.
	s.tokens = 0
	s.login = func(w http.ResponseWriter, n int) bool {
		if n <= 2 {
			w.WriteHeader(503)
		}
		return n > 2
	}
	c = s.client("secret")
	_, err = c.SubmitJob(ctx, JobDescription{})
	if kind, _ := KindOf(err); kind != LoginUnavailable || strings.Contains(err.Error(), "the-key-file") {
		t.Errorf("login server down: %v", err)
	}
	if _, err = c.With(Policy{}.With(LoginUnavailable, Rule{Retries: 2})).SubmitJob(ctx, JobDescription{}); err != nil {
		t.Errorf("login server back: %v", err)
	}
}

func TestDeadline(t *testing.T) {
	s := newServer(t)
	s.answer = func(w http.ResponseWriter, _ int) { fail(429, "{}")(w) }
	c := s.client("secret").With(Policy{}.With(Throttled, Rule{Retries: 9, Pause: time.Hour}))

	// A request that cannot wait that long fails at once, with the reason.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	err := c.Mkdir(ctx, "/x")
	if kind, _ := KindOf(err); kind != Throttled || time.Since(start) > 5*time.Second {
		t.Errorf("with a deadline: %v after %v", err, time.Since(start))
	}

	ctx, cancel = context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	if err := c.Mkdir(ctx, "/x"); !errors.Is(err, context.Canceled) {
		t.Errorf("interrupted: %v", err)
	}
}

func TestRule(t *testing.T) {
	r := Rule{Retries: 5, Pause: 4 * time.Second, Max: 30 * time.Second}
	var got []time.Duration
	for i := 1; i <= 5; i++ {
		got = append(got, r.pause(i)/time.Second)
	}
	if fmt.Sprint(got) != fmt.Sprint([]time.Duration{4, 8, 16, 30, 30}) || r.total() != 88*time.Second {
		t.Errorf("pauses %v, total %v", got, r.total())
	}
	// The server's wish counts, if it is longer.
	retry, ok := Policy{On: map[Kind]Rule{Throttled: r}}.next(retries{}, &Error{Kind: Throttled, RetryAfter: time.Minute}, false)
	if !ok || retry.Wait != time.Minute {
		t.Errorf("Retry-After: %+v %v", retry, ok)
	}
}

func TestRetryAfter(t *testing.T) {
	for _, tc := range []struct {
		retryAfter, date string
		want             time.Duration
	}{
		{"", "", 0},
		{"7", "", 7 * time.Second},
		{"Wed, 02 Dec 2026 06:44:00 GMT", "Wed, 02 Dec 2026 06:43:19 GMT", 42 * time.Second},
		{"Wed, 02 Dec 2026 06:44:00 GMT", "Wed, 02 Dec 2026 06:45:00 GMT", 0},
		{"86400", "", 70 * time.Second},
	} {
		h := http.Header{}
		h.Set("Retry-After", tc.retryAfter)
		h.Set("Date", tc.date)
		if got := retryAfter(h); got != tc.want {
			t.Errorf("retryAfter(%q at %q) = %v, want %v", tc.retryAfter, tc.date, got, tc.want)
		}
	}
}
