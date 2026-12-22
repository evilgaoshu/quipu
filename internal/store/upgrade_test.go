package store_test

// Upgrade (roll-forward) test, issue #28: databases created and filled by
// every released quipu binary listed in testdata/released-versions.txt are
// migrated with the current code and then read and written through the
// public API. See docs/compatibility.md ("Database migrations").
//
// Fixtures live in testdata/upgrade/v<version>/ (quipu.db.gz and
// manifest.json, produced by testdata/upgrade/seed.sh with the release
// binary). Set QUIPU_UPGRADE_FIXTURES to a directory with the same layout to
// test freshly generated fixtures instead (the CI "upgrade" job downloads
// each release from GitHub and does this).

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/server"
	"github.com/evilgaoshu/quipu/internal/store"
)

type upgradeManifest struct {
	Version   string            `json:"version"`
	Username  string            `json:"username"`
	Password  string            `json:"password"`
	AgentKey  string            `json:"agent_key"`
	IDs       map[string]string `json:"ids"`
	Snapshots []struct {
		Path string          `json:"path"`
		Body json.RawMessage `json:"body"`
	} `json:"snapshots"`
}

// volatileKeys change on reads or logins and are not compared.
var volatileKeys = map[string]bool{
	"last_used_at": true, "use_count": true, "last_seen_at": true,
	"csrf_token": true, "session_expires_at": true,
}

func releasedVersions(t *testing.T) []string {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "released-versions.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		if line != "" {
			out = append(out, strings.TrimPrefix(line, "v"))
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if len(out) == 0 {
		t.Fatal("released-versions.txt lists no versions")
	}
	return out
}

func TestUpgradeFromReleasedVersions(t *testing.T) {
	for _, v := range releasedVersions(t) {
		t.Run("v"+v, func(t *testing.T) { testUpgrade(t, v) })
	}
}

// fixtureDB copies the fixture database of version v into home/quipu.db.
func fixtureDB(t *testing.T, v, home string) *upgradeManifest {
	t.Helper()
	dir := filepath.Join("testdata", "upgrade", "v"+v)
	if root := os.Getenv("QUIPU_UPGRADE_FIXTURES"); root != "" {
		dir = filepath.Join(root, "v"+v)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatalf("no upgrade fixture for %s (generate it with testdata/upgrade/seed.sh, see docs/compatibility.md): %v", v, err)
	}
	var man upgradeManifest
	if err := json.Unmarshal(raw, &man); err != nil {
		t.Fatal(err)
	}
	if man.Version != v {
		t.Fatalf("fixture %s was made by quipu %s", dir, man.Version)
	}
	var db []byte
	if gz, err := os.ReadFile(filepath.Join(dir, "quipu.db.gz")); err == nil {
		zr, err := gzip.NewReader(bytes.NewReader(gz))
		if err != nil {
			t.Fatal(err)
		}
		if db, err = io.ReadAll(zr); err != nil {
			t.Fatal(err)
		}
	} else if db, err = os.ReadFile(filepath.Join(dir, "quipu.db")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "quipu.db"), db, 0o600); err != nil {
		t.Fatal(err)
	}
	return &man
}

// apiClient talks to the test server as a session user or an agent.
type apiClient struct {
	t    *testing.T
	base string
	hc   *http.Client
	csrf string
	key  string
}

func (c *apiClient) do(method, path string, body any, want int) []byte {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.csrf != "" && method != http.MethodGet {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		c.t.Fatalf("%s %s: status %d, want %d: %s", method, path, resp.StatusCode, want, b)
	}
	return b
}

func (c *apiClient) json(method, path string, body any, want int, out any) {
	c.t.Helper()
	b := c.do(method, path, body, want)
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			c.t.Fatalf("%s %s: %v: %s", method, path, err, b)
		}
	}
}

func login(t *testing.T, base, username, password string) *apiClient {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &apiClient{t: t, base: base, hc: &http.Client{Jar: jar}}
	var out struct {
		CSRF string `json:"csrf_token"`
	}
	c.json("POST", "/v1/auth/login", map[string]string{"username": username, "password": password}, 200, &out)
	c.csrf = out.CSRF
	return c
}

// subset reports where new lacks or changed a value of old. Objects may
// gain keys; arrays of objects with an "id" are matched by id (lists may
// grow), other arrays element by element (except user project role-ceiling
// perms when allowExtraPerms is set, which may append "sessions").
func subset(path string, old, cur any, diffs *[]string) {
	subsetOpts(path, old, cur, false, diffs)
}

