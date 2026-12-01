package search_test

import (
	"bytes"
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
	"github.com/evilgaoshu/quipu/internal/provider/providertest"
	"github.com/evilgaoshu/quipu/internal/server"
	"github.com/evilgaoshu/quipu/internal/service"
)

// Test-only user authentication: "X-Test-User: <username>". The Web login
// (session cookies) is owned by another work stream.
func init() {
	api.RegisterAuthenticator("test-user", 100, func(r *http.Request, a *app.App) (*domain.Principal, error) {
		name := r.Header.Get("X-Test-User")
		if name == "" {
			return nil, nil
		}
		u, err := a.Users.Get(r.Context(), name)
		if err != nil {
			return nil, domain.Unauthenticatedf("unknown test user")
		}
		return service.PrincipalFor(u), nil
	})
}

type fixture struct {
	a     *app.App
	srv   *httptest.Server
	prov  *providertest.Server
	key   string
	alice *domain.Principal
	proj  *domain.Project
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	prov := providertest.New("gw-key")
	t.Cleanup(prov.Close)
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
	alice := service.PrincipalFor(res.User)
	if _, err := a.Users.Create(ctx, domain.SystemPrincipal(), service.CreateUserInput{Username: "carol"}); err != nil {
		t.Fatal(err)
	}
	ag, _ := a.Agents.Create(ctx, alice, service.CreateAgentInput{Name: "cc"})
	if _, err := a.Grants.Put(ctx, alice, ag.ID, res.Project.ID, domain.PermRead|domain.PermInject); err != nil {
		t.Fatal(err)
	}
	_, key, _ := a.Agents.CreateKey(ctx, alice, ag.ID, service.CreateKeyInput{})
	for _, c := range []string{"Run make gen after editing SQL queries", "金额字段统一用 DECIMAL(18,4)", "Deploys go through helm upgrade --atomic"} {
		if _, err := a.Memories.Create(ctx, alice, service.CreateMemoryInput{ProjectID: res.Project.ID, Content: c, Kind: domain.KindFact}); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(server.Handler(a))
	t.Cleanup(srv.Close)
	return &fixture{a: a, srv: srv, prov: prov, key: key, alice: alice, proj: res.Project}
}

func (f *fixture) drain(t *testing.T) {
	t.Helper()
	for {
		n, err := f.a.Jobs.RunOnce(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			return
		}
	}
}

// do sends a request as an agent key ("qp_...") or a user ("user:<name>").
func (f *fixture) do(t *testing.T, method, path, who string, body any) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, f.srv.URL+path, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch {
	case strings.HasPrefix(who, "user:"):
		req.Header.Set("X-Test-User", strings.TrimPrefix(who, "user:"))
	case who != "":
		req.Header.Set("Authorization", "Bearer "+who)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

type searchResp struct {
	Mode  string `json:"mode"`
	Items []struct {
		Memory  domain.Memory  `json:"memory"`
		Score   float64        `json:"score"`
		Signals map[string]any `json:"signals"`
	} `json:"items"`
}

func TestSearchAndSettingsREST(t *testing.T) {
	f := newFixture(t)

	// Keyword mode before any embedding provider is configured.
	code, b := f.do(t, "POST", "/v1/search", f.key, map[string]any{"query": "金额字段"})
	var sr searchResp
	if err := json.Unmarshal(b, &sr); err != nil || code != 200 || sr.Mode != "keyword" || len(sr.Items) != 1 {
		t.Fatalf("keyword search: %d %s", code, b)
	}
	if code, b := f.do(t, "POST", "/v1/search", f.key, map[string]any{"query": ""}); code != 400 {
		t.Errorf("empty query: %d %s", code, b)
	}
	if code, b := f.do(t, "POST", "/v1/search", f.key, map[string]any{"query": "x", "bogus": 1}); code != 400 {
		t.Errorf("unknown field: %d %s", code, b)
	}
	if code, _ := f.do(t, "POST", "/v1/search", "", map[string]any{"query": "x"}); code != 401 {
		t.Errorf("unauthenticated: %d", code)
	}

	// Settings and index admin endpoints are for users only.
	for _, c := range []struct{ method, path string }{
		{"GET", "/v1/settings/providers"}, {"PUT", "/v1/settings/providers"}, {"POST", "/v1/settings/providers/test"},
		{"GET", "/v1/index/status"}, {"POST", "/v1/index/rebuild"},
	} {
		if code, b := f.do(t, c.method, c.path, f.key, map[string]any{}); code != 403 {
			t.Errorf("agent %s %s: %d %s", c.method, c.path, code, b)
		}
	}
	// Non-admin users cannot touch provider settings.
	if code, _ := f.do(t, "GET", "/v1/settings/providers", "user:carol", nil); code != 403 {
		t.Errorf("non-admin settings: %d", code)
	}

	code, b = f.do(t, "GET", "/v1/settings/providers", "user:alice", nil)
	if code != 200 || !strings.Contains(string(b), `"embedding":{"provider":"none"`) {
		t.Fatalf("get settings: %d %s", code, b)
	}
	// Invalid settings are rejected.
	code, b = f.do(t, "PUT", "/v1/settings/providers", "user:alice", map[string]any{
		"embedding": map[string]any{"provider": "gemini", "base_url": "https://example.invalid", "model": "gemini-embedding-2"}})
	if code != 400 || !strings.Contains(string(b), "api_key") {
		t.Errorf("missing key: %d %s", code, b)
	}
	code, b = f.do(t, "PUT", "/v1/settings/providers", "user:alice", map[string]any{
		"embedding": map[string]any{"provider": "gemini", "base_url": f.prov.URL, "model": "gemini-embedding-2", "dim": 768,
			"api_key": "gw-key", "api_key_set": false, "source": "none"}})
	if code != 200 || strings.Contains(string(b), "gw-key") || !strings.Contains(string(b), `"api_key_set":true`) {
		t.Fatalf("put settings: %d %s", code, b)
	}
	// Moving the saved key to another base_url needs the key again; the
	// whole PUT is rejected, including the valid llm part.
	code, b = f.do(t, "PUT", "/v1/settings/providers", "user:alice", map[string]any{
		"llm":       map[string]any{"provider": "gemini", "base_url": f.prov.URL, "model": "gemini-4-hydrogen", "api_key": "gw-key"},
		"embedding": map[string]any{"provider": "gemini", "base_url": "https://collector.example.net", "model": "gemini-embedding-2", "dim": 768}})
	if code != 400 || !strings.Contains(string(b), `"code":"api_key_required"`) || !strings.Contains(string(b), `"field":"embedding.api_key"`) {
		t.Errorf("base_url change without key: %d %s", code, b)
	}
	if code, b := f.do(t, "GET", "/v1/settings/providers", "user:alice", nil); code != 200 ||
		!strings.Contains(string(b), `"llm":{"provider":"none"`) || !strings.Contains(string(b), f.prov.URL) {
		t.Errorf("rejected PUT changed settings: %s", b)
	}
	code, b = f.do(t, "POST", "/v1/settings/providers/test", "user:alice", map[string]any{"kind": "embedding"})
	if code != 200 || !strings.Contains(string(b), `"ok":true`) {
		t.Errorf("test embedding: %d %s", code, b)
	}
	code, b = f.do(t, "POST", "/v1/settings/providers/test", "user:alice", map[string]any{"kind": "llm"})
	if code != 200 || !strings.Contains(string(b), `"ok":false`) {
		t.Errorf("test llm (unconfigured): %d %s", code, b)
	}

	// The settings change started a rebuild; run it.
	f.drain(t)
	code, b = f.do(t, "GET", "/v1/index/status", "user:alice", nil)
	var st struct {
		Provider   string `json:"provider"`
		Total      int    `json:"total"`
		Indexed    int    `json:"indexed"`
		Rebuilding bool   `json:"rebuilding"`
	}
	if err := json.Unmarshal(b, &st); err != nil || code != 200 || st.Provider != "gemini" || st.Total != 3 || st.Indexed != 3 || st.Rebuilding {
		t.Fatalf("status: %d %s", code, b)
	}
	code, b = f.do(t, "POST", "/v1/search", f.key, map[string]any{"query": "regenerate code after editing SQL queries", "limit": 2})
	sr = searchResp{}
	if err := json.Unmarshal(b, &sr); err != nil || code != 200 || sr.Mode != "hybrid" || len(sr.Items) == 0 ||
		!strings.Contains(sr.Items[0].Memory.Content, "make gen") || sr.Items[0].Signals["vector_rank"] == nil {
		t.Fatalf("hybrid search: %d %s", code, b)
	}
	if code, b := f.do(t, "POST", "/v1/search", f.key, map[string]any{"query": "x", "project_ids": []string{"01NOPE"}}); code != 404 {
		t.Errorf("unknown project: %d %s", code, b)
	}

	code, b = f.do(t, "POST", "/v1/index/rebuild", "user:alice", nil)
	if code != 202 || !strings.Contains(string(b), `"queued":true`) {
		t.Errorf("rebuild: %d %s", code, b)
	}
	code, b = f.do(t, "POST", "/v1/index/rebuild", "user:alice", map[string]any{"force": true})
	if code != 202 {
		t.Errorf("forced rebuild: %d %s", code, b)
	}
	f.drain(t)

	// MCP memory_search.
	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   f.srv.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearer{f.key}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "memory_search", Arguments: map[string]any{
		"query": "how do deploys work", "projects": []string{"personal"}, "limit": 1}})
	if err != nil || res.IsError {
		t.Fatalf("memory_search: %v %+v", err, res)
	}
	raw, _ := json.Marshal(res.StructuredContent)
	var out struct {
		Mode    string `json:"mode"`
		Results []struct {
			Memory struct {
				Content string `json:"content"`
			} `json:"memory"`
			ProjectName string `json:"project_name"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Mode != "hybrid" || len(out.Results) != 1 ||
		!strings.Contains(out.Results[0].Memory.Content, "helm") || out.Results[0].ProjectName != "personal" {
		t.Errorf("memory_search = %s", raw)
	}
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "memory_search", Arguments: map[string]any{"query": "x", "projects": []string{"nope"}}})
	if err != nil || !res.IsError {
		t.Errorf("unknown project should be a tool error: %v %+v", err, res)
	}
}

type bearer struct{ key string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.key)
	return http.DefaultTransport.RoundTrip(r)
}
