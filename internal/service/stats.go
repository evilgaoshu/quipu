package service

import (
	"context"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// StatsService computes the statistics panel (issue #21): memory counts,
// injection effectiveness and extraction / provider cost. Only users may
// read statistics; everything is restricted to the projects the user can
// read, and instance-wide provider counters to instance admins.
type StatsService struct {
	base
	users *UserService
}

// NewStatsService returns the statistics service.
func NewStatsService(st *store.Store, az *authz.Authorizer, log *slog.Logger, users *UserService) *StatsService {
	if log == nil {
		log = slog.Default()
	}
	return &StatsService{base: base{st: st, az: az, log: log}, users: users}
}

// Stats window limits.
const (
	DefaultStatsDays = 30
	MaxStatsDays     = 365
	DefaultStatsTop  = 10
	MaxStatsTop      = 50
)

// StatsQuery selects the projects and window of a statistics request.
type StatsQuery struct {
	// ProjectIDs restricts to these projects (each must be readable);
	// empty means every readable project.
	ProjectIDs []string
	// Days is the window length, today included (default 30, max 365).
	Days int
	// Top is the length of top lists (default 10, max 50).
	Top int
}

// StatsWindow echoes the resolved scope of a response.
type StatsWindow struct {
	Days       int       `json:"days"`
	Since      time.Time `json:"since"`
	Until      time.Time `json:"until"`
	ProjectIDs []string  `json:"project_ids"`
}

type statsScope struct {
	StatsWindow
	projects []authz.ProjectAccess
	filtered bool
}

func (s *StatsService) scope(ctx context.Context, p *domain.Principal, q StatsQuery) (*statsScope, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	days := q.Days
	switch {
	case days == 0:
		days = DefaultStatsDays
	case days < 1 || days > MaxStatsDays:
		return nil, domain.InvalidFieldf("days", "days must be between 1 and %d", MaxStatsDays)
	}
	readable, err := s.az.Accessible(ctx, p, domain.PermRead)
	if err != nil {
		return nil, err
	}
	sc := &statsScope{}
	now := domain.Now()
	sc.Days, sc.Until = days, now
	sc.Since = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -(days - 1))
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
				return nil, domain.NotFoundf("project %s not found", id)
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
	return sc, nil
}

// days lists the YYYY-MM-DD days of the window.
func (w StatsWindow) days() []string {
	out := make([]string, 0, w.Days)
	for d := w.Since; !d.After(w.Until); d = d.AddDate(0, 0, 1) {
		out = append(out, d.Format("2006-01-02"))
	}
	return out
}

// ---- overview ----

// MemoryBreakdown counts memories along each dimension.
type MemoryBreakdown struct {
	Total   int            `json:"total"`
	ByKind  map[string]int `json:"by_kind"`
	ByMode  map[string]int `json:"by_mode"`
	ByTrust map[string]int `json:"by_trust"`
}

func newBreakdown() MemoryBreakdown {
	return MemoryBreakdown{ByKind: map[string]int{}, ByMode: map[string]int{}, ByTrust: map[string]int{}}
}

func (b *MemoryBreakdown) add(c store.MemoryCount) {
	b.Total += c.N
	b.ByKind[string(c.Kind)] += c.N
	b.ByMode[string(c.Mode)] += c.N
	b.ByTrust[string(c.Trust)] += c.N
}

// StaleStats counts stale memories (decay).
type StaleStats struct {
	// Total stale memories (active, mode=auto, unused for decay_days).
	Total int `json:"total"`
	// Human: stale but human-confirmed (flagged only, never demoted).
	Human int `json:"human"`
	// Demotable: stale, not human-confirmed, in projects with decay=demote
	// (the daily job will switch them to manual).
	Demotable int `json:"demotable"`
}

// TrendDay is one day of memory changes.
type TrendDay struct {
	Day      string `json:"day"`
	Created  int    `json:"created"`
	Modified int    `json:"modified"`
	Archived int    `json:"archived"`
	Deleted  int    `json:"deleted"`
}

