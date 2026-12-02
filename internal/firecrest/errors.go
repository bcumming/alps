package firecrest

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Kind is the kind of a failure: what went wrong, and so what can be done
// about it.
type Kind int

const (
	// Rejected is an answer that will be the same the next time: the request
	// is wrong, or not allowed, or what it asks for does not exist.
	Rejected Kind = iota

	// Throttled is a request over the limit of requests per minute. The
	// answer says how long to wait.
	Throttled

	// Unhealthy is a request that was refused because FirecREST's last check
	// of the cluster failed. It checks every two minutes, and refuses all
	// requests until a check succeeds.
	Unhealthy

	// SSHFailed is a failure of the ssh connection from FirecREST to the
	// cluster, over which it runs all commands.
	SSHFailed

	// TimedOut is a request that took too long, in FirecREST, on the cluster
	// (most commands may take 5 seconds) or on the way.
	TimedOut

	// CommandFailed is a command on the cluster that failed, or an error in
	// FirecREST itself.
	CommandFailed

	// Unavailable is an answer from a server in front of FirecREST that did
	// not get one, or an answer that makes no sense.
	Unavailable

	// Unreachable is a request without an answer: there is no network, or the
	// connection was lost.
	Unreachable

	// LoginUnavailable is a failure to get an access token that is not the
	// fault of the keys.
	LoginUnavailable
)

// Error is a request that failed.
type Error struct {
	Kind    Kind
	System  string // name of the cluster
	Message string
	Status  int // of the HTTP response, or 0 if there was none

	// NoEffect is set if the request certainly did nothing. Without it, the
	// request may have done what it was for, in spite of the error.
	NoEffect bool

	// RetryAfter is how long the server asked to wait, or 0.
	RetryAfter time.Duration
}

func (e *Error) Error() string {
	if e.Status == 0 {
		return fmt.Sprintf("FirecREST on %s: %s", e.System, e.Message)
	}
	return fmt.Sprintf("FirecREST on %s: %s (HTTP %d)", e.System, e.Message, e.Status)
}

// KindOf returns the kind of the failure that err is or wraps. It is false if
// err is not from a request.
func KindOf(err error) (Kind, bool) {
	var e *Error
	if !errors.As(err, &e) {
		return 0, false
	}
	return e.Kind, true
}

// IsNotFound reports whether a request failed because the file or job does not
// exist.
func IsNotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

// statusKind returns the kind of an error response. See EXCEPTION_STATUS_CODES
// in the source of FirecREST for the codes it uses.
func statusKind(status int, message string) Kind {
	switch {
	case status == http.StatusTooManyRequests:
		return Throttled
	case status == http.StatusServiceUnavailable && strings.Contains(message, "unhealthy"):
		return Unhealthy
	case status == http.StatusFailedDependency:
		return SSHFailed
	case status == http.StatusGatewayTimeout || status == http.StatusRequestTimeout:
		return TimedOut
	case status == http.StatusInternalServerError:
		return CommandFailed
	case status >= 500 && status != http.StatusNotImplemented:
		return Unavailable
	}
	return Rejected
}

// transportError makes an error from a request that got no answer.
func transportError(err error) *Error {
	e := &Error{Kind: Unreachable, Message: err.Error()}
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		e.Kind = TimedOut
	}
	// Without a connection, nothing was sent.
	var op *net.OpError
	var dns *net.DNSError
	e.NoEffect = errors.As(err, &dns) || errors.As(err, &op) && op.Op == "dial"
	return e
}

// retryAfter returns how long a response asks to wait, or 0. The gateway sends
// the time at which the next minute starts.
func retryAfter(h http.Header) time.Duration {
	value := h.Get("Retry-After")
	var wait time.Duration
	if s, err := strconv.Atoi(value); err == nil {
		wait = time.Duration(s) * time.Second
	} else if at, err := http.ParseTime(value); err == nil {
		// Compare with the server's clock, which can differ from ours.
		now, err := http.ParseTime(h.Get("Date"))
		if err != nil {
			now = time.Now()
		}
		wait = at.Sub(now) + time.Second
	}
	return min(max(wait, 0), 70*time.Second)
}
