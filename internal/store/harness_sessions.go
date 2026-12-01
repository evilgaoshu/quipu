package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// HarnessSession is a harness session reported by hooks (table sessions).
type HarnessSession struct {
	ID         string `json:"id"`
	AgentID    string `json:"agent_id"`
	Harness    string `json:"harness"`
	ExternalID string `json:"external_id"`
	Repo       string `json:"repo"`
	Branch     string `json:"branch"`
	Commit     string `json:"commit,omitempty"`
	Cwd        string `json:"cwd"`
	// ProjectID and PersonalProjectID are the bound projects ("" if none).
	ProjectID         string         `json:"project_id,omitempty"`
	PersonalProjectID string         `json:"personal_project_id,omitempty"`
	Meta              map[string]any `json:"meta"`
	StartedAt         time.Time      `json:"started_at"`
	LastSeenAt        time.Time      `json:"last_seen_at"`
	EndedAt           *time.Time     `json:"ended_at,omitempty"`
	LastEventOffset   int64          `json:"last_event_offset"`
	ExtractedSeq      int64          `json:"extracted_seq"`
	LastExtractedAt   *time.Time     `json:"last_extracted_at,omitempty"`
}

const harnessSessionCols = `id, agent_id, harness, external_id, repo, branch, commit_sha, cwd,
	COALESCE(project_id, ''), COALESCE(personal_project_id, ''), meta, started_at, last_seen_at,
	ended_at, last_event_offset, extracted_seq, last_extracted_at`

func scanHarnessSession(sc interface{ Scan(...any) error }) (*HarnessSession, error) {
	var (
		s                   HarnessSession
		meta, started, seen string
		ended, extracted    sql.NullString
	)
	if err := sc.Scan(&s.ID, &s.AgentID, &s.Harness, &s.ExternalID, &s.Repo, &s.Branch, &s.Commit, &s.Cwd,
		&s.ProjectID, &s.PersonalProjectID, &meta, &started, &seen, &ended, &s.LastEventOffset,
		&s.ExtractedSeq, &extracted); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(meta), &s.Meta); err != nil || s.Meta == nil {
		s.Meta = map[string]any{}
	}
	s.StartedAt, s.LastSeenAt = parseTS(started), parseTS(seen)
	s.EndedAt, s.LastExtractedAt = parseNullTS(ended), parseNullTS(extracted)
	return &s, nil
}

