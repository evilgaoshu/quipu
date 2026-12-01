package mcpserver_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
)

type bearer struct{ key string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.key)
	return http.DefaultTransport.RoundTrip(r)
}

type session struct {
	t  *testing.T
	cs *mcp.ClientSession
}

func connect(t *testing.T, e *apitest.Env, key string) *session {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   e.Server.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearer{key}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return &session{t: t, cs: cs}
}

// call invokes a tool; out (if non-nil) receives the structured result. It
// returns the error text for tool errors ("" on success).
func (s *session) call(name string, args map[string]any, meta map[string]any, out any) string {
	s.t.Helper()
	params := &mcp.CallToolParams{Name: name, Arguments: args}
	if meta != nil {
		params.Meta = meta
	}
	res, err := s.cs.CallTool(context.Background(), params)
	if err != nil {
		return "protocol error: " + err.Error()
	}
	if res.IsError {
		var b strings.Builder
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				b.WriteString(tc.Text)
			}
		}
		return b.String()
	}
	if out != nil {
		raw, _ := json.Marshal(res.StructuredContent)
		if err := json.Unmarshal(raw, out); err != nil {
			s.t.Fatalf("%s: %v: %s", name, err, raw)
		}
	}
	return ""
}

type writeOut struct {
	Status   string `json:"status"`
	ReviewID string `json:"review_id"`
	Message  string `json:"message"`
	Memory   struct {
		ID        string `json:"id"`
		ProjectID string `json:"project_id"`
		Content   string `json:"content"`
		Status    string `json:"status"`
		Trust     string `json:"trust"`
		Version   int    `json:"version"`
		Source    struct {
			AgentName         string `json:"agent_name"`
			SessionID         string `json:"session_id"`
			SessionAccessible bool   `json:"session_accessible"`
			Repo              string `json:"repo"`
			Branch            string `json:"branch"`
			Commit            string `json:"commit"`
		} `json:"source"`
	} `json:"memory"`
	Project struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Reason string `json:"reason"`
	} `json:"project"`
}

func TestToolsListed(t *testing.T) {
	e := apitest.New(t)
	_, key := e.Agent(e.Alice, "a", domain.PermRead, e.Project)
	s := connect(t, e, key)
	tools, err := s.cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]*mcp.Tool{}
	for _, tool := range tools.Tools {
		byName[tool.Name] = tool
	}
	for _, n := range []string{"memory_add", "memory_update", "memory_archive", "memory_get", "project_list"} {
		if byName[n] == nil || len(byName[n].Description) < 80 {
			t.Errorf("tool %s missing or undocumented", n)
		}
	}
	schema, _ := json.Marshal(byName["memory_update"].InputSchema)
	if !strings.Contains(string(schema), `"required":["id","reason"]`) {
		t.Errorf("memory_update schema should require id and reason: %s", schema)
	}
	schema, _ = json.Marshal(byName["memory_add"].InputSchema)
	if !strings.Contains(string(schema), `"required":["content","kind"]`) {
		t.Errorf("memory_add schema should require content and kind: %s", schema)
	}
}