// WriterStats is the number of memories one writer created in the window.
type WriterStats struct {
	// Type is agent, user or system (automatic imports etc.).
	Type      domain.ActorType `json:"type"`
	AgentID   string           `json:"agent_id,omitempty"`
	AgentName string           `json:"agent_name,omitempty"`
	// Harness of the agent, when set.
	Harness string `json:"harness,omitempty"`
	Count   int    `json:"count"`
}

// ProjectStats is the per-project row of the overview.
type ProjectStats struct {
	ID             string           `json:"id"`
	Name           string           `json:"name"`
	Kind           string           `json:"kind"`
	Archived       bool             `json:"archived"`
	Memories       int              `json:"memories"`
	Active         int              `json:"active"`
	Pending        int              `json:"pending"`
	Stale          int              `json:"stale"`
	PendingReviews int              `json:"pending_reviews"`
	Decay          domain.DecayMode `json:"decay"`
	DecayDays      int              `json:"decay_days"`
}

// StatsOverview is the body of GET /v1/stats/overview.
type StatsOverview struct {
	StatsWindow
	// Memories counts every memory that is not deleted (by_status also
	// lists deleted ones); Active breaks down active memories.
	Memories struct {
		Total    int            `json:"total"`
		ByStatus map[string]int `json:"by_status"`
	} `json:"memories"`
	Active MemoryBreakdown `json:"active"`
	Stale  StaleStats      `json:"stale"`
	// PendingReviews counts pending reviews in projects the caller can
	// review (manage).
	PendingReviews int            `json:"pending_reviews"`
	Trend          []TrendDay     `json:"trend"`
	Writers        []WriterStats  `json:"writers"`
	Projects       []ProjectStats `json:"projects"`
}

// Overview computes GET /v1/stats/overview.
func (s *StatsService) Overview(ctx context.Context, p *domain.Principal, q StatsQuery) (*StatsOverview, error) {
	sc, err := s.scope(ctx, p, q)
	if err != nil {
		return nil, err
	}
	out := &StatsOverview{StatsWindow: sc.StatsWindow, Active: newBreakdown(), Trend: []TrendDay{}, Writers: []WriterStats{}, Projects: []ProjectStats{}}
	out.Memories.ByStatus = map[string]int{}
	rows, err := s.st.CountMemories(ctx, sc.ProjectIDs)
	if err != nil {
		return nil, err
	}
	per := map[string]*ProjectStats{}
	var manageable []string
	for _, pa := range sc.projects {
		pol := pa.Project.Settings.Policy(pa.Project.Kind)
		ps := &ProjectStats{ID: pa.Project.ID, Name: pa.Project.Name, Kind: string(pa.Project.Kind),
			Archived: pa.Project.Archived(), Decay: pol.Decay, DecayDays: pol.DecayDays}
		per[pa.Project.ID] = ps
		if pa.CanManage {
			manageable = append(manageable, pa.Project.ID)
		}
	}
	for _, c := range rows {
		out.Memories.ByStatus[string(c.Status)] += c.N
		ps := per[c.ProjectID]
		if c.Status != domain.StatusDeleted {
			out.Memories.Total += c.N
			ps.Memories += c.N
		}
		switch c.Status {
		case domain.StatusActive:
			out.Active.add(c)
			ps.Active += c.N
		case domain.StatusPending:
			ps.Pending += c.N
		}
	}
	now := sc.Until
	for _, pa := range sc.projects {
		pol := pa.Project.Settings.Policy(pa.Project.Kind)
		cutoff, ok := pol.StaleCutoff(now)
		if !ok {
			continue
		}
		c, err := s.st.CountStale(ctx, pa.Project.ID, cutoff)
		if err != nil {
			return nil, err
		}
		out.Stale.Total += c.Total
		out.Stale.Human += c.Human
		if pol.Decay == domain.DecayDemote {
			out.Stale.Demotable += c.Total - c.Human
		}
		per[pa.Project.ID].Stale = c.Total
	}
	reviews, err := s.st.CountPendingReviews(ctx, manageable)
	if err != nil {
		return nil, err
	}
	for id, n := range reviews {
		out.PendingReviews += n
		if ps := per[id]; ps != nil {
			ps.PendingReviews = n
		}
	}
	trend, err := s.st.VersionTrend(ctx, sc.ProjectIDs, sc.Since)
	if err != nil {
		return nil, err
	}
	byDay := map[string]*TrendDay{}
	for _, d := range sc.days() {
		td := &TrendDay{Day: d}
		byDay[d] = td
	}
	for _, c := range trend {
		td := byDay[c.Day]
		if td == nil {
			continue
		}
		switch domain.VersionOp(c.Key) {
		case domain.OpCreate:
			td.Created += c.N
		case domain.OpArchive:
			td.Archived += c.N
		case domain.OpDelete:
			td.Deleted += c.N
		case domain.OpUpdate, domain.OpRestore, domain.OpApprove, domain.OpConfirm:
			td.Modified += c.N
		}
	}
	for _, d := range sc.days() {
		out.Trend = append(out.Trend, *byDay[d])
	}
	writes, err := s.st.WritesByActor(ctx, sc.ProjectIDs, sc.Since)
	if err != nil {
		return nil, err
	}
	for _, w := range writes {
		ws := WriterStats{Type: w.ActorType, AgentID: w.AgentID, Count: w.N}
		if w.AgentID != "" {
			ws.Type = domain.ActorAgent
			if ag, err := s.st.GetAgent(ctx, w.AgentID); err == nil {
				ws.AgentName, ws.Harness = ag.Name, ag.Harness
			}
		}
		out.Writers = append(out.Writers, ws)
	}
	// Merge rows that differ only in created_by_type (an agent's memories
	// approved by a person keep the agent as source).
	out.Writers = mergeWriters(out.Writers)
	for _, pa := range sc.projects {
		out.Projects = append(out.Projects, *per[pa.Project.ID])
	}
	return out, nil
}