// UpsertHarnessSession records a session by (agent, harness, external id):
// a new row on first sight, otherwise last_seen_at is bumped, repo, branch,
// commit and cwd are updated when non-empty, and a session that had ended is
// reopened (resumed sessions report again). The stored row is returned.
func (q *Q) UpsertHarnessSession(ctx context.Context, s *HarnessSession) (*HarnessSession, error) {
	meta := "{}"
	if len(s.Meta) > 0 {
		var err error
		if meta, err = toJSON(s.Meta); err != nil {
			return nil, err
		}
	}
	if s.ID == "" {
		s.ID = domain.NewID()
	}
	now := s.LastSeenAt
	if now.IsZero() {
		now = domain.Now()
	}
	_, err := q.db.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, harness, external_id, repo, branch, commit_sha, cwd,
			meta, started_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (agent_id, harness, external_id) DO UPDATE SET
			last_seen_at = excluded.last_seen_at,
			repo       = CASE WHEN excluded.repo <> '' THEN excluded.repo ELSE sessions.repo END,
			branch     = CASE WHEN excluded.branch <> '' THEN excluded.branch ELSE sessions.branch END,
			commit_sha = CASE WHEN excluded.commit_sha <> '' THEN excluded.commit_sha ELSE sessions.commit_sha END,
			cwd        = CASE WHEN excluded.cwd <> '' THEN excluded.cwd ELSE sessions.cwd END,
			meta       = json_patch(sessions.meta, excluded.meta),
			ended_at   = NULL`,
		s.ID, s.AgentID, s.Harness, s.ExternalID, s.Repo, s.Branch, s.Commit, s.Cwd, meta, ts(now), ts(now))
	if err != nil {
		return nil, mapErr(err, "session")
	}
	row, err := scanHarnessSession(q.db.QueryRowContext(ctx, `SELECT `+harnessSessionCols+` FROM sessions
		WHERE agent_id = ? AND harness = ? AND external_id = ?`, s.AgentID, s.Harness, s.ExternalID))
	return row, mapErr(err, "session")
}

// GetHarnessSession returns a session by internal id.
func (q *Q) GetHarnessSession(ctx context.Context, id string) (*HarnessSession, error) {
	s, err := scanHarnessSession(q.db.QueryRowContext(ctx, `SELECT `+harnessSessionCols+` FROM sessions WHERE id = ?`, id))
	return s, mapErr(err, "session")
}

// SessionOwner identifies who owns a harness session (its agent and that
// agent's owning user), for batch session authorization checks.
type SessionOwner struct {
	AgentID     string
	OwnerUserID string
}

// SessionOwners returns session id -> owner for existing sessions in ids.
func (q *Q) SessionOwners(ctx context.Context, ids []string) (map[string]SessionOwner, error) {
	out := make(map[string]SessionOwner, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	for start := 0; start < len(ids); start += 500 {
		chunk := ids[start:min(start+500, len(ids))]
		rows, err := q.db.QueryContext(ctx, `SELECT s.id, s.agent_id, a.user_id
			FROM sessions s JOIN agents a ON a.id = s.agent_id
			WHERE s.id IN (`+placeholders(len(chunk))+`)`, anySlice(chunk)...)
		if err != nil {
			return nil, mapErr(err, "session")
		}
		for rows.Next() {
			var sid string
			var own SessionOwner
			if err := rows.Scan(&sid, &own.AgentID, &own.OwnerUserID); err != nil {
				rows.Close()
				return nil, err
			}
			out[sid] = own
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// SetSessionProjects stores the bound projects.
func (q *Q) SetSessionProjects(ctx context.Context, id, projectID, personalID string) error {
	_, err := q.db.ExecContext(ctx, `UPDATE sessions SET project_id = ?, personal_project_id = ? WHERE id = ?`,
		nullStr(projectID), nullStr(personalID), id)
	return mapErr(err, "session")
}

// PatchSessionMeta merges patch into the session's meta JSON (RFC 7396:
// null values delete keys).
func (q *Q) PatchSessionMeta(ctx context.Context, id string, patch map[string]any) error {
	b, err := toJSON(patch)
	if err != nil {
		return err
	}
	_, err = q.db.ExecContext(ctx, `UPDATE sessions SET meta = json_patch(meta, ?) WHERE id = ?`, b, id)
	return mapErr(err, "session")
}

// SetSessionOffset records the transcript offset already reported.
func (q *Q) SetSessionOffset(ctx context.Context, id string, offset int64) error {
	_, err := q.db.ExecContext(ctx, `UPDATE sessions SET last_event_offset = ? WHERE id = ?`, offset, id)
	return mapErr(err, "session")
}

// EndHarnessSession marks a session as ended.
func (q *Q) EndHarnessSession(ctx context.Context, id string, at time.Time) error {
	_, err := q.db.ExecContext(ctx, `UPDATE sessions SET ended_at = ? WHERE id = ? AND ended_at IS NULL`, ts(at), id)
	return mapErr(err, "session")
}

// SetExtractedSeq records the last session event processed by extraction.
func (q *Q) SetExtractedSeq(ctx context.Context, id string, seq int64, at time.Time) error {
	_, err := q.db.ExecContext(ctx, `UPDATE sessions SET extracted_seq = MAX(extracted_seq, ?), last_extracted_at = ? WHERE id = ?`,
		seq, ts(at), id)
	return mapErr(err, "session")
}

// SessionFilter selects sessions.
type SessionFilter struct {
	// AgentIDs restricts to these agents (required by permission-checked
	// callers; empty means no restriction).
	AgentIDs []string
	// Before is a keyset cursor on (last_seen_at, id) descending.
	BeforeSeen time.Time
	BeforeID   string
	Limit      int
}

// ListHarnessSessions returns sessions, most recently active first.
func (q *Q) ListHarnessSessions(ctx context.Context, f SessionFilter) ([]*HarnessSession, error) {
	var where []string
	var args []any
	if len(f.AgentIDs) > 0 {
		where = append(where, "agent_id IN ("+placeholders(len(f.AgentIDs))+")")
		args = append(args, anySlice(f.AgentIDs)...)
	}
	if f.BeforeID != "" {
		where = append(where, "(last_seen_at < ? OR (last_seen_at = ? AND id < ?))")
		args = append(args, ts(f.BeforeSeen), ts(f.BeforeSeen), f.BeforeID)
	}
	query := `SELECT ` + harnessSessionCols + ` FROM sessions`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY last_seen_at DESC, id DESC LIMIT ?"
	args = append(args, clampLimit(f.Limit))
	rows, err := q.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, mapErr(err, "session")
	}
	defer rows.Close()
	var out []*HarnessSession
	for rows.Next() {
		s, err := scanHarnessSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// SessionsToExtract returns sessions idle since idleBefore that still have
// unextracted events and have not been extraction-attempted since their
// last activity (not every harness sends SessionEnd; events reported while
// an extraction was running are picked up here too).
func (q *Q) SessionsToExtract(ctx context.Context, idleBefore time.Time, limit int) ([]*HarnessSession, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT `+harnessSessionCols+` FROM sessions s
		WHERE s.last_seen_at < ?
		  AND (s.last_extracted_at IS NULL OR s.last_extracted_at < s.last_seen_at)
		  AND EXISTS (SELECT 1 FROM session_events e WHERE e.session_id = s.id AND e.seq > s.extracted_seq)
		ORDER BY s.last_seen_at LIMIT ?`, ts(idleBefore), clampLimit(limit))
	if err != nil {
		return nil, mapErr(err, "session")
	}
	defer rows.Close()
	var out []*HarnessSession
	for rows.Next() {
		s, err := scanHarnessSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// SessionEvent is a redacted transcript fragment (table session_events).
type SessionEvent struct {
	ID        int64     `json:"id"`
	SessionID string    `json:"session_id"`
	Seq       int64     `json:"seq"`
	Role      string    `json:"role"`
	Content   string    `json:"content"`
	Tokens    int       `json:"tokens"`
	CreatedAt time.Time `json:"created_at"`
}

// AppendSessionEvents appends events with consecutive seq numbers after
// the session's current maximum and returns the last seq.
func (q *Q) AppendSessionEvents(ctx context.Context, sessionID string, evs []SessionEvent) (int64, error) {
	var last int64
	if err := q.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM session_events WHERE session_id = ?`, sessionID).Scan(&last); err != nil {
		return 0, mapErr(err, "session event")
	}
	// Retention may have removed old events; keep seq monotonic with the
	// extraction cursor too.
	var extracted int64
	if err := q.db.QueryRowContext(ctx, `SELECT extracted_seq FROM sessions WHERE id = ?`, sessionID).Scan(&extracted); err != nil {
		return 0, mapErr(err, "session")
	}
	if extracted > last {
		last = extracted
	}
	for _, e := range evs {
		last++
		at := e.CreatedAt
		if at.IsZero() {
			at = domain.Now()
		}
		if _, err := q.db.ExecContext(ctx, `INSERT INTO session_events (session_id, seq, role, content_redacted, tokens, created_at)
			VALUES (?, ?, ?, ?, ?, ?)`, sessionID, last, e.Role, e.Content, e.Tokens, ts(at)); err != nil {
			return 0, mapErr(err, "session event")
		}
	}
	return last, nil
}

// ListSessionEvents returns events with seq > afterSeq (up to limit, in order).
func (q *Q) ListSessionEvents(ctx context.Context, sessionID string, afterSeq int64, limit int) ([]SessionEvent, error) {
	if limit <= 0 {
		limit = 10000
	}
	rows, err := q.db.QueryContext(ctx, `SELECT id, session_id, seq, role, content_redacted, tokens, created_at
		FROM session_events WHERE session_id = ? AND seq > ? ORDER BY seq LIMIT ?`, sessionID, afterSeq, limit)
	if err != nil {
		return nil, mapErr(err, "session event")
	}
	defer rows.Close()
	var out []SessionEvent
	for rows.Next() {
		var e SessionEvent
		var created string
		if err := rows.Scan(&e.ID, &e.SessionID, &e.Seq, &e.Role, &e.Content, &e.Tokens, &created); err != nil {
			return nil, err
		}
		e.CreatedAt = parseTS(created)
		out = append(out, e)
	}
	return out, rows.Err()
}

// SessionEventStats summarises a session's stored events.
type SessionEventStats struct {
	Count              int   `json:"count"`
	MaxSeq             int64 `json:"max_seq"`
	Tokens             int   `json:"tokens"`
	UnextractedCount   int   `json:"unextracted_count"`
	UnextractedTokens  int   `json:"unextracted_tokens"`
	UnextractedUserMsg int   `json:"unextracted_user_messages"`
}

// SessionEventStats returns counts for a session given its extraction cursor.
func (q *Q) SessionEventStats(ctx context.Context, sessionID string, extractedSeq int64) (SessionEventStats, error) {
	var s SessionEventStats
	err := q.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(seq), 0), COALESCE(SUM(tokens), 0),
			COALESCE(SUM(seq > ?), 0), COALESCE(SUM(CASE WHEN seq > ? THEN tokens ELSE 0 END), 0),
			COALESCE(SUM(seq > ? AND role = 'user'), 0)
		FROM session_events WHERE session_id = ?`, extractedSeq, extractedSeq, extractedSeq, sessionID).
		Scan(&s.Count, &s.MaxSeq, &s.Tokens, &s.UnextractedCount, &s.UnextractedTokens, &s.UnextractedUserMsg)
	return s, mapErr(err, "session event")
}

