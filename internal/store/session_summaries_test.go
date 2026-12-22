package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
)

func seedSummaryFixture(t *testing.T, st *Store) (user *domain.User, proj *domain.Project, ag *domain.Agent, sess *HarnessSession) {
	t.Helper()
	ctx := context.Background()
	now := domain.Now()
	user = &domain.User{ID: domain.NewID(), Username: "alice-" + domain.NewID(), CreatedAt: now, UpdatedAt: now}
	if err := st.CreateUser(ctx, user, ""); err != nil {
		t.Fatal(err)
	}
	proj = &domain.Project{ID: domain.NewID(), Kind: domain.ProjectPersonal, OwnerUserID: user.ID, Name: "proj-" + domain.NewID(), CreatedAt: now, UpdatedAt: now}
	if err := st.CreateProject(ctx, proj); err != nil {
		t.Fatal(err)
	}
	ag = &domain.Agent{ID: domain.NewID(), UserID: user.ID, Name: "cc-" + domain.NewID(), Harness: "claude-code", CreatedAt: now, UpdatedAt: now}
	if err := st.CreateAgent(ctx, ag); err != nil {
		t.Fatal(err)
	}
	sess, err := st.UpsertHarnessSession(ctx, &HarnessSession{
		ID: domain.NewID(), AgentID: ag.ID, Harness: "claude-code", ExternalID: "ext-" + domain.NewID(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return user, proj, ag, sess
}

func TestSessionSummaryCRUDAndFTS(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	user, proj, ag, sess := seedSummaryFixture(t, st)
	t0 := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	s := &SessionSummary{
		SessionID: sess.ID,
		UserID:    user.ID,
		ProjectID: proj.ID,
		Title:     "修复 WAL 锁超时",
		Status:    SummaryStatusDone,
		Body: SessionSummaryBody{
			Goal:      "排查 SQLite 并发写入报 busy 错误",
			Outcome:   "在 DSN 里启用 _txlock=immediate",
			Decisions: []SessionSummaryDecision{{Decision: "使用 BEGIN IMMEDIATE", Reason: "避免读升级写死锁"}},
			Pitfalls:  []SessionSummaryPitfall{{Symptom: "SQLITE_BUSY", Cause: "Deferred transaction upgrade", Fix: "Set _txlock=immediate"}},
			Files:     []string{"internal/store/store.go"},
			OpenItems: []string{"补充压测脚本"},
			Keywords:  []string{"sqlite", "concurrency", "锁竞争"},
		},
		ThroughSeq:    5,
		Model:         "openai/gemini-4-hydrogen",
		PromptVersion: "v3",
		CreatedAt:     t0,
		UpdatedAt:     t0,
	}

	ok, err := st.UpsertSessionSummary(ctx, s)
	if err != nil || !ok {
		t.Fatalf("insert summary: ok=%v err=%v", ok, err)
	}

	got, err := st.GetSessionSummary(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Seq <= 0 || got.Title != s.Title || got.Status != SummaryStatusDone || got.ThroughSeq != 5 || got.ProjectID != proj.ID {
		t.Fatalf("unexpected summary: %+v", got)
	}
	if len(got.Body.Decisions) != 1 || got.Body.Decisions[0].Reason != "避免读升级写死锁" || len(got.Body.Pitfalls) != 1 {
		t.Fatalf("unexpected body: %+v", got.Body)
	}

	// FTS matches CJK bigrams, English identifiers, files, and keywords.
	for _, q := range []string{"锁超时", "SQLITE_BUSY", "internal/store/store.go", "压测脚本", "concurrency"} {
		hits, err := st.SearchSessionSummaries(ctx, q, SessionSummarySearchFilter{
			UserID: user.ID, ProjectIDs: []string{proj.ID}, Limit: 5,
		})
		if err != nil || len(hits) != 1 || hits[0].SessionID != sess.ID {
			t.Fatalf("SearchSessionSummaries(%q) = %+v, err=%v", q, hits, err)
		}
	}

	// OwnAgentID matches even when project_id is empty.
	sNoProj := *s
	sNoProj.ProjectID = ""
	sNoProj.Title = "排查部署脚本超时"
	sNoProj.ThroughSeq = 8
	sNoProj.UpdatedAt = t0.Add(time.Minute)
	if ok, err := st.UpsertSessionSummary(ctx, &sNoProj); err != nil || !ok {
		t.Fatalf("update summary: ok=%v err=%v", ok, err)
	}
	// Old FTS term from previous title must be gone (trigger delete + insert).
	hits, err := st.SearchSessionSummaries(ctx, "锁超时", SessionSummarySearchFilter{
		UserID: user.ID, OwnAgentID: ag.ID,
	})
	if err != nil || len(hits) != 0 {
		t.Fatalf("stale FTS term still matched: %+v err=%v", hits, err)
	}
	// Project filter alone does not see project_id = NULL, OwnAgentID does.
	hits, err = st.SearchSessionSummaries(ctx, "部署脚本", SessionSummarySearchFilter{
		UserID: user.ID, ProjectIDs: []string{proj.ID},
	})
	if err != nil || len(hits) != 0 {
		t.Fatalf("expected no hit without OwnAgentID: %+v err=%v", hits, err)
	}
	hits, err = st.SearchSessionSummaries(ctx, "部署脚本", SessionSummarySearchFilter{
		UserID: user.ID, OwnAgentID: ag.ID,
	})
	if err != nil || len(hits) != 1 {
		t.Fatalf("expected hit with OwnAgentID: %+v err=%v", hits, err)
	}

	// Older through_seq does not regress the stored summary.
	sOlder := sNoProj
	sOlder.Title = "stale"
	sOlder.ThroughSeq = 3
	if ok, err := st.UpsertSessionSummary(ctx, &sOlder); err != nil || ok {
		t.Fatalf("older through_seq should be skipped: ok=%v err=%v", ok, err)
	}

	// Poisoned unconfirmed summary is hidden unless IncludeUnconfirmed is true.
	sPoison := sNoProj
	sPoison.ThroughSeq = 10
	sPoison.PoisonFlags = []string{"override_ignore_previous"}
	sPoison.ConfirmedAt = nil
	if ok, err := st.UpsertSessionSummary(ctx, &sPoison); err != nil || !ok {
		t.Fatalf("poisoned upsert: ok=%v err=%v", ok, err)
	}
	hits, err = st.SearchSessionSummaries(ctx, "部署脚本", SessionSummarySearchFilter{
		UserID: user.ID, OwnAgentID: ag.ID,
	})
	if err != nil || len(hits) != 0 {
		t.Fatalf("unconfirmed poisoned summary leaked into search: %+v err=%v", hits, err)
	}
	hits, err = st.SearchSessionSummaries(ctx, "部署脚本", SessionSummarySearchFilter{
		UserID: user.ID, OwnAgentID: ag.ID, IncludeUnconfirmed: true,
	})
	if err != nil || len(hits) != 1 {
		t.Fatalf("IncludeUnconfirmed should find poisoned summary: %+v err=%v", hits, err)
	}

	// Human edit sets edited_at and blocks subsequent automatic overwrites.
	sEdit := sPoison
	sEdit.Title = "人工修正标题"
	sEdit.PoisonFlags = nil
	confirmed := t0.Add(2 * time.Minute)
	sEdit.ConfirmedAt = &confirmed
	sEdit.UpdatedAt = confirmed
	if err := st.UpdateSessionSummary(ctx, &sEdit); err != nil {
		t.Fatal(err)
	}
	sAuto := sEdit
	sAuto.Title = "自动覆盖尝试"
	sAuto.ThroughSeq = 20
	sAuto.EditedAt = nil
	if ok, err := st.UpsertSessionSummary(ctx, &sAuto); err != nil || ok {
		t.Fatalf("edited summary must not be overwritten: ok=%v err=%v", ok, err)
	}
	got, err = st.GetSessionSummary(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "人工修正标题" || got.EditedAt == nil || got.ConfirmedAt == nil {
		t.Fatalf("human edit lost: %+v", got)
	}

	// Delete removes the summary and its FTS entry.
	if err := st.DeleteSessionSummary(ctx, sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetSessionSummary(ctx, sess.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
	hits, err = st.SearchSessionSummaries(ctx, "人工修正", SessionSummarySearchFilter{
		UserID: user.ID, OwnAgentID: ag.ID, IncludeUnconfirmed: true,
	})
	if err != nil || len(hits) != 0 {
		t.Fatalf("deleted summary remained in FTS: %+v err=%v", hits, err)
	}
}

func TestSessionSummaryCascadeOnSessionDelete(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	user, proj, _, sess := seedSummaryFixture(t, st)
	ok, err := st.UpsertSessionSummary(ctx, &SessionSummary{
		SessionID: sess.ID, UserID: user.ID, ProjectID: proj.ID,
		Title: "cascade check", Status: SummaryStatusUnknown, ThroughSeq: 1,
	})
	if err != nil || !ok {
		t.Fatalf("insert: ok=%v err=%v", ok, err)
	}
	if _, err := st.DB().ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetSessionSummary(ctx, sess.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected cascade delete, got %v", err)
	}
	hits, err := st.SearchSessionSummaries(ctx, "cascade", SessionSummarySearchFilter{
		UserID: user.ID, ProjectIDs: []string{proj.ID},
	})
	if err != nil || len(hits) != 0 {
		t.Fatalf("expected FTS delete trigger on cascade, got %+v err=%v", hits, err)
	}
}
