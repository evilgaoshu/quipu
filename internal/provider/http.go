package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// RetryPolicy controls retries of 429 / 5xx / network failures.
type RetryPolicy struct {
	MaxAttempts int           // total attempts including the first (default 4)
	BaseDelay   time.Duration // first backoff (default 500ms), doubled each retry
	MaxDelay    time.Duration // cap per backoff, also caps Retry-After (default 8s)
}

// DefaultRetry is used when Settings.Retry is zero.
var DefaultRetry = RetryPolicy{MaxAttempts: 4, BaseDelay: 500 * time.Millisecond, MaxDelay: 8 * time.Second}

func (p RetryPolicy) withDefaults() RetryPolicy {
	if p.MaxAttempts <= 0 {
		p.MaxAttempts = DefaultRetry.MaxAttempts
	}
	if p.BaseDelay <= 0 {
		p.BaseDelay = DefaultRetry.BaseDelay
	}
	if p.MaxDelay <= 0 {
		p.MaxDelay = DefaultRetry.MaxDelay
	}
	return p
}

func (p RetryPolicy) backoff(attempt int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		return min(retryAfter, p.MaxDelay)
	}
	d := p.BaseDelay << (attempt - 1)
	if d <= 0 || d > p.MaxDelay {
		d = p.MaxDelay
	}
	// Full jitter in [d/2, d).
	half := d / 2
	return half + time.Duration(rand.Int64N(int64(half)+1))
}

// maxResponseBytes bounds provider response bodies (embedding batches of
// 3072-dim vectors are a few MB).
const maxResponseBytes = 64 << 20

// transport is the HTTP plumbing shared by both wire formats.
type transport struct {
	provider string
	client   *http.Client
	timeout  time.Duration // per attempt
	retry    RetryPolicy
	headers  func(h http.Header)
}

// postJSON POSTs body to url and decodes a 2xx JSON response into out,
// retrying transient failures.
func (t *transport) postJSON(ctx context.Context, url string, body, out any, timeout time.Duration) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return &Error{Kind: ErrConfig, Provider: t.provider, Message: "encode request: " + err.Error()}
	}
	if timeout <= 0 {
		timeout = t.timeout
	}
	pol := t.retry.withDefaults()
	var last *Error
	for attempt := 1; attempt <= pol.MaxAttempts; attempt++ {
		retryAfter, perr := t.once(ctx, url, payload, out, timeout)
		if perr == nil {
			return nil
		}
		perr.Attempts = attempt
		last = perr
		if !perr.Retryable() || attempt == pol.MaxAttempts || ctx.Err() != nil {
			break
		}
		wait := pol.backoff(attempt, retryAfter)
		select {
		case <-ctx.Done():
			return last
		case <-time.After(wait):
		}
	}
	return last
}

func (t *transport) once(ctx context.Context, url string, payload []byte, out any, timeout time.Duration) (time.Duration, *Error) {
	actx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(actx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return 0, &Error{Kind: ErrConfig, Provider: t.provider, Message: "build request: " + redactURL(err.Error())}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "quipu")
	if t.headers != nil {
		t.headers(req.Header)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return 0, t.transportError(ctx, actx, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return 0, t.transportError(ctx, actx, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return parseRetryAfter(resp.Header.Get("Retry-After")), &Error{
			Kind: kindForStatus(resp.StatusCode), Provider: t.provider, Status: resp.StatusCode,
			Message: errorMessage(raw),
		}
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return 0, &Error{Kind: ErrInvalidResponse, Provider: t.provider, Status: resp.StatusCode,
			Message: "decode response: " + err.Error(), Err: err}
	}
	return 0, nil
}

func (t *transport) transportError(parent, attempt context.Context, err error) *Error {
	switch {
	case parent.Err() != nil:
		// The caller gave up; do not retry.
		return &Error{Kind: ErrTimeout, Provider: t.provider, Message: "request cancelled: " + parent.Err().Error(), Err: parent.Err()}
	case attempt.Err() != nil || isTimeout(err):
		return &Error{Kind: ErrTimeout, Provider: t.provider, Message: "request timed out", Err: err}
	default:
		return &Error{Kind: ErrNetwork, Provider: t.provider, Message: redactURL(err.Error()), Err: err}
	}
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// redactURL strips query strings (which might carry a key=... parameter)
// from URLs quoted in error messages.
func redactURL(s string) string {
	for {
		i := strings.Index(s, "?key=")
		if i < 0 {
			return s
		}
		j := i + 1
		for j < len(s) && s[j] != '"' && s[j] != ' ' && s[j] != ':' {
			j++
		}
		s = s[:i] + "?<redacted>" + s[j:]
	}
}

func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

// errorMessage extracts a short message from an error body (OpenAI and
// Gemini both use {"error": {"message": ...}}).
func errorMessage(raw []byte) string {
	var body struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &body) == nil && len(body.Error) > 0 {
		var obj struct {
			Message string `json:"message"`
			Status  string `json:"status"`
			Code    any    `json:"code"`
		}
		if json.Unmarshal(body.Error, &obj) == nil && obj.Message != "" {
			return truncate(obj.Message, 300)
		}
		var s string
		if json.Unmarshal(body.Error, &s) == nil && s != "" {
			return truncate(s, 300)
		}
	}
	return truncate(strings.TrimSpace(string(raw)), 300)
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// joinURL appends an API path ("/v1/...", "/v1beta/...") to a base URL. A
// base that already ends with the path's version segment
// ("https://api.openai.com/v1", as many providers document it) is accepted
// too: the segment is not doubled.
func joinURL(base, path string) string {
	base = strings.TrimRight(base, "/")
	if strings.HasPrefix(path, "/") {
		if i := strings.Index(path[1:], "/"); i > 0 {
			if seg := path[:i+1]; strings.HasSuffix(base, seg) {
				base = strings.TrimSuffix(base, seg)
			}
		}
	}
	return base + path
}

func newHTTPClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConnsPerHost = 8
	return &http.Client{Transport: tr, CheckRedirect: sameHostRedirect}
}

// sameHostRedirect follows redirects only within the provider's host and
// never from https to http. net/http drops Authorization on a cross-host
// redirect but forwards other headers, such as Gemini's x-goog-api-key.
func sameHostRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	first := via[0].URL
	if !strings.EqualFold(req.URL.Host, first.Host) || (first.Scheme == "https" && req.URL.Scheme != "https") {
		return fmt.Errorf("refusing to follow a redirect from %s to %s://%s: the API key would leave the configured base_url",
			first.Host, req.URL.Scheme, req.URL.Host)
	}
	return nil
}

func invalid(provider, format string, args ...any) *Error {
	return &Error{Kind: ErrInvalidResponse, Provider: provider, Message: fmt.Sprintf(format, args...)}
}