func TestMemoryAddUpdateArchive(t *testing.T) {
	e := apitest.New(t)
	_, key := e.Agent(e.Alice, "laptop", domain.PermRead|domain.PermWrite|domain.PermUpdate, e.Project)
	s := connect(t, e, key)

	// Single writable project: chosen automatically.
	var out writeOut
	if msg := s.call("memory_add", map[string]any{"content": "Integration tests need Docker", "kind": "procedure",
		"repo": "git@github.com:org/app.git", "branch": "main"}, nil, &out); msg != "" {
		t.Fatal(msg)
	}
	if out.Status != "created" || out.Memory.Trust != "agent" || out.Project.ID != e.Project.ID || out.Project.Reason != "only writable project" ||
		out.Memory.Source.Repo != "github.com/org/app" || out.Memory.Source.Branch != "main" {
		t.Errorf("add = %+v", out)
	}
	id := out.Memory.ID

	// Identical content is reported as a duplicate, not written twice.
	var dup writeOut
	s.call("memory_add", map[string]any{"content": "integration  tests need docker", "kind": "procedure"}, nil, &dup)
	if dup.Status != "duplicate" || dup.Memory.ID != id {
		t.Errorf("duplicate = %+v", dup)
	}
	if msg := s.call("memory_add", map[string]any{"content": "x", "kind": "gossip"}, nil, nil); !strings.Contains(msg, "kind") {
		t.Errorf("bad kind: %q", msg)
	}

	// Update needs a reason.
	if msg := s.call("memory_update", map[string]any{"id": id, "content": "new", "reason": " "}, nil, nil); !strings.Contains(msg, "reason") {
		t.Errorf("update without reason: %q", msg)
	}
	var up writeOut
	if msg := s.call("memory_update", map[string]any{"id": "m:" + id, "content": "Integration tests need Docker 24+", "reason": "version matters",
		"expected_version": 1}, nil, &up); msg != "" {
		t.Fatal(msg)
	}
	if up.Status != "updated" || up.Memory.Version != 2 || up.Memory.Content != "Integration tests need Docker 24+" {
		t.Errorf("update = %+v", up)
	}
	if msg := s.call("memory_update", map[string]any{"id": id, "content": "stale", "reason": "r", "expected_version": 1}, nil, nil); !strings.Contains(msg, "version") {
		t.Errorf("stale update: %q", msg)
	}

	// Human-confirmed memories: update and archive go to review.
	_, err := e.App.Memories.Confirm(e.Ctx, e.Alice, id, "")
	e.Must(err)
	var pend writeOut
	s.call("memory_update", map[string]any{"id": id, "content": "agent rewrite", "reason": "r"}, nil, &pend)
	if pend.Status != "pending_review" || pend.ReviewID == "" || pend.Memory.Content != "Integration tests need Docker 24+" {
		t.Errorf("update of human memory = %+v", pend)
	}
	s.call("memory_archive", map[string]any{"id": id, "reason": "obsolete"}, nil, &pend)
	if pend.Status != "pending_review" {
		t.Errorf("archive of human memory = %+v", pend)
	}

	// Archive of an agent memory applies directly.
	var other writeOut
	s.call("memory_add", map[string]any{"content": "Temporary workaround for flaky test", "kind": "note"}, nil, &other)
	if msg := s.call("memory_archive", map[string]any{"id": other.Memory.ID}, nil, nil); !strings.Contains(msg, "reason") {
		t.Errorf("archive without reason: %q", msg)
	}
	var arch writeOut
	s.call("memory_archive", map[string]any{"id": other.Memory.ID, "reason": "fixed upstream"}, nil, &arch)
	if arch.Status != "archived" || arch.Memory.Status != "archived" {
		t.Errorf("archive = %+v", arch)
	}

	// memory_get with history.
	var got struct {
		Memory  struct{ Version int } `json:"memory"`
		History []struct {
			Version int    `json:"version"`
			Op      string `json:"op"`
		} `json:"history"`
	}
	s.call("memory_get", map[string]any{"id": id, "include_history": true}, nil, &got)
	if got.Memory.Version != 3 || len(got.History) != 3 || got.History[0].Op != "confirm" {
		t.Errorf("memory_get history = %+v", got)
	}
}

