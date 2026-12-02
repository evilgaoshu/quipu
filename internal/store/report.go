package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// CaptureHarnessRow is one harness's session/fragment totals in a window.
type CaptureHarnessRow struct {
	Harness        string
	Sessions       int
	Fragments      int
	LastReportedAt time.Time
}

// CaptureSummary queries session counts, fragment counts and last reported
// timestamps grouped by harness for sessions active since `since`.
func (q *Q) CaptureSummary(ctx context.Context, projectIDs, unboundAgentIDs []string, since time.Time) ([]CaptureHarnessRow, error) {
	if len(projectIDs) == 0 && len(unboundAgentIDs) == 0 {
		return nil, nil
	}
	var scopeClauses []string
	var scopeArgs []any
	if len(projectIDs) > 0 {
		ph := placeholders(len(projectIDs))
		scopeClauses = append(scopeClauses, "(s.project_id IN ("+ph+") OR s.personal_project_id IN ("+ph+"))")
		scopeArgs = append(scopeArgs, anySlice(projectIDs)...)
		scopeArgs = append(scopeArgs, anySlice(projectIDs)...)
	}
	if len(unboundAgentIDs) > 0 {
		ph := placeholders(len(unboundAgentIDs))
		scopeClauses = append(scopeClauses, "(s.project_id IS NULL AND s.personal_project_id IS NULL AND s.agent_id IN ("+ph+"))")
		scopeArgs = append(scopeArgs, anySlice(unboundAgentIDs)...)
	}

	// For each session active in the window, count stored session_events in the
	// window; if events were purged by retain=none/retention after extraction,
	// fall back to extracted_seq for sessions started/extracted in the window.
	query := `SELECT harness, COUNT(*), COALESCE(SUM(frags), 0), MAX(last_seen_at)
	FROM (
		SELECT COALESCE(NULLIF(s.harness, ''), 'unknown') AS harness,
		       s.last_seen_at,
		       CASE
		           WHEN (SELECT COUNT(*) FROM session_events e WHERE e.session_id = s.id AND e.created_at >= ?) > 0
		               THEN (SELECT COUNT(*) FROM session_events e WHERE e.session_id = s.id AND e.created_at >= ?)
		           WHEN s.extracted_seq > 0 AND (s.last_extracted_at IS NULL OR s.last_extracted_at >= ?)
		               THEN s.extracted_seq
		           ELSE 0
		       END AS frags
		FROM sessions s
		WHERE (` + strings.Join(scopeClauses, " OR ") + `) AND s.last_seen_at >= ?
	)
	GROUP BY harness
	ORDER BY COUNT(*) DESC, harness ASC`

	finalArgs := make([]any, 0, len(scopeArgs)+4)
	finalArgs = append(finalArgs, ts(since), ts(since), ts(since))
	finalArgs = append(finalArgs, scopeArgs...)
	finalArgs = append(finalArgs, ts(since))

	rows, err := q.db.QueryContext(ctx, query, finalArgs...)
	if err != nil {
		return nil, mapErr(err, "session")
	}
	defer rows.Close()
	var out []CaptureHarnessRow
	for rows.Next() {
		var r CaptureHarnessRow
		var last string
		if err := rows.Scan(&r.Harness, &r.Sessions, &r.Fragments, &last); err != nil {
			return nil, err
		}
		r.LastReportedAt = parseTS(last)
		out = append(out, r)
	}
	return out, rows.Err()
}

// ExtractionRunSummaryRow is one aggregate row of extraction_runs split by
// path ("server" or "client") and status.
type ExtractionRunSummaryRow struct {
	Path         string
	Status       string
	Runs         int
	DurationMS   int64
	InputTokens  int
	OutputTokens int
}

