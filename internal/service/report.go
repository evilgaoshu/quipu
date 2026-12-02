package service

import (
	"context"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// DefaultReportDays is the default window length for usage reports (7 days).
const DefaultReportDays = 7

// MaxPreviewRunes caps memory content previews in usage reports so full
// private memory bodies are never included.
const MaxPreviewRunes = 40

// ReportQuery selects the projects and window for GET /v1/stats/report.
type ReportQuery struct {
	ProjectIDs []string
	// Days is the window length when Since is zero (default 7, max 365).
	Days int
	// Since overrides Days with an explicit start timestamp (UTC).
	Since time.Time
	// Top caps the top_injected list (default 10, max 50).
	Top int
}

// ReportProjectRef identifies one project covered by the report.
type ReportProjectRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// HarnessCaptureStats summarizes capture activity for one harness in the window.
type HarnessCaptureStats struct {
	Harness        string     `json:"harness"`
	Sessions       int        `json:"sessions"`
	Fragments      int        `json:"fragments"`
	LastReportedAt *time.Time `json:"last_reported_at,omitempty"`
}

// CaptureReport summarizes session/fragment capture and capture health alerts.
type CaptureReport struct {
	Sessions       int                   `json:"sessions"`
	Fragments      int                   `json:"fragments"`
	LastReportedAt *time.Time            `json:"last_reported_at,omitempty"`
	ByHarness      []HarnessCaptureStats `json:"by_harness"`
	Health         store.CaptureHealth   `json:"health"`
}

// ReasonCount is one skipped extraction reason and its occurrence count.
type ReasonCount struct {
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

// ExtractionOutcomesReport counts proposal outcomes across extraction runs.
type ExtractionOutcomesReport struct {
	Created         int `json:"created"`
	Duplicate       int `json:"duplicate"`
	PendingReview   int `json:"pending_review"`
	UpdateProposed  int `json:"update_proposed"`
	ArchiveProposed int `json:"archive_proposed"`
	Skipped         int `json:"skipped"`
}

// ExtractionPerRunAvg reports average outcomes per completed (status=ok) run.
type ExtractionPerRunAvg struct {
	Created       float64 `json:"created"`
	Duplicate     float64 `json:"duplicate"`
	PendingReview float64 `json:"pending_review"`
	Skipped       float64 `json:"skipped"`
}

// ExtractionPathStats aggregates extraction runs for one execution path
// (platform server LLM vs client-side harness).
type ExtractionPathStats struct {
	Runs          int     `json:"runs"`
	OK            int     `json:"ok"`
	Failed        int     `json:"failed"`
	Skipped       int     `json:"skipped"`
	DurationMS    int64   `json:"duration_ms"`
	AvgDurationMS float64 `json:"avg_duration_ms"`
	InputTokens   int     `json:"input_tokens"`
	OutputTokens  int     `json:"output_tokens"`
}

// ExtractionReport summarizes extraction runs, skipped reasons, outcomes and
// server vs client path costs.
type ExtractionReport struct {
	TotalRuns      int                      `json:"total_runs"`
	ByStatus       map[string]int           `json:"by_status"`
	SkippedReasons []ReasonCount            `json:"skipped_reasons"`
	SkippedNoLLM   int                      `json:"skipped_no_llm"`
	Outcomes       ExtractionOutcomesReport `json:"outcomes"`
	PerRunAvg      ExtractionPerRunAvg      `json:"per_run_avg"`
	ServerPath     ExtractionPathStats      `json:"server_path"`
	ClientPath     ExtractionPathStats      `json:"client_path"`
}

// QualityReport contains proxy metrics for memory quality, review queue
// pressure, and poisoning detections.
type QualityReport struct {
	CreatedInWindow    int        `json:"created_in_window"`
	RejectedCount      int        `json:"rejected_count"`
	ArchivedCount      int        `json:"archived_count"`
	EditedCount        int        `json:"edited_count"`
	MergedCount        int        `json:"merged_count"`
	NoiseCount         int        `json:"noise_count"`
	RejectedRate       float64    `json:"rejected_rate"`
	ArchivedRate       float64    `json:"archived_rate"`
	EditedRate         float64    `json:"edited_rate"`
	MergedRate         float64    `json:"merged_rate"`
	NoiseRate          float64    `json:"noise_rate"`
	PendingReviews     int        `json:"pending_reviews"`
	OldestPendingAt    *time.Time `json:"oldest_pending_at,omitempty"`
	OldestPendingHours *float64   `json:"oldest_pending_hours,omitempty"`
	PoisoningHits      int        `json:"poisoning_hits"`
}

// EventInjectionReport summarizes injections for one hook event.
type EventInjectionReport struct {
	Injections int     `json:"injections"`
	Items      int     `json:"items"`
	AvgItems   float64 `json:"avg_items"`
	AvgChars   float64 `json:"avg_chars"`
	AvgTokens  float64 `json:"avg_tokens"`
}

// TopMemoryPreview is one entry in the top-injected memories list. Content is
// strictly truncated to MaxPreviewRunes (40 runes) to avoid leaking private
// memory bodies in dogfood reports.
type TopMemoryPreview struct {
	ID             string    `json:"id"`
	ProjectID      string    `json:"project_id"`
	Kind           string    `json:"kind"`
	Mode           string    `json:"mode"`
	Preview        string    `json:"preview"`
	Injections     int       `json:"injections"`
	Hits           int       `json:"hits"`
	Tokens         int       `json:"tokens"`
	LastInjectedAt time.Time `json:"last_injected_at"`
}

// InjectionReport summarizes session-start/prompt injections, top memories,
// never-injected memory ratio and rule-file deduplication counts.
type InjectionReport struct {
	SessionStart      EventInjectionReport `json:"session_start"`
	Prompt            EventInjectionReport `json:"prompt"`
	TopInjected       []TopMemoryPreview   `json:"top_injected"`
	ActiveMemories    int                  `json:"active_memories"`
	NeverInjected     int                  `json:"never_injected"`
	NeverInjectedRate float64              `json:"never_injected_rate"`
	ActiveAuto        int                  `json:"active_auto"`
	NeverInjectedAuto int                  `json:"never_injected_auto"`
	ExcludedByRules   int                  `json:"excluded_by_rules"`
}

// UsageReport is the body of GET /v1/stats/report (Experimental).
type UsageReport struct {
	GeneratedAt time.Time          `json:"generated_at"`
	Window      StatsWindow        `json:"window"`
	Projects    []ReportProjectRef `json:"projects"`
	Capture     CaptureReport      `json:"capture"`
	Extraction  ExtractionReport   `json:"extraction"`
	Quality     QualityReport      `json:"quality"`
	Injection   InjectionReport    `json:"injection"`
}

// ParseSince parses a report --since / ?since= value:
//   - relative duration in days ("7d", "14d") or Go duration ("24h", "72h")
//   - calendar date ("2026-12-01", UTC midnight)
//   - RFC3339 timestamp ("2026-12-01T00:00:00Z")
func ParseSince(raw string, now time.Time) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, domain.InvalidFieldf("since", "since cannot be empty")
	}
	if strings.HasSuffix(s, "d") || strings.HasSuffix(s, "D") {
		nStr := strings.TrimSpace(s[:len(s)-1])
		n, err := strconv.Atoi(nStr)
		if err != nil || n < 1 || n > MaxStatsDays {
			return time.Time{}, domain.InvalidFieldf("since", "invalid day duration %q (want 1d–%dd)", raw, MaxStatsDays)
		}
		return now.UTC().Add(-time.Duration(n) * 24 * time.Hour), nil
	}
	if d, err := time.ParseDuration(s); err == nil {
		if d <= 0 || d > time.Duration(MaxStatsDays)*24*time.Hour {
			return time.Time{}, domain.InvalidFieldf("since", "duration %q out of range (1s–%dd)", raw, MaxStatsDays)
		}
		return now.UTC().Add(-d), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		if t.After(now.Add(time.Minute)) {
			return time.Time{}, domain.InvalidFieldf("since", "since %q is in the future", raw)
		}
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.DateOnly, s); err == nil {
		if t.After(now.Add(24 * time.Hour)) {
			return time.Time{}, domain.InvalidFieldf("since", "since %q is in the future", raw)
		}
		return t.UTC(), nil
	}
	return time.Time{}, domain.InvalidFieldf("since", "cannot parse %q (use e.g. 7d, 24h, 2026-12-01, or RFC3339)", raw)
}