func mergeWriters(in []WriterStats) []WriterStats {
	idx := map[string]int{}
	var out []WriterStats
	for _, w := range in {
		key := string(w.Type) + ":" + w.AgentID
		if i, ok := idx[key]; ok {
			out[i].Count += w.Count
			continue
		}
		idx[key] = len(out)
		out = append(out, w)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Count > out[j].Count })
	if out == nil {
		out = []WriterStats{}
	}
	return out
}

// ---- injections ----

// InjectionSummary are injection totals for one scope.
type InjectionSummary struct {
	// Injections that included at least one memory of the projects.
	Injections int `json:"injections"`
	// Items: injected (injection, memory) pairs.
	Items int `json:"items"`
	// Tokens: tokens of the injected memories of the projects.
	Tokens int `json:"tokens"`
	// AvgTokens: average tokens of a whole injection (framing included).
	AvgTokens float64 `json:"avg_tokens"`
	// AvgBudgetUtilization: average of tokens / budget per injection (0–1).
	AvgBudgetUtilization float64 `json:"avg_budget_utilization"`
	// HitItems: injected memories that were used afterwards (see docs/api.md
	// "injection hit"); HitRate = HitItems / Items.
	HitItems int     `json:"hit_items"`
	HitRate  float64 `json:"hit_rate"`
	// InjectionsWithHit: injections with at least one hit;
	// InjectionHitRate = InjectionsWithHit / Injections.
	InjectionsWithHit int     `json:"injections_with_hit"`
	InjectionHitRate  float64 `json:"injection_hit_rate"`
}

func summary(t store.InjectionTotals) InjectionSummary {
	s := InjectionSummary{Injections: t.Injections, Items: t.Items, Tokens: t.Tokens,
		HitItems: t.ItemHits, InjectionsWithHit: t.InjectionsWithHit}
	if t.Injections > 0 {
		s.AvgTokens = round2(float64(t.SumInjectionTokens) / float64(t.Injections))
	}
	if t.Budgeted > 0 {
		s.AvgBudgetUtilization = round3(t.SumUtilization / float64(t.Budgeted))
	}
	if t.Items > 0 {
		s.HitRate = round3(float64(t.ItemHits) / float64(t.Items))
	}
	if t.Injections > 0 {
		s.InjectionHitRate = round3(float64(t.InjectionsWithHit) / float64(t.Injections))
	}
	return s
}

