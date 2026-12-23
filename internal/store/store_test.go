package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	st, err := Open(context.Background(), filepath.Join(t.TempDir(), "quipu.db"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestOpenAppliesPragmasAndMigrations(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	var journal string
	var fk, busy int
	if err := st.DB().QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&journal); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&busy); err != nil {
		t.Fatal(err)
	}
	if journal != "wal" || fk != 1 || busy != 5000 {
		t.Errorf("journal_mode=%s foreign_keys=%d busy_timeout=%d", journal, fk, busy)
	}

	states, unknown, err := st.MigrationStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(unknown) != 0 {
		t.Errorf("unknown: %v", unknown)
	}
	for _, s := range states {
		if !s.Applied {
			t.Errorf("%s not applied", s.File)
		}
		// Ranges are allocated per work stream in CLAUDE.md (0001-0199 so far).
		if n := s.Version; n < "0001" || n > "0199" {
			t.Errorf("migration %s outside the allocated 0001-0199 ranges", s.File)
		}
	}

	for _, table := range []string{"users", "teams", "team_members", "projects", "project_bindings", "agents",
		"api_keys", "grants", "sessions", "session_events", "session_summaries", "session_summaries_fts", "injection_log", "memories", "memory_versions",
		"memories_fts", "reviews", "audit_log", "jobs", "provider_configs", "extraction_leases", "local_login_tickets", "session_skills", "context_snapshots", "session_context", "job_schedules", "schema_migrations"} {
		var n int
		if err := st.DB().QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE name = ?`, table).Scan(&n); err != nil || n != 1 {
			t.Errorf("table %s missing (n=%d, err=%v)", table, n, err)
		}
	}

	// Re-running is a no-op.
	applied, err := st.Migrate(ctx)
	if err != nil || len(applied) != 0 {
		t.Errorf("second migrate: applied=%v err=%v", applied, err)
	}
}

func TestMigrationRules(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "m.db"), Options{SkipMigrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	fsys := fstest.MapFS{
		"migrations/0001_a.sql": {Data: []byte(`CREATE TABLE a (x INTEGER);`)},
		"migrations/0020_c.sql": {Data: []byte(`CREATE TABLE c (x INTEGER);`)},
	}
	applied, err := st.migrateFS(ctx, fsys)
	if err != nil || strings.Join(applied, ",") != "0001_a.sql,0020_c.sql" {
		t.Fatalf("applied=%v err=%v", applied, err)
	}

	// A branch merged later adds a lower-numbered migration: still applied.
	fsys["migrations/0010_b.sql"] = &fstest.MapFile{Data: []byte(`CREATE TABLE b (x INTEGER);`)}
	applied, err = st.migrateFS(ctx, fsys)
	if err != nil || strings.Join(applied, ",") != "0010_b.sql" {
		t.Fatalf("out-of-order: applied=%v err=%v", applied, err)
	}

	// Editing an applied migration is refused.
	fsys["migrations/0001_a.sql"] = &fstest.MapFile{Data: []byte(`CREATE TABLE a (x INTEGER, y TEXT);`)}
	if _, err := st.migrateFS(ctx, fsys); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("expected checksum error, got %v", err)
	}

	// A failing migration is rolled back and not recorded.
	bad := fstest.MapFS{"migrations/0030_bad.sql": {Data: []byte(`CREATE TABLE d (x INTEGER); SELECT * FROM nope;`)}}
	if _, err := st.migrateFS(ctx, bad); err == nil {
		t.Fatal("expected failure")
	}
	var n int
	_ = st.DB().QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE name = 'd'`).Scan(&n)
	if n != 0 {
		t.Error("failed migration was not rolled back")
	}
	_ = st.DB().QueryRowContext(ctx, `SELECT count(*) FROM schema_migrations WHERE version = '0030'`).Scan(&n)
	if n != 0 {
		t.Error("failed migration was recorded")
	}

	for name, f := range map[string]fstest.MapFS{
		"bad name": {"migrations/1_x.sql": {Data: []byte(`SELECT 1;`)}},
		"upper":    {"migrations/0001_Init.sql": {Data: []byte(`SELECT 1;`)}},
		"dup":      {"migrations/0001_a.sql": {Data: []byte(`SELECT 1;`)}, "migrations/0001_b.sql": {Data: []byte(`SELECT 1;`)}},
	} {
		if _, err := LoadMigrations(f); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func seedUserProject(t *testing.T, st *Store) (*domain.User, *domain.Project) {
	t.Helper()
	ctx := context.Background()
	now := domain.Now()
	u := &domain.User{ID: domain.NewID(), Username: "alice", DisplayName: "Alice", CreatedAt: now, UpdatedAt: now}
	if err := st.CreateUser(ctx, u, ""); err != nil {
		t.Fatal(err)
	}
	p := &domain.Project{ID: domain.NewID(), Kind: domain.ProjectPersonal, OwnerUserID: u.ID, Name: "personal",
		CreatedAt: now, UpdatedAt: now,
		Bindings: []domain.Binding{{ID: domain.NewID(), Type: domain.BindingGitRemote, Pattern: "github.com/o/r", CreatedAt: now}}}
	if err := st.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	return u, p
}

func TestConstraints(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	u, p := seedUserProject(t, st)
	now := domain.Now()

	// Duplicate username (case-insensitive) is a conflict.
	err := st.CreateUser(ctx, &domain.User{ID: domain.NewID(), Username: "ALICE", CreatedAt: now, UpdatedAt: now}, "")
	if !errors.Is(err, domain.ErrConflict) {
		t.Errorf("duplicate username: %v", err)
	}
	// Personal project without owner violates the CHECK.
	err = st.CreateProject(ctx, &domain.Project{ID: domain.NewID(), Kind: domain.ProjectPersonal, Name: "x", CreatedAt: now, UpdatedAt: now})
	if !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("ownerless personal project: %v", err)
	}
	// Team project pointing at a missing team violates the FK.
	err = st.CreateProject(ctx, &domain.Project{ID: domain.NewID(), Kind: domain.ProjectTeam, TeamID: "nope", Name: "x", CreatedAt: now, UpdatedAt: now})
	if !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("missing team: %v", err)
	}
	// Same project name for the same owner is a conflict.
	err = st.CreateProject(ctx, &domain.Project{ID: domain.NewID(), Kind: domain.ProjectPersonal, OwnerUserID: u.ID, Name: "Personal", CreatedAt: now, UpdatedAt: now})
	if !errors.Is(err, domain.ErrConflict) {
		t.Errorf("duplicate project name: %v", err)
	}
	got, err := st.GetProject(ctx, p.ID)
	if err != nil || len(got.Bindings) != 1 || got.Bindings[0].Pattern != "github.com/o/r" {
		t.Errorf("bindings: %+v %v", got, err)
	}
	if _, err := st.GetProject(ctx, "missing"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("missing project: %v", err)
	}
	// A project with memories cannot be deleted out from under them.
	m := newMemory(p.ID, "keep me")
	if err := st.InsertMemory(ctx, m); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, `DELETE FROM projects WHERE id = ?`, p.ID); err == nil {
		t.Error("deleting a project with memories should fail (ON DELETE RESTRICT)")
	}
}

