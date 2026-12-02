// Package firecrest is a client for FirecREST, the HTTP API of CSCS to the
// clusters: files, and Slurm jobs. It has the calls that alps needs.
//
// See https://eth-cscs.github.io/firecrest-v2/openapi. Version 2.6.3 was
// deployed when this was written.
package firecrest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
)

// Config is how to reach one cluster.
type Config struct {
	BaseURL  string // of the API
	TokenURL string // of the identity provider
	System   string // name of the cluster

	// The keys of an application of the CSCS Developer Portal.
	ClientID     string
	ClientSecret string
	KeySource    string // where the keys come from, for messages
}

// Client sends requests for one cluster. Its methods can be used at the same
// time.
type Client struct {
	config Config
	policy Policy
	http   *http.Client
	login  *login
}

// New returns a client that returns every failure at once: see With.
func New(c Config) *Client {
	// The access token is sent with every request, so never follow a redirect
	// with it. The same goes for the keys.
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Client{config: c, http: client, login: &login{
		client: client,
		conf: clientcredentials.Config{
			ClientID:     c.ClientID,
			ClientSecret: c.ClientSecret,
			TokenURL:     c.TokenURL,
			AuthStyle:    oauth2.AuthStyleInHeader,
		},
	}}
}

// With returns a client that handles failures as the policy describes. The two
// share the access token.
func (c *Client) With(p Policy) *Client {
	other := *c
	other.policy = p
	return &other
}

// login gets access tokens for the keys. A token is valid for 5 minutes.
type login struct {
	client *http.Client
	conf   clientcredentials.Config

	mu    sync.Mutex
	token *oauth2.Token
}

const loginTimeout = 30 * time.Second

func (l *login) accessToken(ctx context.Context) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.token.Valid() {
		return l.token.AccessToken, nil
	}
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	token, err := l.conf.Token(context.WithValue(ctx, oauth2.HTTPClient, l.client))
	if err != nil {
		return "", err
	}
	l.token = token
	return token.AccessToken, nil
}

// request is one call of the API.
type request struct {
	method string
	path   string // below the base URL
	query  url.Values
	body   any // sent as JSON, if not nil

	// A file to send instead of a JSON body.
	fileName string
	file     []byte

	// once is set if the request must not be repeated when it may have taken
	// effect.
	once bool
}

// content is the encoded body of a request.
type content struct {
	data     []byte
	mimeType string
	timeout  time.Duration // for the request
}

func (r request) encode() (content, error) {
	switch {
	case r.fileName != "":
		var b bytes.Buffer
		w := multipart.NewWriter(&b)
		part, err := w.CreateFormFile("file", r.fileName)
		if err != nil {
			return content{}, err
		}
		part.Write(r.file) // writing to a buffer does not fail
		w.Close()
		return content{b.Bytes(), w.FormDataContentType(), 5 * time.Minute}, nil // for a slow connection
	case r.body != nil:
		data, err := json.Marshal(r.body)
		return content{data, "application/json", time.Minute}, err
	}
	return content{timeout: time.Minute}, nil
}

// do sends a request, repeats it as the policy says, and decodes the JSON
// response into out, if not nil. A failure is an *Error, unless ctx ended.
func (c *Client) do(ctx context.Context, r request, out any) error {
	body, err := r.encode()
	if err != nil {
		return err
	}
	n := retries{}
	for {
		failure := c.send(ctx, r, body, out)
		if failure == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		failure.System = c.config.System
		retry, ok := c.policy.next(n, failure, r.once)
		if !ok {
			return failure
		}
		if c.policy.Notify != nil {
			c.policy.Notify(retry)
		}
		if !sleep(ctx, retry.Wait) {
			if errors.Is(ctx.Err(), context.Canceled) {
				return ctx.Err()
			}
			return failure // says more than that the time is over
		}
	}
}

// send sends a request once.
func (c *Client) send(ctx context.Context, r request, body content, out any) *Error {
	token, err := c.login.accessToken(ctx)
	if err != nil {
		return c.loginError(err)
	}
	ctx, cancel := context.WithTimeout(ctx, body.timeout)
	defer cancel()
	target := c.config.BaseURL + r.path
	if len(r.query) > 0 {
		target += "?" + r.query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, r.method, target, bytes.NewReader(body.data))
	if err != nil {
		return &Error{Kind: Rejected, Message: err.Error(), NoEffect: true}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	if body.mimeType != "" {
		req.Header.Set("Content-Type", body.mimeType)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return transportError(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return transportError(err)
	}
	if resp.StatusCode/100 != 2 {
		return c.statusError(resp, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return &Error{Kind: Unavailable, Message: fmt.Sprintf("%s %s: unexpected response: %v", r.method, r.path, err)}
		}
	}
	return nil
}

// loginError makes an error from a failure to get an access token. The request
// itself was not sent.
func (c *Client) loginError(err error) *Error {
	var refused *oauth2.RetrieveError
	if !errors.As(err, &refused) {
		return &Error{Kind: LoginUnavailable, NoEffect: true, Message: "no access token: " + err.Error()}
	}
	status := refused.Response.StatusCode
	reason := refused.ErrorDescription
	if reason == "" {
		reason = refused.Response.Status
	}
	if status >= 500 || status == http.StatusTooManyRequests {
		return &Error{Kind: LoginUnavailable, NoEffect: true, RetryAfter: retryAfter(refused.Response.Header),
			Message: "no access token, because the login server does not work: " + reason}
	}
	return &Error{Kind: Rejected, NoEffect: true,
		Message: fmt.Sprintf("no access token for the API keys in %s: %s", c.config.KeySource, reason)}
}

// notSubscribed is the code with which the gateway refuses the requests of an
// application that is not subscribed to the API.
const notSubscribed = "900908"

// statusError makes an error from an error response. FirecREST and the
// gateway in front of it both send a message, in slightly different forms.
func (c *Client) statusError(resp *http.Response, data []byte) *Error {
	var answer struct {
		Code    any    `json:"code"`
		Message string `json:"message"`
	}
	json.Unmarshal(data, &answer) // without a message, the status has to do
	message := strings.TrimSpace(answer.Message)
	if message == "" {
		message = http.StatusText(resp.StatusCode)
	}
	e := &Error{Status: resp.StatusCode, Kind: statusKind(resp.StatusCode, message), RetryAfter: retryAfter(resp.Header)}
	// Refused before anything was done.
	e.NoEffect = e.Kind == Rejected || e.Kind == Throttled || e.Kind == Unhealthy
	switch {
	case fmt.Sprint(answer.Code) == notSubscribed:
		message = fmt.Sprintf("the application of the API keys in %s is not subscribed to %s; subscribe it at https://developer.cscs.ch", c.config.KeySource, c.config.BaseURL)
	case e.Status == http.StatusUnauthorized:
		message = fmt.Sprintf("the API keys in %s were not accepted: %s", c.config.KeySource, message)
	case e.Kind == Throttled:
		message = "too many requests for the limit of the application of the API keys: " + message
	}
	e.Message = message
	return e
}
