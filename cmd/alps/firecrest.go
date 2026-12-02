package main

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
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
)

// FirecREST is the HTTP API of CSCS to the clusters: files, and Slurm jobs.
// See https://eth-cscs.github.io/firecrest-v2/openapi. Version 2.6.3 was
// deployed when this was written.

const (
	apiBase  = "https://api.cscs.ch"
	tokenURL = "https://auth.cscs.ch/auth/realms/firecrest-clients/protocol/openid-connect/token"
)

// apiKeys are the keys of an application of the CSCS Developer Portal.
type apiKeys struct {
	id, secret string
	source     string // where they come from, for messages
}

var apiKeysNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// apiKeysPath is the key file with the given name. The place and format are
// those of the cscs-api-keys agent skill, so that one file serves every tool.
func apiKeysPath(name string) string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "cscs", "api-keys", name+".env")
}

// loadAPIKeys returns the keys in the environment, or else those in the key
// file with the given name ("" is "default").
func loadAPIKeys(name string) (apiKeys, error) {
	const idVar, secretVar = "CSCS_CLIENT_ID", "CSCS_CLIENT_SECRET"
	k := apiKeys{id: os.Getenv(idVar), secret: os.Getenv(secretVar), source: "the environment"}
	if k.id != "" && k.secret != "" {
		return k, nil
	}
	if name == "" {
		name = "default"
	}
	if !apiKeysNameRE.MatchString(name) {
		return apiKeys{}, fmt.Errorf("invalid name of an API key file: %q", name)
	}
	path := apiKeysPath(name)
	info, err := os.Stat(path)
	if err != nil {
		return apiKeys{}, fmt.Errorf("the CSCS API keys: %w (create keys at https://developer.cscs.ch)", err)
	}
	if mode := info.Mode().Perm(); mode&0o077 != 0 {
		return apiKeys{}, fmt.Errorf("the CSCS API keys: other users have access to %s (mode %o); fix it with 'chmod 600 %s'", path, mode, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return apiKeys{}, fmt.Errorf("the CSCS API keys: %w", err)
	}
	k = apiKeys{source: path}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		switch strings.TrimSpace(strings.TrimPrefix(key, "export ")) {
		case idVar:
			k.id = value
		case secretVar:
			k.secret = value
		}
	}
	if k.id == "" || k.secret == "" {
		return apiKeys{}, fmt.Errorf("the CSCS API keys: %s must set %s and %s", path, idVar, secretVar)
	}
	return k, nil
}

// firecrest is a client for one cluster.
type firecrest struct {
	base   string // URL of the API
	system string // name of the cluster
	keys   apiKeys
	client *http.Client
	pause  time.Duration // before a request is repeated the first time
}

func newFirecrest(base, tokenURL, system string, keys apiKeys) *firecrest {
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	conf := clientcredentials.Config{
		ClientID:     keys.id,
		ClientSecret: keys.secret,
		TokenURL:     tokenURL,
		AuthStyle:    oauth2.AuthStyleInHeader,
	}
	// A token is valid for 5 minutes: the client gets a new one when needed.
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient,
		&http.Client{Timeout: 30 * time.Second, CheckRedirect: noRedirect})
	client := conf.Client(ctx)
	// The token is added to every request, so never follow a redirect with it.
	client.CheckRedirect = noRedirect
	return &firecrest{base: base, system: system, keys: keys, client: client, pause: 2 * time.Second}
}

// apiError is an error status returned by the API.
type apiError struct {
	status  int
	message string
}

func (e *apiError) Error() string { return fmt.Sprintf("%s (HTTP %d)", e.message, e.status) }

// unhealthy reports whether FirecREST refused a request because its last check
// of the cluster failed.
func (e *apiError) unhealthy() bool {
	return e.status == http.StatusServiceUnavailable && strings.Contains(e.message, "unhealthy")
}

func isNotFound(err error) bool {
	var e *apiError
	return errors.As(err, &e) && e.status == http.StatusNotFound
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

	// once is set if the request must not be repeated after a server error,
	// because it may have taken effect.
	once bool
}

