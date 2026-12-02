package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/harness"
)

// Capture health thresholds calibrated against real Claude Code (2.1.334, ~14%
// parsed lines) and Codex CLI (0.173.0, ~20% parsed lines) transcripts.
const (
	// CaptureHealthRecentLimit is the number of most-recent sessions per
	// harness inspected when computing capture health alerts.
	CaptureHealthRecentLimit = 10
	// LowParseRateThreshold triggers a low_parse_rate alert when the parsed
	// line ratio drops below 5% across at least LowParseRateMinLines lines.
	LowParseRateThreshold = 0.05
	// LowParseRateMinLines avoids noisy alerts on tiny transcripts.
	LowParseRateMinLines = 10
	// ZeroParsedMinLines triggers a low_parse_rate alert whenever at least this
	// many transcript lines were read yet zero messages were extracted.
	ZeroParsedMinLines = 5
)

// TypeCount is a skipped transcript line type and its count.
type TypeCount struct {
	Type  string `json:"type"`
	Count int    `json:"count"`
}

// CaptureHealthSession is one session row with its stored fragment count and
// accumulated transcript parse statistics from sessions.meta.
type CaptureHealthSession struct {
	ID           string
	Harness      string
	StartedAt    time.Time
	LastSeenAt   time.Time
	EndedAt      *time.Time
	ExtractedSeq int64
	EventCount   int
	Stats        harness.TranscriptStats
}

// HasFragments reports whether the session captured at least one transcript
// fragment (including fragments already extracted and cleared by retention).
func (s CaptureHealthSession) HasFragments() bool {
	return s.EventCount > 0 || s.ExtractedSeq > 0
}

// HarnessHealth summarizes recent capture health for one harness.
type HarnessHealth struct {
	Harness                  string      `json:"harness"`
	RecentSessions           int         `json:"recent_sessions"`
	SessionsWithFragments    int         `json:"sessions_with_fragments"`
	SessionsWithoutFragments int         `json:"sessions_without_fragments"`
	SessionsWithStats        int         `json:"sessions_with_stats"`
	LinesRead                int         `json:"lines_read"`
	MessagesParsed           int         `json:"messages_parsed"`
	LinesSkipped             int         `json:"lines_skipped"`
	ParseRate                *float64    `json:"parse_rate,omitempty"`
	TopSkippedTypes          []TypeCount `json:"top_skipped_types,omitempty"`
	LastSeenAt               *time.Time  `json:"last_seen_at,omitempty"`
}

// CaptureAlert is a capture health warning surfaced in `quipu doctor` and the
// usage report.
type CaptureAlert struct {
	Harness         string      `json:"harness"`
	Code            string      `json:"code"` // low_parse_rate | zero_fragments
	Severity        string      `json:"severity"`
	Message         string      `json:"message"`
	ParseRate       *float64    `json:"parse_rate,omitempty"`
	LinesRead       int         `json:"lines_read,omitempty"`
	MessagesParsed  int         `json:"messages_parsed,omitempty"`
	TopSkippedTypes []TypeCount `json:"top_skipped_types,omitempty"`
}

// CaptureHealth summarizes capture health across harnesses.
type CaptureHealth struct {
	RecentWindowSessions int             `json:"recent_window_sessions"`
	Harnesses            []HarnessHealth `json:"harnesses"`
	Alerts               []CaptureAlert  `json:"alerts"`
}

// ParseTranscriptStats extracts accumulated transcript_stats from sessions.meta.
func ParseTranscriptStats(meta map[string]any) harness.TranscriptStats {
	var out harness.TranscriptStats
	if meta == nil {
		return out
	}
	raw, ok := meta["transcript_stats"]
	if !ok || raw == nil {
		return out
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return out
	}
	_ = json.Unmarshal(b, &out)
	if out.LinesRead < 0 {
		out.LinesRead = 0
	}
	if out.MessagesParsed < 0 {
		out.MessagesParsed = 0
	}
	if out.LinesSkipped < 0 {
		out.LinesSkipped = 0
	}
	return out
}

