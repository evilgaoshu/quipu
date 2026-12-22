package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/textseg"
)

// Session summary statuses (table session_summaries).
const (
	SummaryStatusDone      = "done"
	SummaryStatusPartial   = "partial"
	SummaryStatusAbandoned = "abandoned"
	SummaryStatusUnknown   = "unknown"
)

// ValidSummaryStatus reports whether s is a valid session summary status.
func ValidSummaryStatus(s string) bool {
	switch s {
	case SummaryStatusDone, SummaryStatusPartial, SummaryStatusAbandoned, SummaryStatusUnknown:
		return true
	default:
		return false
	}
}

// SessionSummaryDecision records one decision and its rationale.
type SessionSummaryDecision struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason,omitempty"`
}

// SessionSummaryPitfall records one pitfall, its cause, and how it was fixed.
type SessionSummaryPitfall struct {
	Symptom string `json:"symptom"`
	Cause   string `json:"cause,omitempty"`
	Fix     string `json:"fix,omitempty"`
}

// SessionSummaryBody is the structured JSON stored in session_summaries.body.
// Skills are intentionally excluded: they come from session_skills on read.
type SessionSummaryBody struct {
	Goal      string                   `json:"goal,omitempty"`
	Outcome   string                   `json:"outcome,omitempty"`
	Decisions []SessionSummaryDecision `json:"decisions,omitempty"`
	Pitfalls  []SessionSummaryPitfall  `json:"pitfalls,omitempty"`
	Files     []string                 `json:"files,omitempty"`
	OpenItems []string                 `json:"open_items,omitempty"`
	Keywords  []string                 `json:"keywords,omitempty"`
}

