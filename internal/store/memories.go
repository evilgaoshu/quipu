package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/secrets"
	"github.com/evilgaoshu/quipu/internal/textseg"
)

const memoryCols = `id, project_id, content, content_hash, kind, mode, status, trust, scope,
	COALESCE(source_agent_id, ''), COALESCE(source_session_id, ''), source_harness, source_repo,
	source_branch, source_commit, source_cwd, source_excerpt, source_excerpt_expires_at, created_by_type, created_by_id,
	version, use_count, last_used_at, expires_at, created_at, updated_at, deleted_at`

func scanMemory(sc interface{ Scan(...any) error }) (*domain.Memory, error) {
	var (
		m                                domain.Memory
		kind, mode, status, trust, scope string
		createdByType                    string
		created, updated                 string
		excerptExp                       sql.NullString
		lastUsed, expires, deleted       sql.NullString
	)
	if err := sc.Scan(&m.ID, &m.ProjectID, &m.Content, &m.ContentHash, &kind, &mode, &status, &trust, &scope,
		&m.Source.AgentID, &m.Source.SessionID, &m.Source.Harness, &m.Source.Repo,
		&m.Source.Branch, &m.Source.Commit, &m.Source.Cwd, &m.Source.Excerpt, &excerptExp, &createdByType, &m.CreatedBy.ID,
		&m.Version, &m.UseCount, &lastUsed, &expires, &created, &updated, &deleted); err != nil {
		return nil, err
	}
	m.Kind, m.Mode, m.Status, m.Trust = domain.MemoryKind(kind), domain.MemoryMode(mode), domain.MemoryStatus(status), domain.Trust(trust)
	m.CreatedBy.Type = domain.ActorType(createdByType)
	if err := json.Unmarshal([]byte(scope), &m.Scope); err != nil {
		return nil, err
	}
	m.Source.ExcerptExpiresAt = parseNullTS(excerptExp)
	m.LastUsedAt, m.ExpiresAt, m.DeletedAt = parseNullTS(lastUsed), parseNullTS(expires), parseNullTS(deleted)
	m.CreatedAt, m.UpdatedAt = parseTS(created), parseTS(updated)
	m.Redactions = secrets.Markers(m.Content, m.Source.Excerpt)
	return &m, nil
}

// InsertMemory inserts a new memory row (version history is written separately
// with InsertVersion, normally in the same transaction).
func (q *Q) InsertMemory(ctx context.Context, m *domain.Memory) error {
	scope, err := toJSON(m.Scope)
	if err != nil {
		return err
	}
	_, err = q.db.ExecContext(ctx, `INSERT INTO memories (`+memoryInsertCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.ProjectID, m.Content, textseg.SegmentForFTS(m.Content), m.ContentHash, string(m.Kind), string(m.Mode), string(m.Status), string(m.Trust), scope,
		nullStr(m.Source.AgentID), nullStr(m.Source.SessionID), m.Source.Harness, m.Source.Repo,
		m.Source.Branch, m.Source.Commit, m.Source.Cwd, m.Source.Excerpt, tsPtr(m.Source.ExcerptExpiresAt), string(m.CreatedBy.Type), m.CreatedBy.ID,
		m.Version, m.UseCount, tsPtr(m.LastUsedAt), tsPtr(m.ExpiresAt), ts(m.CreatedAt), ts(m.UpdatedAt), tsPtr(m.DeletedAt))
	return mapErr(err, "memory")
}

const memoryInsertCols = `id, project_id, content, content_fts, content_hash, kind, mode, status, trust, scope,
	source_agent_id, source_session_id, source_harness, source_repo,
	source_branch, source_commit, source_cwd, source_excerpt, source_excerpt_expires_at, created_by_type, created_by_id,
	version, use_count, last_used_at, expires_at, created_at, updated_at, deleted_at`

// GetMemory returns a memory by id (any status).
func (q *Q) GetMemory(ctx context.Context, id string) (*domain.Memory, error) {
	m, err := scanMemory(q.db.QueryRowContext(ctx, `SELECT `+memoryCols+` FROM memories WHERE id = ?`, id))
	if err != nil {
		return nil, mapErr(err, "memory")
	}
	if err := q.attachDerived(ctx, []*domain.Memory{m}); err != nil {
		return nil, err
	}
	return m, nil
}

