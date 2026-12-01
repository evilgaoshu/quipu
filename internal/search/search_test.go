package search_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/index"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/provider/providertest"
	"github.com/evilgaoshu/quipu/internal/search"
	"github.com/evilgaoshu/quipu/internal/service"
)

const testKey = "test-key"

type fx struct {
	a       *app.App
	srv     *providertest.Server
	user    *domain.Principal
	project *domain.Project
	home    string
}

func embeddingConfig(srv *providertest.Server, providerName string) config.EmbeddingConfig {
	return config.EmbeddingConfig{Provider: providerName, BaseURL: srv.URL, APIKey: testKey, Model: "gemini-embedding-2", Dim: 768}
}

func newFx(t *testing.T, embed bool) *fx {
	t.Helper()
	srv := providertest.New(testKey)
	t.Cleanup(srv.Close)
	home := t.TempDir()
	f := &fx{srv: srv, home: home}
	f.a = f.open(t, func(c *config.Config) {
		if embed {
			c.Embedding = embeddingConfig(srv, "gemini")
		}
	})
	res, err := f.a.Users.Bootstrap(context.Background(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	f.user, f.project = service.PrincipalFor(res.User), res.Project
	return f
}

func (f *fx) open(t *testing.T, mod func(*config.Config)) *app.App {
	t.Helper()
	cfg := config.Default(f.home)
	if mod != nil {
		mod(cfg)
	}
	a, err := app.New(context.Background(), cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if err := a.Search.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return a
}

// drain runs ready jobs until none are left.
func drain(t *testing.T, a *app.App) {
	t.Helper()
	for i := 0; i < 1000; i++ {
		n, err := a.Jobs.RunOnce(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			return
		}
	}
	t.Fatal("jobs did not drain")
}

func (f *fx) add(t *testing.T, p *domain.Principal, projectID, content string, kind domain.MemoryKind) *domain.Memory {
	t.Helper()
	res, err := f.a.Memories.Create(context.Background(), p, service.CreateMemoryInput{ProjectID: projectID, Content: content, Kind: kind})
	if err != nil {
		t.Fatal(err)
	}
	return res.Memory
}

func ids(res *search.Result) []string {
	var out []string
	for _, it := range res.Items {
		out = append(out, it.Memory.Content)
	}
	return out
}

func contains(res *search.Result, content string) bool {
	for _, it := range res.Items {
		if it.Memory.Content == content {
			return true
		}
	}
	return false
}

func TestKeywordModeWithoutEmbedder(t *testing.T) {
	f := newFx(t, false)
	ctx := context.Background()
	f.add(t, f.user, f.project.ID, "SQLite database is locked under concurrent tests", domain.KindFact)
	f.add(t, f.user, f.project.ID, "金额字段统一用 DECIMAL(18,4)", domain.KindDecision)
	drain(t, f.a) // index jobs succeed as no-ops
	res, err := f.a.Search.Search(ctx, f.user, search.Request{Query: "database locked"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != search.ModeKeyword || len(res.Items) != 1 || res.Items[0].Signals.FTSRank != 1 || res.Items[0].Signals.VectorRank != 0 {
		t.Fatalf("res = %+v", res)
	}
	res, _ = f.a.Search.Search(ctx, f.user, search.Request{Query: "金额字段"})
	if len(res.Items) != 1 {
		t.Errorf("CJK keyword: %v", ids(res))
	}
	// Not every term matches: AND finds nothing, the OR fallback finds the
	// memory and marks it partial.
	res, _ = f.a.Search.Search(ctx, f.user, search.Request{Query: "why is the database locked"})
	if len(res.Items) != 1 || !res.Items[0].Signals.FTSPartial || res.Items[0].Signals.FTSRank != 1 {
		t.Errorf("OR fallback: %+v", res.Items)
	}
	res, _ = f.a.Search.Search(ctx, f.user, search.Request{Query: "database locked"})
	if len(res.Items) != 1 || res.Items[0].Signals.FTSPartial {
		t.Errorf("AND hit marked partial: %+v", res.Items)
	}
	st, err := f.a.Search.IndexStatus(ctx)
	if err != nil || st.Provider != "" || st.Total != 2 || st.Serving != "" {
		t.Errorf("status = %+v %v", st, err)
	}
	if _, err := f.a.Search.Rebuild(ctx, false); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("rebuild without embedder: %v", err)
	}
	for _, bad := range []search.Request{{Query: " "}, {Query: "x", Limit: 51}, {Query: "x", Kinds: []domain.MemoryKind{"bogus"}},
		{Query: strings.Repeat("x", 2001)}} {
		if _, err := f.a.Search.Search(ctx, f.user, bad); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%+v: %v", bad.Limit, err)
		}
	}
}

func TestHybridSearchAndRecheck(t *testing.T) {
	f := newFx(t, true)
	ctx := context.Background()
	locked := f.add(t, f.user, f.project.ID, "SQLite database is locked when tests run concurrently: use a single writer connection", domain.KindFact)
	f.add(t, f.user, f.project.ID, "Run make gen after editing SQL queries", domain.KindProcedure)
	pref := f.add(t, f.user, f.project.ID, "Prefer pnpm over npm for frontend packages", domain.KindPreference)
	f.add(t, f.user, f.project.ID, "数据库迁移必须在 MySQL 8 上验证", domain.KindDecision)
	drain(t, f.a)

	st, _ := f.a.Search.IndexStatus(ctx)
	if st.Total != 4 || st.Indexed != 4 || st.Pending != 0 || st.Rebuilding || st.Serving != "gemini/gemini-embedding-2@768" {
		t.Fatalf("status = %+v", st)
	}

	// No keyword overlap with "database locked": the vector leg finds it.
	res, err := f.a.Search.Search(ctx, f.user, search.Request{Query: "sqlite tests concurrently single writer"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != search.ModeHybrid || len(res.Items) == 0 || res.Items[0].Memory.ID != locked.ID {
		t.Fatalf("hybrid: %+v", ids(res))
	}
	top := res.Items[0]
	if top.Signals.VectorRank != 1 || top.Signals.VectorScore <= 0 || top.Signals.FTSRank != 1 || top.Score <= 0 {
		t.Errorf("signals = %+v score %v", top.Signals, top.Score)
	}
	// Partial keyword overlap in hybrid mode: OR+BM25 matches the memory and
	// marks FTSPartial=true because "yarn" is absent.
	res, _ = f.a.Search.Search(ctx, f.user, search.Request{Query: "pnpm packages yarn"})
	if len(res.Items) == 0 || res.Items[0].Memory.ID != pref.ID || res.Items[0].Signals.FTSRank != 1 || !res.Items[0].Signals.FTSPartial {
		t.Errorf("hybrid partial FTS: %v %+v", ids(res), res.Items)
	}
	// Zero lexical overlap: FTS returns nothing, vector leg still returns results.
	res, _ = f.a.Search.Search(ctx, f.user, search.Request{Query: "xylophone zebra"})
	if len(res.Items) == 0 || res.Items[0].Signals.FTSRank != 0 {
		t.Errorf("vector only: %v %+v", ids(res), res.Items)
	}
	// Kinds and limit.
	res, _ = f.a.Search.Search(ctx, f.user, search.Request{Query: "sqlite tests", Kinds: []domain.MemoryKind{domain.KindProcedure}})
	for _, it := range res.Items {
		if it.Memory.Kind != domain.KindProcedure {
			t.Errorf("kind filter: %+v", it.Memory)
		}
	}
	res, _ = f.a.Search.Search(ctx, f.user, search.Request{Query: "sqlite tests", Limit: 2})
	if len(res.Items) != 2 {
		t.Errorf("limit: %d", len(res.Items))
	}
	// Searching bumps use_count.
	m, _ := f.a.Memories.Get(ctx, f.user, locked.ID)
	if m.UseCount == 0 || m.LastUsedAt == nil {
		t.Errorf("use_count not updated: %+v", m)
	}

	// Archive without running the index job: the stale vector is still in
	// the index, but the SQLite re-check drops the memory.
	if _, err := f.a.Memories.Archive(ctx, f.user, locked.ID, "obsolete"); err != nil {
		t.Fatal(err)
	}
	res, _ = f.a.Search.Search(ctx, f.user, search.Request{Query: "sqlite tests concurrently single writer"})
	if contains(res, locked.Content) {
		t.Error("archived memory returned")
	}
	drain(t, f.a)
	var n int
	_ = f.a.Store.QueryRow(ctx, `SELECT count(*) FROM memory_embeddings WHERE memory_id = ?`, locked.ID).Scan(&n)
	if n != 0 {
		t.Error("archived memory's vector not removed")
	}
	// Restoring re-indexes.
	if _, err := f.a.Memories.Restore(ctx, f.user, locked.ID, 1, "back"); err != nil {
		t.Fatal(err)
	}
	drain(t, f.a)
	res, _ = f.a.Search.Search(ctx, f.user, search.Request{Query: "sqlite tests concurrently single writer"})
	if len(res.Items) == 0 || res.Items[0].Memory.ID != locked.ID {
		t.Errorf("after restore: %v", ids(res))
	}
	// Editing re-embeds.
	newContent := "Kubernetes deployments roll out with helm upgrade --atomic"
	if _, err := f.a.Memories.Update(ctx, f.user, locked.ID, service.UpdateMemoryInput{Content: &newContent}); err != nil {
		t.Fatal(err)
	}
	drain(t, f.a)
	res, _ = f.a.Search.Search(ctx, f.user, search.Request{Query: "helm upgrade rollout"})
	if len(res.Items) == 0 || res.Items[0].Memory.ID != locked.ID {
		t.Errorf("after edit: %v", ids(res))
	}
	// Purge removes the vector (FK cascade + in-memory removal).
	if err := f.a.Memories.Purge(ctx, f.user, locked.ID, "gone"); err != nil {
		t.Fatal(err)
	}
	drain(t, f.a)
	res, _ = f.a.Search.Search(ctx, f.user, search.Request{Query: "helm upgrade rollout"})
	if contains(res, newContent) {
		t.Error("purged memory returned")
	}
}

func TestSearchPermissions(t *testing.T) {
	f := newFx(t, true)
	ctx := context.Background()
	f.add(t, f.user, f.project.ID, "alice deploys with helm", domain.KindFact)
	bob, err := f.a.Users.Create(ctx, domain.SystemPrincipal(), service.CreateUserInput{Username: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	bobP := service.PrincipalFor(bob)
	bobProj, _ := f.a.Projects.Create(ctx, bobP, service.CreateProjectInput{Name: "bob"})
	for i := 0; i < 15; i++ {
		f.add(t, bobP, bobProj.ID, "bob deploys with helm secret plan", domain.KindFact)
	}
	drain(t, f.a)

	// Alice never sees bob's memories, and they do not eat her limit.
	res, err := f.a.Search.Search(ctx, f.user, search.Request{Query: "deploys with helm", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 || res.Items[0].Memory.ProjectID != f.project.ID {
		t.Fatalf("alice: %v", ids(res))
	}
	if _, err := f.a.Search.Search(ctx, f.user, search.Request{Query: "helm", ProjectIDs: []string{bobProj.ID}}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("explicit foreign project: %v", err)
	}

	// An agent with inject but not read sees nothing; with read it sees
	// only granted projects.
	ag, _ := f.a.Agents.Create(ctx, f.user, service.CreateAgentInput{Name: "a"})
	_, key, _ := f.a.Agents.CreateKey(ctx, f.user, ag.ID, service.CreateKeyInput{})
	agentP, _ := f.a.Agents.Authenticate(ctx, key)
	if _, err := f.a.Grants.Put(ctx, f.user, ag.ID, f.project.ID, domain.PermInject); err != nil {
		t.Fatal(err)
	}
	res, _ = f.a.Search.Search(ctx, agentP, search.Request{Query: "deploys with helm"})
	if len(res.Items) != 0 {
		t.Errorf("agent without read: %v", ids(res))
	}
	if _, err := f.a.Grants.Put(ctx, f.user, ag.ID, f.project.ID, domain.PermRead); err != nil {
		t.Fatal(err)
	}
	res, _ = f.a.Search.Search(ctx, agentP, search.Request{Query: "deploys with helm"})
	if len(res.Items) != 1 {
		t.Errorf("agent with read: %v", ids(res))
	}
	// Revoking read takes effect immediately (no index change needed).
	if err := f.a.Grants.Delete(ctx, f.user, ag.ID, f.project.ID); err != nil {
		t.Fatal(err)
	}
	res, _ = f.a.Search.Search(ctx, agentP, search.Request{Query: "deploys with helm"})
	if len(res.Items) != 0 {
		t.Errorf("after revoke: %v", ids(res))
	}
	if _, err := f.a.Search.Search(ctx, nil, search.Request{Query: "x"}); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("nil principal: %v", err)
	}
}

func TestEmbeddingFailures(t *testing.T) {
	f := newFx(t, true)
	ctx := context.Background()
	f.add(t, f.user, f.project.ID, "the build uses bazel remote cache", domain.KindFact)
	poison := f.add(t, f.user, f.project.ID, "poison memory that the provider rejects", domain.KindFact)
	f.srv.RejectText("poison")
	drain(t, f.a)
	// Only the rejected memory fails; the rest of the batch is indexed.
	st, _ := f.a.Search.IndexStatus(ctx)
	if st.Indexed != 1 || st.Failed != 1 {
		t.Errorf("status = %+v", st)
	}
	f.srv.RejectText("")

	// Query embedding fails (non-retryable): keyword results with a notice.
	f.srv.FailNext(1, 400)
	res, err := f.a.Search.Search(ctx, f.user, search.Request{Query: "bazel remote cache"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != search.ModeKeyword || res.Notice == "" || len(res.Items) != 1 {
		t.Errorf("fallback: %+v", res)
	}

	// A provider outage requeues index jobs; a later run succeeds.
	f.srv.FailNext(100, 503)
	newM := f.add(t, f.user, f.project.ID, "outage memory about terraform state locking", domain.KindFact)
	drain(t, f.a)
	var status, lastErr string
	_ = f.a.Store.QueryRow(ctx, `SELECT status, last_error FROM jobs WHERE type = 'index_memory' ORDER BY id DESC LIMIT 1`).Scan(&status, &lastErr)
	if status != "queued" || !strings.Contains(lastErr, "503") {
		t.Errorf("after outage: %s %q", status, lastErr)
	}
	f.srv.FailNext(0, 0)
	if _, err := f.a.Store.Exec(ctx, `UPDATE jobs SET run_after = '2000-01-01T00:00:00.000Z' WHERE status = 'queued'`); err != nil {
		t.Fatal(err)
	}
	drain(t, f.a)
	res, _ = f.a.Search.Search(ctx, f.user, search.Request{Query: "terraform state locking"})
	if len(res.Items) == 0 || res.Items[0].Memory.ID != newM.ID || res.Items[0].Signals.VectorRank != 1 {
		t.Errorf("after recovery: %+v", res.Items)
	}
	// A forced rebuild repairs the memory that failed before.
	if _, err := f.a.Search.Rebuild(ctx, true); err != nil {
		t.Fatal(err)
	}
	drain(t, f.a)
	h, _ := f.a.Index.Hashes(ctx, 1, []string{poison.ID})
	if h[poison.ID] != poison.ContentHash {
		t.Errorf("poison memory not repaired: %v", h)
	}
}

func TestHotModelSwitch(t *testing.T) {
	f := newFx(t, true)
	ctx := context.Background()
	for _, c := range []string{"alpha release checklist", "beta deploy steps", "gamma rollback plan"} {
		f.add(t, f.user, f.project.ID, c, domain.KindProcedure)
	}
	drain(t, f.a)
	before := f.srv.EmbedTexts.Load()

	// Switch to the OpenAI wire format (same model, different space).
	if _, err := f.a.Providers.Update(ctx, f.user.Actor(), provider.KindEmbedding, provider.Update{
		Provider: "openai", BaseURL: f.srv.URL, Model: "gemini-embedding-2", Dim: 768}); err != nil {
		t.Fatal(err)
	}
	st, _ := f.a.Search.IndexStatus(ctx)
	if !st.Rebuilding || st.Provider != "openai" || st.Serving != "gemini/gemini-embedding-2@768" || st.Indexed != 0 {
		t.Fatalf("during rebuild: %+v", st)
	}
	// The old model keeps serving hybrid search meanwhile.
	res, _ := f.a.Search.Search(ctx, f.user, search.Request{Query: "rollback gamma"})
	if res.Mode != search.ModeHybrid || len(res.Items) == 0 {
		t.Errorf("serving during rebuild: %+v", res)
	}
	// A memory written during the rebuild goes to both spaces.
	f.add(t, f.user, f.project.ID, "delta canary analysis", domain.KindProcedure)
	if _, err := f.a.Jobs.RunOnce(ctx); err != nil { // index job (priority) before reindex
		t.Fatal(err)
	}
	var n int
	_ = f.a.Store.QueryRow(ctx, `SELECT count(DISTINCT space_id) FROM memory_embeddings e JOIN memories m ON m.id = e.memory_id
		WHERE m.content = 'delta canary analysis'`).Scan(&n)
	if n != 2 {
		t.Errorf("new memory in %d spaces", n)
	}
	drain(t, f.a)
	st, _ = f.a.Search.IndexStatus(ctx)
	if st.Rebuilding || st.Indexed != 4 || st.Serving != "openai/gemini-embedding-2@768" {
		t.Fatalf("after rebuild: %+v", st)
	}
	statuses := map[string]index.SpaceStatus{}
	for _, s := range st.Spaces {
		statuses[s.Model.Provider] = s.Status
	}
	if statuses["gemini"] != index.SpaceRetired || statuses["openai"] != index.SpaceActive {
		t.Errorf("spaces = %+v", st.Spaces)
	}
	if got := f.srv.EmbedTexts.Load() - before; got < 4 {
		t.Errorf("rebuild embedded %d texts", got)
	}
	res, _ = f.a.Search.Search(ctx, f.user, search.Request{Query: "canary analysis delta"})
	if res.Mode != search.ModeHybrid || len(res.Items) == 0 || res.Items[0].Memory.Content != "delta canary analysis" {
		t.Errorf("after switch: %v", ids(res))
	}

	// Switching back reuses the retired space: only changed memories are
	// re-embedded (here: the one written during the first rebuild).
	before = f.srv.EmbedTexts.Load()
	if _, err := f.a.Providers.Update(ctx, f.user.Actor(), provider.KindEmbedding, provider.Update{
		Provider: "gemini", BaseURL: f.srv.URL, Model: "gemini-embedding-2", Dim: 768}); err != nil {
		t.Fatal(err)
	}
	drain(t, f.a)
	if got := f.srv.EmbedTexts.Load() - before; got != 0 {
		t.Errorf("switch back re-embedded %d texts, want 0", got)
	}
	st, _ = f.a.Search.IndexStatus(ctx)
	if st.Serving != "gemini/gemini-embedding-2@768" || st.Indexed != 4 {
		t.Errorf("after switch back: %+v", st)
	}
	ns, nv, err := f.a.Search.Prune(ctx)
	if err != nil || ns != 1 || nv != 4 {
		t.Errorf("prune = %d %d %v", ns, nv, err)
	}

	// Disabling embeddings: keyword mode.
	if _, err := f.a.Providers.Update(ctx, f.user.Actor(), provider.KindEmbedding, provider.Update{Provider: "none"}); err != nil {
		t.Fatal(err)
	}
	res, _ = f.a.Search.Search(ctx, f.user, search.Request{Query: "canary"})
	if res.Mode != search.ModeKeyword || len(res.Items) != 1 {
		t.Errorf("disabled: %+v", res)
	}
}

func TestRestartWithNewModel(t *testing.T) {
	f := newFx(t, true)
	ctx := context.Background()
	f.add(t, f.user, f.project.ID, "omega incident runbook", domain.KindProcedure)
	drain(t, f.a)
	f.a.Close()

	// Restart with a different embedding configuration: the old embedder is
	// gone, so search is keyword-only until the new space is built.
	a2 := f.open(t, func(c *config.Config) { c.Embedding = embeddingConfig(f.srv, "openai") })
	res, err := a2.Search.Search(ctx, f.user, search.Request{Query: "runbook incident omega"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != search.ModeKeyword || len(res.Items) != 1 {
		t.Errorf("before rebuild: %+v", res)
	}
	drain(t, a2)
	res, _ = a2.Search.Search(ctx, f.user, search.Request{Query: "incident runbook for omega outage"})
	if res.Mode != search.ModeHybrid || len(res.Items) != 1 {
		t.Errorf("after rebuild: %+v", res)
	}
	// ReindexNow (CLI path) is a no-op when everything is current.
	rep, err := a2.Search.ReindexNow(ctx, false, nil)
	if err != nil || rep.Embedded != 0 || rep.Scanned != 1 || rep.Activated {
		t.Errorf("reindex now: %+v %v", rep, err)
	}
	rep, err = a2.Search.ReindexNow(ctx, true, nil)
	if err != nil || rep.Embedded != 1 {
		t.Errorf("forced: %+v %v", rep, err)
	}
}

func TestHybridORModeAndLegacyANDMode(t *testing.T) {
	f := newFx(t, true)
	ctx := context.Background()
	target := f.add(t, f.user, f.project.ID, "Gateway error code E4096 indicates upstream body checksum mismatch; disable gzip.", domain.KindFact)
	f.add(t, f.user, f.project.ID, "Gateway error code E4091 indicates upstream TLS certificate chain expiry; rotate bundle.", domain.KindFact)
	f.add(t, f.user, f.project.ID, "Gateway error code E4092 indicates upstream mTLS client key mismatch; verify secret.", domain.KindFact)
	drain(t, f.a)

	// Default hybrid OR+BM25 finds the exact error code even inside a natural-language question.
	res, err := f.a.Search.Search(ctx, f.user, search.Request{Query: "how do I fix gateway error E4096 in production"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != search.ModeHybrid || len(res.Items) == 0 || res.Items[0].Memory.ID != target.ID {
		t.Fatalf("OR hybrid: got %v, want %s first", ids(res), target.ID)
	}
	if res.Items[0].Signals.FTSRank != 1 || !res.Items[0].Signals.FTSPartial {
		t.Errorf("expected FTSRank=1 FTSPartial=true, got %+v", res.Items[0].Signals)
	}

	// Long prompt near MaxQueryLength containing an identifier at the end works without FTS5 errors.
	longQ := strings.Repeat("contextual filler sentence about deployment pipeline ", 30) + "E4096"
	res, err = f.a.Search.Search(ctx, f.user, search.Request{Query: longQ})
	if err != nil {
		t.Fatalf("long prompt search: %v", err)
	}
	if len(res.Items) == 0 || res.Items[0].Memory.ID != target.ID || res.Items[0].Signals.FTSRank != 1 {
		t.Errorf("long prompt: top=%+v", res.Items)
	}

	// Legacy FTSMode="and" preserves v1.0 AND-only FTS behavior in hybrid mode.
	f.a.Close()
	aLegacy := f.open(t, func(c *config.Config) {
		c.Embedding = embeddingConfig(f.srv, "gemini")
		c.Search.FTSMode = search.FTSModeAND
	})
	res, err = aLegacy.Search.Search(ctx, f.user, search.Request{Query: "how do I fix gateway error E4096 in production"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != search.ModeHybrid || len(res.Items) == 0 || res.Items[0].Signals.FTSRank != 0 {
		t.Errorf("legacy AND mode should get FTSRank=0 for partial query: %+v", res.Items)
	}
}

// stubHybridIndex wraps an index.Index to exercise the optional
// index.HybridSearcher path (HasSparse + SearchHybrid) offline.
type stubHybridIndex struct {
	index.Index
	hasSparse  bool
	usedSparse bool
	sparseHits []index.Hit
	hybridErr  error
	calls      int
}

func (s *stubHybridIndex) HasSparse(ctx context.Context, spaceID int64) bool {
	return s.hasSparse
}

func (s *stubHybridIndex) SearchHybrid(ctx context.Context, spaceID int64, vec []float32, query string, f index.Filter, k int) ([]index.Hit, []index.Hit, bool, error) {
	s.calls++
	if s.hybridErr != nil {
		return nil, nil, false, s.hybridErr
	}
	dense, err := s.Index.Search(ctx, spaceID, vec, f, k)
	if err != nil {
		return nil, nil, false, err
	}
	if !s.usedSparse {
		return dense, nil, false, nil
	}
	return dense, s.sparseHits, true, nil
}

func TestHybridSearcherBackendPath(t *testing.T) {
	f := newFx(t, true)
	ctx := context.Background()
	m1 := f.add(t, f.user, f.project.ID, "Gateway error code E4091 indicates TLS certificate expiry", domain.KindFact)
	m2 := f.add(t, f.user, f.project.ID, "Gateway error code E4096 indicates body checksum mismatch", domain.KindFact)
	mArch := f.add(t, f.user, f.project.ID, "Archived E4096 historical note", domain.KindFact)
	if _, err := f.a.Memories.Archive(ctx, f.user, mArch.ID, "old"); err != nil {
		t.Fatal(err)
	}
	drain(t, f.a)

	stub := &stubHybridIndex{
		Index:      f.a.Index,
		hasSparse:  true,
		usedSparse: true,
		// Positive BM25 scores (matching Qdrant IDF-BM25 convention): m2 strongly beats m1.
		sparseHits: []index.Hit{
			{MemoryID: m2.ID, Score: 14.5},
			{MemoryID: m1.ID, Score: 2.1},
		},
	}
	eng, err := search.New(ctx, f.a.Store, f.a.Authz, stub, f.a.Jobs, f.a.Providers, slog.New(slog.DiscardHandler), search.Options{})
	if err != nil {
		t.Fatal(err)
	}

	// Active-only query uses SearchHybrid directly and fuses positive sparse BM25 scores.
	res, err := eng.Search(ctx, f.user, search.Request{Query: "gateway error E4096"})
	if err != nil {
		t.Fatal(err)
	}
	if stub.calls != 1 || res.Mode != search.ModeHybrid || len(res.Items) == 0 || res.Items[0].Memory.ID != m2.ID {
		t.Fatalf("sparse hybrid: calls=%d mode=%s items=%+v", stub.calls, res.Mode, res.Items)
	}
	if res.Items[0].Signals.FTSRank != 1 || res.Items[0].Signals.VectorRank == 0 {
		t.Errorf("signals = %+v", res.Items[0].Signals)
	}

	// Non-active status bypasses SearchHybrid and uses SQLite FTS5 so archived rows are returned.
	prevCalls := stub.calls
	res, err = eng.Search(ctx, f.user, search.Request{Query: "E4096", Statuses: []domain.MemoryStatus{domain.StatusArchived}})
	if err != nil {
		t.Fatal(err)
	}
	if stub.calls != prevCalls || len(res.Items) != 1 || res.Items[0].Memory.ID != mArch.ID {
		t.Errorf("archived search: calls=%d/%d items=%+v", stub.calls, prevCalls, res.Items)
	}

	// usedSparse=false (legacy v1.0 collection): transparently falls back to SQLite FTS5 OR+BM25.
	stub.usedSparse = false
	res, err = eng.Search(ctx, f.user, search.Request{Query: "gateway error E4096"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != search.ModeHybrid || len(res.Items) == 0 || res.Items[0].Memory.ID != m2.ID || res.Items[0].Signals.FTSRank != 1 {
		t.Errorf("usedSparse=false fallback: %+v", res.Items)
	}

	// SearchHybrid error degrades cleanly to keyword-only mode with a notice.
	stub.hybridErr = errors.New("qdrant unavailable")
	res, err = eng.Search(ctx, f.user, search.Request{Query: "E4096"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != search.ModeKeyword || res.Notice == "" || len(res.Items) != 1 || res.Items[0].Memory.ID != m2.ID {
		t.Errorf("hybrid error fallback: %+v", res)
	}
}