func subsetOpts(path string, old, cur any, allowExtraPerms bool, diffs *[]string) {
	switch o := old.(type) {
	case map[string]any:
		n, ok := cur.(map[string]any)
		if !ok {
			*diffs = append(*diffs, fmt.Sprintf("%s: was an object, now %T", path, cur))
			return
		}
		for k, ov := range o {
			if volatileKeys[k] {
				continue
			}
			nv, ok := n[k]
			if !ok {
				*diffs = append(*diffs, fmt.Sprintf("%s.%s: field removed (was %v)", path, k, ov))
				continue
			}
			if allowExtraPerms && k == "perms" {
				if isPermsSupersetWithSessions(ov, nv) {
					continue
				}
			}
			subsetOpts(path+"."+k, ov, nv, allowExtraPerms, diffs)
		}
	case []any:
		n, ok := cur.([]any)
		if !ok {
			*diffs = append(*diffs, fmt.Sprintf("%s: was an array, now %T", path, cur))
			return
		}
		if byID := indexByID(n); byID != nil && indexByID(o) != nil {
			for _, ov := range o {
				id := ov.(map[string]any)["id"]
				nv, ok := byID[fmt.Sprint(id)]
				if !ok {
					*diffs = append(*diffs, fmt.Sprintf("%s[id=%v]: missing", path, id))
					continue
				}
				subsetOpts(fmt.Sprintf("%s[id=%v]", path, id), ov, nv, allowExtraPerms, diffs)
			}
			return
		}
		if len(n) != len(o) {
			*diffs = append(*diffs, fmt.Sprintf("%s: %d elements, was %d", path, len(n), len(o)))
			return
		}
		for i := range o {
			subsetOpts(fmt.Sprintf("%s[%d]", path, i), o[i], n[i], allowExtraPerms, diffs)
		}
	default:
		if !reflect.DeepEqual(old, cur) {
			*diffs = append(*diffs, fmt.Sprintf("%s: %v, was %v", path, cur, old))
		}
	}
}

func isPermsSupersetWithSessions(old, cur any) bool {
	oa, ok1 := old.([]any)
	na, ok2 := cur.([]any)
	if !ok1 || !ok2 || len(na) != len(oa)+1 {
		return false
	}
	for i := range oa {
		if oa[i] == "sessions" || !reflect.DeepEqual(oa[i], na[i]) {
			return false
		}
	}
	return na[len(oa)] == "sessions"
}

func indexByID(a []any) map[string]any {
	out := map[string]any{}
	for _, v := range a {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		id, ok := m["id"]
		if !ok {
			return nil
		}
		out[fmt.Sprint(id)] = m
	}
	return out
}

