package store

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// Statistics queries (issue #21). Every query takes the project ids the
// caller may see; the service layer computes them. All of them are served
// by indexes from migration 0061 (see the benchmark in stats_bench_test.go).

// MemoryCount is one group of CountMemories.
type MemoryCount struct {
	ProjectID string
	Status    domain.MemoryStatus
	Mode      domain.MemoryMode
	Kind      domain.MemoryKind
	Trust     domain.Trust
	// NeverInjected: the memories of this group were never injected.
	NeverInjected bool
	N             int
}

// CountMemories counts memories by project, status, mode, kind, trust and
// whether they were ever injected (index memories_stats, read in index
// order).
func (q *Q) CountMemories(ctx context.Context, projectIDs []string) ([]MemoryCount, error) {
	if len(projectIDs) == 0 {
		return nil, nil
	}
	rows, err := q.db.QueryContext(ctx, `SELECT project_id, status, mode, kind, trust, last_injected_at IS NULL, count(*) FROM memories
		WHERE project_id IN (`+placeholders(len(projectIDs))+`)
		GROUP BY project_id, status, mode, kind, trust, last_injected_at IS NULL`, anySlice(projectIDs)...)
	if err != nil {
		return nil, mapErr(err, "memory")
	}
	defer rows.Close()
	var out []MemoryCount
	for rows.Next() {
		var (
			c                         MemoryCount
			status, mode, kind, trust string
		)
		if err := rows.Scan(&c.ProjectID, &status, &mode, &kind, &trust, &c.NeverInjected, &c.N); err != nil {
			return nil, err
		}
		c.Status, c.Mode, c.Kind, c.Trust = domain.MemoryStatus(status), domain.MemoryMode(mode), domain.MemoryKind(kind), domain.Trust(trust)
		out = append(out, c)
	}
	return out, rows.Err()
}

// StaleCount is the number of stale memories of a project, split by trust.
type StaleCount struct {
	Total int
	Human int
}

// CountStale counts the active mode=auto memories of a project whose last
// activity is before cutoff (index memories_activity).
func (q *Q) CountStale(ctx context.Context, projectID string, cutoff time.Time) (StaleCount, error) {
	var c StaleCount
	err := q.db.QueryRowContext(ctx, `SELECT count(*), COALESCE(sum(trust = 'human'), 0) FROM memories
		WHERE project_id = ? AND status = 'active' AND mode = 'auto' AND `+activitySQL+` < ?`,
		projectID, ts(cutoff)).Scan(&c.Total, &c.Human)
	return c, mapErr(err, "memory")
}