// ExtractionPathSummary groups extraction runs in scope since `since` by
// execution path ("server" vs "client") and status.
func (q *Q) ExtractionPathSummary(ctx context.Context, projectIDs []string, since time.Time) ([]ExtractionRunSummaryRow, error) {
	if len(projectIDs) == 0 {
		return nil, nil
	}
	where, args := extractionScope(projectIDs, since)
	rows, err := q.db.QueryContext(ctx, `SELECT
			CASE WHEN r.model LIKE 'client:%' THEN 'client' ELSE 'server' END AS path,
			r.status,
			COUNT(*),
			COALESCE(SUM(r.duration_ms), 0),
			COALESCE(SUM(r.input_tokens), 0),
			COALESCE(SUM(r.output_tokens), 0)
		FROM extraction_runs r
		WHERE `+where+`
		GROUP BY path, r.status
		ORDER BY path, r.status`, args...)
	if err != nil {
		return nil, mapErr(err, "extraction run")
	}
	defer rows.Close()
	var out []ExtractionRunSummaryRow
	for rows.Next() {
		var r ExtractionRunSummaryRow
		if err := rows.Scan(&r.Path, &r.Status, &r.Runs, &r.DurationMS, &r.InputTokens, &r.OutputTokens); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SkippedReasonRow counts skipped extraction runs grouped by their reason.
type SkippedReasonRow struct {
	Reason string
	Count  int
}

// ExtractionSkippedReasons groups status='skipped' extraction runs in scope by
// their error/reason string, most frequent first.
func (q *Q) ExtractionSkippedReasons(ctx context.Context, projectIDs []string, since time.Time) ([]SkippedReasonRow, error) {
	if len(projectIDs) == 0 {
		return nil, nil
	}
	where, args := extractionScope(projectIDs, since)
	rows, err := q.db.QueryContext(ctx, `SELECT COALESCE(NULLIF(TRIM(r.error), ''), 'unknown') AS reason, COUNT(*) AS n
		FROM extraction_runs r
		WHERE `+where+` AND r.status = 'skipped'
		GROUP BY reason
		ORDER BY n DESC, reason ASC`, args...)
	if err != nil {
		return nil, mapErr(err, "extraction run")
	}
	defer rows.Close()
	var out []SkippedReasonRow
	for rows.Next() {
		var r SkippedReasonRow
		if err := rows.Scan(&r.Reason, &r.Count); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// QualityProxyRow counts memories created in the window and how many of them
// were subsequently rejected, archived, edited by a human, or superseded/merged.
type QualityProxyRow struct {
	Created  int
	Rejected int
	Archived int
	Edited   int
	Merged   int
	Noise    int
}

// MemoryQualityProxy computes noise-rate proxy counts for memories created in
// projectIDs since `since`.
func (q *Q) MemoryQualityProxy(ctx context.Context, projectIDs []string, since time.Time) (QualityProxyRow, error) {
	var out QualityProxyRow
	if len(projectIDs) == 0 {
		return out, nil
	}
	ph := placeholders(len(projectIDs))
	args := append(anySlice(projectIDs), ts(since))
	err := q.db.QueryRowContext(ctx, `WITH cohort AS (
		SELECT m.id,
			(EXISTS (SELECT 1 FROM memory_versions v WHERE v.memory_id = m.id AND v.op = 'reject')
			 OR EXISTS (SELECT 1 FROM reviews r WHERE r.memory_id = m.id AND r.op = 'add' AND r.status = 'rejected')) AS rejected,
			EXISTS (SELECT 1 FROM memory_versions v WHERE v.memory_id = m.id AND v.op = 'archive' AND v.actor_type = 'user') AS archived,
			EXISTS (SELECT 1 FROM memory_versions v WHERE v.memory_id = m.id AND v.op = 'update' AND v.actor_type = 'user') AS edited,
			EXISTS (SELECT 1 FROM memory_relations rel WHERE rel.to_id = m.id AND rel.type = 'supersedes') AS merged
		FROM memories m
		WHERE m.project_id IN (`+ph+`) AND m.created_at >= ?
	)
	SELECT COUNT(*),
	       COALESCE(SUM(rejected), 0),
	       COALESCE(SUM(archived), 0),
	       COALESCE(SUM(edited), 0),
	       COALESCE(SUM(merged), 0),
	       COALESCE(SUM(rejected OR archived OR edited OR merged), 0)
	FROM cohort`, args...).Scan(&out.Created, &out.Rejected, &out.Archived, &out.Edited, &out.Merged, &out.Noise)
	return out, mapErr(err, "memory")
}

// PendingReviewQueueStats returns the pending review queue length and the
// creation timestamp of the oldest pending review across projectIDs.
func (q *Q) PendingReviewQueueStats(ctx context.Context, projectIDs []string) (count int, oldest *time.Time, err error) {
	if len(projectIDs) == 0 {
		return 0, nil, nil
	}
	var minCreated sql.NullString
	err = q.db.QueryRowContext(ctx, `SELECT COUNT(*), MIN(created_at) FROM reviews
		WHERE project_id IN (`+placeholders(len(projectIDs))+`) AND status = 'pending'`, anySlice(projectIDs)...).
		Scan(&count, &minCreated)
	if err != nil {
		return 0, nil, mapErr(err, "review")
	}
	return count, parseNullTS(minCreated), nil
}

// CountPoisoningHits counts audit_log entries in scope since `since` that
// recorded write-side poisoning detection flags.
func (q *Q) CountPoisoningHits(ctx context.Context, projectIDs []string, since time.Time) (int, error) {
	if len(projectIDs) == 0 {
		return 0, nil
	}
	args := append(anySlice(projectIDs), ts(since))
	var n int
	err := q.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_log
		WHERE project_id IN (`+placeholders(len(projectIDs))+`) AND created_at >= ?
		  AND json_valid(meta) AND json_extract(meta, '$.poison_flags') IS NOT NULL`, args...).Scan(&n)
	return n, mapErr(err, "audit")
}

// InjectionReportEventRow aggregates injection_log rows for one event type
// (session-start or prompt), including chars and rule-file exclusions.
type InjectionReportEventRow struct {
	Event           string
	Injections      int
	Items           int
	Chars           int
	Tokens          int
	ExcludedByRules int
}

// InjectionReportByEvent computes injection counts, item sums, character sums,
// token sums and `in_rules_file` exclusions per event in scope since `since`.
func (q *Q) InjectionReportByEvent(ctx context.Context, projectIDs []string, since time.Time) (map[string]InjectionReportEventRow, error) {
	out := map[string]InjectionReportEventRow{}
	if len(projectIDs) == 0 {
		return out, nil
	}
	ph := placeholders(len(projectIDs))
	args := make([]any, 0, len(projectIDs)*3+1)
	args = append(args, anySlice(projectIDs)...) // scoped_items
	args = append(args, ts(since))               // l.created_at >= ?
	args = append(args, anySlice(projectIDs)...) // sessions project_id
	args = append(args, anySlice(projectIDs)...) // sessions personal_project_id

	rows, err := q.db.QueryContext(ctx, `WITH scoped_items AS (
		SELECT injection_id, SUM(items) AS items
		FROM injection_projects
		WHERE project_id IN (`+ph+`)
		GROUP BY injection_id
	),
	scoped_logs AS (
		SELECT l.id, l.event, l.tokens, l.scores, l.memory_ids,
		       COALESCE(si.items, 0) AS scoped_items
		FROM injection_log l
		LEFT JOIN scoped_items si ON si.injection_id = l.id
		WHERE l.created_at >= ?
		  AND (
		      si.injection_id IS NOT NULL
		      OR (
		          json_array_length(l.memory_ids) = 0
		          AND l.session_id IN (
		              SELECT id FROM sessions
		              WHERE project_id IN (`+ph+`) OR personal_project_id IN (`+ph+`)
		          )
		      )
		  )
	)
	SELECT event,
	       COALESCE(SUM(CASE WHEN scoped_items > 0 THEN 1 ELSE 0 END), 0),
	       COALESCE(SUM(scoped_items), 0),
	       COALESCE(SUM(CASE WHEN scoped_items > 0 AND json_valid(scores) THEN COALESCE(CAST(json_extract(scores, '$.chars') AS INTEGER), 0) ELSE 0 END), 0),
	       COALESCE(SUM(CASE WHEN scoped_items > 0 THEN tokens ELSE 0 END), 0),
	       COALESCE(SUM(CASE WHEN json_valid(scores) THEN COALESCE(CAST(json_extract(scores, '$.excluded_by_rules') AS INTEGER), 0) ELSE 0 END), 0)
	FROM scoped_logs
	GROUP BY event`, args...)
	if err != nil {
		return nil, mapErr(err, "injection")
	}
	defer rows.Close()
	for rows.Next() {
		var r InjectionReportEventRow
		if err := rows.Scan(&r.Event, &r.Injections, &r.Items, &r.Chars, &r.Tokens, &r.ExcludedByRules); err != nil {
			return nil, err
		}
		out[r.Event] = r
	}
	return out, rows.Err()
}