// CaptureHealthFilter restricts RecentCaptureSessions. Empty filters include
// all sessions (used by local `quipu doctor`).
type CaptureHealthFilter struct {
	// ProjectIDs matches sessions bound to any of these projects (as project_id
	// or personal_project_id).
	ProjectIDs []string
	// UnboundAgentIDs, when non-empty, also includes sessions with no bound
	// projects that belong to these agents.
	UnboundAgentIDs []string
	// Since, when non-zero, restricts to sessions with last_seen_at >= Since.
	Since time.Time
	// PerHarnessLimit caps how many recent sessions per harness are returned
	// (default CaptureHealthRecentLimit).
	PerHarnessLimit int
}

// RecentCaptureSessions returns up to PerHarnessLimit most-recent sessions per
// harness matching f, along with each session's fragment count and parse stats.
func (q *Q) RecentCaptureSessions(ctx context.Context, f CaptureHealthFilter) ([]CaptureHealthSession, error) {
	limit := f.PerHarnessLimit
	if limit <= 0 {
		limit = CaptureHealthRecentLimit
	}
	var where []string
	var args []any

	if !f.Since.IsZero() {
		where = append(where, "s.last_seen_at >= ?")
		args = append(args, ts(f.Since))
	}
	var scopeClauses []string
	if len(f.ProjectIDs) > 0 {
		ph := placeholders(len(f.ProjectIDs))
		scopeClauses = append(scopeClauses, "(s.project_id IN ("+ph+") OR s.personal_project_id IN ("+ph+"))")
		args = append(args, anySlice(f.ProjectIDs)...)
		args = append(args, anySlice(f.ProjectIDs)...)
	}
	if len(f.UnboundAgentIDs) > 0 {
		ph := placeholders(len(f.UnboundAgentIDs))
		scopeClauses = append(scopeClauses, "(s.project_id IS NULL AND s.personal_project_id IS NULL AND s.agent_id IN ("+ph+"))")
		args = append(args, anySlice(f.UnboundAgentIDs)...)
	}
	if len(scopeClauses) > 0 {
		where = append(where, "("+strings.Join(scopeClauses, " OR ")+")")
	}

	whereSQL := ""
	if len(where) > 0 {
		whereSQL = "WHERE " + strings.Join(where, " AND ")
	}
	args = append(args, limit)

	query := `WITH ranked AS (
		SELECT s.id, COALESCE(NULLIF(s.harness, ''), 'unknown') AS harness,
		       s.started_at, s.last_seen_at, s.ended_at, s.extracted_seq, s.meta,
		       ROW_NUMBER() OVER (PARTITION BY COALESCE(NULLIF(s.harness, ''), 'unknown') ORDER BY s.last_seen_at DESC, s.id DESC) AS rn
		FROM sessions s
		` + whereSQL + `
	)
	SELECT r.id, r.harness, r.started_at, r.last_seen_at, r.ended_at, r.extracted_seq, r.meta,
	       (SELECT COUNT(*) FROM session_events e WHERE e.session_id = r.id) AS event_count
	FROM ranked r
	WHERE r.rn <= ?
	ORDER BY r.harness ASC, r.last_seen_at DESC, r.id DESC`

	rows, err := q.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, mapErr(err, "session")
	}
	defer rows.Close()

	var out []CaptureHealthSession
	for rows.Next() {
		var (
			s                  CaptureHealthSession
			started, seen, raw string
			ended              sql.NullString
		)
		if err := rows.Scan(&s.ID, &s.Harness, &started, &seen, &ended, &s.ExtractedSeq, &raw, &s.EventCount); err != nil {
			return nil, err
		}
		s.StartedAt = parseTS(started)
		s.LastSeenAt = parseTS(seen)
		s.EndedAt = parseNullTS(ended)
		var meta map[string]any
		if json.Unmarshal([]byte(raw), &meta) == nil {
			s.Stats = ParseTranscriptStats(meta)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// EvaluateCaptureHealth aggregates recent per-harness session rows and emits
// alerts for low transcript parse rates or sessions without any fragments.
func EvaluateCaptureHealth(sessions []CaptureHealthSession, recentLimit int) CaptureHealth {
	if recentLimit <= 0 {
		recentLimit = CaptureHealthRecentLimit
	}
	health := CaptureHealth{
		RecentWindowSessions: recentLimit,
		Harnesses:            []HarnessHealth{},
		Alerts:               []CaptureAlert{},
	}
	if len(sessions) == 0 {
		return health
	}

	type acc struct {
		hh      HarnessHealth
		skipped map[string]int
	}
	byHarness := map[string]*acc{}
	var order []string
	for _, s := range sessions {
		h := s.Harness
		if h == "" {
			h = "unknown"
		}
		a, ok := byHarness[h]
		if !ok {
			a = &acc{hh: HarnessHealth{Harness: h}, skipped: map[string]int{}}
			byHarness[h] = a
			order = append(order, h)
		}
		a.hh.RecentSessions++
		if s.HasFragments() {
			a.hh.SessionsWithFragments++
		} else {
			a.hh.SessionsWithoutFragments++
		}
		if !s.LastSeenAt.IsZero() && (a.hh.LastSeenAt == nil || s.LastSeenAt.After(*a.hh.LastSeenAt)) {
			t := s.LastSeenAt
			a.hh.LastSeenAt = &t
		}
		if s.Stats.LinesRead > 0 {
			a.hh.SessionsWithStats++
			a.hh.LinesRead += s.Stats.LinesRead
			a.hh.MessagesParsed += s.Stats.MessagesParsed
			a.hh.LinesSkipped += s.Stats.LinesSkipped
			for k, n := range s.Stats.SkippedTypes {
				if n > 0 {
					a.skipped[k] += n
				}
			}
		}
	}

	sort.Strings(order)
	for _, h := range order {
		a := byHarness[h]
		hh := a.hh
		hh.TopSkippedTypes = topTypeCounts(a.skipped, 5)
		if hh.LinesRead > 0 {
			parsedLines := hh.LinesRead - hh.LinesSkipped
			if parsedLines < 0 {
				parsedLines = 0
			}
			rate := math.Round((float64(parsedLines)/float64(hh.LinesRead))*10000) / 10000
			hh.ParseRate = &rate

			if (hh.LinesRead >= ZeroParsedMinLines && hh.MessagesParsed == 0) ||
				(hh.LinesRead >= LowParseRateMinLines && rate < LowParseRateThreshold) {
				r := rate
				msg := fmt.Sprintf("harness %s: low transcript parse rate %.1f%% (%d message(s) from %d line(s) across %d session(s))",
					h, r*100, hh.MessagesParsed, hh.LinesRead, hh.SessionsWithStats)
				if len(hh.TopSkippedTypes) > 0 {
					parts := make([]string, 0, len(hh.TopSkippedTypes))
					for _, tc := range hh.TopSkippedTypes {
						parts = append(parts, fmt.Sprintf("%s=%d", tc.Type, tc.Count))
					}
					msg += "; top skipped types: " + strings.Join(parts, ", ")
				}
				health.Alerts = append(health.Alerts, CaptureAlert{
					Harness:         h,
					Code:            "low_parse_rate",
					Severity:        "warn",
					Message:         msg,
					ParseRate:       &r,
					LinesRead:       hh.LinesRead,
					MessagesParsed:  hh.MessagesParsed,
					TopSkippedTypes: hh.TopSkippedTypes,
				})
			}
		}
		if hh.RecentSessions > 0 && hh.SessionsWithFragments == 0 {
			health.Alerts = append(health.Alerts, CaptureAlert{
				Harness:  h,
				Code:     "zero_fragments",
				Severity: "warn",
				Message: fmt.Sprintf("harness %s: %d recent session(s) recorded with 0 captured fragments (check transcript format, hooks, or auto_capture policy)",
					h, hh.RecentSessions),
			})
		}
		health.Harnesses = append(health.Harnesses, hh)
	}
	return health
}

func topTypeCounts(m map[string]int, limit int) []TypeCount {
	if len(m) == 0 {
		return nil
	}
	out := make([]TypeCount, 0, len(m))
	for k, v := range m {
		if v > 0 {
			out = append(out, TypeCount{Type: k, Count: v})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Type < out[j].Type
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}