// ListStaleIDs returns up to limit ids of stale active mode=auto memories
// of a project, optionally only those not confirmed by a person, oldest
// activity first.
func (q *Q) ListStaleIDs(ctx context.Context, projectID string, cutoff time.Time, agentOnly bool, limit int) ([]string, error) {
	query := `SELECT id FROM memories WHERE project_id = ? AND status = 'active' AND mode = 'auto' AND ` + activitySQL + ` < ?`
	if agentOnly {
		query += ` AND trust <> 'human'`
	}
	query += ` ORDER BY ` + activitySQL + ` LIMIT ?`
	rows, err := q.db.QueryContext(ctx, query, projectID, ts(cutoff), limit)
	if err != nil {
		return nil, mapErr(err, "memory")
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// DayCount is a per-day count of something (day is YYYY-MM-DD, UTC).
type DayCount struct {
	Day string
	Key string
	N   int
}

// VersionTrend counts memory versions per day and op since t (rollup
// table memory_activity_days, maintained by a trigger on memory_versions).
func (q *Q) VersionTrend(ctx context.Context, projectIDs []string, since time.Time) ([]DayCount, error) {
	if len(projectIDs) == 0 {
		return nil, nil
	}
	args := append(anySlice(projectIDs), since.UTC().Format("2006-01-02"))
	rows, err := q.db.QueryContext(ctx, `SELECT day, op, sum(n) FROM memory_activity_days
		WHERE project_id IN (`+placeholders(len(projectIDs))+`) AND day >= ?
		GROUP BY day, op ORDER BY day`, args...)
	if err != nil {
		return nil, mapErr(err, "memory version")
	}
	return scanDayCounts(rows)
}

func scanDayCounts(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
	Close() error
}) ([]DayCount, error) {
	defer rows.Close()
	var out []DayCount
	for rows.Next() {
		var c DayCount
		if err := rows.Scan(&c.Day, &c.Key, &c.N); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// WriteCount is the number of memories created by one writer.
type WriteCount struct {
	ActorType domain.ActorType
	AgentID   string // "" for users and the system
	N         int
}

// WritesByActor counts memories created since t per creator type and agent
// (index memories_created).
func (q *Q) WritesByActor(ctx context.Context, projectIDs []string, since time.Time) ([]WriteCount, error) {
	if len(projectIDs) == 0 {
		return nil, nil
	}
	args := append(anySlice(projectIDs), ts(since))
	rows, err := q.db.QueryContext(ctx, `SELECT created_by_type, COALESCE(source_agent_id, ''), count(*) FROM memories
		WHERE project_id IN (`+placeholders(len(projectIDs))+`) AND created_at >= ?
		GROUP BY created_by_type, COALESCE(source_agent_id, '')`, args...)
	if err != nil {
		return nil, mapErr(err, "memory")
	}
	defer rows.Close()
	var out []WriteCount
	for rows.Next() {
		var (
			c  WriteCount
			at string
		)
		if err := rows.Scan(&at, &c.AgentID, &c.N); err != nil {
			return nil, err
		}
		c.ActorType = domain.ActorType(at)
		out = append(out, c)
	}
	return out, rows.Err()
}

// ---- injections ----

// InjectionTotals summarises injection_items of one event for a project
// set and window. Averages are left to the caller (sums and counts here).
type InjectionTotals struct {
	// Injections is the number of injections that included at least one
	// memory of the projects; Items the injected (injection, memory) pairs.
	Injections int
	Items      int
	Tokens     int
	ItemHits   int
	MCPHits    int
	// InjectionsWithHit: injections with at least one hit item.
	InjectionsWithHit int
	// SumInjectionTokens: the whole injections' tokens; SumUtilization the
	// sum of tokens / budget over Budgeted injections (budget > 0).
	SumInjectionTokens int
	SumUtilization     float64
	Budgeted           int
}

// Add accumulates o into t.
func (t *InjectionTotals) Add(o InjectionTotals) {
	t.Injections += o.Injections
	t.Items += o.Items
	t.Tokens += o.Tokens
	t.ItemHits += o.ItemHits
	t.MCPHits += o.MCPHits
	t.InjectionsWithHit += o.InjectionsWithHit
	t.SumInjectionTokens += o.SumInjectionTokens
	t.SumUtilization += o.SumUtilization
	t.Budgeted += o.Budgeted
}

func injectionWhere(projectIDs []string, since time.Time) (string, []any) {
	return `project_id IN (` + placeholders(len(projectIDs)) + `) AND created_at >= ?`,
		append(anySlice(projectIDs), ts(since))
}

// InjectionTotalsByEvent computes the totals per event (session-start,
// prompt) from injection_projects (one row per injection and project;
// grouped by injection so that an injection drawing on several projects
// counts once).
func (q *Q) InjectionTotalsByEvent(ctx context.Context, projectIDs []string, since time.Time) (map[string]InjectionTotals, error) {
	out := map[string]InjectionTotals{}
	if len(projectIDs) == 0 {
		return out, nil
	}
	where, args := injectionWhere(projectIDs, since)
	rows, err := q.db.QueryContext(ctx, `SELECT event, count(*), sum(n), sum(tok), sum(hits), sum(mcp), sum(hits > 0), sum(itok),
			COALESCE(sum(CASE WHEN budget > 0 THEN itok * 1.0 / budget END), 0), sum(budget > 0)
		FROM (SELECT injection_id, event, sum(items) AS n, sum(tokens) AS tok, sum(hits) AS hits,
				sum(mcp_hits) AS mcp, max(injection_tokens) AS itok, max(budget) AS budget
			FROM injection_projects WHERE `+where+` GROUP BY injection_id, event)
		GROUP BY event`, args...)
	if err != nil {
		return nil, mapErr(err, "injection")
	}
	defer rows.Close()
	for rows.Next() {
		var (
			ev string
			t  InjectionTotals
		)
		if err := rows.Scan(&ev, &t.Injections, &t.Items, &t.Tokens, &t.ItemHits, &t.MCPHits, &t.InjectionsWithHit,
			&t.SumInjectionTokens, &t.SumUtilization, &t.Budgeted); err != nil {
			return nil, err
		}
		out[ev] = t
	}
	return out, rows.Err()
}

// InjectionDay is one day of the injection series.
type InjectionDay struct {
	Day        string
	Injections int
	Items      int
	Hits       int
	Tokens     int
}

// InjectionSeries returns per-day injection counts.
func (q *Q) InjectionSeries(ctx context.Context, projectIDs []string, since time.Time) ([]InjectionDay, error) {
	if len(projectIDs) == 0 {
		return nil, nil
	}
	where, args := injectionWhere(projectIDs, since)
	rows, err := q.db.QueryContext(ctx, `SELECT substr(created_at, 1, 10) AS day, count(DISTINCT injection_id), sum(items),
			sum(hits), sum(tokens)
		FROM injection_projects WHERE `+where+` GROUP BY day ORDER BY day`, args...)
	if err != nil {
		return nil, mapErr(err, "injection")
	}
	defer rows.Close()
	var out []InjectionDay
	for rows.Next() {
		var d InjectionDay
		if err := rows.Scan(&d.Day, &d.Injections, &d.Items, &d.Hits, &d.Tokens); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// InjectedMemory is one row of TopInjected.
type InjectedMemory struct {
	MemoryID string
	N        int
	Hits     int
	Tokens   int
	LastAt   time.Time
}

// TopInjected returns the most injected memories. A memory belongs to one
// project, so each project is ranked on its own (index injection_items_top,
// grouped in index order) and the results are merged.
func (q *Q) TopInjected(ctx context.Context, projectIDs []string, since time.Time, limit int) ([]InjectedMemory, error) {
	var all []InjectedMemory
	for _, pid := range projectIDs {
		rows, err := q.db.QueryContext(ctx, `SELECT memory_id, count(*) AS n, COALESCE(sum(hit_at IS NOT NULL), 0),
				COALESCE(sum(tokens), 0), max(created_at)
			FROM injection_items INDEXED BY injection_items_top
			WHERE project_id = ? AND created_at >= ? GROUP BY memory_id ORDER BY n DESC, memory_id LIMIT ?`, pid, ts(since), limit)
		if err != nil {
			return nil, mapErr(err, "injection")
		}
		for rows.Next() {
			var (
				m    InjectedMemory
				last string
			)
			if err := rows.Scan(&m.MemoryID, &m.N, &m.Hits, &m.Tokens, &last); err != nil {
				rows.Close()
				return nil, err
			}
			m.LastAt = parseTS(last)
			all = append(all, m)
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].N != all[j].N {
			return all[i].N > all[j].N
		}
		return all[i].MemoryID < all[j].MemoryID
	})
	if len(all) > limit {
		all = all[:limit]
	}
	return all, nil
}

// HitWindow is how long after an injection an MCP read or edit of the
// injected memory by the same agent counts as a hit.
const HitWindow = 2 * time.Hour

// MarkInjectionHits records that an agent read or changed memories over
// MCP at time at: injections of those memories to the same agent in the
// preceding HitWindow that have no hit yet become hits (hit_via = mcp).
func (q *Q) MarkInjectionHits(ctx context.Context, agentID string, memoryIDs []string, at time.Time) (int64, error) {
	if agentID == "" || len(memoryIDs) == 0 {
		return 0, nil
	}
	args := append([]any{ts(at), agentID}, anySlice(memoryIDs)...)
	args = append(args, ts(at.Add(-HitWindow)), ts(at))
	res, err := q.db.ExecContext(ctx, `UPDATE injection_items SET hit_at = ?, hit_via = 'mcp'
		WHERE agent_id = ? AND memory_id IN (`+placeholders(len(memoryIDs))+`) AND hit_at IS NULL
		  AND created_at >= ? AND created_at <= ?`, args...)
	if err != nil {
		return 0, mapErr(err, "injection")
	}
	return res.RowsAffected()
}

// ---- extraction and provider usage ----

// ExtractionGroup aggregates extraction runs for one key (status, model or
// day).
type ExtractionGroup struct {
	Key          string
	Runs         int
	OK           int
	Failed       int
	Skipped      int
	LLMCalls     int
	InputTokens  int
	OutputTokens int
	DurationMS   int64
	Proposed     int
}

// extractionScope restricts extraction_runs to sessions bound to the
// projects (as repository or personal project).
func extractionScope(projectIDs []string, since time.Time) (string, []any) {
	ph := placeholders(len(projectIDs))
	args := append([]any{ts(since)}, anySlice(projectIDs)...)
	args = append(args, anySlice(projectIDs)...)
	return `r.created_at >= ? AND r.session_id IN (SELECT id FROM sessions s
		WHERE s.project_id IN (` + ph + `) OR s.personal_project_id IN (` + ph + `))`, args
}

// ExtractionStats groups extraction runs by key: "" (totals), "model" or
// "day".
func (q *Q) ExtractionStats(ctx context.Context, projectIDs []string, since time.Time, by string) ([]ExtractionGroup, error) {
	if len(projectIDs) == 0 {
		return nil, nil
	}
	key := `''`
	switch by {
	case "model":
		key = `r.model`
	case "day":
		key = `substr(r.created_at, 1, 10)`
	}
	where, args := extractionScope(projectIDs, since)
	rows, err := q.db.QueryContext(ctx, `SELECT `+key+` AS k, count(*), COALESCE(sum(r.status = 'ok'), 0),
			COALESCE(sum(r.status = 'failed'), 0), COALESCE(sum(r.status = 'skipped'), 0), COALESCE(sum(r.llm_calls), 0),
			COALESCE(sum(r.input_tokens), 0), COALESCE(sum(r.output_tokens), 0), COALESCE(sum(r.duration_ms), 0),
			COALESCE(sum(r.proposed), 0)
		FROM extraction_runs r WHERE `+where+` GROUP BY k ORDER BY k`, args...)
	if err != nil {
		return nil, mapErr(err, "extraction run")
	}
	defer rows.Close()
	var out []ExtractionGroup
	for rows.Next() {
		var g ExtractionGroup
		if err := rows.Scan(&g.Key, &g.Runs, &g.OK, &g.Failed, &g.Skipped, &g.LLMCalls, &g.InputTokens,
			&g.OutputTokens, &g.DurationMS, &g.Proposed); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// ExtractionOutcomes counts the policy engine's actions (created,
// pending_review, duplicate, ...) over the runs in scope.
func (q *Q) ExtractionOutcomes(ctx context.Context, projectIDs []string, since time.Time) (map[string]int, error) {
	out := map[string]int{}
	if len(projectIDs) == 0 {
		return out, nil
	}
	where, args := extractionScope(projectIDs, since)
	rows, err := q.db.QueryContext(ctx, `SELECT COALESCE(json_extract(j.value, '$.action'), ''), count(*)
		FROM extraction_runs r, json_each(r.results) j WHERE `+where+` GROUP BY 1`, args...)
	if err != nil {
		return nil, mapErr(err, "extraction run")
	}
	defer rows.Close()
	for rows.Next() {
		var a string
		var n int
		if err := rows.Scan(&a, &n); err != nil {
			return nil, err
		}
		if a != "" {
			out[a] = n
		}
	}
	return out, rows.Err()
}

// ProviderUsage is one row of provider_usage (or an aggregate of rows).
type ProviderUsage struct {
	Day          string `json:"day,omitempty"`
	Kind         string `json:"kind"`
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	Purpose      string `json:"purpose,omitempty"`
	Calls        int64  `json:"calls"`
	Errors       int64  `json:"errors"`
	Items        int64  `json:"items"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	DurationMS   int64  `json:"duration_ms"`
}

// AddProviderUsage adds counters to the per-day rows.
func (q *Q) AddProviderUsage(ctx context.Context, rows []ProviderUsage) error {
	for _, u := range rows {
		if _, err := q.db.ExecContext(ctx, `INSERT INTO provider_usage
			(day, kind, provider, model, purpose, calls, errors, items, input_tokens, output_tokens, duration_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(day, kind, provider, model, purpose) DO UPDATE SET
				calls = calls + excluded.calls, errors = errors + excluded.errors, items = items + excluded.items,
				input_tokens = input_tokens + excluded.input_tokens, output_tokens = output_tokens + excluded.output_tokens,
				duration_ms = duration_ms + excluded.duration_ms`,
			u.Day, u.Kind, u.Provider, u.Model, u.Purpose, u.Calls, u.Errors, u.Items, u.InputTokens, u.OutputTokens, u.DurationMS); err != nil {
			return mapErr(err, "provider usage")
		}
	}
	return nil
}

// ProviderUsageSince aggregates provider_usage from day since (YYYY-MM-DD).
// by lists the grouping columns among day, kind, provider, model, purpose.
func (q *Q) ProviderUsageSince(ctx context.Context, since string, by ...string) ([]ProviderUsage, error) {
	cols := map[string]string{"day": "day", "kind": "kind", "provider": "provider", "model": "model", "purpose": "purpose"}
	sel := make([]string, 0, 5)
	var group []string
	for _, c := range []string{"day", "kind", "provider", "model", "purpose"} {
		use := false
		for _, b := range by {
			if b == c {
				use = true
			}
		}
		if use {
			sel = append(sel, cols[c])
			group = append(group, cols[c])
		} else {
			sel = append(sel, "''")
		}
	}
	query := `SELECT ` + strings.Join(sel, ", ") + `, sum(calls), sum(errors), sum(items), sum(input_tokens),
		sum(output_tokens), sum(duration_ms) FROM provider_usage WHERE day >= ?`
	if len(group) > 0 {
		query += ` GROUP BY ` + strings.Join(group, ", ") + ` ORDER BY ` + strings.Join(group, ", ")
	}
	rows, err := q.db.QueryContext(ctx, query, since)
	if err != nil {
		return nil, mapErr(err, "provider usage")
	}
	defer rows.Close()
	var out []ProviderUsage
	for rows.Next() {
		var u ProviderUsage
		var calls, errs, items, in, outTok, dur *int64
		if err := rows.Scan(&u.Day, &u.Kind, &u.Provider, &u.Model, &u.Purpose, &calls, &errs, &items, &in, &outTok, &dur); err != nil {
			return nil, err
		}
		if calls == nil { // no rows at all (aggregate without GROUP BY)
			continue
		}
		u.Calls, u.Errors, u.Items, u.InputTokens, u.OutputTokens, u.DurationMS = *calls, *errs, *items, *in, *outTok, *dur
		out = append(out, u)
	}
	return out, rows.Err()
}