func TestMemoryAddProjectResolution(t *testing.T) {
	e := apitest.New(t)
	repo, err := e.App.Projects.Create(e.Ctx, e.Alice, service.CreateProjectInput{Name: "app",
		Bindings: []service.BindingInput{{Type: domain.BindingGitRemote, Pattern: "github.com/org/app"}}})
	e.Must(err)
	work, err := e.App.Projects.Create(e.Ctx, e.Alice, service.CreateProjectInput{Name: "work",
		Bindings: []service.BindingInput{{Type: domain.BindingPath, Pattern: "/home/me/work"}}})
	e.Must(err)
	agentID, key := e.Agent(e.Alice, "laptop", domain.PermRead|domain.PermWrite, e.Project, repo, work)
	s := connect(t, e, key)

	var out writeOut
	fresh := func() *writeOut { out = writeOut{}; return &out }
	s.call("memory_add", map[string]any{"content": "App uses PostgreSQL 16", "kind": "fact", "repo": "https://github.com/org/app.git"}, nil, fresh())
	if out.Project.ID != repo.ID || !strings.Contains(out.Project.Reason, "git_remote:github.com/org/app") {
		t.Errorf("by repo = %+v", out)
	}
	s.call("memory_add", map[string]any{"content": "Work notes live in docs/", "kind": "fact", "cwd": "/home/me/work/sub/dir"}, nil, fresh())
	if out.Project.ID != work.ID {
		t.Errorf("by cwd = %+v", out)
	}
	// No context: the only global project (personal) is used.
	s.call("memory_add", map[string]any{"content": "I like short commit messages", "kind": "preference"}, nil, fresh())
	if out.Project.ID != e.Project.ID || !strings.Contains(out.Project.Reason, "global") {
		t.Errorf("fallback = %+v", out)
	}
	// Explicit project by name.
	s.call("memory_add", map[string]any{"content": "Explicit target", "kind": "note", "project": "work"}, nil, fresh())
	if out.Project.ID != work.ID {
		t.Errorf("explicit = %+v", out)
	}
	if msg := s.call("memory_add", map[string]any{"content": "x", "kind": "note", "project": "nope"}, nil, nil); !strings.Contains(msg, "not found") {
		t.Errorf("unknown project: %q", msg)
	}

	// Two global writable projects: ambiguous, candidates listed.
	extra, err := e.App.Projects.Create(e.Ctx, e.Alice, service.CreateProjectInput{Name: "scratch"})
	e.Must(err)
	_, err = e.App.Grants.Put(e.Ctx, e.Alice, agentID, extra.ID, domain.PermWrite)
	e.Must(err)
	msg := s.call("memory_add", map[string]any{"content": "Where does this go?", "kind": "note"}, nil, nil)
	if !strings.Contains(msg, "pass project explicitly") || !strings.Contains(msg, "scratch") || !strings.Contains(msg, "personal") {
		t.Errorf("ambiguous: %q", msg)
	}
	var pl struct {
		DefaultWriteProject *struct{ ID string } `json:"default_write_project"`
		DefaultWriteError   string               `json:"default_write_error"`
	}
	s.call("project_list", map[string]any{}, nil, &pl)
	if pl.DefaultWriteProject != nil || pl.DefaultWriteError == "" {
		t.Errorf("project_list without context = %+v", pl)
	}
	s.call("project_list", map[string]any{"repo": "git@github.com:org/app.git"}, nil, &pl)
	if pl.DefaultWriteProject == nil || pl.DefaultWriteProject.ID != repo.ID {
		t.Errorf("project_list with repo = %+v", pl)
	}

	// The harness session id in _meta (Codex style) resolves repo, branch, commit and session.
	now := store.FormatTime(domain.Now())
	_, err = e.App.Store.DB().Exec(`INSERT INTO sessions (id, agent_id, harness, external_id, repo, branch, commit_sha, cwd, started_at, last_seen_at)
		VALUES ('S1', ?, 'codex', 'codex-session-1', 'github.com/org/app', 'feature', '0123456789abcdef0123456789abcdef01234567', '/src/app', ?, ?)`, agentID, now, now)
	e.Must(err)
	meta := map[string]any{"x-codex-turn-metadata": map[string]any{"session_id": "codex-session-1", "turn_id": "t1"}}
	s.call("memory_add", map[string]any{"content": "Session-linked memory", "kind": "note"}, meta, fresh())
	if out.Project.ID != repo.ID || out.Memory.Source.SessionID != "S1" || out.Memory.Source.Branch != "feature" ||
		out.Memory.Source.Commit != "0123456789abcdef0123456789abcdef01234567" || !out.Memory.Source.SessionAccessible ||
		out.Memory.Source.AgentName == "" {
		t.Errorf("via _meta = %+v", out)
	}
	// Explicit commit argument wins over session commit.
	s.call("memory_add", map[string]any{"content": "Explicit commit memory", "kind": "note", "commit": "deadbeef1234"}, meta, fresh())
	if out.Memory.Source.Commit != "deadbeef1234" {
		t.Errorf("explicit commit = %+v", out.Memory.Source)
	}
	// Another agent's session id is not visible.
	_, otherKey := e.Agent(e.Alice, "other", domain.PermWrite, e.Project, repo)
	s2 := connect(t, e, otherKey)
	msg = s2.call("memory_add", map[string]any{"content": "Not linked", "kind": "note"}, meta, fresh())
	if msg != "" || out.Memory.Source.SessionID != "" {
		t.Errorf("foreign session leaked: %q %+v", msg, out)
	}
}

func TestMemoryAddPermissions(t *testing.T) {
	e := apitest.New(t)
	_, key := e.Agent(e.Alice, "reader", domain.PermRead, e.Project)
	s := connect(t, e, key)
	if msg := s.call("memory_add", map[string]any{"content": "x", "kind": "note"}, nil, nil); !strings.Contains(msg, "write permission") {
		t.Errorf("no writable project: %q", msg)
	}
	if msg := s.call("memory_add", map[string]any{"content": "x", "kind": "note", "project": e.Project.ID}, nil, nil); !strings.Contains(msg, "missing write") {
		t.Errorf("explicit project without write: %q", msg)
	}
	m, err := e.App.Memories.Create(e.Ctx, e.Alice, service.CreateMemoryInput{ProjectID: e.Project.ID, Content: "human", Kind: domain.KindFact})
	e.Must(err)
	if msg := s.call("memory_update", map[string]any{"id": m.Memory.ID, "content": "y", "reason": "r"}, nil, nil); !strings.Contains(msg, "missing update") {
		t.Errorf("update without permission: %q", msg)
	}

	// Raw JSON-RPC, as curl would send it (stateless server, no initialize).
	req, _ := http.NewRequest("POST", e.Server.URL+"/mcp", strings.NewReader(
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"project_list","arguments":{}}}`))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	e.Must(err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(b), e.Project.ID) || !strings.Contains(string(b), `"id":7`) {
		t.Errorf("raw tools/call: %d %s", resp.StatusCode, b)
	}
}