func (s *StatsService) reportScope(ctx context.Context, p *domain.Principal, q ReportQuery) (*statsScope, []string, error) {
	if err := requirePrincipal(p); err != nil {
		return nil, nil, err
	}
	now := domain.Now()
	sc := &statsScope{}
	sc.Until = now
	if !q.Since.IsZero() {
		if q.Since.After(now.Add(time.Minute)) {
			return nil, nil, domain.InvalidFieldf("since", "since must not be in the future")
		}
		sc.Since = q.Since.UTC()
		days := int(math.Ceil(now.Sub(sc.Since).Hours() / 24))
		if days < 1 {
			days = 1
		}
		if days > MaxStatsDays {
			return nil, nil, domain.InvalidFieldf("since", "window exceeds maximum of %d days", MaxStatsDays)
		}
		sc.Days = days
	} else {
		days := q.Days
		switch {
		case days == 0:
			days = DefaultReportDays
		case days < 1 || days > MaxStatsDays:
			return nil, nil, domain.InvalidFieldf("days", "days must be between 1 and %d", MaxStatsDays)
		}
		sc.Days = days
		sc.Since = now.UTC().Add(-time.Duration(days) * 24 * time.Hour)
	}

	readable, err := s.az.Accessible(ctx, p, domain.PermRead)
	if err != nil {
		return nil, nil, err
	}
	if len(q.ProjectIDs) == 0 {
		sc.projects = readable
	} else {
		sc.filtered = true
		byID := map[string]authz.ProjectAccess{}
		for _, pa := range readable {
			byID[pa.Project.ID] = pa
		}
		seen := map[string]bool{}
		for _, id := range q.ProjectIDs {
			id = strings.TrimSpace(id)
			if id == "" || seen[id] {
				continue
			}
			pa, ok := byID[id]
			if !ok {
				return nil, nil, domain.NotFoundf("project %s not found", id)
			}
			seen[id] = true
			sc.projects = append(sc.projects, pa)
		}
	}
	sort.Slice(sc.projects, func(i, j int) bool { return sc.projects[i].Project.ID < sc.projects[j].Project.ID })
	sc.ProjectIDs = make([]string, 0, len(sc.projects))
	for _, pa := range sc.projects {
		sc.ProjectIDs = append(sc.ProjectIDs, pa.Project.ID)
	}

	var unboundAgentIDs []string
	if !sc.filtered {
		switch p.Type {
		case domain.ActorAgent:
			if p.AgentID != "" {
				unboundAgentIDs = []string{p.AgentID}
			}
		case domain.ActorUser:
			if agents, err := s.st.ListAgents(ctx, p.UserID); err == nil {
				for _, ag := range agents {
					unboundAgentIDs = append(unboundAgentIDs, ag.ID)
				}
			}
		}
	}
	return sc, unboundAgentIDs, nil
}