// MemoryFilter selects memories. ProjectIDs is required by callers that
// enforce permissions; an empty ProjectIDs means "no restriction".
type MemoryFilter struct {
	ProjectIDs []string
	IDs        []string
	Statuses   []domain.MemoryStatus // default: active only
	Kinds      []domain.MemoryKind
	Modes      []domain.MemoryMode
	Trust      domain.Trust
	// Query restricts to memories matching an FTS5 keyword query (segmented
	// with textseg.MatchQuery). A query without searchable terms matches nothing.
	Query string
	// Keyset cursor: only memories strictly after (UpdatedBefore, BeforeID)
	// in the (updated_at DESC, id DESC) order. Ignored when BeforeID is "".
	UpdatedBefore time.Time
	BeforeID      string
	Limit         int // default 50, max 500
	Offset        int
	// ExcludeSuperseded drops memories replaced by an active or archived
	// memory (relations of type supersedes).
	ExcludeSuperseded bool
	// Stale, when non-nil, keeps only stale (true) or only non-stale
	// (false) memories. StaleCutoffs gives, per project, the time before
	// which an active mode=auto memory's last activity makes it stale;
	// projects without an entry (decay off) have no stale memories.
	Stale        *bool
	StaleCutoffs map[string]time.Time
}

// activitySQL is the last activity of a memory (domain.Memory.LastActivity),
// spelled exactly like the memories_activity index expression.
const activitySQL = `max(COALESCE(last_used_at, updated_at), updated_at)`