// SessionSummary is one row of session_summaries.
type SessionSummary struct {
	Seq       int64  `json:"seq"`
	SessionID string `json:"session_id"`
	UserID    string `json:"user_id"`
	ProjectID string `json:"project_id,omitempty"`
	// Repo is the session's repository when the summary was first stored.
	// UpsertSessionSummary takes it from the session row; setting it has no
	// effect.
	Repo   string             `json:"repo,omitempty"`
	Title  string             `json:"title"`
	Status string             `json:"status"`
	Body   SessionSummaryBody `json:"body"`
	// FromSeq and ThroughSeq are the first and last session_events.seq the
	// summary covers. FromSeq is fixed by the first write; above 1 it marks a
	// partial summary, 0 an unknown start.
	FromSeq       int64  `json:"from_seq"`
	ThroughSeq    int64  `json:"through_seq"`
	Model         string `json:"model,omitempty"`
	PromptVersion string `json:"prompt_version,omitempty"`
	// Shared is computed by UpsertSessionSummary; setting it has no effect.
	Shared      bool       `json:"shared"`
	PoisonFlags []string   `json:"poison_flags,omitempty"`
	ConfirmedAt *time.Time `json:"confirmed_at,omitempty"`
	EditedAt    *time.Time `json:"edited_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// SearchText concatenates all indexed summary fields before FTS segmentation.
func (s *SessionSummary) SearchText() string {
	var parts []string
	add := func(v string) {
		if v = strings.TrimSpace(v); v != "" {
			parts = append(parts, v)
		}
	}
	add(s.Title)
	add(s.Body.Goal)
	add(s.Body.Outcome)
	for _, d := range s.Body.Decisions {
		add(d.Decision)
		add(d.Reason)
	}
	for _, p := range s.Body.Pitfalls {
		add(p.Symptom)
		add(p.Cause)
		add(p.Fix)
	}
	for _, f := range s.Body.Files {
		add(f)
	}
	for _, it := range s.Body.OpenItems {
		add(it)
	}
	for _, kw := range s.Body.Keywords {
		add(kw)
	}
	return strings.Join(parts, "\n")
}

// Poisoned reports whether the summary matched any poisoning rule.
func (s *SessionSummary) Poisoned() bool {
	return len(s.PoisonFlags) > 0
}

const sessionSummaryCols = `seq, session_id, user_id, COALESCE(project_id, ''), repo, title, status, body,
	from_seq, through_seq, model, prompt_version, shared, poison_flags, confirmed_at, edited_at, created_at, updated_at`

func scanSessionSummary(sc interface{ Scan(...any) error }) (*SessionSummary, error) {
	var (
		s                 SessionSummary
		body, flags       string
		confirmed, edited sql.NullString
		created, updated  string
	)
	if err := sc.Scan(&s.Seq, &s.SessionID, &s.UserID, &s.ProjectID, &s.Repo, &s.Title, &s.Status, &body,
		&s.FromSeq, &s.ThroughSeq, &s.Model, &s.PromptVersion, &s.Shared, &flags, &confirmed, &edited, &created, &updated); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(body), &s.Body); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(flags), &s.PoisonFlags); err != nil {
		return nil, err
	}
	if len(s.PoisonFlags) == 0 {
		s.PoisonFlags = nil
	}
	s.ConfirmedAt = parseNullTS(confirmed)
	s.EditedAt = parseNullTS(edited)
	s.CreatedAt = parseTS(created)
	s.UpdatedAt = parseTS(updated)
	return &s, nil
}

func marshalSummaryFields(s *SessionSummary) (status, bodyJSON, searchFTS, flagsJSON string, err error) {
	status = s.Status
	if status == "" {
		status = SummaryStatusUnknown
	}
	if !ValidSummaryStatus(status) {
		return "", "", "", "", domain.Invalidf("invalid summary status %q", status)
	}
	bodyJSON, err = toJSON(s.Body)
	if err != nil {
		return "", "", "", "", err
	}
	flags := s.PoisonFlags
	if flags == nil {
		flags = []string{}
	}
	flagsJSON, err = toJSON(flags)
	if err != nil {
		return "", "", "", "", err
	}
	searchFTS = textseg.SegmentForFTS(s.SearchText())
	return status, bodyJSON, searchFTS, flagsJSON, nil
}

// Session meta keys that decide whether a summary may be shared or updated.
// They are sticky: comparing the session's current project would miss a change
// that was later reverted, or one made before the first summary.
const (
	// MetaContextChecked is set when a session is created by a server that
	// tracks the keys below; older sessions are never shared.
	MetaContextChecked = "context_checked"
	// MetaContextUnmatched is set once the session was seen in a repository or
	// directory that no binding of its project matches.
	MetaContextUnmatched = "context_unmatched"
	// MetaBoundContext is the repository and directory the session was last
	// bound and checked for successfully.
	MetaBoundContext = "bound_context"
	// MetaProjectChanged is set once the session moved to another project.
	MetaProjectChanged = "project_changed"
)

// UpsertSessionSummary inserts or updates a session summary generated by
// automatic extraction. It returns false when a guard skipped the write: a
// human edited the summary, it is flagged and unconfirmed (overwriting would
// lose the text the owner has to judge), the stored through_seq is higher, or
// the session changed project (its content would mix both). shared is derived
// from the session row in the same statement, so a change during a slow LLM
// call is seen. repo, taken from that row too, and from_seq are only set by the
// insert.
func (q *Q) UpsertSessionSummary(ctx context.Context, s *SessionSummary) (bool, error) {
	status, bodyJSON, searchFTS, flagsJSON, err := marshalSummaryFields(s)
	if err != nil {
		return false, err
	}
	now := s.UpdatedAt
	if now.IsZero() {
		now = domain.Now()
	}
	created := s.CreatedAt
	if created.IsZero() {
		created = now
	}
	res, err := q.db.ExecContext(ctx, `INSERT INTO session_summaries (
			session_id, user_id, project_id, repo, title, status, body, search_fts,
			from_seq, through_seq, model, prompt_version, poison_flags, confirmed_at, edited_at,
			created_at, updated_at, shared
		) SELECT se.id, ?, ?, se.repo, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
			se.project_id IS NOT NULL AND se.project_id IS ?
				AND json_extract(se.meta, '$.`+MetaContextChecked+`') IS NOT NULL
				AND json_extract(se.meta, '$.`+MetaContextUnmatched+`') IS NULL
		FROM sessions se
		WHERE se.id = ? AND json_extract(se.meta, '$.`+MetaProjectChanged+`') IS NULL
		ON CONFLICT (session_id) DO UPDATE SET
			user_id        = excluded.user_id,
			project_id     = excluded.project_id,
			title          = excluded.title,
			status         = excluded.status,
			body           = excluded.body,
			search_fts     = excluded.search_fts,
			through_seq    = excluded.through_seq,
			model          = excluded.model,
			prompt_version = excluded.prompt_version,
			shared         = excluded.shared,
			poison_flags   = excluded.poison_flags,
			confirmed_at   = excluded.confirmed_at,
			updated_at     = excluded.updated_at
		WHERE session_summaries.edited_at IS NULL
		  AND (json_array_length(session_summaries.poison_flags) = 0 OR session_summaries.confirmed_at IS NOT NULL)
		  AND excluded.through_seq >= session_summaries.through_seq`,
		s.UserID, nullStr(s.ProjectID), s.Title, status, bodyJSON, searchFTS,
		s.FromSeq, s.ThroughSeq, s.Model, s.PromptVersion, flagsJSON, tsPtr(s.ConfirmedAt), tsPtr(s.EditedAt),
		ts(created), ts(now), nullStr(s.ProjectID), s.SessionID)
	if err != nil {
		return false, mapErr(err, "session summary")
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// UnshareSessionSummary withdraws a summary from the user's other agents.
func (q *Q) UnshareSessionSummary(ctx context.Context, sessionID string) error {
	_, err := q.db.ExecContext(ctx, `UPDATE session_summaries SET shared = 0 WHERE session_id = ?`, sessionID)
	return mapErr(err, "session summary")
}

// GetSessionSummary returns the summary for sessionID, or domain.ErrNotFound.
func (q *Q) GetSessionSummary(ctx context.Context, sessionID string) (*SessionSummary, error) {
	s, err := scanSessionSummary(q.db.QueryRowContext(ctx,
		`SELECT `+sessionSummaryCols+` FROM session_summaries WHERE session_id = ?`, sessionID))
	return s, mapErr(err, "session summary")
}

// UpdateSessionSummary applies an explicit human edit to an existing summary.
// If s.EditedAt is nil it is set to now.
func (q *Q) UpdateSessionSummary(ctx context.Context, s *SessionSummary) error {
	status, bodyJSON, searchFTS, flagsJSON, err := marshalSummaryFields(s)
	if err != nil {
		return err
	}
	now := s.UpdatedAt
	if now.IsZero() {
		now = domain.Now()
	}
	edited := s.EditedAt
	if edited == nil {
		t := now
		edited = &t
	}
	res, err := q.db.ExecContext(ctx, `UPDATE session_summaries SET
			title = ?, status = ?, body = ?, search_fts = ?,
			poison_flags = ?, confirmed_at = ?, edited_at = ?, updated_at = ?
		WHERE session_id = ?`,
		s.Title, status, bodyJSON, searchFTS, flagsJSON, tsPtr(s.ConfirmedAt), tsPtr(edited), ts(now), s.SessionID)
	if err != nil {
		return mapErr(err, "session summary")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.NotFoundf("session summary not found")
	}
	return nil
}

// DeleteSessionSummary deletes the summary for sessionID, or returns
// domain.ErrNotFound if none exists.
func (q *Q) DeleteSessionSummary(ctx context.Context, sessionID string) error {
	res, err := q.db.ExecContext(ctx, `DELETE FROM session_summaries WHERE session_id = ?`, sessionID)
	if err != nil {
		return mapErr(err, "session summary")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.NotFoundf("session summary not found")
	}
	return nil
}

// ConfirmSessionSummary marks a session summary as confirmed by its owner
// without modifying edited_at (so subsequent automatic rolling updates may
// still proceed unless the summary was also human-edited).
func (q *Q) ConfirmSessionSummary(ctx context.Context, sessionID string, at time.Time) error {
	if at.IsZero() {
		at = domain.Now()
	}
	res, err := q.db.ExecContext(ctx,
		`UPDATE session_summaries SET confirmed_at = ?, updated_at = ? WHERE session_id = ?`,
		ts(at), ts(at), sessionID)
	if err != nil {
		return mapErr(err, "session summary")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.NotFoundf("session summary not found")
	}
	return nil
}

// SessionSummaryRecord pairs a session summary with its owning session's
// metadata (agent, owner user, repo, branch, harness, and timestamps).
type SessionSummaryRecord struct {
	Summary     *SessionSummary
	AgentID     string
	OwnerUserID string
	Harness     string
	Repo        string
	Branch      string
	StartedAt   time.Time
	LastSeenAt  time.Time
}

// GetSessionSummaryRecords returns session_id -> record for existing summaries
// in sessionIDs in a single batched query (no N+1).
func (q *Q) GetSessionSummaryRecords(ctx context.Context, sessionIDs []string) (map[string]*SessionSummaryRecord, error) {
	out := make(map[string]*SessionSummaryRecord, len(sessionIDs))
	if len(sessionIDs) == 0 {
		return out, nil
	}
	seen := make(map[string]bool, len(sessionIDs))
	unique := make([]string, 0, len(sessionIDs))
	for _, id := range sessionIDs {
		if id != "" && !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	for start := 0; start < len(unique); start += 500 {
		chunk := unique[start:min(start+500, len(unique))]
		rows, err := q.db.QueryContext(ctx, `SELECT
				ss.seq, ss.session_id, ss.user_id, COALESCE(ss.project_id, ''), ss.title, ss.status, ss.body,
				ss.through_seq, ss.model, ss.prompt_version, ss.shared, ss.poison_flags,
				ss.confirmed_at, ss.edited_at, ss.created_at, ss.updated_at,
				s.agent_id, a.user_id, s.harness, s.repo, s.branch, s.started_at, s.last_seen_at
			FROM session_summaries ss
			JOIN sessions s ON s.id = ss.session_id
			JOIN agents a ON a.id = s.agent_id
			WHERE ss.session_id IN (`+placeholders(len(chunk))+`)`, anySlice(chunk)...)
		if err != nil {
			return nil, mapErr(err, "session summary")
		}
		for rows.Next() {
			var (
				sum               SessionSummary
				body, flags       string
				confirmed, edited sql.NullString
				created, updated  string
				rec               SessionSummaryRecord
				started, seenAt   string
			)
			if err := rows.Scan(
				&sum.Seq, &sum.SessionID, &sum.UserID, &sum.ProjectID, &sum.Title, &sum.Status, &body,
				&sum.ThroughSeq, &sum.Model, &sum.PromptVersion, &sum.Shared, &flags,
				&confirmed, &edited, &created, &updated,
				&rec.AgentID, &rec.OwnerUserID, &rec.Harness, &rec.Repo, &rec.Branch, &started, &seenAt,
			); err != nil {
				rows.Close()
				return nil, err
			}
			if err := json.Unmarshal([]byte(body), &sum.Body); err != nil {
				rows.Close()
				return nil, err
			}
			if err := json.Unmarshal([]byte(flags), &sum.PoisonFlags); err != nil {
				rows.Close()
				return nil, err
			}
			if len(sum.PoisonFlags) == 0 {
				sum.PoisonFlags = nil
			}
			sum.ConfirmedAt = parseNullTS(confirmed)
			sum.EditedAt = parseNullTS(edited)
			sum.CreatedAt = parseTS(created)
			sum.UpdatedAt = parseTS(updated)
			rec.Summary = &sum
			rec.StartedAt = parseTS(started)
			rec.LastSeenAt = parseTS(seenAt)
			out[sum.SessionID] = &rec
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// SessionSummaryHit is one FTS5 match over session_summaries.
// Score is FTS5 bm25 (lower is better).
type SessionSummaryHit struct {
	SessionID string
	Score     float64
}

// SessionSummarySearchFilter restricts SearchSessionSummaries.
// Callers enforce agent/project authorization by passing UserID and ProjectIDs
// (shared summaries of granted projects) and OwnAgentID (everything that agent
// produced itself), or AllUserSummaries for an owning human user.
type SessionSummarySearchFilter struct {
	UserID             string
	ProjectIDs         []string
	OwnAgentID         string
	AllUserSummaries   bool
	IncludeUnconfirmed bool
	Repo               string
	Since              *time.Time
	Until              *time.Time
	Any                bool
	Limit              int
}

func escapeLikePattern(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// SearchSessionSummaries runs an FTS5 query over session_summaries, mirroring
// KeywordSearch over memories. A query without searchable terms returns no hits.
func (q *Q) SearchSessionSummaries(ctx context.Context, query string, f SessionSummarySearchFilter) ([]SessionSummaryHit, error) {
	var match string
	if f.Any {
		match = textseg.MatchAnyQuery(query)
	} else {
		match = textseg.MatchQuery(query)
	}
	if match == "" || f.UserID == "" {
		return nil, nil
	}
	var vis []string
	var args []any
	args = append(args, match, f.UserID)
	if f.AllUserSummaries {
		vis = append(vis, "1 = 1")
	}
	if len(f.ProjectIDs) > 0 {
		vis = append(vis, "(ss.shared = 1 AND ss.project_id IN ("+placeholders(len(f.ProjectIDs))+"))")
		args = append(args, anySlice(f.ProjectIDs)...)
	}
	if f.OwnAgentID != "" {
		vis = append(vis, "s.agent_id = ?")
		args = append(args, f.OwnAgentID)
	}
	if len(vis) == 0 {
		return nil, nil
	}
	sqlStr := `SELECT ss.session_id, bm25(session_summaries_fts) AS score
		FROM session_summaries_fts
		JOIN session_summaries ss ON ss.seq = session_summaries_fts.rowid
		JOIN sessions s ON s.id = ss.session_id
		WHERE session_summaries_fts MATCH ?
		  AND ss.user_id = ?
		  AND (` + strings.Join(vis, " OR ") + `)`
	if !f.IncludeUnconfirmed {
		sqlStr += ` AND (json_array_length(ss.poison_flags) = 0 OR ss.confirmed_at IS NOT NULL)`
	}
	if repo := strings.TrimSpace(f.Repo); repo != "" {
		norm := domain.NormalizeGitRemote(repo)
		if norm == "" {
			return nil, nil
		}
		sqlStr += ` AND (LOWER(s.repo) = LOWER(?) OR LOWER(s.repo) LIKE ? ESCAPE '\')`
		args = append(args, norm, "%/"+escapeLikePattern(strings.ToLower(norm)))
	}
	if f.Since != nil {
		sqlStr += ` AND s.started_at >= ?`
		args = append(args, ts(*f.Since))
	}
	if f.Until != nil {
		sqlStr += ` AND s.started_at <= ?`
		args = append(args, ts(*f.Until))
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 20
	}
	args = append(args, limit)
	sqlStr += ` ORDER BY score, ss.updated_at DESC LIMIT ?`
	rows, err := q.db.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		if strings.Contains(err.Error(), "fts5") {
			return nil, domain.Invalidf("invalid search query")
		}
		return nil, mapErr(err, "session summary search")
	}
	defer rows.Close()
	var out []SessionSummaryHit
	for rows.Next() {
		var h SessionSummaryHit
		if err := rows.Scan(&h.SessionID, &h.Score); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