// InjectionDayStats is one day of the injection series.
type InjectionDayStats struct {
	Day        string `json:"day"`
	Injections int    `json:"injections"`
	Items      int    `json:"items"`
	Hits       int    `json:"hits"`
	Tokens     int    `json:"tokens"`
}

// TopInjectedMemory is one entry of the most injected memories.
type TopInjectedMemory struct {
	Memory         RelatedMemory `json:"memory"`
	Injections     int           `json:"injections"`
	Hits           int           `json:"hits"`
	Tokens         int           `json:"tokens"`
	LastInjectedAt time.Time     `json:"last_injected_at"`
}

// StatsInjections is the body of GET /v1/stats/injections.
type StatsInjections struct {
	StatsWindow
	InjectionSummary
	ByEvent map[string]InjectionSummary `json:"by_event"`
	// HitsVia splits HitItems by detection: transcript | mcp.
	HitsVia map[string]int      `json:"hits_via"`
	Series  []InjectionDayStats `json:"series"`
	Top     []TopInjectedMemory `json:"top"`
	// NeverInjectedAuto: active mode=auto memories never injected (all
	// time; cleanup candidates). ActiveAuto: all active mode=auto memories.
	NeverInjectedAuto int `json:"never_injected_auto"`
	ActiveAuto        int `json:"active_auto"`
	// HitWindowMinutes is the MCP hit window (see docs/api.md).
	HitWindowMinutes int `json:"hit_window_minutes"`
}

// Injections computes GET /v1/stats/injections.
func (s *StatsService) Injections(ctx context.Context, p *domain.Principal, q StatsQuery) (*StatsInjections, error) {
	sc, err := s.scope(ctx, p, q)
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
	out := &StatsInjections{StatsWindow: sc.StatsWindow, ByEvent: map[string]InjectionSummary{},
		Series: []InjectionDayStats{}, Top: []TopInjectedMemory{}, HitWindowMinutes: int(store.HitWindow / time.Minute)}
	byEvent, err := s.st.InjectionTotalsByEvent(ctx, sc.ProjectIDs, sc.Since)
	if err != nil {
		return nil, err
	}
	var all store.InjectionTotals
	for _, ev := range []string{"session-start", "prompt"} {
		out.ByEvent[ev] = summary(byEvent[ev])
	}
	for _, t := range byEvent {
		all.Add(t)
	}
	out.InjectionSummary = summary(all)
	out.HitsVia = map[string]int{"transcript": all.ItemHits - all.MCPHits, "mcp": all.MCPHits}
	days, err := s.st.InjectionSeries(ctx, sc.ProjectIDs, sc.Since)
	if err != nil {
		return nil, err
	}
	byDay := map[string]store.InjectionDay{}
	for _, d := range days {
		byDay[d.Day] = d
	}
	for _, d := range sc.days() {
		v := byDay[d]
		out.Series = append(out.Series, InjectionDayStats{Day: d, Injections: v.Injections, Items: v.Items, Hits: v.Hits, Tokens: v.Tokens})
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
		mems, err := s.st.ListMemories(ctx, store.MemoryFilter{IDs: ids, ProjectIDs: sc.ProjectIDs, Limit: len(ids),
			Statuses: []domain.MemoryStatus{domain.StatusActive, domain.StatusPending, domain.StatusArchived, domain.StatusDeleted}})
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
				continue // purged
			}
			out.Top = append(out.Top, TopInjectedMemory{Memory: relatedMemory(m), Injections: t.N, Hits: t.Hits,
				Tokens: t.Tokens, LastInjectedAt: t.LastAt})
		}
	}
	counts, err := s.st.CountMemories(ctx, sc.ProjectIDs)
	if err != nil {
		return nil, err
	}
	for _, c := range counts {
		if c.Status == domain.StatusActive && c.Mode == domain.ModeAuto {
			out.ActiveAuto += c.N
			if c.NeverInjected {
				out.NeverInjectedAuto += c.N
			}
		}
	}
	return out, nil
}

