package hooks_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/api/hooks"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/mcpserver"
	"github.com/evilgaoshu/quipu/internal/search"
	"github.com/evilgaoshu/quipu/internal/service"
)

func mcpCall(t *testing.T, baseURL, key, tool string, args map[string]any, dst any) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  map[string]any{"name": tool, "arguments": args},
	})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest("POST", baseURL+"/mcp", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("MCP %s: status %d", tool, resp.StatusCode)
	}
	var env struct {
		Result struct {
			IsError           bool            `json:"isError"`
			StructuredContent json.RawMessage `json:"structuredContent"`
			Content           []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		t.Fatal(err)
	}
	if env.Error != nil {
		t.Fatalf("MCP %s JSON-RPC error: %s", tool, env.Error.Message)
	}
	if env.Result.IsError {
		msg := ""
		if len(env.Result.Content) > 0 {
			msg = env.Result.Content[0].Text
		}
		t.Fatalf("MCP %s tool error: %s", tool, msg)
	}
	if dst != nil {
		raw := env.Result.StructuredContent
		if len(raw) == 0 && len(env.Result.Content) > 0 {
			raw = []byte(env.Result.Content[0].Text)
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			t.Fatalf("MCP %s decode %s: %v", tool, raw, err)
		}
	}
}

func TestProvenanceHookExtractRetentionAndVersions(t *testing.T) {
	const commitSHA = "daed53e0123456789abcdef0123456789abcdef0"
	f := setup(t, func(c *config.Config) {
		c.Capture.Retain = config.RetainDays
		c.Capture.RetainDays = 7
	})
	// Write a loose ref for main so loopback ReadGit resolves the commit SHA.
	if err := os.MkdirAll(filepath.Join(f.repoDir, ".git", "refs", "heads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.repoDir, ".git", "refs", "heads", "main"), []byte(commitSHA+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	f.llm.ChatReply = `{"memories":[{"op":"add","target_id":null,"kind":"procedure","content":"Run make check before opening a PR.","mode":"auto","target":"project","confidence":0.95,"evidence":"always run make check; token AKIAFAKEEXAMPLE12345","conflicts_with":[],"reason":"stated"}]}`
	f.hook("UserPromptSubmit", map[string]any{"prompt": "always run make check before opening a PR"}).Want(http.StatusOK)
	f.hook("SessionEnd", map[string]any{"last_assistant_message": "Noted."}).Want(http.StatusOK)
	drain(t, f)

	sess := onlySession(t, f)
	if sess.Commit != commitSHA {
		t.Fatalf("session commit = %q, want %q", sess.Commit, commitSHA)
	}
	alice := f.Login("alice", apitest.Password)
	var sd hooks.SessionDetail
	alice.Do("GET", "/v1/sessions/"+sess.ID, nil).Want(http.StatusOK).JSON(&sd)
	if sd.Commit != commitSHA {
		t.Fatalf("session detail commit = %q, want %q", sd.Commit, commitSHA)
	}

	// Owner sees full provenance including commit, agent_name, session link, and redacted excerpt.
	var page struct {
		Items []domain.Memory `json:"items"`
	}
	alice.Do("GET", "/v1/memories", nil).Want(http.StatusOK).JSON(&page)
	if len(page.Items) != 1 {
		t.Fatalf("expected 1 memory, got %d", len(page.Items))
	}
	m := page.Items[0]
	if m.Source.SessionID != sess.ID || !m.Source.SessionAccessible ||
		m.Source.AgentID != f.agentID || m.Source.AgentName != "claude" ||
		m.Source.Harness != "claude-code" || m.Source.Repo != "github.com/acme/widgets" ||
		m.Source.Branch != "main" || m.Source.Commit != commitSHA ||
		m.Source.ExcerptStatus != domain.ExcerptAvailable ||
		strings.Contains(m.Source.Excerpt, "AKIA") || !strings.Contains(m.Source.Excerpt, "[REDACTED:aws_access_key]") ||
		len(m.Redactions) == 0 {
		t.Fatalf("unexpected memory provenance: %+v redactions=%v", m.Source, m.Redactions)
	}

	// Version snapshot in DB and via API must NOT hold a copy of the session excerpt.
	var versions struct {
		Items []struct {
			Snapshot domain.Memory `json:"snapshot"`
		} `json:"items"`
	}
	alice.Do("GET", "/v1/memories/"+m.ID+"/versions", nil).Want(http.StatusOK).JSON(&versions)
	if len(versions.Items) != 1 || versions.Items[0].Snapshot.Source.Excerpt != "" {
		t.Fatalf("version snapshot leaked session excerpt: %+v", versions.Items)
	}
	var rawSnap string
	if err := f.App.Store.DB().QueryRow(`SELECT snapshot FROM memory_versions WHERE memory_id = ?`, m.ID).Scan(&rawSnap); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rawSnap, "always run make check") || strings.Contains(rawSnap, "REDACTED") {
		t.Fatalf("raw memory_versions.snapshot stored session excerpt: %s", rawSnap)
	}

	// Retention expiry: advance MemoryService clock past 7 days -> read-time hides excerpt immediately.
	future := time.Now().UTC().AddDate(0, 0, 8)
	f.App.Memories.SetClock(func() time.Time { return future })
	var expired domain.Memory
	alice.Do("GET", "/v1/memories/"+m.ID, nil).Want(http.StatusOK).JSON(&expired)
	if expired.Source.Excerpt != "" || expired.Source.ExcerptStatus != domain.ExcerptExpired ||
		expired.Source.SessionID != sess.ID || !expired.Source.SessionAccessible ||
		expired.Source.Commit != commitSHA || len(expired.Redactions) != 0 {
		t.Fatalf("expired read = %+v redactions=%v", expired.Source, expired.Redactions)
	}

	// Physical retention sweep wipes source_excerpt in SQLite while keeping reference.
	if _, err := f.App.Store.ClearExpiredMemoryExcerpts(f.Ctx, future, false, future.AddDate(0, 0, -7)); err != nil {
		t.Fatal(err)
	}
	var dbExcerpt string
	var dbSessID string
	if err := f.App.Store.DB().QueryRow(`SELECT source_excerpt, COALESCE(source_session_id, '') FROM memories WHERE id = ?`, m.ID).
		Scan(&dbExcerpt, &dbSessID); err != nil {
		t.Fatal(err)
	}
	if dbExcerpt != "" || dbSessID != sess.ID {
		t.Fatalf("after sweep: dbExcerpt=%q dbSessID=%q", dbExcerpt, dbSessID)
	}
}

func TestProvenanceRetainNoneDropsExcerptImmediately(t *testing.T) {
	const commitSHA = "11223344556677889900aabbccddeeff00112233"
	f := setup(t, func(c *config.Config) {
		c.Capture.Retain = config.RetainNone
	})
	f.llm.ChatReply = `{"memories":[{"op":"add","target_id":null,"kind":"preference","content":"Prefer concise replies.","mode":"auto","target":"personal","confidence":0.9,"evidence":"please keep replies short","conflicts_with":[],"reason":"stated"}]}`
	f.hook("UserPromptSubmit", map[string]any{
		"prompt": "please keep replies short",
		"quipu":  map[string]any{"repo": "github.com/acme/widgets", "branch": "feat/x", "commit": commitSHA},
	}).Want(http.StatusOK)
	f.hook("SessionEnd", map[string]any{
		"last_assistant_message": "Sure.",
		"quipu":                  map[string]any{"repo": "github.com/acme/widgets", "branch": "feat/x", "commit": commitSHA},
	}).Want(http.StatusOK)
	drain(t, f)

	sess := onlySession(t, f)
	alice := f.Login("alice", apitest.Password)
	var page struct {
		Items []domain.Memory `json:"items"`
	}
	alice.Do("GET", "/v1/memories", nil).Want(http.StatusOK).JSON(&page)
	if len(page.Items) != 1 {
		t.Fatalf("expected 1 memory, got %d", len(page.Items))
	}
	m := page.Items[0]
	if m.Source.Excerpt != "" || m.Source.ExcerptStatus != domain.ExcerptExpired ||
		m.Source.SessionID != sess.ID || !m.Source.SessionAccessible ||
		m.Source.Commit != commitSHA || m.Source.Branch != "feat/x" {
		t.Fatalf("retain=none memory source = %+v", m.Source)
	}
	var dbExcerpt string
	if err := f.App.Store.DB().QueryRow(`SELECT source_excerpt FROM memories WHERE id = ?`, m.ID).Scan(&dbExcerpt); err != nil {
		t.Fatal(err)
	}
	if dbExcerpt != "" {
		t.Fatalf("retain=none stored non-empty source_excerpt in DB: %q", dbExcerpt)
	}
}

func TestProvenanceDeleteAgentClearsOrphanedExcerpts(t *testing.T) {
	f := setup(t)
	f.llm.ChatReply = `{"memories":[{"op":"add","target_id":null,"kind":"fact","content":"Uses modernc sqlite.","mode":"auto","target":"project","confidence":0.9,"evidence":"we switched to modernc sqlite","conflicts_with":[],"reason":"fact"}]}`
	f.hook("UserPromptSubmit", map[string]any{"prompt": "we switched to modernc sqlite"}).Want(http.StatusOK)
	f.hook("SessionEnd", map[string]any{"last_assistant_message": "ok"}).Want(http.StatusOK)
	drain(t, f)

	alice := f.Login("alice", apitest.Password)
	var page struct {
		Items []domain.Memory `json:"items"`
	}
	alice.Do("GET", "/v1/memories", nil).Want(http.StatusOK).JSON(&page)
	if len(page.Items) != 1 || page.Items[0].Source.Excerpt == "" {
		t.Fatalf("expected excerpt before agent delete: %+v", page.Items)
	}
	memID := page.Items[0].ID

	// Deleting the agent cascades sessions and must clear orphaned session excerpts.
	alice.Do("DELETE", "/v1/agents/"+f.agentID, nil).Want(http.StatusNoContent)
	var after domain.Memory
	alice.Do("GET", "/v1/memories/"+memID, nil).Want(http.StatusOK).JSON(&after)
	if after.Source.Excerpt != "" || after.Source.ExcerptStatus != domain.ExcerptExpired || after.Source.SessionID != "" {
		t.Fatalf("after agent delete: %+v", after.Source)
	}
}

func TestProvenanceSessionPermissionsAcrossRESTAndMCP(t *testing.T) {
	const commitSHA = "abcdef0123456789abcdef0123456789abcdef01"
	f := setup(t)

	// Create team with Alice (owner), Carol (team admin + instance admin), Bob (member).
	carolUser, err := f.App.Users.CreateWithProject(f.Ctx, f.Alice, service.AdminCreateUserInput{
		Username: "carol", DisplayName: "Carol", IsAdmin: true, Password: apitest.Password,
	})
	f.Must(err)
	if err := f.App.Store.SetMustChangePassword(f.Ctx, carolUser.ID, false); err != nil {
		t.Fatal(err)
	}
	bobUser, err := f.App.Users.CreateWithProject(f.Ctx, f.Alice, service.AdminCreateUserInput{
		Username: "bob", DisplayName: "Bob", IsAdmin: false, Password: apitest.Password,
	})
	f.Must(err)
	if err := f.App.Store.SetMustChangePassword(f.Ctx, bobUser.ID, false); err != nil {
		t.Fatal(err)
	}
	bobP := service.PrincipalFor(bobUser)
	carolP := service.PrincipalFor(carolUser)

	team, err := f.App.Teams.Create(f.Ctx, f.Alice, service.CreateTeamInput{Name: "eng"})
	f.Must(err)
	_, err = f.App.Teams.AddMember(f.Ctx, f.Alice, team.ID, carolUser.ID, domain.RoleAdmin)
	f.Must(err)
	_, err = f.App.Teams.AddMember(f.Ctx, f.Alice, team.ID, bobUser.ID, domain.RoleMember)
	f.Must(err)

	teamProj, err := f.App.Projects.Create(f.Ctx, f.Alice, service.CreateProjectInput{
		Name: "eng-repo", Kind: domain.ProjectTeam, TeamID: team.ID,
		Bindings: []service.BindingInput{{Type: domain.BindingGitRemote, Pattern: "github.com/acme/widgets"}},
	})
	f.Must(err)
	// Grant Alice's primary agent, Alice's second agent, and Bob's agent access to the team project.
	_, err = f.App.Grants.Put(f.Ctx, f.Alice, f.agentID, teamProj.ID, domain.PermRead|domain.PermInject|domain.PermWrite)
	f.Must(err)
	_, aliceAgent2Key := f.Agent(f.Alice, "claude-2", domain.PermRead, teamProj)
	_, bobAgentKey := f.Agent(bobP, "bob-agent", domain.PermRead, teamProj)

	// Extract a memory into the team project (team default extraction=review -> pending memory + review).
	f.llm.ChatReply = `{"memories":[{"op":"add","target_id":null,"kind":"fact","content":"Staging runs Postgres 16 with WAL archiving.","mode":"auto","target":"project","confidence":0.95,"evidence":"staging uses postgres 16; key AKIAFAKEEXAMPLE99999","conflicts_with":[],"reason":"infra fact"}]}`
	f.hook("UserPromptSubmit", map[string]any{
		"prompt": "staging uses postgres 16",
		"quipu":  map[string]any{"repo": "github.com/acme/widgets", "branch": "main", "commit": commitSHA},
	}).Want(http.StatusOK)
	f.hook("SessionEnd", map[string]any{"last_assistant_message": "Recorded."}).Want(http.StatusOK)
	drain(t, f)

	sess := onlySession(t, f)
	alice := f.Login("alice", apitest.Password)
	carol := f.Login("carol", apitest.Password)
	bob := f.Login("bob", apitest.Password)

	// 1. Before approval: Carol (team admin + instance admin) inspects GET /v1/reviews.
	//    Carol sees metadata + restricted excerpt_status, NEVER the verbatim excerpt!
	var revPage struct {
		Items []service.ReviewView `json:"items"`
	}
	carol.Do("GET", "/v1/reviews?project_id="+teamProj.ID, nil).Want(http.StatusOK).JSON(&revPage)
	if len(revPage.Items) != 1 || revPage.Items[0].Current == nil {
		t.Fatalf("expected 1 pending review, got %+v", revPage.Items)
	}
	revMem := revPage.Items[0].Current
	if revMem.Source.SessionID != sess.ID || revMem.Source.Commit != commitSHA ||
		revMem.Source.AgentName != "claude" || revMem.Source.SessionAccessible ||
		revMem.Source.Excerpt != "" || revMem.Source.ExcerptStatus != domain.ExcerptRestricted ||
		len(revMem.Redactions) != 0 {
		t.Fatalf("team admin review leaked excerpt or wrong metadata: %+v redactions=%v", revMem.Source, revMem.Redactions)
	}
	memID := revMem.ID

	// Approve the review so the memory becomes active (and searchable).
	alice.Do("POST", "/v1/reviews/"+revPage.Items[0].ID+"/approve", map[string]any{"note": "ok"}).Want(http.StatusOK)

	// 2. Helper to assert restricted vs full visibility.
	checkRestricted := func(label string, m domain.Memory) {
		t.Helper()
		if m.Source.SessionID != sess.ID || m.Source.AgentID != f.agentID ||
			m.Source.AgentName != "claude" || m.Source.Harness != "claude-code" ||
			m.Source.Branch != "main" || m.Source.Commit != commitSHA {
			t.Errorf("%s: missing provenance metadata: %+v", label, m.Source)
		}
		if m.Source.SessionAccessible {
			t.Errorf("%s: session_accessible must be false", label)
		}
		if m.Source.Excerpt != "" {
			t.Errorf("%s: leaked excerpt %q", label, m.Source.Excerpt)
		}
		if m.Source.ExcerptStatus != domain.ExcerptRestricted {
			t.Errorf("%s: excerpt_status = %q, want restricted", label, m.Source.ExcerptStatus)
		}
		if len(m.Redactions) != 0 {
			t.Errorf("%s: leaked redactions %v from restricted excerpt", label, m.Redactions)
		}
	}
	checkAllowed := func(label string, m domain.Memory) {
		t.Helper()
		if !m.Source.SessionAccessible || m.Source.ExcerptStatus != domain.ExcerptAvailable ||
			!strings.Contains(m.Source.Excerpt, "[REDACTED:aws_access_key]") ||
			strings.Contains(m.Source.Excerpt, "AKIA") || m.Source.Commit != commitSHA ||
			m.Source.AgentName != "claude" {
			t.Errorf("%s: expected full provenance with redacted excerpt, got %+v", label, m.Source)
		}
	}

	// 3. REST GET /v1/memories/{id}, GET /v1/memories, POST /v1/search for Alice, Bob, Carol.
	var aliceGot, bobGot, carolGot domain.Memory
	alice.Do("GET", "/v1/memories/"+memID, nil).Want(http.StatusOK).JSON(&aliceGot)
	checkAllowed("alice detail", aliceGot)

	bob.Do("GET", "/v1/memories/"+memID, nil).Want(http.StatusOK).JSON(&bobGot)
	checkRestricted("bob detail", bobGot)

	carol.Do("GET", "/v1/memories/"+memID, nil).Want(http.StatusOK).JSON(&carolGot)
	checkRestricted("carol (team+instance admin) detail", carolGot)

	var listPage struct {
		Items []domain.Memory `json:"items"`
	}
	bob.Do("GET", "/v1/memories?project_id="+teamProj.ID, nil).Want(http.StatusOK).JSON(&listPage)
	if len(listPage.Items) != 1 {
		t.Fatalf("bob list count = %d", len(listPage.Items))
	}
	checkRestricted("bob list", listPage.Items[0])

	var sr search.Result
	bob.Do("POST", "/v1/search", map[string]any{"query": "Postgres 16", "project_ids": []string{teamProj.ID}}).Want(http.StatusOK).JSON(&sr)
	if len(sr.Items) != 1 {
		t.Fatalf("bob search count = %d", len(sr.Items))
	}
	checkRestricted("bob search", *sr.Items[0].Memory)

	// 4. MCP memory_get & memory_search: writing agent sees excerpt; sibling agent & Bob's agent do NOT!
	var mg mcpserver.MemoryGetOutput
	mcpCall(t, f.Server.URL, f.key, "memory_get", map[string]any{"id": memID}, &mg)
	if !mg.Memory.Source.SessionAccessible || mg.Memory.Source.ExcerptStatus != "available" ||
		!strings.Contains(mg.Memory.Source.Excerpt, "[REDACTED:aws_access_key]") ||
		mg.Memory.Source.Commit != commitSHA || mg.Memory.Source.AgentName != "claude" {
		t.Fatalf("owner agent MCP memory_get = %+v", mg.Memory.Source)
	}

	for _, tc := range []struct {
		name string
		key  string
	}{
		{"alice sibling agent", aliceAgent2Key},
		{"bob agent", bobAgentKey},
	} {
		var out mcpserver.MemoryGetOutput
		mcpCall(t, f.Server.URL, tc.key, "memory_get", map[string]any{"id": memID}, &out)
		if out.Memory.Source.SessionID != sess.ID || out.Memory.Source.Commit != commitSHA ||
			out.Memory.Source.AgentName != "claude" || out.Memory.Source.SessionAccessible ||
			out.Memory.Source.Excerpt != "" || out.Memory.Source.ExcerptStatus != "restricted" ||
			len(out.Memory.Redactions) != 0 {
			t.Errorf("%s MCP memory_get = %+v redactions=%v", tc.name, out.Memory.Source, out.Memory.Redactions)
		}
		var ms mcpserver.MemorySearchOutput
		mcpCall(t, f.Server.URL, tc.key, "memory_search", map[string]any{"query": "Postgres 16"}, &ms)
		if len(ms.Results) != 1 {
			t.Fatalf("%s MCP memory_search count = %d", tc.name, len(ms.Results))
		}
		src := ms.Results[0].Memory.Source
		if src.Excerpt != "" || src.ExcerptStatus != "restricted" || src.SessionAccessible || src.Commit != commitSHA {
			t.Errorf("%s MCP memory_search = %+v", tc.name, src)
		}
	}

	// Silence unused principal lint if needed.
	_ = carolP
}