// Report computes GET /v1/stats/report (Experimental, may change in 1.x).
// Both users and agents may call it; data is scoped strictly to readable
// projects and memory previews are truncated to MaxPreviewRunes (40 runes).
func (s *StatsService) Report(ctx context.Context, p *domain.Principal, q ReportQuery) (*UsageReport, error) {
	sc, unboundAgentIDs, err := s.reportScope(ctx, p, q)
	if err != nil {
		return nil, err
	}
	top := q.Top
	switch {
	case top == 0:
		top = DefaultStatsTop
	case top < 1 || top > MaxStatsTop:
		return nil, domain.InvalidFieldf("top", "top must be between 1 and %d", MaxStatsTop)
	}

	rep := &UsageReport{
		GeneratedAt: sc.Until,
		Window:      sc.StatsWindow,
		Projects:    make([]ReportProjectRef, 0, len(sc.projects)),
		Capture: CaptureReport{
			ByHarness: []HarnessCaptureStats{},
			Health: store.CaptureHealth{
				RecentWindowSessions: store.CaptureHealthRecentLimit,
				Harnesses:            []store.HarnessHealth{},
				Alerts:               []store.CaptureAlert{},
			},
		},
		Extraction: ExtractionReport{
			ByStatus: map[string]int{
				"ok":      0,
				"failed":  0,
				"skipped": 0,
			},
			SkippedReasons: []ReasonCount{},
		},
		Injection: InjectionReport{
			TopInjected: []TopMemoryPreview{},
		},
	}
	for _, pa := range sc.projects {
		rep.Projects = append(rep.Projects, ReportProjectRef{
			ID:   pa.Project.ID,
			Name: pa.Project.Name,
			Kind: string(pa.Project.Kind),
		})
	}

	// 1. Capture summary + health check
	capRows, err := s.st.CaptureSummary(ctx, sc.ProjectIDs, unboundAgentIDs, sc.Since)
	if err != nil {
		return nil, err
	}
	for _, r := range capRows {
		rep.Capture.Sessions += r.Sessions
		rep.Capture.Fragments += r.Fragments
		var last *time.Time
		if !r.LastReportedAt.IsZero() {
			t := r.LastReportedAt
			last = &t
			if rep.Capture.LastReportedAt == nil || t.After(*rep.Capture.LastReportedAt) {
				t2 := t
				rep.Capture.LastReportedAt = &t2
			}
		}
		rep.Capture.ByHarness = append(rep.Capture.ByHarness, HarnessCaptureStats{
			Harness:        r.Harness,
			Sessions:       r.Sessions,
			Fragments:      r.Fragments,
			LastReportedAt: last,
		})
	}
	if len(sc.ProjectIDs) > 0 || len(unboundAgentIDs) > 0 {
		recentSessions, err := s.st.RecentCaptureSessions(ctx, store.CaptureHealthFilter{
			ProjectIDs:      sc.ProjectIDs,
			UnboundAgentIDs: unboundAgentIDs,
			Since:           sc.Since,
			PerHarnessLimit: store.CaptureHealthRecentLimit,
		})
		if err != nil {
			return nil, err
		}
		rep.Capture.Health = store.EvaluateCaptureHealth(recentSessions, store.CaptureHealthRecentLimit)
	}

	// 2. Extraction runs, skipped reasons, outcomes, server vs client path
	pathRows, err := s.st.ExtractionPathSummary(ctx, sc.ProjectIDs, sc.Since)
	if err != nil {
		return nil, err
	}
	for _, r := range pathRows {
		rep.Extraction.TotalRuns += r.Runs
		rep.Extraction.ByStatus[r.Status] += r.Runs
		ps := &rep.Extraction.ServerPath
		if r.Path == "client" {
			ps = &rep.Extraction.ClientPath
		}
		ps.Runs += r.Runs
		ps.DurationMS += r.DurationMS
		ps.InputTokens += r.InputTokens
		ps.OutputTokens += r.OutputTokens
		switch r.Status {
		case "ok":
			ps.OK += r.Runs
		case "failed":
			ps.Failed += r.Runs
		case "skipped":
			ps.Skipped += r.Runs
		}
	}
	finalizePathAvg(&rep.Extraction.ServerPath)
	finalizePathAvg(&rep.Extraction.ClientPath)

	skippedRows, err := s.st.ExtractionSkippedReasons(ctx, sc.ProjectIDs, sc.Since)
	if err != nil {
		return nil, err
	}
	for _, sr := range skippedRows {
		rep.Extraction.SkippedReasons = append(rep.Extraction.SkippedReasons, ReasonCount{Reason: sr.Reason, Count: sr.Count})
		if strings.Contains(strings.ToLower(sr.Reason), "no llm") {
			rep.Extraction.SkippedNoLLM += sr.Count
		}
	}

	outcomes, err := s.st.ExtractionOutcomes(ctx, sc.ProjectIDs, sc.Since)
	if err != nil {
		return nil, err
	}
	rep.Extraction.Outcomes = ExtractionOutcomesReport{
		Created:         outcomes["created"],
		Duplicate:       outcomes["duplicate"],
		PendingReview:   outcomes["pending_review"],
		UpdateProposed:  outcomes["update_proposed"],
		ArchiveProposed: outcomes["archive_proposed"],
		Skipped:         outcomes["skipped"],
	}
	if okRuns := rep.Extraction.ByStatus["ok"]; okRuns > 0 {
		d := float64(okRuns)
		rep.Extraction.PerRunAvg = ExtractionPerRunAvg{
			Created:       round2(float64(rep.Extraction.Outcomes.Created) / d),
			Duplicate:     round2(float64(rep.Extraction.Outcomes.Duplicate) / d),
			PendingReview: round2(float64(rep.Extraction.Outcomes.PendingReview) / d),
			Skipped:       round2(float64(rep.Extraction.Outcomes.Skipped) / d),
		}
	}

	// 3. Memory quality proxies, pending review queue, poisoning hits
	qp, err := s.st.MemoryQualityProxy(ctx, sc.ProjectIDs, sc.Since)
	if err != nil {
		return nil, err
	}
	rep.Quality.CreatedInWindow = qp.Created
	rep.Quality.RejectedCount = qp.Rejected
	rep.Quality.ArchivedCount = qp.Archived
	rep.Quality.EditedCount = qp.Edited
	rep.Quality.MergedCount = qp.Merged
	rep.Quality.NoiseCount = qp.Noise
	if qp.Created > 0 {
		d := float64(qp.Created)
		rep.Quality.RejectedRate = round4(float64(qp.Rejected) / d)
		rep.Quality.ArchivedRate = round4(float64(qp.Archived) / d)
		rep.Quality.EditedRate = round4(float64(qp.Edited) / d)
		rep.Quality.MergedRate = round4(float64(qp.Merged) / d)
		rep.Quality.NoiseRate = round4(float64(qp.Noise) / d)
	}
	pendingCount, oldestPending, err := s.st.PendingReviewQueueStats(ctx, sc.ProjectIDs)
	if err != nil {
		return nil, err
	}
	rep.Quality.PendingReviews = pendingCount
	if pendingCount > 0 && oldestPending != nil {
		rep.Quality.OldestPendingAt = oldestPending
		hrs := sc.Until.Sub(*oldestPending).Hours()
		if hrs < 0 {
			hrs = 0
		}
		h := round2(hrs)
		rep.Quality.OldestPendingHours = &h
	}
	poisonHits, err := s.st.CountPoisoningHits(ctx, sc.ProjectIDs, sc.Since)
	if err != nil {
		return nil, err
	}
	rep.Quality.PoisoningHits = poisonHits

	// 4. Injections
	injByEv, err := s.st.InjectionReportByEvent(ctx, sc.ProjectIDs, sc.Since)
	if err != nil {
		return nil, err
	}
	rep.Injection.SessionStart = toEventInjectionReport(injByEv["session-start"])
	rep.Injection.Prompt = toEventInjectionReport(injByEv["prompt"])
	for _, r := range injByEv {
		rep.Injection.ExcludedByRules += r.ExcludedByRules
	}

	tops, err := s.st.TopInjected(ctx, sc.ProjectIDs, sc.Since, top)
	if err != nil {
		return nil, err
	}
	if len(tops) > 0 {
		ids := make([]string, len(tops))
		for i, t := range tops {
			ids[i] = t.MemoryID
		}
		mems, err := s.st.ListMemories(ctx, store.MemoryFilter{
			IDs:        ids,
			ProjectIDs: sc.ProjectIDs,
			Limit:      len(ids),
			Statuses:   []domain.MemoryStatus{domain.StatusActive, domain.StatusPending, domain.StatusArchived, domain.StatusDeleted},
		})
		if err != nil {
			return nil, err
		}
		byID := map[string]*domain.Memory{}
		for _, m := range mems {
			byID[m.ID] = m
		}
		for _, t := range tops {
			m := byID[t.MemoryID]
			if m == nil {
				continue
			}
			rep.Injection.TopInjected = append(rep.Injection.TopInjected, TopMemoryPreview{
				ID:             m.ID,
				ProjectID:      m.ProjectID,
				Kind:           string(m.Kind),
				Mode:           string(m.Mode),
				Preview:        safePreview(m.Content, MaxPreviewRunes),
				Injections:     t.N,
				Hits:           t.Hits,
				Tokens:         t.Tokens,
				LastInjectedAt: t.LastAt,
			})
		}
	}

	memCounts, err := s.st.CountMemories(ctx, sc.ProjectIDs)
	if err != nil {
		return nil, err
	}
	for _, c := range memCounts {
		if c.Status == domain.StatusActive {
			rep.Injection.ActiveMemories += c.N
			if c.NeverInjected {
				rep.Injection.NeverInjected += c.N
			}
			if c.Mode == domain.ModeAuto {
				rep.Injection.ActiveAuto += c.N
				if c.NeverInjected {
					rep.Injection.NeverInjectedAuto += c.N
				}
			}
		}
	}
	if rep.Injection.ActiveMemories > 0 {
		rep.Injection.NeverInjectedRate = round4(float64(rep.Injection.NeverInjected) / float64(rep.Injection.ActiveMemories))
	}
	return rep, nil
}

func finalizePathAvg(p *ExtractionPathStats) {
	if ran := p.OK + p.Failed; ran > 0 {
		p.AvgDurationMS = round2(float64(p.DurationMS) / float64(ran))
	}
}

func toEventInjectionReport(r store.InjectionReportEventRow) EventInjectionReport {
	e := EventInjectionReport{
		Injections: r.Injections,
		Items:      r.Items,
	}
	if r.Injections > 0 {
		d := float64(r.Injections)
		e.AvgItems = round2(float64(r.Items) / d)
		e.AvgChars = round2(float64(r.Chars) / d)
		e.AvgTokens = round2(float64(r.Tokens) / d)
	}
	return e
}

// safePreview collapses whitespace/newlines and truncates s to at most maxRunes
// so reports never leak full private memory text.
func safePreview(s string, maxRunes int) string {
	var b strings.Builder
	prevSpace := false
	for _, r := range strings.TrimSpace(s) {
		if unicode.IsSpace(r) {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	return domain.TruncateRunes(b.String(), maxRunes)
}

func round4(f float64) float64 { return math.Round(f*10000) / 10000 }
