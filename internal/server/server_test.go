package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

// A test-only module that panics, to exercise the recoverer.
func init() {
	api.RegisterModule("zz_test_panic", func(r *api.Router, a *app.App) {
		r.Handle("GET /v1/test/panic", func(http.ResponseWriter, *http.Request) error { panic("boom") }, api.Public())
	})
}

type fixture struct {
	srv     *httptest.Server
	app     *app.App
	key     string
	agent   *domain.Principal
	user    *domain.Principal
	project *domain.Project
	memory  *domain.Memory
	bobMem  *domain.Memory
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	cfg := config.Default(t.TempDir())
	a, err := app.New(ctx, cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	res, err := a.Users.Bootstrap(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	user := service.PrincipalFor(res.User)
	ag, err := a.Agents.Create(ctx, user, service.CreateAgentInput{Name: "test", Harness: "curl"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Grants.Put(ctx, user, ag.ID, res.Project.ID, domain.PermRead|domain.PermInject); err != nil {
		t.Fatal(err)
	}
	_, key, err := a.Agents.CreateKey(ctx, user, ag.ID, service.CreateKeyInput{})
	if err != nil {
		t.Fatal(err)
	}
	agentP, err := a.Agents.Authenticate(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	m, err := a.Memories.Create(ctx, user, service.CreateMemoryInput{ProjectID: res.Project.ID, Content: "Builds run on the remote machine", Kind: domain.KindProcedure,
		Source: domain.Source{Repo: "github.com/evilgaoshu/quipu", Branch: "main"}})
	if err != nil {
		t.Fatal(err)
	}
	bob, err := a.Users.Create(ctx, domain.SystemPrincipal(), service.CreateUserInput{Username: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	bobP := service.PrincipalFor(bob)
	bobProj, err := a.Projects.Create(ctx, bobP, service.CreateProjectInput{Name: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	bm, err := a.Memories.Create(ctx, bobP, service.CreateMemoryInput{ProjectID: bobProj.ID, Content: "bob only", Kind: domain.KindNote})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(Handler(a))
	t.Cleanup(srv.Close)
	return &fixture{srv: srv, app: a, key: key, agent: agentP, user: user, project: res.Project, memory: m.Memory, bobMem: bm.Memory}
}

func (f *fixture) do(t *testing.T, method, path, key string, body io.Reader) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, f.srv.URL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

func errorCode(t *testing.T, b []byte) string {
	t.Helper()
	var body api.ErrorBody
	if err := json.Unmarshal(b, &body); err != nil || body.Error == nil {
		t.Fatalf("not a JSON error body: %s", b)
	}
	if body.Error.Message == "" {
		t.Errorf("empty error message: %s", b)
	}
	return body.Error.Code
}

func TestHealthz(t *testing.T) {
	f := newFixture(t)
	resp, b := f.do(t, "GET", "/healthz", "", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"status":"ok"`) {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	if resp.Header.Get("X-Request-ID") == "" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("headers: %v", resp.Header)
	}
}

func TestAuthentication(t *testing.T) {
	f := newFixture(t)
	cases := []struct {
		name, header string
	}{
		{"missing", ""},
		{"wrong scheme", "Basic dXNlcjpwYXNz"},
		{"empty bearer", "Bearer "},
		{"malformed key", "Bearer sk-not-ours"},
		{"unknown key", "Bearer qp_000000000000000000000000000000000000000000"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req, _ := http.NewRequest("GET", f.srv.URL+"/v1/auth/me", nil)
			if c.header != "" {
				req.Header.Set("Authorization", c.header)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 401 || errorCode(t, b) != api.CodeUnauthenticated {
				t.Errorf("%d %s", resp.StatusCode, b)
			}
			if resp.Header.Get("WWW-Authenticate") == "" {
				t.Error("missing WWW-Authenticate")
			}
		})
	}

	resp, b := f.do(t, "GET", "/v1/auth/me", f.key, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	var me struct {
		Principal domain.Principal `json:"principal"`
		Agent     domain.Agent     `json:"agent"`
	}
	if err := json.Unmarshal(b, &me); err != nil {
		t.Fatal(err)
	}
	if me.Principal.AgentID != f.agent.AgentID || me.Principal.UserID != f.user.UserID || me.Agent.Name != "test" {
		t.Errorf("me = %+v", me)
	}

	// Revoked keys stop working immediately.
	if err := f.app.Agents.RevokeKey(context.Background(), f.user, f.agent.KeyID); err != nil {
		t.Fatal(err)
	}
	resp, b = f.do(t, "GET", "/v1/auth/me", f.key, nil)
	if resp.StatusCode != 401 || !strings.Contains(string(b), "revoked") {
		t.Errorf("revoked: %d %s", resp.StatusCode, b)
	}
}

func TestProjectsAndErrors(t *testing.T) {
	f := newFixture(t)
	resp, b := f.do(t, "GET", "/v1/projects", f.key, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	var list struct {
		Projects []struct {
			Project domain.Project `json:"project"`
			Perms   []string       `json:"perms"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(b, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Projects) != 1 || list.Projects[0].Project.ID != f.project.ID || strings.Join(list.Projects[0].Perms, ",") != "read,inject" {
		t.Errorf("projects = %s", b)
	}

	resp, b = f.do(t, "GET", "/v1/projects/"+f.bobMem.ProjectID, f.key, nil)
	if resp.StatusCode != 404 || errorCode(t, b) != api.CodeNotFound {
		t.Errorf("other user's project: %d %s", resp.StatusCode, b)
	}
	resp, b = f.do(t, "GET", "/v1/does-not-exist", f.key, nil)
	if resp.StatusCode != 404 || errorCode(t, b) != api.CodeNotFound {
		t.Errorf("unknown route: %d %s", resp.StatusCode, b)
	}
	resp, b = f.do(t, "DELETE", "/v1/projects", f.key, nil)
	if resp.StatusCode != 405 || errorCode(t, b) != api.CodeMethodNotAllowed || !strings.Contains(resp.Header.Get("Allow"), "GET") {
		t.Errorf("wrong method: %d %s allow=%q", resp.StatusCode, b, resp.Header.Get("Allow"))
	}
	resp, b = f.do(t, "GET", "/v1/test/panic", "", nil)
	if resp.StatusCode != 500 || errorCode(t, b) != api.CodeInternal || strings.Contains(string(b), "boom") {
		t.Errorf("panic: %d %s", resp.StatusCode, b)
	}
}

func TestWebUIPlaceholder(t *testing.T) {
	f := newFixture(t)
	resp, b := f.do(t, "GET", "/", "", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "Quipu") || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		t.Errorf("/: %d %s", resp.StatusCode, b)
	}
	resp, _ = f.do(t, "POST", "/", "", nil)
	if resp.StatusCode != 405 {
		t.Errorf("POST /: %d", resp.StatusCode)
	}
}

type bearerTransport struct{ key string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.key)
	return http.DefaultTransport.RoundTrip(r)
}

func TestMCP(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	// Unauthenticated requests get Quipu's JSON 401.
	resp, b := f.do(t, "POST", "/mcp", "", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if resp.StatusCode != 401 || errorCode(t, b) != api.CodeUnauthenticated {
		t.Errorf("unauthenticated MCP: %d %s", resp.StatusCode, b)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   f.srv.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearerTransport{f.key}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range tools.Tools {
		names[tool.Name] = true
	}
	if !names["project_list"] || !names["memory_get"] {
		t.Fatalf("tools = %v", names)
	}

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "project_list", Arguments: map[string]any{}})
	if err != nil || res.IsError {
		t.Fatalf("project_list: %v %+v", err, res)
	}
	var pl struct {
		Projects []struct {
			ID          string   `json:"id"`
			Permissions []string `json:"permissions"`
		} `json:"projects"`
	}
	raw, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(raw, &pl); err != nil || len(pl.Projects) != 1 || pl.Projects[0].ID != f.project.ID ||
		strings.Join(pl.Projects[0].Permissions, ",") != "read,inject" {
		t.Errorf("project_list = %s (%v)", raw, err)
	}

	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "memory_get", Arguments: map[string]any{"id": "m:" + f.memory.ID}})
	if err != nil || res.IsError {
		t.Fatalf("memory_get: %v %+v", err, res)
	}
	raw, _ = json.Marshal(res.StructuredContent)
	if !strings.Contains(string(raw), "Builds run on the remote machine") || !strings.Contains(string(raw), `"branch":"main"`) {
		t.Errorf("memory_get = %s", raw)
	}

	// Another user's memory: tool error, no leak.
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "memory_get", Arguments: map[string]any{"id": f.bobMem.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Errorf("expected tool error for other user's memory: %+v", res)
	}
	text := ""
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text += tc.Text
		}
	}
	if strings.Contains(text, "bob only") || !strings.Contains(text, "not found") {
		t.Errorf("error text = %q", text)
	}

	// Missing required argument is rejected by schema validation.
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "memory_get", Arguments: map[string]any{}})
	if err == nil && !res.IsError {
		t.Errorf("memory_get without id should fail")
	}
}

// TestMCPRawStateless mirrors what a curl user would do: a single POST
// without initialize, since the server is stateless.
func TestMCPRawStateless(t *testing.T) {
	f := newFixture(t)
	req, _ := http.NewRequest("POST", f.srv.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
	req.Header.Set("Authorization", "Bearer "+f.key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "project_list") || !strings.Contains(string(b), "memory_get") {
		t.Errorf("%d %s", resp.StatusCode, b)
	}
}
