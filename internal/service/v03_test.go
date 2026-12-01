package service

import (
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

func TestRelationsCRUDAndPermissions(t *testing.T) {
	te := newTeamEnv(t)
	ctx := te.ctx
	old := te.create(te.alice, "Deploy with make deploy")
	repl := te.create(te.alice, "Deploy with the release workflow")

	v, err := te.svc.Memories.AddRelation(ctx, te.alice, repl.ID, AddRelationInput{ToID: "m:" + old.ID, Type: domain.RelSupersedes, Note: "workflow replaced make"})
	te.must(err)
	if v.Direction != DirOutgoing || !v.Effective || v.Other.ID != old.ID || v.CreatedByName != "alice" {
		t.Fatalf("view = %+v", v)
	}
	if _, err := te.svc.Memories.AddRelation(ctx, te.alice, repl.ID, AddRelationInput{ToID: old.ID, Type: domain.RelSupersedes}); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("duplicate: %v", err)
	}
	if _, err := te.svc.Memories.AddRelation(ctx, te.alice, old.ID, AddRelationInput{ToID: repl.ID, Type: domain.RelSupersedes}); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("reverse supersedes: %v", err)
	}
	for _, in := range []AddRelationInput{{ToID: repl.ID, Type: domain.RelRelated}, {ToID: old.ID, Type: "replaces"}, {Type: domain.RelRelated}} {
		if _, err := te.svc.Memories.AddRelation(ctx, te.alice, repl.ID, in); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%+v: %v", in, err)
		}
	}
	// The superseded memory knows its replacement.
	got, err := te.svc.Memories.Get(ctx, te.alice, old.ID)
	te.must(err)
	if len(got.SupersededBy) != 1 || got.SupersededBy[0] != repl.ID {
		t.Errorf("superseded_by = %v", got.SupersededBy)
	}
	rels, err := te.svc.Memories.Relations(ctx, te.alice, old.ID)
	te.must(err)
	if len(rels) != 1 || rels[0].Direction != DirIncoming || rels[0].Other.ID != repl.ID {
		t.Errorf("incoming = %+v", rels)
	}
	// Archiving the replacement keeps it effective; deleting it does not.
	_, err = te.svc.Memories.Archive(ctx, te.alice, repl.ID, "")
	te.must(err)
	if got, _ := te.svc.Memories.Get(ctx, te.alice, old.ID); len(got.SupersededBy) != 1 {
		t.Error("archived replacement must still supersede")
	}
	_, err = te.svc.Memories.Delete(ctx, te.alice, repl.ID, "")
	te.must(err)
	if got, _ := te.svc.Memories.Get(ctx, te.alice, old.ID); len(got.SupersededBy) != 0 {
		t.Error("deleted replacement must not supersede")
	}

	// Cross-user: bob cannot see alice's personal memories.
	bobMem, err := te.svc.Memories.Create(ctx, te.bob, CreateMemoryInput{ProjectID: te.tp.ID, Content: "team fact", Kind: domain.KindFact})
	te.must(err)
	if _, err := te.svc.Memories.AddRelation(ctx, te.bob, bobMem.Memory.ID, AddRelationInput{ToID: old.ID, Type: domain.RelRelated}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("relate to invisible memory: %v", err)
	}
	// Alice links her personal memory to the team memory; bob does not see
	// the incoming relation from a project he cannot read.
	_, err = te.svc.Memories.AddRelation(ctx, te.alice, old.ID, AddRelationInput{ToID: bobMem.Memory.ID, Type: domain.RelRelated})
	te.must(err)
	if rels, _ := te.svc.Memories.Relations(ctx, te.bob, bobMem.Memory.ID); len(rels) != 0 {
		t.Errorf("leaked relation: %+v", rels)
	}
	// carol (viewer) cannot remove it (no update anywhere); alice can.
	if err := te.svc.Memories.RemoveRelation(ctx, te.carol, bobMem.Memory.ID, RemoveRelationInput{FromID: old.ID, Type: domain.RelRelated}); err == nil {
		t.Error("viewer removed a relation")
	}
	te.must(te.svc.Memories.RemoveRelation(ctx, te.alice, bobMem.Memory.ID, RemoveRelationInput{FromID: old.ID, Type: domain.RelRelated}))
	if err := te.svc.Memories.RemoveRelation(ctx, te.alice, old.ID, RemoveRelationInput{ToID: bobMem.Memory.ID, Type: domain.RelRelated}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("second remove: %v", err)
	}
	// Audit entries.
	var n int
	te.must(te.st.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action IN ('memory.relate', 'memory.unrelate')`).Scan(&n))
	if n < 4 {
		t.Errorf("audit entries = %d", n)
	}
}

func TestAgentSupersedesHumanGoesToReview(t *testing.T) {
	e := newEnv(t)
	ctx := e.ctx
	human := e.create(e.alice, "Tests run with go test ./...")
	ag := e.agent(e.alice, "cc", domain.PermRead|domain.PermWrite|domain.PermUpdate|domain.PermInject, e.proj)
	agentMem, err := e.svc.Memories.Create(ctx, ag, CreateMemoryInput{ProjectID: e.proj.ID, Content: "agent fact", Kind: domain.KindFact})
	e.must(err)

	// Directly: forbidden for a human memory, allowed for an agent memory.
	if _, err := e.svc.Memories.AddRelation(ctx, ag, agentMem.Memory.ID, AddRelationInput{ToID: human.ID, Type: domain.RelSupersedes}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("agent supersedes human directly: %v", err)
	}
	// memory_add with supersedes of a human memory: pending, relation proposed.
	res, err := e.svc.Memories.Create(ctx, ag, CreateMemoryInput{ProjectID: e.proj.ID, Content: "Tests run with make test",
		Kind: domain.KindProcedure, Supersedes: []string{human.ID}})
	e.must(err)
	if !res.Queued() || res.Memory.Status != domain.StatusPending {
		t.Fatalf("not queued: %+v", res)
	}
	if got, _ := e.svc.Memories.Get(ctx, e.alice, human.ID); len(got.SupersededBy) != 0 {
		t.Fatal("pending memory must not supersede")
	}
	rv, err := e.svc.Reviews.Get(ctx, e.alice, res.Review.ID)
	e.must(err)
	var prop map[string]any
	e.must(json.Unmarshal(rv.Proposed, &prop))
	if prop["content"] != "Tests run with make test" || prop["supersedes"] == nil {
		t.Errorf("proposed = %v", prop)
	}
	if rv.Supersede != nil {
		t.Errorf("pending review has a supersede decision: %v", *rv.Supersede)
	}
	dec, err := e.svc.Reviews.Approve(ctx, e.alice, res.Review.ID, ApproveInput{})
	e.must(err)
	if dec.Review.Supersede == nil || !*dec.Review.Supersede {
		t.Errorf("default approval: supersede = %v", dec.Review.Supersede)
	}
	got, _ := e.svc.Memories.Get(ctx, e.alice, human.ID)
	if len(got.SupersededBy) != 1 || got.SupersededBy[0] != res.Memory.ID {
		t.Errorf("after approve: %v", got.SupersededBy)
	}

	// supersede=false records related instead.
	other := e.create(e.alice, "Lint with golangci-lint")
	res, err = e.svc.Memories.Create(ctx, ag, CreateMemoryInput{ProjectID: e.proj.ID, Content: "Lint with go vet",
		Kind: domain.KindProcedure, Supersedes: []string{other.ID}})
	e.must(err)
	_, err = e.svc.Reviews.Approve(ctx, e.alice, res.Review.ID, ApproveInput{Supersede: ptr(false)})
	e.must(err)
	rels, err := e.svc.Memories.Relations(ctx, e.alice, other.ID)
	e.must(err)
	if len(rels) != 1 || rels[0].Type != domain.RelRelated {
		t.Errorf("supersede=false: %+v", rels)
	}
	// The decision is stored with the review (#34).
	rv, err = e.svc.Reviews.Get(ctx, e.alice, res.Review.ID)
	e.must(err)
	if rv.Supersede == nil || *rv.Supersede {
		t.Errorf("supersede=false not recorded: %v", rv.Supersede)
	}
	b, _ := json.Marshal(rv)
	if !strings.Contains(string(b), `"supersede":false`) {
		t.Errorf("ReviewView JSON lacks supersede:false: %s", b)
	}
	// Rejected reviews have none.
	res, err = e.svc.Memories.Create(ctx, ag, CreateMemoryInput{ProjectID: e.proj.ID, Content: "Lint with staticcheck",
		Kind: domain.KindProcedure, Supersedes: []string{other.ID}})
	e.must(err)
	dec, err = e.svc.Reviews.Reject(ctx, e.alice, res.Review.ID, "")
	e.must(err)
	if dec.Review.Supersede != nil {
		t.Errorf("rejected review: supersede = %v", *dec.Review.Supersede)
	}
	if rv, err = e.svc.Reviews.Get(ctx, e.alice, res.Review.ID); err != nil || rv.Supersede != nil {
		t.Errorf("rejected review (stored): %v %v", err, rv)
	}
	// Superseding an agent memory needs no review.
	res, err = e.svc.Memories.Create(ctx, ag, CreateMemoryInput{ProjectID: e.proj.ID, Content: "agent fact v2",
		Kind: domain.KindFact, Supersedes: []string{agentMem.Memory.ID}})
	e.must(err)
	if res.Queued() {
		t.Fatal("superseding an agent memory was queued")
	}
	if got, _ := e.svc.Memories.Get(ctx, e.alice, agentMem.Memory.ID); len(got.SupersededBy) != 1 {
		t.Error("immediate supersedes not recorded")
	}
	// Unknown targets are rejected.
	if _, err := e.svc.Memories.Create(ctx, ag, CreateMemoryInput{ProjectID: e.proj.ID, Content: "x y z", Kind: domain.KindFact,
		Supersedes: []string{"01NOPE"}}); !errors.Is(err, domain.ErrInvalid) || domain.FieldOf(err) != "supersedes" {
		t.Errorf("unknown supersedes: %v", err)
	}
	// Superseded memories are excluded by the store filter used by injection.
	ms, err := e.st.ListMemories(ctx, store.MemoryFilter{ProjectIDs: []string{e.proj.ID}, ExcludeSuperseded: true, Limit: 100})
	e.must(err)
	for _, m := range ms {
		if m.ID == human.ID || m.ID == agentMem.Memory.ID {
			t.Errorf("superseded memory %s listed", m.ID)
		}
	}
	// Version snapshots never contain derived fields.
	vs, err := e.svc.Memories.Versions(ctx, e.alice, human.ID)
	e.must(err)
	for _, v := range vs {
		if v.Snapshot.Stale || len(v.Snapshot.SupersededBy) > 0 {
			t.Errorf("derived fields in snapshot %+v", v.Snapshot)
		}
	}
}

func setActivity(e *env, id string, at time.Time) {
	e.t.Helper()
	_, err := e.st.Exec(e.ctx, `UPDATE memories SET updated_at = ?, last_used_at = NULL WHERE id = ?`, store.FormatTime(at), id)
	e.must(err)
}

func TestDecayFlagAndDemote(t *testing.T) {
	e := newEnv(t)
	ctx := e.ctx
	ag := e.agent(e.alice, "cc", domain.PermRead|domain.PermWrite|domain.PermUpdate, e.proj)
	old := time.Now().UTC().AddDate(0, 0, -100)
	agentOld, err := e.svc.Memories.Create(ctx, ag, CreateMemoryInput{ProjectID: e.proj.ID, Content: "old agent fact", Kind: domain.KindFact})
	e.must(err)
	humanOld := e.create(e.alice, "old human fact")
	pinnedOld, err := e.svc.Memories.Create(ctx, e.alice, CreateMemoryInput{ProjectID: e.proj.ID, Content: "old pinned", Kind: domain.KindFact, Mode: domain.ModePinned})
	e.must(err)
	used := e.create(e.alice, "old but used yesterday")
	fresh := e.create(e.alice, "fresh fact")
	for _, id := range []string{agentOld.Memory.ID, humanOld.ID, pinnedOld.Memory.ID, used.ID} {
		setActivity(e, id, old)
	}
	e.must(e.st.MarkMemoriesUsed(ctx, []string{used.ID}, time.Now().UTC().AddDate(0, 0, -1)))

	// Default policy: flag after 90 days.
	stale := true
	page, err := e.svc.Memories.ListPage(ctx, e.alice, ListMemoriesInput{Stale: &stale})
	e.must(err)
	ids := map[string]bool{}
	for _, m := range page.Items {
		ids[m.ID] = true
		if !m.Stale {
			t.Errorf("stale filter returned non-stale %s", m.Content)
		}
	}
	if len(ids) != 2 || !ids[agentOld.Memory.ID] || !ids[humanOld.ID] {
		t.Errorf("stale = %v", page.Items)
	}
	notStale := false
	page, err = e.svc.Memories.ListPage(ctx, e.alice, ListMemoriesInput{Stale: &notStale})
	e.must(err)
	if len(page.Items) != 3 {
		t.Errorf("non-stale = %d", len(page.Items))
	}
	if m, _ := e.svc.Memories.Get(ctx, e.alice, fresh.ID); m.Stale {
		t.Error("fresh memory stale")
	}
	// flag never changes anything.
	res, err := e.svc.Memories.Demote(ctx, domain.Now())
	e.must(err)
	if res.Demoted != 0 {
		t.Errorf("flag demoted %d", res.Demoted)
	}
	// demote: only the agent memory is switched to manual.
	_, err = e.svc.Projects.PutSettings(ctx, e.alice, e.proj.ID, ProjectSettingsInput{Decay: ptr("demote")})
	e.must(err)
	res, err = e.svc.Memories.Demote(ctx, domain.Now())
	e.must(err)
	if res.Demoted != 1 {
		t.Fatalf("demoted = %+v", res)
	}
	m, _ := e.svc.Memories.Get(ctx, e.alice, agentOld.Memory.ID)
	if m.Mode != domain.ModeManual || m.Stale || m.Version != 2 {
		t.Errorf("demoted memory = %+v", m)
	}
	if h, _ := e.svc.Memories.Get(ctx, e.alice, humanOld.ID); h.Mode != domain.ModeAuto || !h.Stale {
		t.Errorf("human memory = %+v", h)
	}
	vs, _ := e.svc.Memories.Versions(ctx, e.alice, m.ID)
	if last := vs[len(vs)-1]; last.Actor.Type != domain.ActorSystem || last.Op != domain.OpUpdate {
		t.Errorf("version = %+v", last)
	}
	var action string
	e.must(e.st.QueryRow(ctx, `SELECT action FROM audit_log WHERE target_id = ? ORDER BY id DESC LIMIT 1`, m.ID).Scan(&action))
	if action != "memory.decay" {
		t.Errorf("audit = %s", action)
	}
	// Restorable: back to auto, and not stale again right away.
	r, err := e.svc.Memories.Restore(ctx, e.alice, m.ID, 1, "still valid")
	e.must(err)
	if r.Memory.Mode != domain.ModeAuto {
		t.Fatalf("restore = %+v", r.Memory)
	}
	if res, _ = e.svc.Memories.Demote(ctx, domain.Now()); res.Demoted != 0 {
		t.Error("restored memory demoted again")
	}
	// off: nothing is stale.
	_, err = e.svc.Projects.PutSettings(ctx, e.alice, e.proj.ID, ProjectSettingsInput{Decay: ptr("off")})
	e.must(err)
	page, err = e.svc.Memories.ListPage(ctx, e.alice, ListMemoriesInput{Stale: &stale})
	e.must(err)
	if len(page.Items) != 0 {
		t.Errorf("decay off still stale: %d", len(page.Items))
	}
}

func TestStatsOverviewInjectionsUsage(t *testing.T) {
	te := newTeamEnv(t)
	ctx := te.ctx
	stats := NewStatsService(te.st, authz.New(te.st), slog.New(slog.DiscardHandler), te.svc.Users)
	ag := te.agent(te.alice, "cc", domain.PermRead|domain.PermWrite|domain.PermUpdate|domain.PermInject, te.proj)
	m1, err := te.svc.Memories.Create(ctx, ag, CreateMemoryInput{ProjectID: te.proj.ID, Content: "agent memory", Kind: domain.KindFact})
	te.must(err)
	m2 := te.create(te.alice, "human memory")
	_, err = te.svc.Memories.Create(ctx, te.alice, CreateMemoryInput{ProjectID: te.proj.ID, Content: "a preference", Kind: domain.KindPreference, Mode: domain.ModeManual})
	te.must(err)
	_, err = te.svc.Memories.Archive(ctx, te.alice, m2.ID, "")
	te.must(err)
	tm, err := te.svc.Memories.Create(ctx, te.bob, CreateMemoryInput{ProjectID: te.tp.ID, Content: "team memory", Kind: domain.KindDecision})
	te.must(err)
	setActivity(te.env, m1.Memory.ID, time.Now().UTC().AddDate(0, 0, -200))

	ov, err := stats.Overview(ctx, te.alice, StatsQuery{Days: 7})
	te.must(err)
	if ov.Memories.Total != 4 || ov.Memories.ByStatus["archived"] != 1 || ov.Active.Total != 3 ||
		ov.Active.ByKind["fact"] != 1 || ov.Active.ByMode["manual"] != 1 || ov.Active.ByTrust["agent"] != 1 {
		t.Errorf("overview counts = %+v %+v", ov.Memories, ov.Active)
	}
	if ov.Stale.Total != 1 || ov.Stale.Human != 0 || len(ov.Trend) != 7 || len(ov.Projects) != 2 {
		t.Errorf("stale/trend/projects = %+v %d %d", ov.Stale, len(ov.Trend), len(ov.Projects))
	}
	today := ov.Trend[len(ov.Trend)-1]
	if today.Created != 4 || today.Archived != 1 {
		t.Errorf("today = %+v", today)
	}
	var agentWrites int
	for _, w := range ov.Writers {
		if w.Type == domain.ActorAgent && w.AgentName == "cc" {
			agentWrites = w.Count
		}
	}
	if agentWrites != 1 {
		t.Errorf("writers = %+v", ov.Writers)
	}
	// bob only sees the team project; alice's personal project is a 404.
	ovb, err := stats.Overview(ctx, te.bob, StatsQuery{})
	te.must(err)
	if ovb.Memories.Total != 1 || len(ovb.Projects) != 1 || ovb.Days != DefaultStatsDays {
		t.Errorf("bob overview = %+v", ovb.Memories)
	}
	if _, err := stats.Overview(ctx, te.bob, StatsQuery{ProjectIDs: []string{te.proj.ID}}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("invisible project: %v", err)
	}
	if _, err := stats.Overview(ctx, ag, StatsQuery{}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("agent: %v", err)
	}
	if _, err := stats.Overview(ctx, te.alice, StatsQuery{Days: 400}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("days: %v", err)
	}

	// Injections: one session-start with two memories, one prompt.
	sess, err := te.st.UpsertHarnessSession(ctx, &store.HarnessSession{AgentID: ag.AgentID, Harness: "claude-code", ExternalID: "s1"})
	te.must(err)
	te.must(te.st.SetSessionProjects(ctx, sess.ID, te.proj.ID, te.proj.ID))
	inj := func(event string, budget int, items ...string) {
		type it struct {
			ID        string `json:"id"`
			ProjectID string `json:"project_id"`
			Mode      string `json:"mode"`
			Tokens    int    `json:"tokens"`
		}
		var its []it
		for _, id := range items {
			pid := te.proj.ID
			if id == tm.Memory.ID {
				pid = te.tp.ID
			}
			its = append(its, it{id, pid, "auto", 10})
		}
		details, _ := json.Marshal(map[string]any{"budget": budget, "tokens": 50, "items": its})
		te.must(te.st.InsertInjection(ctx, &store.Injection{SessionID: sess.ID, AgentID: ag.AgentID, Event: event,
			MemoryIDs: items, Details: details, Tokens: 50}))
	}
	inj("session-start", 100, m1.Memory.ID, tm.Memory.ID)
	inj("prompt", 200, m1.Memory.ID)
	// The model cites m1 in its answer (transcript hit) ...
	_, err = te.st.AppendSessionEvents(ctx, sess.ID, []store.SessionEvent{{Role: "assistant", Content: "Per [m:" + m1.Memory.ID + "] ..."}})
	te.must(err)
	// ... and reads the team memory over MCP (mcp hit).
	stats.NoteAgentUse(ctx, ag, tm.Memory.ID)
	// A user message mentioning an id is not a hit.
	_, err = te.st.AppendSessionEvents(ctx, sess.ID, []store.SessionEvent{{Role: "user", Content: m1.Memory.ID}})
	te.must(err)

	is, err := stats.Injections(ctx, te.alice, StatsQuery{})
	te.must(err)
	if is.Injections != 2 || is.Items != 3 || is.Tokens != 30 || is.HitItems != 3 || is.InjectionsWithHit != 2 {
		t.Errorf("injections = %+v", is.InjectionSummary)
	}
	if is.AvgTokens != 50 || is.AvgBudgetUtilization != 0.375 {
		t.Errorf("tokens/utilization = %v %v", is.AvgTokens, is.AvgBudgetUtilization)
	}
	if is.HitsVia["transcript"] != 2 || is.HitsVia["mcp"] != 1 {
		t.Errorf("hits via = %v", is.HitsVia)
	}
	if is.ByEvent["prompt"].Injections != 1 || is.ByEvent["session-start"].Items != 2 {
		t.Errorf("by event = %+v", is.ByEvent)
	}
	if len(is.Top) != 2 || is.Top[0].Memory.ID != m1.Memory.ID || is.Top[0].Injections != 2 {
		t.Errorf("top = %+v", is.Top)
	}
	// Never injected: the active auto memories without injections (none
	// of alice's are left: m1 injected, m2 archived, the preference manual;
	// the team memory was injected).
	if is.NeverInjectedAuto != 0 || is.ActiveAuto != 2 {
		t.Errorf("never injected = %d / %d", is.NeverInjectedAuto, is.ActiveAuto)
	}
	// bob sees only the team memory's injection.
	isb, err := stats.Injections(ctx, te.bob, StatsQuery{})
	te.must(err)
	if isb.Injections != 1 || isb.Items != 1 || len(isb.Top) != 1 || isb.Top[0].Memory.ID != tm.Memory.ID {
		t.Errorf("bob injections = %+v %+v", isb.InjectionSummary, isb.Top)
	}

	// Usage.
	results, _ := json.Marshal([]map[string]any{{"action": "created"}, {"action": "duplicate"}})
	te.must(te.st.InsertExtractionRun(ctx, &store.ExtractionRun{SessionID: sess.ID, AgentID: ag.AgentID, Status: "ok", LLMCalls: 1,
		Model: "gemini/gemini-4-hydrogen", InputTokens: 2700, OutputTokens: 300, DurationMS: 4000, Proposed: 2, Results: results}))
	te.must(te.st.InsertExtractionRun(ctx, &store.ExtractionRun{SessionID: sess.ID, AgentID: ag.AgentID, Status: "failed", Model: "gemini/gemini-4-hydrogen", DurationMS: 1000}))
	te.must(te.st.InTx(ctx, func(q *store.Q) error {
		return q.AddProviderUsage(ctx, []store.ProviderUsage{{Day: time.Now().UTC().Format("2006-01-02"), Kind: "embedding",
			Provider: "gemini", Model: "gemini-embedding-2", Purpose: "query", Calls: 3, Items: 3, InputTokens: 30}})
	}))
	us, err := stats.Usage(ctx, te.alice, StatsQuery{Days: 3})
	te.must(err)
	if us.Extraction.Runs != 2 || us.Extraction.Failed != 1 || us.Extraction.InputTokens != 2700 || us.Extraction.AvgDurationMS != 2500 {
		t.Errorf("extraction = %+v", us.Extraction)
	}
	if us.Outcomes["created"] != 1 || len(us.ExtractionByModel) != 1 || us.ExtractionByModel[0].Provider != "gemini" || len(us.ExtractionSeries) != 3 {
		t.Errorf("outcomes/by model = %v %+v", us.Outcomes, us.ExtractionByModel)
	}
	if us.Providers == nil || len(us.Providers.Embedding) != 1 || us.Providers.Embedding[0].Calls != 3 ||
		us.Providers.Series[len(us.Providers.Series)-1].EmbeddingCalls != 3 {
		t.Errorf("providers = %+v", us.Providers)
	}
	// Non-admins and project-filtered requests get no instance counters.
	if usb, err := stats.Usage(ctx, te.bob, StatsQuery{}); err != nil || usb.Providers != nil || usb.Extraction.Runs != 0 {
		t.Errorf("bob usage = %+v %v", usb, err)
	}
	if usf, _ := stats.Usage(ctx, te.alice, StatsQuery{ProjectIDs: []string{te.proj.ID}}); usf.Providers != nil || usf.Extraction.Runs != 2 {
		t.Errorf("filtered usage = %+v", usf)
	}
}