// DeleteSessionEventsUpTo removes a session's events with seq <= seq
// (retain = "none": raw fragments go away once extracted).
func (q *Q) DeleteSessionEventsUpTo(ctx context.Context, sessionID string, seq int64) (int64, error) {
	res, err := q.db.ExecContext(ctx, `DELETE FROM session_events WHERE session_id = ? AND seq <= ?`, sessionID, seq)
	if err != nil {
		return 0, mapErr(err, "session event")
	}
	return res.RowsAffected()
}

// DeleteSessionEventsBefore removes events created before t (retention).
func (q *Q) DeleteSessionEventsBefore(ctx context.Context, t time.Time) (int64, error) {
	res, err := q.db.ExecContext(ctx, `DELETE FROM session_events WHERE created_at < ?`, ts(t))
	if err != nil {
		return 0, mapErr(err, "session event")
	}
	return res.RowsAffected()
}

// Injection is one row of injection_log.
type Injection struct {
	ID        string          `json:"id"`
	SessionID string          `json:"session_id,omitempty"`
	AgentID   string          `json:"agent_id,omitempty"`
	Event     string          `json:"event"`
	Query     string          `json:"query,omitempty"`
	MemoryIDs []string        `json:"memory_ids"`
	Details   json.RawMessage `json:"details"`
	Tokens    int             `json:"tokens"`
	CreatedAt time.Time       `json:"created_at"`
}

