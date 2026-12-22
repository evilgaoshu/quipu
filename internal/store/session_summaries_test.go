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

// repo and from_seq describe where a summary started, so only the insert sets
// them.
func TestSessionSummaryOriginIsFixedByTheFirstWrite(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	user, _, ag, _ := seedSummaryFixture(t, st)
	report := func(repo string) *HarnessSession {
		t.Helper()
		sess, err := st.UpsertHarnessSession(ctx, &HarnessSession{AgentID: ag.ID, Harness: "claude-code", ExternalID: "origin", Repo: repo})
		if err != nil {
			t.Fatal(err)
		}
		return sess
	}
	get := func(id string) *SessionSummary {
		t.Helper()
		s, err := st.GetSessionSummary(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	sess := report("github.com/acme/first")
	put := func(from, through int64) {
		t.Helper()
		ok, err := st.UpsertSessionSummary(ctx, &SessionSummary{SessionID: sess.ID, UserID: user.ID, Title: "t",
			Repo: "ignored", FromSeq: from, ThroughSeq: through})
		if err != nil || !ok {
			t.Fatalf("upsert: ok=%v err=%v", ok, err)
		}
	}
	put(3, 4)
	if s := get(sess.ID); s.Repo != "github.com/acme/first" || s.FromSeq != 3 || s.ThroughSeq != 4 {
		t.Fatalf("insert: %+v", s)
	}
	report("github.com/acme/second")
	put(5, 8)
	s := get(sess.ID)
	if s.Repo != "github.com/acme/first" || s.FromSeq != 3 || s.ThroughSeq != 8 {
		t.Fatalf("update changed the origin: %+v", s)
	}
	s.Repo, s.FromSeq, s.Title = "github.com/acme/edited", 1, "edited"
	if err := st.UpdateSessionSummary(ctx, s); err != nil {
		t.Fatal(err)
	}
	if s = get(sess.ID); s.Repo != "github.com/acme/first" || s.FromSeq != 3 || s.Title != "edited" {
		t.Fatalf("edit changed the origin: %+v", s)
	}
}

// markShareable gives sess the project and the meta of a session whose context
// matched the project's bindings.
func markShareable(t *testing.T, st *Store, sessID, projID string) {
	t.Helper()
	ctx := context.Background()
	if err := st.SetSessionProjects(ctx, sessID, projID, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.PatchSessionMeta(ctx, sessID, map[string]any{MetaContextChecked: true}); err != nil {
		t.Fatal(err)
	}
}

// ftsRows counts index rows directly: SearchSessionSummaries joins the table
// and would hide rows a broken delete trigger left behind.
func ftsRows(t *testing.T, st *Store, match string) (n int) {
	t.Helper()
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM session_summaries_fts WHERE session_summaries_fts MATCH ?`, match).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSessionSummaryCRUDAndFTS(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	user, proj, ag, sess := seedSummaryFixture(t, st)
	t0 := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	markShareable(t, st, sess.ID, proj.ID)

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
	if n := ftsRows(t, st, "sqlite"); n != 0 {
		t.Fatalf("delete left %d index rows", n)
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
	if n := ftsRows(t, st, "cascade"); n != 1 {
		t.Fatalf("index rows before delete = %d, want 1", n)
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
	if n := ftsRows(t, st, "cascade"); n != 0 {
		t.Fatalf("cascade left %d index rows", n)
	}
}

func TestSessionSummarySharingAndGuards(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	user, proj, _, sess := seedSummaryFixture(t, st)
	put := func(title string, seq int64, flags ...string) bool {
		t.Helper()
		ok, err := st.UpsertSessionSummary(ctx, &SessionSummary{SessionID: sess.ID, UserID: user.ID, ProjectID: proj.ID,
			Title: title, ThroughSeq: seq, PoisonFlags: flags, Shared: true})
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	get := func() *SessionSummary {
		t.Helper()
		s, err := st.GetSessionSummary(ctx, sess.ID)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	visible := func() bool {
		t.Helper()
		hits, err := st.SearchSessionSummaries(ctx, "migration", SessionSummarySearchFilter{UserID: user.ID, ProjectIDs: []string{proj.ID}})
		if err != nil {
			t.Fatal(err)
		}
		return len(hits) > 0
	}

	// Without the context check the caller cannot make a summary shared.
	if !put("migration one", 1) || get().Shared || visible() {
		t.Fatalf("unchecked session was shared: %+v", get())
	}
	markShareable(t, st, sess.ID, proj.ID)
	if !put("migration two", 2) || !get().Shared || !visible() {
		t.Fatalf("matching session is not shared: %+v", get())
	}
	if err := st.UnshareSessionSummary(ctx, sess.ID); err != nil || visible() {
		t.Fatalf("still visible after unshare: %v", err)
	}

	// A flagged summary is kept until its owner confirms it.
	if !put("migration flagged", 3, "auth_disable_security") || put("migration later", 4) || get().Title != "migration flagged" {
		t.Fatalf("flagged summary was overwritten: %+v", get())
	}
	if _, err := st.DB().ExecContext(ctx, `UPDATE session_summaries SET confirmed_at = ? WHERE session_id = ?`, ts(domain.Now()), sess.ID); err != nil {
		t.Fatal(err)
	}
	if !put("migration later", 4) {
		t.Fatal("confirmed summary cannot be updated")
	}

	// After a project change nothing is written, whatever the current project.
	if err := st.PatchSessionMeta(ctx, sess.ID, map[string]any{MetaProjectChanged: true}); err != nil {
		t.Fatal(err)
	}
	if put("migration mixed", 5) || get().Title != "migration later" {
		t.Fatalf("summary updated after a project change: %+v", get())
	}
}

func TestSessionSummaryHelpersConfirmRecordsAndFilters(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	user, proj, ag, sess := seedSummaryFixture(t, st)
	markShareable(t, st, sess.ID, proj.ID)

	t1 := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	if _, err := st.DB().ExecContext(ctx, `UPDATE sessions SET repo = ?, branch = ?, started_at = ? WHERE id = ?`,
		"github.com/evilgaoshu/quipu", "main", ts(t1), sess.ID); err != nil {
		t.Fatal(err)
	}

	ok, err := st.UpsertSessionSummary(ctx, &SessionSummary{
		SessionID:   sess.ID,
		UserID:      user.ID,
		ProjectID:   proj.ID,
		Title:       "Investigate FTS5 ranking",
		Status:      SummaryStatusDone,
		Body:        SessionSummaryBody{Goal: "Tune BM25"},
		ThroughSeq:  4,
		PoisonFlags: []string{"override_ignore_previous"},
		CreatedAt:   t1,
		UpdatedAt:   t1,
	})
	if err != nil || !ok {
		t.Fatalf("upsert: ok=%v err=%v", ok, err)
	}

	// ConfirmSessionSummary sets confirmed_at without touching edited_at.
	confirmAt := t1.Add(time.Hour)
	if err := st.ConfirmSessionSummary(ctx, sess.ID, confirmAt); err != nil {
		t.Fatalf("ConfirmSessionSummary: %v", err)
	}
	got, err := st.GetSessionSummary(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ConfirmedAt == nil || !got.ConfirmedAt.Equal(confirmAt) {
		t.Fatalf("ConfirmedAt = %v, want %v", got.ConfirmedAt, confirmAt)
	}
	if got.EditedAt != nil {
		t.Fatalf("ConfirmSessionSummary must not set EditedAt, got %v", got.EditedAt)
	}
	if err := st.ConfirmSessionSummary(ctx, "missing-session", confirmAt); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("ConfirmSessionSummary missing = %v, want ErrNotFound", err)
	}

	// GetSessionSummaryRecords returns joined session + agent owner metadata.
	recs, err := st.GetSessionSummaryRecords(ctx, []string{sess.ID, "missing"})
	if err != nil {
		t.Fatal(err)
	}
	rec := recs[sess.ID]
	if rec == nil || rec.AgentID != ag.ID || rec.OwnerUserID != user.ID || rec.Repo != "github.com/evilgaoshu/quipu" || rec.Branch != "main" {
		t.Fatalf("unexpected record: %+v", rec)
	}
	if !rec.StartedAt.Equal(t1) {
		t.Fatalf("StartedAt = %v, want %v", rec.StartedAt, t1)
	}

	// Search filters: AllUserSummaries, Repo (full URL, org/repo, suffix), Since, Until.
	sinceOK := t1.Add(-time.Minute)
	untilOK := t1.Add(time.Minute)
	sinceLate := t1.Add(time.Minute)
	untilEarly := t1.Add(-time.Minute)

	for _, repo := range []string{"https://github.com/evilgaoshu/quipu.git", "evilgaoshu/quipu", "quipu"} {
		hits, err := st.SearchSessionSummaries(ctx, "FTS5", SessionSummarySearchFilter{
			UserID:           user.ID,
			AllUserSummaries: true,
			Repo:             repo,
			Since:            &sinceOK,
			Until:            &untilOK,
		})
		if err != nil || len(hits) != 1 {
			t.Fatalf("SearchSessionSummaries(repo=%q) = %+v, err=%v", repo, hits, err)
		}
	}
	for _, badRepo := range []string{"other-quipu", "ipu", "github.com/other/repo"} {
		hits, err := st.SearchSessionSummaries(ctx, "FTS5", SessionSummarySearchFilter{
			UserID:           user.ID,
			AllUserSummaries: true,
			Repo:             badRepo,
		})
		if err != nil || len(hits) != 0 {
			t.Fatalf("SearchSessionSummaries(badRepo=%q) = %+v, err=%v", badRepo, hits, err)
		}
	}
	if hits, err := st.SearchSessionSummaries(ctx, "FTS5", SessionSummarySearchFilter{
		UserID: user.ID, AllUserSummaries: true, Since: &sinceLate,
	}); err != nil || len(hits) != 0 {
		t.Fatalf("Since filter failed: %+v err=%v", hits, err)
	}
	if hits, err := st.SearchSessionSummaries(ctx, "FTS5", SessionSummarySearchFilter{
		UserID: user.ID, AllUserSummaries: true, Until: &untilEarly,
	}); err != nil || len(hits) != 0 {
		t.Fatalf("Until filter failed: %+v err=%v", hits, err)
	}

	// Non-empty repo filters that normalize to "" must not match repo-less sessions.
	emptyRepoSess, err := st.UpsertHarnessSession(ctx, &HarnessSession{
		ID: domain.NewID(), AgentID: ag.ID, Harness: "claude-code", ExternalID: "ext-empty-repo",
	})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := st.UpsertSessionSummary(ctx, &SessionSummary{
		SessionID: emptyRepoSess.ID, UserID: user.ID, ProjectID: proj.ID,
		Title: "FTS5 repo-less note", Status: SummaryStatusDone, ThroughSeq: 1, CreatedAt: t1, UpdatedAt: t1,
	}); err != nil || !ok {
		t.Fatalf("upsert empty-repo summary: ok=%v err=%v", ok, err)
	}
	for _, junkRepo := range []string{"/", ".git", "https://"} {
		hits, err := st.SearchSessionSummaries(ctx, "FTS5", SessionSummarySearchFilter{
			UserID: user.ID, AllUserSummaries: true, Repo: junkRepo,
		})
		if err != nil || len(hits) != 0 {
			t.Fatalf("junk repo filter %q matched %+v, err=%v", junkRepo, hits, err)
		}
	}
}