func testUpgrade(t *testing.T, version string) {
	ctx := context.Background()
	home := t.TempDir()
	man := fixtureDB(t, version, home)
	id := func(k string) string {
		v := man.IDs[k]
		if v == "" {
			t.Fatalf("manifest has no id %q", k)
		}
		return v
	}
	dbPath := filepath.Join(home, "quipu.db")

	// What the old binary left behind.
	old, err := store.Open(ctx, dbPath, store.Options{SkipMigrate: true})
	if err != nil {
		t.Fatal(err)
	}
	oldSchema, err := old.SchemaVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := old.PendingMigrations(ctx)
	if err != nil {
		t.Fatalf("released migrations were modified: %v", err)
	}
	old.Close()

	cfg := config.Default(home)
	a, err := app.New(ctx, cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("open and migrate the %s database: %v", version, err)
	}
	closed := false
	defer func() {
		if !closed {
			a.Close()
		}
	}()
	rep := a.Store.OpenReport()
	if len(rep.Applied) != len(pending) {
		t.Errorf("applied %v, %d migrations were pending", rep.Applied, len(pending))
	}
	if len(pending) > 0 {
		if want := dbPath + ".bak-" + oldSchema + "-"; !strings.HasPrefix(rep.Backup, want) {
			t.Errorf("backup = %q, want %s<time>", rep.Backup, want)
		} else if _, err := os.Stat(rep.Backup); err != nil {
			t.Errorf("backup missing: %v", err)
		}
	}
	if p, err := a.Store.PendingMigrations(ctx); err != nil || len(p) != 0 {
		t.Fatalf("still pending after open: %v %v", p, err)
	}

	srv := httptest.NewServer(server.Handler(a))
	defer srv.Close()

	// Password hashes and API key hashes from the old release still work.
	alice := login(t, srv.URL, man.Username, man.Password)
	agent := &apiClient{t: t, base: srv.URL, hc: http.DefaultClient, key: man.AgentKey}
	var me struct {
		Principal struct {
			AgentID string `json:"agent_id"`
		} `json:"principal"`
	}
	agent.json("GET", "/v1/auth/me", nil, 200, &me)
	if me.Principal.AgentID != id("agent") {
		t.Errorf("agent key authenticates as %q", me.Principal.AgentID)
	}

	// Every field the old release returned is still there with the same value.
	for _, s := range man.Snapshots {
		var oldBody, newBody any
		if err := json.Unmarshal(s.Body, &oldBody); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(alice.do("GET", s.Path, nil, 200), &newBody); err != nil {
			t.Fatal(err)
		}
		var diffs []string
		// User project responses return the owner's role ceiling, which gained
		// the opt-in "sessions" bit in v1.2; stored agent grants stay exact.
		allowExtraPerms := s.Path == "/v1/projects" || strings.HasPrefix(s.Path, "/v1/projects/")
		subsetOpts("", oldBody, newBody, allowExtraPerms, &diffs)
		if len(diffs) > 0 {
			sort.Strings(diffs)
			t.Errorf("GET %s differs from quipu %s:\n  %s", s.Path, version, strings.Join(diffs, "\n  "))
		}
	}

	// Writes on migrated data.
	type memory struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
		Status  string `json:"status"`
		Trust   string `json:"trust"`
		Content string `json:"content"`
	}
	var m memory
	alice.json("GET", "/v1/memories/"+id("edited_memory"), nil, 200, &m)
	alice.json("PATCH", "/v1/memories/"+id("edited_memory"), map[string]any{
		"content": m.Content + " Squash fixups before merging.", "expected_version": m.Version, "reason": "upgrade test"}, 200, &m)
	if m.Version < 3 {
		t.Errorf("edited memory version %d", m.Version)
	}
	alice.json("POST", "/v1/projects/"+id("personal_project")+"/memories", map[string]any{
		"content": "Written after the upgrade.", "kind": "note"}, 201, &m)
	alice.json("POST", "/v1/reviews/"+id("pending_review")+"/approve", map[string]any{"note": "after upgrade"}, 200, nil)
	alice.json("GET", "/v1/memories/"+id("pending_memory"), nil, 200, &m)
	if m.Status != "active" || m.Trust != "human" {
		t.Errorf("approved memory: %+v", m)
	}
	alice.json("POST", "/v1/memories/"+id("restored_memory")+"/delete", map[string]any{"reason": "again"}, 200, nil)
	alice.json("POST", "/v1/memories/"+id("restored_memory")+"/restore", map[string]any{"version": 0}, 200, &m)
	if m.Status != "active" {
		t.Errorf("restored memory: %+v", m)
	}
	agent.json("PATCH", "/v1/memories/"+id("agent_memory"), map[string]any{
		"content": "The importer test needs TZ=UTC and LANG=C.", "reason": "found another"}, 200, nil)

	// Keyword search and list filters over migrated rows (FTS index intact).
	var found struct {
		Items []struct {
			Memory memory `json:"memory"`
		} `json:"items"`
	}
	alice.json("POST", "/v1/search", map[string]any{"query": "remote build machine"}, 200, &found)
	if len(found.Items) == 0 || found.Items[0].Memory.ID != id("pinned_memory") {
		t.Errorf("search: %+v", found)
	}
	var list struct {
		Items []memory `json:"items"`
	}
	alice.json("GET", "/v1/projects/"+id("personal_project")+"/memories?q=Conventional", nil, 200, &list)
	if len(list.Items) != 1 || list.Items[0].ID != id("edited_memory") {
		t.Errorf("keyword list: %+v", list)
	}

	// The old harness session continues; a new agent and key can be made.
	agent.json("POST", "/v1/hooks/claude-code", map[string]any{"session_id": id("session_external_id"), "cwd": "/srv/upgrade",
		"hook_event_name": "UserPromptSubmit", "prompt": "where do builds run?"}, 200, nil)
	var sessions struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	alice.json("GET", "/v1/sessions", nil, 200, &sessions)
	if len(sessions.Items) != 1 || sessions.Items[0].ID != id("session") {
		t.Errorf("sessions: %+v", sessions)
	}
	var ag struct {
		ID string `json:"id"`
	}
	alice.json("POST", "/v1/agents", map[string]any{"name": "after-upgrade"}, 201, &ag)
	alice.json("POST", "/v1/agents/"+ag.ID+"/keys", nil, 201, nil)
	login(t, srv.URL, "bob", man.Password).json("GET", "/v1/teams/"+id("team"), nil, 200, nil)
	if exp := alice.do("GET", "/v1/export?format=quipu-jsonl", nil, 200); !bytes.Contains(exp, []byte(id("repo_memory"))) {
		t.Error("export lacks a migrated memory")
	}

	// MCP over the migrated data.
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "upgrade-test", Version: "0"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer(man.AgentKey)}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "memory_get", Arguments: map[string]any{"id": id("pinned_memory"), "include_history": true}})
	if err != nil || res.IsError {
		t.Fatalf("memory_get: %v %+v", err, res)
	}
	cs.Close()

	// Reopening the migrated database is a no-op.
	srv.Close()
	a.Close()
	closed = true
	a2, err := app.New(ctx, cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer a2.Close()
	if r := a2.Store.OpenReport(); len(r.Applied) != 0 || r.Backup != "" {
		t.Errorf("second open: %+v", r)
	}
}

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}