// InsertInjection writes an injection_log row.
func (q *Q) InsertInjection(ctx context.Context, in *Injection) error {
	if in.ID == "" {
		in.ID = domain.NewID()
	}
	if in.CreatedAt.IsZero() {
		in.CreatedAt = domain.Now()
	}
	ids, err := toJSON(in.MemoryIDs)
	if err != nil {
		return err
	}
	if in.MemoryIDs == nil {
		ids = "[]"
	}
	details := string(in.Details)
	if details == "" {
		details = "{}"
	}
	_, err = q.db.ExecContext(ctx, `INSERT INTO injection_log (id, session_id, agent_id, event, query, memory_ids, scores, tokens, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, in.ID, nullStr(in.SessionID), nullStr(in.AgentID), in.Event, in.Query,
		ids, details, in.Tokens, ts(in.CreatedAt))
	return mapErr(err, "injection")
}

// InjectionFilter selects injection_log rows.
type InjectionFilter struct {
	SessionID string
	// AgentIDs restricts to these agents (permission scope); empty = any.
	AgentIDs []string
	// MemoryID restricts to injections that included this memory.
	MemoryID string
	Limit    int
}

// ListInjections returns injections, newest first.
func (q *Q) ListInjections(ctx context.Context, f InjectionFilter) ([]*Injection, error) {
	var where []string
	var args []any
	if f.SessionID != "" {
		where = append(where, "session_id = ?")
		args = append(args, f.SessionID)
	}
	if len(f.AgentIDs) > 0 {
		where = append(where, "agent_id IN ("+placeholders(len(f.AgentIDs))+")")
		args = append(args, anySlice(f.AgentIDs)...)
	}
	if f.MemoryID != "" {
		where = append(where, "id IN (SELECT injection_id FROM injection_items WHERE memory_id = ?)")
		args = append(args, f.MemoryID)
	}
	query := `SELECT id, COALESCE(session_id, ''), COALESCE(agent_id, ''), event, query, memory_ids, scores, tokens, created_at FROM injection_log`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY created_at DESC, id DESC LIMIT ?"
	args = append(args, clampLimit(f.Limit))
	rows, err := q.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, mapErr(err, "injection")
	}
	defer rows.Close()
	var out []*Injection
	for rows.Next() {
		var in Injection
		var ids, details, created string
		if err := rows.Scan(&in.ID, &in.SessionID, &in.AgentID, &in.Event, &in.Query, &ids, &details, &in.Tokens, &created); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(ids), &in.MemoryIDs)
		if in.MemoryIDs == nil {
			in.MemoryIDs = []string{}
		}
		in.Details = json.RawMessage(details)
		in.CreatedAt = parseTS(created)
		out = append(out, &in)
	}
	return out, rows.Err()
}

// InjectedMemoryIDs returns the ids of every memory already injected into
// a session.
func (q *Q) InjectedMemoryIDs(ctx context.Context, sessionID string) (map[string]bool, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT DISTINCT j.value FROM injection_log, json_each(injection_log.memory_ids) AS j
		WHERE injection_log.session_id = ?`, sessionID)
	if err != nil {
		return nil, mapErr(err, "injection")
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// CountInjections returns the number of injection_log rows for a session.
func (q *Q) CountInjections(ctx context.Context, sessionID string) (int, error) {
	var n int
	err := q.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM injection_log WHERE session_id = ?`, sessionID).Scan(&n)
	return n, mapErr(err, "injection")
}

// ExtractionRun is one row of extraction_runs.
type ExtractionRun struct {
	ID           string          `json:"id"`
	SessionID    string          `json:"session_id,omitempty"`
	AgentID      string          `json:"agent_id,omitempty"`
	Status       string          `json:"status"`
	FromSeq      int64           `json:"from_seq"`
	ToSeq        int64           `json:"to_seq"`
	Chunks       int             `json:"chunks"`
	LLMCalls     int             `json:"llm_calls"`
	Model        string          `json:"model,omitempty"`
	InputTokens  int             `json:"input_tokens"`
	OutputTokens int             `json:"output_tokens"`
	DurationMS   int64           `json:"duration_ms"`
	Proposed     int             `json:"proposed"`
	Results      json.RawMessage `json:"results"`
	Error        string          `json:"error,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
}

// InsertExtractionRun records an extraction run.
func (q *Q) InsertExtractionRun(ctx context.Context, r *ExtractionRun) error {
	if r.ID == "" {
		r.ID = domain.NewID()
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = domain.Now()
	}
	results := string(r.Results)
	if results == "" || results == "null" {
		results = "[]"
	}
	_, err := q.db.ExecContext(ctx, `INSERT INTO extraction_runs (id, session_id, agent_id, status, from_seq, to_seq,
			chunks, llm_calls, model, input_tokens, output_tokens, duration_ms, proposed, results, error, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, nullStr(r.SessionID), nullStr(r.AgentID), r.Status, r.FromSeq, r.ToSeq, r.Chunks, r.LLMCalls, r.Model,
		r.InputTokens, r.OutputTokens, r.DurationMS, r.Proposed, results, r.Error, ts(r.CreatedAt))
	return mapErr(err, "extraction run")
}

// ListExtractionRuns returns a session's extraction runs, newest first.
func (q *Q) ListExtractionRuns(ctx context.Context, sessionID string, limit int) ([]*ExtractionRun, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT id, COALESCE(session_id, ''), COALESCE(agent_id, ''), status, from_seq, to_seq,
			chunks, llm_calls, model, input_tokens, output_tokens, duration_ms, proposed, results, error, created_at
		FROM extraction_runs WHERE session_id = ? ORDER BY created_at DESC, id DESC LIMIT ?`, sessionID, clampLimit(limit))
	if err != nil {
		return nil, mapErr(err, "extraction run")
	}
	defer rows.Close()
	var out []*ExtractionRun
	for rows.Next() {
		var r ExtractionRun
		var results, created string
		if err := rows.Scan(&r.ID, &r.SessionID, &r.AgentID, &r.Status, &r.FromSeq, &r.ToSeq, &r.Chunks, &r.LLMCalls,
			&r.Model, &r.InputTokens, &r.OutputTokens, &r.DurationMS, &r.Proposed, &results, &r.Error, &created); err != nil {
			return nil, err
		}
		r.Results = json.RawMessage(results)
		r.CreatedAt = parseTS(created)
		out = append(out, &r)
	}
	return out, rows.Err()
}

// InjectionHit is when and how an injected memory was used afterwards.
type InjectionHit struct {
	At  time.Time `json:"at"`
	Via string    `json:"via"` // transcript | mcp
}

// InjectionHits returns injection id -> memory id -> hit for the given
// injections (only items with a hit).
func (q *Q) InjectionHits(ctx context.Context, injectionIDs []string) (map[string]map[string]InjectionHit, error) {
	out := map[string]map[string]InjectionHit{}
	for start := 0; start < len(injectionIDs); start += 500 {
		chunk := injectionIDs[start:min(start+500, len(injectionIDs))]
		rows, err := q.db.QueryContext(ctx, `SELECT injection_id, memory_id, hit_at, COALESCE(hit_via, '') FROM injection_items
			WHERE injection_id IN (`+placeholders(len(chunk))+`) AND hit_at IS NOT NULL`, anySlice(chunk)...)
		if err != nil {
			return nil, mapErr(err, "injection")
		}
		for rows.Next() {
			var inj, mem, at, via string
			if err := rows.Scan(&inj, &mem, &at, &via); err != nil {
				rows.Close()
				return nil, err
			}
			if out[inj] == nil {
				out[inj] = map[string]InjectionHit{}
			}
			out[inj][mem] = InjectionHit{At: parseTS(at), Via: via}
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// LastExtraction is the latest extraction run of a session, without its
// results.
type LastExtraction struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	Proposed  int       `json:"proposed"`
	Error     string    `json:"error,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// LastExtractionRun returns the latest extraction run of a session, or nil.
func (q *Q) LastExtractionRun(ctx context.Context, sessionID string) (*LastExtraction, error) {
	var (
		r  LastExtraction
		at string
	)
	err := q.db.QueryRowContext(ctx, `SELECT id, status, proposed, error, created_at FROM extraction_runs
		WHERE session_id = ? ORDER BY created_at DESC, id DESC LIMIT 1`, sessionID).Scan(&r.ID, &r.Status, &r.Proposed, &r.Error, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, mapErr(err, "extraction run")
	}
	r.CreatedAt = parseTS(at)
	return &r, nil
}