func relatedMemory(m *domain.Memory) RelatedMemory {
	return RelatedMemory{ID: m.ID, ProjectID: m.ProjectID, Kind: m.Kind, Mode: m.Mode, Status: m.Status,
		Trust: m.Trust, Content: domain.TruncateRunes(m.Content, 200)}
}

// ---- usage ----

// ExtractionStats aggregates extraction runs.
type ExtractionStats struct {
	Provider      string  `json:"provider,omitempty"`
	Model         string  `json:"model,omitempty"`
	Runs          int     `json:"runs"`
	OK            int     `json:"ok"`
	Failed        int     `json:"failed"`
	Skipped       int     `json:"skipped"`
	LLMCalls      int     `json:"llm_calls"`
	InputTokens   int     `json:"input_tokens"`
	OutputTokens  int     `json:"output_tokens"`
	DurationMS    int64   `json:"duration_ms"`
	AvgDurationMS float64 `json:"avg_duration_ms"`
	// Proposed: memories proposed by the LLM.
	Proposed int `json:"proposed"`
}

func extractionStats(g store.ExtractionGroup) ExtractionStats {
	e := ExtractionStats{Runs: g.Runs, OK: g.OK, Failed: g.Failed, Skipped: g.Skipped, LLMCalls: g.LLMCalls,
		InputTokens: g.InputTokens, OutputTokens: g.OutputTokens, DurationMS: g.DurationMS, Proposed: g.Proposed}
	if ran := g.OK + g.Failed; ran > 0 {
		e.AvgDurationMS = round2(float64(g.DurationMS) / float64(ran))
	}
	return e
}

// ExtractionDay is one day of the extraction series.
type ExtractionDay struct {
	Day          string `json:"day"`
	Runs         int    `json:"runs"`
	Failed       int    `json:"failed"`
	InputTokens  int    `json:"input_tokens"`
	OutputTokens int    `json:"output_tokens"`
	DurationMS   int64  `json:"duration_ms"`
}

// ProviderDay is one day of instance-wide provider usage.
type ProviderDay struct {
	Day                string `json:"day"`
	LLMCalls           int64  `json:"llm_calls"`
	LLMInputTokens     int64  `json:"llm_input_tokens"`
	LLMOutputTokens    int64  `json:"llm_output_tokens"`
	EmbeddingCalls     int64  `json:"embedding_calls"`
	EmbeddingItems     int64  `json:"embedding_items"`
	EmbeddingEstTokens int64  `json:"embedding_est_tokens"`
}

// ProviderStats is instance-wide provider usage (admins only).
type ProviderStats struct {
	// Scope is always "instance": provider calls are not attributed to
	// projects.
	Scope string `json:"scope"`
	// LLM and Embedding are grouped by provider, model and purpose
	// (extract | query | index | test | other). For embeddings
	// input_tokens is an estimate and items the number of texts.
	LLM       []store.ProviderUsage `json:"llm"`
	Embedding []store.ProviderUsage `json:"embedding"`
	Series    []ProviderDay         `json:"series"`
}

// StatsUsage is the body of GET /v1/stats/usage.
type StatsUsage struct {
	StatsWindow
	// Extraction: runs of sessions bound to the projects.
	Extraction ExtractionStats `json:"extraction"`
	// Outcomes counts what the policy engine did with proposals
	// (created, pending_review, duplicate, update_proposed, skipped, ...).
	Outcomes          map[string]int    `json:"outcomes"`
	ExtractionByModel []ExtractionStats `json:"extraction_by_model"`
	ExtractionSeries  []ExtractionDay   `json:"extraction_series"`
	// Providers is present for instance admins when no project_id filter
	// is given.
	Providers *ProviderStats `json:"providers,omitempty"`
}

