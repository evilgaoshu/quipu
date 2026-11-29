// Package apitest provides an end-to-end HTTP fixture for REST handler
// tests: a real *app.App on a temporary SQLite database served by
// httptest, an admin user with a password, and clients that authenticate
// with a Web session (cookie + CSRF token) or an agent API key.
//
// Only tests import it.
package apitest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/api/auth"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/server"
	"github.com/evilgaoshu/quipu/internal/service"
)

// Password is the password of every user created by the fixture. It is an
// obvious test value, not a secret.
const Password = "test-password-123"

// Env is a running server with an admin user "alice" and her default
// personal project.
type Env struct {
	T       *testing.T
	Ctx     context.Context
	App     *app.App
	Server  *httptest.Server
	Alice   *domain.Principal
	Project *domain.Project
}

// New starts a fixture. mutate, if non-nil, can adjust the config first.
func New(t *testing.T, mutate ...func(*config.Config)) *Env {
	t.Helper()
	ctx := context.Background()
	cfg := config.Default(t.TempDir())
	for _, m := range mutate {
		m(cfg)
	}
	a, err := app.New(ctx, cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	res, err := a.Users.Bootstrap(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Users.SetPassword(ctx, domain.SystemPrincipal(), res.User.ID, Password); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.Handler(a))
	t.Cleanup(srv.Close)
	return &Env{T: t, Ctx: ctx, App: a, Server: srv, Alice: service.PrincipalFor(res.User), Project: res.Project}
}

// Must fails the test on error.
func (e *Env) Must(err error) {
	e.T.Helper()
	if err != nil {
		e.T.Fatal(err)
	}
}

// User creates another user with Password and its personal project.
func (e *Env) User(name string) (*domain.Principal, *domain.Project) {
	e.T.Helper()
	u, err := e.App.Users.Create(e.Ctx, domain.SystemPrincipal(), service.CreateUserInput{Username: name})
	e.Must(err)
	e.Must(e.App.Users.SetPassword(e.Ctx, domain.SystemPrincipal(), u.ID, Password))
	p := service.PrincipalFor(u)
	proj, err := e.App.Projects.Create(e.Ctx, p, service.CreateProjectInput{Name: "personal"})
	e.Must(err)
	return p, proj
}

// Agent creates an agent owned by owner with perms on projects and returns
// its id and a fresh API key.
func (e *Env) Agent(owner *domain.Principal, name string, perms domain.Perm, projects ...*domain.Project) (string, string) {
	e.T.Helper()
	ag, err := e.App.Agents.Create(e.Ctx, owner, service.CreateAgentInput{Name: name, Harness: "test"})
	e.Must(err)
	for _, p := range projects {
		_, err := e.App.Grants.Put(e.Ctx, owner, ag.ID, p.ID, perms)
		e.Must(err)
	}
	_, key, err := e.App.Agents.CreateKey(e.Ctx, owner, ag.ID, service.CreateKeyInput{})
	e.Must(err)
	return ag.ID, key
}

// Client is an HTTP client bound to the fixture.
type Client struct {
	env  *Env
	http *http.Client
	// Key, when set, is sent as a Bearer API key.
	Key string
	// CSRF, when set, is sent as X-CSRF-Token on non-GET requests.
	CSRF string
	// Header is added to every request.
	Header http.Header
}

// Anon returns a client without credentials (but with a cookie jar).
func (e *Env) Anon() *Client {
	jar, _ := cookiejar.New(nil)
	return &Client{env: e, http: &http.Client{Jar: jar}, Header: http.Header{}}
}

// Bearer returns a client authenticating with an API key.
func (e *Env) Bearer(key string) *Client {
	c := e.Anon()
	c.Key = key
	return c
}

// Login logs in and returns a client holding the session cookie and CSRF token.
func (e *Env) Login(username, password string) *Client {
	e.T.Helper()
	c := e.Anon()
	r := c.Do("POST", "/v1/auth/login", map[string]string{"username": username, "password": password})
	r.Want(http.StatusOK)
	var body struct {
		CSRFToken string `json:"csrf_token"`
	}
	r.JSON(&body)
	if body.CSRFToken == "" {
		e.T.Fatalf("login returned no csrf_token: %s", r.Body)
	}
	c.CSRF = body.CSRFToken
	return c
}

// Response is a completed request.
type Response struct {
	t      *testing.T
	Status int
	Header http.Header
	Body   []byte
	req    string
}

// Do sends a request. body is JSON-encoded unless it is a string or nil.
func (c *Client) Do(method, path string, body any) *Response {
	c.env.T.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		buf, err := json.Marshal(b)
		if err != nil {
			c.env.T.Fatal(err)
		}
		rd = bytes.NewReader(buf)
	}
	req, err := http.NewRequest(method, c.env.Server.URL+path, rd)
	if err != nil {
		c.env.T.Fatal(err)
	}
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}
	if c.CSRF != "" && method != http.MethodGet {
		req.Header.Set(auth.CSRFHeader, c.CSRF)
	}
	for k, vs := range c.Header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.env.T.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return &Response{t: c.env.T, Status: resp.StatusCode, Header: resp.Header, Body: b, req: method + " " + path}
}

// Want fails the test unless the status matches.
func (r *Response) Want(status int) *Response {
	r.t.Helper()
	if r.Status != status {
		r.t.Fatalf("%s: status %d, want %d: %s", r.req, r.Status, status, r.Body)
	}
	return r
}

// WantError fails the test unless the response is a JSON error with status and code.
func (r *Response) WantError(status int, code string) *Response {
	r.t.Helper()
	r.Want(status)
	var body api.ErrorBody
	if err := json.Unmarshal(r.Body, &body); err != nil || body.Error == nil {
		r.t.Fatalf("%s: not a JSON error: %s", r.req, r.Body)
	}
	if body.Error.Code != code {
		r.t.Fatalf("%s: error code %q, want %q: %s", r.req, body.Error.Code, code, r.Body)
	}
	return r
}

// JSON decodes the body into v.
func (r *Response) JSON(v any) {
	r.t.Helper()
	if err := json.Unmarshal(r.Body, v); err != nil {
		r.t.Fatalf("%s: decode %T: %v: %s", r.req, v, err, r.Body)
	}
}

// Contains reports whether the body contains s.
func (r *Response) Contains(s string) bool { return bytes.Contains(r.Body, []byte(s)) }