// do sends a request and decodes the JSON response into out, if not nil.
func (f *firecrest) do(ctx context.Context, r request, out any) error {
	var body []byte
	contentType := "application/json"
	timeout := time.Minute
	switch {
	case r.fileName != "":
		var b bytes.Buffer
		w := multipart.NewWriter(&b)
		part, err := w.CreateFormFile("file", r.fileName)
		if err != nil {
			return err
		}
		part.Write(r.file)
		w.Close()
		body, contentType = b.Bytes(), w.FormDataContentType()
		timeout = 5 * time.Minute // for a slow connection
	case r.body != nil:
		var err error
		if body, err = json.Marshal(r.body); err != nil {
			return err
		}
	}
	target := f.base + r.path
	if len(r.query) > 0 {
		target += "?" + r.query.Encode()
	}

	const (
		attempts       = 5
		unhealthyTries = 12
	)
	throttled, unhealthy := 0, 0
	for attempt := 1; ; attempt++ {
		data, wait, err := f.send(ctx, r.method, target, contentType, body, timeout)
		if err == nil {
			if out == nil {
				return nil
			}
			if err := json.Unmarshal(data, out); err != nil {
				return fmt.Errorf("FirecREST: %s %s: unexpected response: %w", r.method, r.path, err)
			}
			return nil
		}
		err = fmt.Errorf("FirecREST on %s: %w", f.system, err)
		var e *apiError
		if !errors.As(err, &e) {
			return err
		}
		if e.unhealthy() {
			// FirecREST checks its connection to the cluster every two minutes,
			// and after a failed check refuses all requests until the next. The
			// request had no effect, so it can always be repeated.
			attempt--
			wait = 8 * f.pause
			if unhealthy++; unhealthy == 1 && canWait(ctx, wait) {
				progress("waiting for FirecREST, at most %v: %s", unhealthyTries*wait, e.message)
			}
			if unhealthy == unhealthyTries || !canWait(ctx, wait) {
				return fmt.Errorf("%w; you can use --via %s instead", err, viaSSH)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
			continue
		}
		if attempt == attempts {
			return err
		}
		switch {
		case e.status == http.StatusTooManyRequests:
			// The request had no effect, so it can always be repeated. The
			// limit is for each minute, and can be as low as 10 requests.
		case e.status >= 500 && !r.once:
			// Not if once is set: the request may have taken effect.
		default:
			return err
		}
		if wait == 0 {
			wait = f.pause << (attempt - 1)
		}
		if !canWait(ctx, wait) {
			return err
		}
		if e.status == http.StatusTooManyRequests {
			if throttled++; throttled == 1 {
				progress("waiting %v: the limit of requests per minute of the API keys is reached", wait.Round(time.Second))
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// canWait reports whether there is time to wait before ctx ends.
func canWait(ctx context.Context, wait time.Duration) bool {
	end, ok := ctx.Deadline()
	return !ok || time.Until(end) > wait
}

// send sends a request once. With an error it also returns how long the
// server asked to wait, if it did.
func (f *firecrest) send(ctx context.Context, method, target, contentType string, body []byte, timeout time.Duration) ([]byte, time.Duration, error) {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, method, target, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	if len(body) > 0 {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := f.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		var refused *oauth2.RetrieveError
		if errors.As(err, &refused) {
			reason := refused.ErrorDescription
			if reason == "" {
				reason = refused.Response.Status
			}
			return nil, 0, fmt.Errorf("no access token for the API keys in %s: %s", f.keys.source, reason)
		}
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode/100 == 2 {
		return data, 0, nil
	}
	return nil, retryAfter(resp.Header), f.statusError(resp.StatusCode, data)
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

// statusError makes an error from an error response. FirecREST and the
// gateway in front of it both send a message, in slightly different forms.
func (f *firecrest) statusError(status int, data []byte) error {
	var answer struct {
		Code        any    `json:"code"`
		Message     string `json:"message"`
		Description string `json:"description"`
	}
	json.Unmarshal(data, &answer)
	message := strings.TrimSpace(answer.Message)
	if message == "" {
		message = http.StatusText(status)
	}
	switch {
	case fmt.Sprint(answer.Code) == "900908":
		message = fmt.Sprintf("the application of the API keys in %s is not subscribed to %s; subscribe it at https://developer.cscs.ch", f.keys.source, f.base)
	case status == http.StatusUnauthorized:
		message = fmt.Sprintf("the API keys in %s were not accepted: %s", f.keys.source, message)
	case status == http.StatusTooManyRequests:
		message = "too many requests for the limit of the application of the API keys: " + message
	}
	return &apiError{status: status, message: message}
}

// Files. Paths are absolute: the API does not expand ~ or variables.

func (f *firecrest) ops(name string) string { return "/filesystem/" + f.system + "/ops/" + name }

// userInfo returns the name of the user on the cluster, and of the user's
// primary group ("" if it is not known).
func (f *firecrest) userInfo(ctx context.Context) (user, group string, err error) {
	var out struct {
		User struct {
			Name string `json:"name"`
		} `json:"user"`
		Groups []struct {
			Name    string `json:"name"`
			Default bool   `json:"default"`
		} `json:"groups"`
	}
	err = f.do(ctx, request{method: "GET", path: "/status/" + f.system + "/userinfo"}, &out)
	for _, g := range out.Groups {
		if g.Default {
			group = g.Name
		}
	}
	return out.User.Name, group, err
}

// checksum returns the SHA-256 of a file.
func (f *firecrest) checksum(ctx context.Context, path string) (string, error) {
	var out struct {
		Output struct {
			Checksum string `json:"checksum"`
		} `json:"output"`
	}
	err := f.do(ctx, request{method: "GET", path: f.ops("checksum"), query: url.Values{"path": {path}}}, &out)
	return out.Output.Checksum, err
}

// tail returns the last lines of a file.
func (f *firecrest) tail(ctx context.Context, path string, lines int) (string, error) {
	var out struct {
		Output struct {
			Content string `json:"content"`
		} `json:"output"`
	}
	err := f.do(ctx, request{method: "GET", path: f.ops("tail"),
		query: url.Values{"path": {path}, "lines": {strconv.Itoa(lines)}}}, &out)
	return out.Output.Content, err
}

// mkdir creates a directory and its parents. It may exist already.
func (f *firecrest) mkdir(ctx context.Context, path string) error {
	return f.do(ctx, request{method: "POST", path: f.ops("mkdir"),
		body: map[string]any{"sourcePath": path, "parent": true}}, nil)
}

func (f *firecrest) chmod(ctx context.Context, path, mode string) error {
	return f.do(ctx, request{method: "PUT", path: f.ops("chmod"),
		body: map[string]any{"sourcePath": path, "mode": mode}}, nil)
}

// rm deletes a file or a directory with its content. It may be missing.
func (f *firecrest) rm(ctx context.Context, path string) error {
	err := f.do(ctx, request{method: "DELETE", path: f.ops("rm"), query: url.Values{"path": {path}}}, nil)
	if isNotFound(err) {
		return nil
	}
	return err
}

// maxUpload is the size of the largest file that is uploaded. The gateway in
// front of FirecREST limits a request to 5 MiB, with everything around the
// file.
const maxUpload = 5<<20 - 64<<10

// upload writes a file of at most maxUpload bytes, and replaces an existing
// one. A new file gets the default permissions.
func (f *firecrest) upload(ctx context.Context, dir, name string, content []byte) error {
	return f.do(ctx, request{method: "POST", path: f.ops("upload"),
		query: url.Values{"path": {dir}}, fileName: name, file: content}, nil)
}

// Jobs.

// jobDescription is a job to submit. FirecREST makes sbatch options of the
// fields, and passes the script on standard input.
type jobDescription struct {
	Name             string `json:"name"`
	Account          string `json:"account,omitempty"`
	Partition        string `json:"partition"`
	TimeLimit        int    `json:"timeLimit"` // minutes
	WorkingDirectory string `json:"workingDirectory"`
	StandardOutput   string `json:"standardOutput"`
	Script           string `json:"script"`
}

func (f *firecrest) jobs() string { return "/compute/" + f.system + "/jobs" }

func (f *firecrest) submitJob(ctx context.Context, job jobDescription) (string, error) {
	var out struct {
		JobID string `json:"jobId"`
	}
	err := f.do(ctx, request{method: "POST", path: f.jobs(), once: true,
		body: map[string]any{"job": job}}, &out)
	return out.JobID, err
}

// jobStatus returns the state of a job as Slurm names it. A job that was
// submitted a moment ago may not be found yet.
func (f *firecrest) jobStatus(ctx context.Context, id string) (string, error) {
	var out struct {
		Jobs []struct {
			JobID  string `json:"jobId"`
			Status struct {
				State string `json:"state"`
			} `json:"status"`
		} `json:"jobs"`
	}
	if err := f.do(ctx, request{method: "GET", path: f.jobs() + "/" + id}, &out); err != nil {
		return "", err
	}
	for _, job := range out.Jobs {
		// The state can have a detail, as in "CANCELLED by 1000".
		if state := strings.Fields(job.Status.State); job.JobID == id && len(state) > 0 {
			return state[0], nil
		}
	}
	return "", &apiError{status: http.StatusNotFound, message: "job " + id + " not found"}
}

func (f *firecrest) cancelJob(ctx context.Context, id string) error {
	return f.do(ctx, request{method: "DELETE", path: f.jobs() + "/" + id, once: true}, nil)
}