// staleCondition returns the SQL condition "memory is stale" for the given
// per-project cutoffs, or "0" when no project decays.
func staleCondition(cutoffs map[string]time.Time) (string, []any) {
	if len(cutoffs) == 0 {
		return "0", nil
	}
	var (
		b    strings.Builder
		args []any
	)
	b.WriteString("(status = 'active' AND mode = 'auto' AND " + activitySQL + " < CASE project_id")
	for _, id := range sortedKeys(cutoffs) {
		b.WriteString(" WHEN ? THEN ?")
		args = append(args, id, ts(cutoffs[id]))
	}
	b.WriteString(" ELSE '' END)")
	return b.String(), args
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ListMemories returns memories matching f, most recently updated first.
func (q *Q) ListMemories(ctx context.Context, f MemoryFilter) ([]*domain.Memory, error) {
	var (
		where []string
		args  []any
	)
	in := func(col string, vals []any) {
		where = append(where, col+" IN ("+placeholders(len(vals))+")")
		args = append(args, vals...)
	}
	if len(f.ProjectIDs) > 0 {
		in("project_id", anySlice(f.ProjectIDs))
	}
	if len(f.IDs) > 0 {
		in("id", anySlice(f.IDs))
	}
	statuses := f.Statuses
	if len(statuses) == 0 {
		statuses = []domain.MemoryStatus{domain.StatusActive}
	}
	in("status", anySlice(statuses))
	if len(f.Kinds) > 0 {
		in("kind", anySlice(f.Kinds))
	}
	if len(f.Modes) > 0 {
		in("mode", anySlice(f.Modes))
	}
	if f.Trust != "" {
		where = append(where, "trust = ?")
		args = append(args, string(f.Trust))
	}
	if f.Query != "" {
		match := textseg.MatchQuery(f.Query)
		if match == "" {
			return nil, nil
		}
		where = append(where, "seq IN (SELECT rowid FROM memories_fts WHERE memories_fts MATCH ?)")
		args = append(args, match)
	}
	if f.BeforeID != "" {
		c := ts(f.UpdatedBefore)
		where = append(where, "(updated_at < ? OR (updated_at = ? AND id < ?))")
		args = append(args, c, c, f.BeforeID)
	}
	if f.ExcludeSuperseded {
		where = append(where, "NOT "+fmt.Sprintf(supersededSQL, "memories.id"))
	}
	if f.Stale != nil {
		cond, cargs := staleCondition(f.StaleCutoffs)
		if !*f.Stale {
			cond = "NOT " + cond
		}
		where = append(where, cond)
		args = append(args, cargs...)
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	query := `SELECT ` + memoryCols + ` FROM memories WHERE ` + strings.Join(where, " AND ") +
		` ORDER BY updated_at DESC, id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, f.Offset)
	// database/sql cannot bind named string types; normalise to string.
	for i, a := range args {
		switch v := a.(type) {
		case domain.MemoryStatus:
			args[i] = string(v)
		case domain.MemoryKind:
			args[i] = string(v)
		case domain.MemoryMode:
			args[i] = string(v)
		}
	}
	rows, err := q.db.QueryContext(ctx, query, args...)
	if err != nil {
		if f.Query != "" && strings.Contains(err.Error(), "fts5") {
			return nil, domain.Invalidf("invalid search query")
		}
		return nil, mapErr(err, "memory")
	}
	defer rows.Close()
	var out []*domain.Memory
	for rows.Next() {
		m, err := scanMemory(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err := q.attachDerived(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateMemoryRow writes all mutable fields of m, bumping nothing itself.
// It succeeds only if the stored version equals prevVersion (optimistic
// concurrency); otherwise it returns domain.ErrConflict.
func (q *Q) UpdateMemoryRow(ctx context.Context, m *domain.Memory, prevVersion int) error {
	scope, err := toJSON(m.Scope)
	if err != nil {
		return err
	}
	res, err := q.db.ExecContext(ctx, `UPDATE memories SET
		content = ?, content_fts = ?, content_hash = ?, kind = ?, mode = ?, status = ?, trust = ?, scope = ?,
		version = ?, expires_at = ?, updated_at = ?, deleted_at = ?
		WHERE id = ? AND version = ?`,
		m.Content, textseg.SegmentForFTS(m.Content), m.ContentHash, string(m.Kind), string(m.Mode), string(m.Status), string(m.Trust), scope,
		m.Version, tsPtr(m.ExpiresAt), ts(m.UpdatedAt), tsPtr(m.DeletedAt), m.ID, prevVersion)
	if err != nil {
		return mapErr(err, "memory")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.Conflictf("memory %s was modified concurrently (expected version %d)", m.ID, prevVersion)
	}
	return nil
}

// MarkMemoriesUsed increments use_count and sets last_used_at.
func (q *Q) MarkMemoriesUsed(ctx context.Context, ids []string, at time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	args := append([]any{ts(at)}, anySlice(ids)...)
	_, err := q.db.ExecContext(ctx, `UPDATE memories SET use_count = use_count + 1, last_used_at = ?
		WHERE id IN (`+placeholders(len(ids))+`)`, args...)
	return mapErr(err, "memory")
}

// PurgeMemory hard-deletes a memory and (by cascade) its versions and reviews.
func (q *Q) PurgeMemory(ctx context.Context, id string) error {
	res, err := q.db.ExecContext(ctx, `DELETE FROM memories WHERE id = ?`, id)
	return mustAffect(res, err, "memory")
}

// ClearExpiredMemoryExcerpts physically wipes expired session-backed excerpts
// so only the provenance reference remains past retention. It clears:
//   - any row whose explicit source_excerpt_expires_at <= now;
//   - when retainNone is true, any session-backed row still holding an excerpt;
//   - when cutoff is non-zero, any session-backed row created before cutoff
//     (covers pre-0110 upgraded rows or shortened retain_days).
func (q *Q) ClearExpiredMemoryExcerpts(ctx context.Context, now time.Time, retainNone bool, cutoff time.Time) (int64, error) {
	nowTS := ts(now)
	var total int64
	res, err := q.db.ExecContext(ctx, `UPDATE memories SET source_excerpt = ''
		WHERE source_excerpt <> '' AND source_excerpt_expires_at IS NOT NULL AND source_excerpt_expires_at <= ?`, nowTS)
	if err != nil {
		return 0, mapErr(err, "memory")
	}
	if n, err := res.RowsAffected(); err == nil {
		total += n
	}
	if retainNone {
		res, err := q.db.ExecContext(ctx, `UPDATE memories
			SET source_excerpt = '', source_excerpt_expires_at = COALESCE(source_excerpt_expires_at, ?)
			WHERE source_excerpt <> '' AND source_session_id IS NOT NULL`, nowTS)
		if err != nil {
			return total, mapErr(err, "memory")
		}
		if n, err := res.RowsAffected(); err == nil {
			total += n
		}
	} else if !cutoff.IsZero() {
		res, err := q.db.ExecContext(ctx, `UPDATE memories
			SET source_excerpt = '', source_excerpt_expires_at = COALESCE(source_excerpt_expires_at, ?)
			WHERE source_excerpt <> '' AND source_session_id IS NOT NULL AND created_at < ?`, nowTS, ts(cutoff))
		if err != nil {
			return total, mapErr(err, "memory")
		}
		if n, err := res.RowsAffected(); err == nil {
			total += n
		}
	}
	return total, nil
}

// FindMemoryByHash returns non-deleted memories in a project with the same content hash.
func (q *Q) FindMemoryByHash(ctx context.Context, projectID, hash string) ([]*domain.Memory, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT `+memoryCols+` FROM memories
		WHERE project_id = ? AND content_hash = ? AND status <> 'deleted' ORDER BY created_at`, projectID, hash)
	if err != nil {
		return nil, mapErr(err, "memory")
	}
	defer rows.Close()
	var out []*domain.Memory
	for rows.Next() {
		m, err := scanMemory(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ---- versions ----

// InsertVersion appends a version snapshot.
func (q *Q) InsertVersion(ctx context.Context, v *domain.MemoryVersion) error {
	snap, err := toJSON(v.Snapshot)
	if err != nil {
		return err
	}
	_, err = q.db.ExecContext(ctx, `INSERT INTO memory_versions
		(id, memory_id, version, op, snapshot, actor_type, actor_id, reason, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		v.ID, v.MemoryID, v.Version, string(v.Op), snap, string(v.Actor.Type), v.Actor.ID, v.Reason, ts(v.CreatedAt))
	return mapErr(err, "memory version")
}

func scanVersion(sc interface{ Scan(...any) error }) (*domain.MemoryVersion, error) {
	var (
		v                            domain.MemoryVersion
		op, snap, actorType, created string
	)
	if err := sc.Scan(&v.ID, &v.MemoryID, &v.Version, &op, &snap, &actorType, &v.Actor.ID, &v.Reason, &created); err != nil {
		return nil, err
	}
	v.Op, v.Actor.Type, v.CreatedAt = domain.VersionOp(op), domain.ActorType(actorType), parseTS(created)
	if err := json.Unmarshal([]byte(snap), &v.Snapshot); err != nil {
		return nil, err
	}
	return &v, nil
}

const versionCols = `id, memory_id, version, op, snapshot, actor_type, actor_id, reason, created_at`

// ListVersions returns all versions of a memory, oldest first.
func (q *Q) ListVersions(ctx context.Context, memoryID string) ([]*domain.MemoryVersion, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT `+versionCols+` FROM memory_versions WHERE memory_id = ? ORDER BY version`, memoryID)
	if err != nil {
		return nil, mapErr(err, "memory version")
	}
	defer rows.Close()
	var out []*domain.MemoryVersion
	for rows.Next() {
		v, err := scanVersion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// GetVersion returns one version of a memory.
func (q *Q) GetVersion(ctx context.Context, memoryID string, version int) (*domain.MemoryVersion, error) {
	v, err := scanVersion(q.db.QueryRowContext(ctx, `SELECT `+versionCols+` FROM memory_versions
		WHERE memory_id = ? AND version = ?`, memoryID, version))
	return v, mapErr(err, "memory version")
}

// ---- reviews ----

// InsertReview stores a review item.
func (q *Q) InsertReview(ctx context.Context, r *domain.Review) error {
	proposed := string(r.Proposed)
	if proposed == "" {
		proposed = "{}"
	}
	var base any
	if r.BaseVersion > 0 {
		base = r.BaseVersion
	}
	_, err := q.db.ExecContext(ctx, `INSERT INTO reviews
		(id, project_id, memory_id, op, proposed, base_version, proposer_type, proposer_id, session_id, reason,
		 status, decided_by, decided_at, decision_note, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.ProjectID, nullStr(r.MemoryID), r.Op, proposed, base, string(r.Proposer.Type), r.Proposer.ID,
		nullStr(r.SessionID), r.Reason, string(r.Status), nullStr(r.DecidedBy), tsPtr(r.DecidedAt), r.DecisionNote,
		ts(r.CreatedAt))
	return mapErr(err, "review")
}

// GetReview returns a review by id.
func (q *Q) GetReview(ctx context.Context, id string) (*domain.Review, error) {
	r, err := scanReview(q.db.QueryRowContext(ctx, `SELECT `+reviewCols+` FROM reviews WHERE id = ?`, id))
	if err != nil {
		return nil, mapErr(err, "review")
	}
	return r, nil
}

// ---- audit ----

// AuditEntry is a row of audit_log.
type AuditEntry struct {
	Actor      domain.Actor
	Action     string
	TargetType string
	TargetID   string
	ProjectID  string
	Meta       map[string]any
	CreatedAt  time.Time
}

// InsertAudit appends to the audit log.
func (q *Q) InsertAudit(ctx context.Context, e *AuditEntry) error {
	meta := "{}"
	if m := addRequestMeta(ctx, e.Meta); len(m) > 0 {
		b, err := json.Marshal(m)
		if err != nil {
			return err
		}
		meta = string(b)
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = domain.Now()
	}
	_, err := q.db.ExecContext(ctx, `INSERT INTO audit_log
		(actor_type, actor_id, action, target_type, target_id, project_id, meta, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, string(e.Actor.Type), e.Actor.ID, e.Action, e.TargetType, e.TargetID,
		nullStr(e.ProjectID), meta, ts(e.CreatedAt))
	return mapErr(err, "audit entry")
}