// Usage computes GET /v1/stats/usage.
func (s *StatsService) Usage(ctx context.Context, p *domain.Principal, q StatsQuery) (*StatsUsage, error) {
	sc, err := s.scope(ctx, p, q)
	if err != nil {
		return nil, err
	}
	out := &StatsUsage{StatsWindow: sc.StatsWindow, ExtractionByModel: []ExtractionStats{}, ExtractionSeries: []ExtractionDay{}}
	tot, err := s.st.ExtractionStats(ctx, sc.ProjectIDs, sc.Since, "")
	if err != nil {
		return nil, err
	}
	if len(tot) > 0 {
		out.Extraction = extractionStats(tot[0])
	}
	if out.Outcomes, err = s.st.ExtractionOutcomes(ctx, sc.ProjectIDs, sc.Since); err != nil {
		return nil, err
	}
	byModel, err := s.st.ExtractionStats(ctx, sc.ProjectIDs, sc.Since, "model")
	if err != nil {
		return nil, err
	}
	for _, g := range byModel {
		e := extractionStats(g)
		e.Provider, e.Model = splitModel(g.Key)
		out.ExtractionByModel = append(out.ExtractionByModel, e)
	}
	byDay, err := s.st.ExtractionStats(ctx, sc.ProjectIDs, sc.Since, "day")
	if err != nil {
		return nil, err
	}
	days := map[string]store.ExtractionGroup{}
	for _, g := range byDay {
		days[g.Key] = g
	}
	for _, d := range sc.days() {
		g := days[d]
		out.ExtractionSeries = append(out.ExtractionSeries, ExtractionDay{Day: d, Runs: g.Runs, Failed: g.Failed,
			InputTokens: g.InputTokens, OutputTokens: g.OutputTokens, DurationMS: g.DurationMS})
	}
	if p.IsAdmin && !sc.filtered {
		ps, err := s.providerStats(ctx, sc.StatsWindow)
		if err != nil {
			return nil, err
		}
		out.Providers = ps
	}
	return out, nil
}

func (s *StatsService) providerStats(ctx context.Context, w StatsWindow) (*ProviderStats, error) {
	since := w.Since.Format("2006-01-02")
	rows, err := s.st.ProviderUsageSince(ctx, since, "kind", "provider", "model", "purpose")
	if err != nil {
		return nil, err
	}
	ps := &ProviderStats{Scope: "instance", LLM: []store.ProviderUsage{}, Embedding: []store.ProviderUsage{}, Series: []ProviderDay{}}
	for _, r := range rows {
		if r.Kind == "llm" {
			ps.LLM = append(ps.LLM, r)
		} else {
			ps.Embedding = append(ps.Embedding, r)
		}
	}
	daily, err := s.st.ProviderUsageSince(ctx, since, "day", "kind")
	if err != nil {
		return nil, err
	}
	byDay := map[string]*ProviderDay{}
	for _, d := range w.days() {
		byDay[d] = &ProviderDay{Day: d}
	}
	for _, r := range daily {
		pd := byDay[r.Day]
		if pd == nil {
			continue
		}
		if r.Kind == "llm" {
			pd.LLMCalls, pd.LLMInputTokens, pd.LLMOutputTokens = r.Calls, r.InputTokens, r.OutputTokens
		} else {
			pd.EmbeddingCalls, pd.EmbeddingItems, pd.EmbeddingEstTokens = r.Calls, r.Items, r.InputTokens
		}
	}
	for _, d := range w.days() {
		ps.Series = append(ps.Series, *byDay[d])
	}
	return ps, nil
}

// splitModel splits an extraction run's model ("provider/model").
func splitModel(s string) (string, string) {
	if i := strings.Index(s, "/"); i > 0 {
		return s[:i], s[i+1:]
	}
	return "", s
}

func round2(f float64) float64 { return float64(int64(f*100+0.5)) / 100 }
func round3(f float64) float64 { return float64(int64(f*1000+0.5)) / 1000 }

// NoteAgentUse records that an agent read or changed memories over MCP:
// recent injections of them to that agent become hits (store.HitWindow).
// Failures are logged, never returned.
func (s *StatsService) NoteAgentUse(ctx context.Context, p *domain.Principal, memoryIDs ...string) {
	if s == nil || !p.IsAgent() || len(memoryIDs) == 0 {
		return
	}
	if _, err := s.st.MarkInjectionHits(ctx, p.AgentID, memoryIDs, domain.Now()); err != nil {
		s.log.Warn("stats: mark injection hits", "err", err)
	}
}