func newMemory(projectID, content string) *domain.Memory {
	now := domain.Now()
	return &domain.Memory{
		ID: domain.NewID(), ProjectID: projectID, Content: content, ContentHash: domain.ContentHash(content),
		Kind: domain.KindFact, Mode: domain.ModeAuto, Status: domain.StatusActive, Trust: domain.TrustHuman,
		CreatedBy: domain.Actor{Type: domain.ActorUser, ID: "u"}, Version: 1, CreatedAt: now, UpdatedAt: now,
	}
}

func search(t *testing.T, st *Store, projectID, q string) []string {
	t.Helper()
	hits, err := st.KeywordSearch(context.Background(), q, KeywordFilter{ProjectIDs: []string{projectID}})
	if err != nil {
		t.Fatalf("search %q: %v", q, err)
	}
	ids := []string{}
	for _, h := range hits {
		ids = append(ids, h.MemoryID)
	}
	return ids
}

func TestFTSTriggers(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	_, p := seedUserProject(t, st)

	m := newMemory(p.ID, "Database migrations must be verified on MySQL 8")
	zh := newMemory(p.ID, "提交信息用中文写，不要在本机跑重任务")
	for _, x := range []*domain.Memory{m, zh} {
		if err := st.InsertMemory(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	var seg string
	if err := st.DB().QueryRow(`SELECT content_fts FROM memories WHERE id = ?`, zh.ID).Scan(&seg); err != nil || !strings.HasPrefix(seg, "提交 交信 信息") {
		t.Errorf("content_fts = %q (%v)", seg, err)
	}
	if ids := search(t, st, p.ID, "mysql"); len(ids) != 1 || ids[0] != m.ID {
		t.Errorf("english match: %v", ids)
	}
	if ids := search(t, st, p.ID, "跑重任务"); len(ids) != 1 || ids[0] != zh.ID {
		t.Errorf("chinese match: %v", ids)
	}

	m.Content, m.Version = "Migrations are verified on PostgreSQL 16", 2
	if err := st.UpdateMemoryRow(ctx, m, 1); err != nil {
		t.Fatal(err)
	}
	if ids := search(t, st, p.ID, "mysql"); len(ids) != 0 {
		t.Errorf("stale content still indexed: %v", ids)
	}
	if ids := search(t, st, p.ID, "postgresql"); len(ids) != 1 {
		t.Errorf("new content not indexed: %v", ids)
	}
	// Optimistic concurrency.
	if err := st.UpdateMemoryRow(ctx, m, 1); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("stale version update: %v", err)
	}

	if err := st.PurgeMemory(ctx, zh.ID); err != nil {
		t.Fatal(err)
	}
	if ids := search(t, st, p.ID, "跑重任务"); len(ids) != 0 {
		t.Errorf("purged content still indexed: %v", ids)
	}
	// The FTS index stays consistent with its content table.
	if _, err := st.DB().Exec(`INSERT INTO memories_fts(memories_fts, rank) VALUES ('integrity-check', 1)`); err != nil {
		t.Errorf("fts integrity-check: %v", err)
	}
}

func TestKeywordSearchChineseAndEnglish(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	_, p := seedUserProject(t, st)
	docs := map[string]string{
		"commit":  "提交信息用中文写",
		"remote":  "不要在本机跑重任务，编译和测试都放到远程构建机上",
		"mysql":   "数据库迁移必须在 MySQL 8 上验证，因为 SQLite 会掩盖语法问题",
		"pnpm":    "前端项目统一用pnpm管理依赖",
		"english": "Always run go vet before committing",
		"mixed":   "Web UI 用 React + Vite 构建",
	}
	ids := map[string]string{}
	for k, content := range docs {
		m := newMemory(p.ID, content)
		if err := st.InsertMemory(ctx, m); err != nil {
			t.Fatal(err)
		}
		ids[m.ID] = k
	}
	cases := []struct {
		query string
		want  []string // expected doc keys, any order
	}{
		{"提交信息", []string{"commit"}},
		{"中文", []string{"commit"}},
		{"远程构建", []string{"remote"}},
		{"本机 编译", []string{"remote"}}, // AND across terms
		{"数据库迁移 MySQL", []string{"mysql"}},
		{"mysql", []string{"mysql"}},
		{"sqlite 语法", []string{"mysql"}},
		{"pnpm", []string{"pnpm"}}, // ASCII inside a CJK run
		{"管理依赖", []string{"pnpm"}},
		{"go vet", []string{"english"}},
		{"Committing", []string{"english"}},
		{"react 构建", []string{"mixed"}},
		{"构建", []string{"remote", "mixed"}},
		{"中文 MySQL", nil},       // AND: no doc has both
		{"跑步", nil},             // bigram not present
		{"！？", nil},             // nothing searchable
		{`"unbalanced OR`, nil}, // operators are inert, no error
	}
	for _, c := range cases {
		got := search(t, st, p.ID, c.query)
		gotKeys := map[string]bool{}
		for _, id := range got {
			gotKeys[ids[id]] = true
		}
		ok := len(gotKeys) == len(c.want)
		for _, w := range c.want {
			ok = ok && gotKeys[w]
		}
		if !ok {
			t.Errorf("query %q: got %v, want %v", c.query, gotKeys, c.want)
		}
	}
	// Status and project filters apply.
	hits, err := st.KeywordSearch(ctx, "中文", KeywordFilter{ProjectIDs: []string{"other"}})
	if err != nil || len(hits) != 0 {
		t.Errorf("other project: %v %v", hits, err)
	}
	hits, err = st.KeywordSearch(ctx, "中文", KeywordFilter{ProjectIDs: []string{p.ID}, Statuses: []domain.MemoryStatus{domain.StatusArchived}})
	if err != nil || len(hits) != 0 {
		t.Errorf("archived filter: %v %v", hits, err)
	}
}

func TestInTxRollback(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	_, p := seedUserProject(t, st)
	m := newMemory(p.ID, "rolled back")
	sentinel := errors.New("boom")
	err := st.InTx(ctx, func(q *Q) error {
		if err := q.InsertMemory(ctx, m); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v", err)
	}
	if _, err := st.GetMemory(ctx, m.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("memory should not exist after rollback: %v", err)
	}
}

func TestMemoryListFilterAndVersions(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	_, p := seedUserProject(t, st)
	a := newMemory(p.ID, "one")
	b := newMemory(p.ID, "two")
	b.Status, b.Mode = domain.StatusArchived, domain.ModePinned
	for _, m := range []*domain.Memory{a, b} {
		if err := st.InsertMemory(ctx, m); err != nil {
			t.Fatal(err)
		}
		if err := st.InsertVersion(ctx, &domain.MemoryVersion{ID: domain.NewID(), MemoryID: m.ID, Version: 1,
			Op: domain.OpCreate, Snapshot: *m, Actor: domain.Actor{Type: domain.ActorUser, ID: "u"}, CreatedAt: m.CreatedAt}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.ListMemories(ctx, MemoryFilter{ProjectIDs: []string{p.ID}})
	if err != nil || len(got) != 1 || got[0].ID != a.ID {
		t.Errorf("default (active) list: %v %v", got, err)
	}
	got, err = st.ListMemories(ctx, MemoryFilter{ProjectIDs: []string{p.ID}, Statuses: []domain.MemoryStatus{domain.StatusArchived}, Modes: []domain.MemoryMode{domain.ModePinned}})
	if err != nil || len(got) != 1 || got[0].ID != b.ID {
		t.Errorf("archived pinned list: %v %v", got, err)
	}
	vs, err := st.ListVersions(ctx, a.ID)
	if err != nil || len(vs) != 1 || vs[0].Snapshot.Content != "one" {
		t.Errorf("versions: %v %v", vs, err)
	}
	if err := st.InsertVersion(ctx, &domain.MemoryVersion{ID: domain.NewID(), MemoryID: a.ID, Version: 1,
		Op: domain.OpUpdate, Snapshot: *a, Actor: domain.Actor{Type: domain.ActorUser}, CreatedAt: a.CreatedAt}); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("duplicate version number: %v", err)
	}
}

func TestMigration0081DependsOnlyOnCore(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "core_only.db"), Options{SkipMigrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Build a filesystem containing ONLY core migrations (0001-0009) and 0081
	// (deliberately excluding 0020_web_sessions.sql) to verify the 0001-0009
	// dependency constraint.
	all, err := LoadMigrations(migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	subset := fstest.MapFS{}
	var found0081 bool
	for _, m := range all {
		if (m.Version >= "0001" && m.Version <= "0009") || m.Version == "0081" {
			subset["migrations/"+m.File] = &fstest.MapFile{Data: []byte(m.SQL)}
			if m.Version == "0081" {
				found0081 = true
			}
		}
	}
	if !found0081 {
		t.Fatal("migration 0081 not found")
	}
	if _, err := st.migrateFS(ctx, subset); err != nil {
		t.Fatalf("0081 failed without non-core migrations: %v", err)
	}
	var n int
	if err := st.DB().QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE name = 'web_session_security'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("web_session_security missing: n=%d err=%v", n, err)
	}
}

func TestWebSessionPurgeAndOrphanCleanup(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	u, _ := seedUserProject(t, st)
	now := domain.Now()
	reauth := now

	mk := func(id, tok string, created, seen, exp int) {
		t.Helper()
		c := now.Add(time.Duration(created) * time.Minute)
		s := now.Add(time.Duration(seen) * time.Minute)
		e := now.Add(time.Duration(exp) * time.Minute)
		err := st.InTx(ctx, func(q *Q) error {
			return q.CreateWebSession(ctx, &WebSession{
				ID: id, UserID: u.ID, TokenHash: strings.Repeat(tok, 64), CSRFToken: strings.Repeat("c", 32),
				UserAgent: "ua", IP: "127.0.0.1", CreatedAt: c, LastSeenAt: s, ExpiresAt: e,
				MFAUsed: true, ReauthenticatedAt: &reauth,
			})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	mk("s-active", "1", -5, -1, 60)
	mk("s-expired-exp", "2", -10, -2, -1)
	mk("s-expired-idle", "3", -100, -50, 60) // idle cutoff -30m
	mk("s-expired-max", "4", -200, -1, 60)   // maxAge cutoff -120m
	// Insert an orphaned web_session_security row with no matching web_sessions row.
	if _, err := st.DB().ExecContext(ctx, `INSERT INTO web_session_security (session_id, user_id, mfa_used) VALUES ('s-orphan', ?, 0)`, u.ID); err != nil {
		t.Fatal(err)
	}
	n, err := st.DeleteExpiredWebSessions(ctx, now, now.Add(-30*time.Minute), now.Add(-120*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("purged = %d, want 3", n)
	}
	list, err := st.ListWebSessionsByUser(ctx, u.ID)
	if err != nil || len(list) != 1 || list[0].ID != "s-active" {
		t.Fatalf("remaining = %+v err=%v", list, err)
	}
	var secCount int
	if err := st.DB().QueryRowContext(ctx, `SELECT count(*) FROM web_session_security`).Scan(&secCount); err != nil || secCount != 1 {
		t.Fatalf("web_session_security count = %d, want 1 (orphan should be purged)", secCount)
	}
}

func TestKeywordSearchAnyOR(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	_, p := seedUserProject(t, st)
	mBody := newMemory(p.ID, "上传文件大小上限是 20MB，由 Nginx 的 client_max_body_size 限制。")
	mConn := newMemory(p.ID, "数据库连接池最大连接数设为 50，超过会触发 MySQL 的 max_connections 告警。")
	mErr := newMemory(p.ID, "消费者报 E_OUTBOX_POISON_BATCH 时导出 dead_letter 任务排查。")
	mArch := newMemory(p.ID, "archived client_max_body_size old rule")
	mArch.Status = domain.StatusArchived
	for _, m := range []*domain.Memory{mBody, mConn, mErr, mArch} {
		if err := st.InsertMemory(ctx, m); err != nil {
			t.Fatal(err)
		}
	}

	// Default AND returns nothing for a natural-language question with extra terms.
	andHits, err := st.KeywordSearch(ctx, "what is the nginx client_max_body_size limit", KeywordFilter{ProjectIDs: []string{p.ID}})
	if err != nil || len(andHits) != 0 {
		t.Fatalf("AND hits = %+v err=%v, want empty", andHits, err)
	}
	// Any=true (OR + BM25 + compound phrases) ranks the exact identifier match #1.
	orHits, err := st.KeywordSearch(ctx, "what is the nginx client_max_body_size limit", KeywordFilter{ProjectIDs: []string{p.ID}, Any: true})
	if err != nil || len(orHits) == 0 || orHits[0].MemoryID != mBody.ID {
		t.Fatalf("OR hits = %+v err=%v, want %s first", orHits, err, mBody.ID)
	}
	if orHits[0].Score >= 0 {
		t.Errorf("expected negative FTS5 bm25 score, got %v", orHits[0].Score)
	}
	// CJK-adjacent identifier without spaces matches cleanly.
	zhHits, err := st.KeywordSearch(ctx, "排查E_OUTBOX_POISON_BATCH怎么处理", KeywordFilter{ProjectIDs: []string{p.ID}, Any: true})
	if err != nil || len(zhHits) == 0 || zhHits[0].MemoryID != mErr.ID {
		t.Fatalf("CJK+ident OR hits = %+v err=%v, want %s first", zhHits, err, mErr.ID)
	}
	// Archived memories are excluded unless requested; FTS5 operators stay inert.
	for _, h := range orHits {
		if h.MemoryID == mArch.ID {
			t.Errorf("archived memory leaked into active OR search")
		}
	}
	if _, err := st.KeywordSearch(ctx, `"unbalanced OR NEAR(x) * col:val`, KeywordFilter{ProjectIDs: []string{p.ID}, Any: true}); err != nil {
		t.Errorf("FTS5 operator input errored: %v", err)
	}
}
