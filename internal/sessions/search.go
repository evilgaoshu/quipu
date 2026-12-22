package sessions

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/inject"
	"github.com/evilgaoshu/quipu/internal/store"
	"github.com/evilgaoshu/quipu/internal/textseg"
	"github.com/evilgaoshu/quipu/internal/tokens"
)

const (
	searchRRFK          = 60.0
	searchPartialWeight = 0.7
)

// SearchInput specifies a multi-query FTS5 search over session summaries.
type SearchInput struct {
	Queries []string
	Repo    string
	Since   *time.Time
	Until   *time.Time
	Limit   int
}

// SearchHit is one compact session summary match (~120 tokens).
// Keywords are index-only and never included.
type SearchHit struct {
	SessionID string    `json:"session_id"`
	ProjectID string    `json:"project_id,omitempty"`
	Repo      string    `json:"repo,omitempty"`
	Date      time.Time `json:"date"`
	Title     string    `json:"title"`
	Status    string    `json:"status"`
	Outcome   string    `json:"outcome"`
	Snippet   string    `json:"snippet"`
	Score     float64   `json:"score"`
}

// SearchResult is the fused result of Search.
type SearchResult struct {
	Items  []SearchHit `json:"items"`
	Notice string      `json:"notice,omitempty"`
}

// Search runs FTS5 search for each query in in.Queries via
// store.SearchSessionSummaries, fuses the ranked lists server-side with RRF,
// enforces summary authorization, and trims each hit to ~120 tokens.
// It uses SQLite FTS5 exclusively so SQLite and Qdrant deployments behave
// identically.
func (s *Service) Search(ctx context.Context, p *domain.Principal, in SearchInput) (*SearchResult, error) {
	if err := requirePrincipal(p); err != nil {
		return nil, err
	}
	queries, err := normalizeSearchQueries(in.Queries)
	if err != nil {
		return nil, err
	}
	limit := in.Limit
	switch {
	case limit == 0:
		limit = DefaultSearchLimit
	case limit < 0 || limit > MaxSearchLimit:
		return nil, domain.InvalidFieldf("limit", "limit must be between 1 and %d", MaxSearchLimit)
	}
	if in.Since != nil && in.Until != nil && in.Since.After(*in.Until) {
		return nil, domain.Invalidf("since must not be after until")
	}

	res := &SearchResult{Items: []SearchHit{}}
	if p.IsAgent() {
		res.Notice = ReferenceNotice
	}

	userDisabled, agentDisabled, err := s.callerStatus(ctx, p)
	if err != nil {
		return nil, err
	}
	if userDisabled || agentDisabled {
		return res, nil
	}

	candidateLimit := max(limit*4, 20)
	baseFilter := store.SessionSummarySearchFilter{
		Repo:  strings.TrimSpace(in.Repo),
		Since: in.Since,
		Until: in.Until,
		Limit: candidateLimit,
	}

	var projectPerms map[string]domain.Perm
	switch p.Type {
	case domain.ActorUser:
		baseFilter.UserID = p.UserID
		baseFilter.AllUserSummaries = true
		baseFilter.IncludeUnconfirmed = true
	case domain.ActorAgent:
		baseFilter.UserID = p.UserID
		baseFilter.OwnAgentID = p.AgentID
		baseFilter.IncludeUnconfirmed = false
		accessible, err := s.az.Accessible(ctx, p, domain.PermRead|domain.PermSessions)
		if err != nil {
			return nil, err
		}
		projectPerms = make(map[string]domain.Perm, len(accessible))
		for _, pa := range accessible {
			baseFilter.ProjectIDs = append(baseFilter.ProjectIDs, pa.Project.ID)
			projectPerms[pa.Project.ID] = pa.Perms
		}
	case domain.ActorSystem:
		if p.UserID == "" {
			return res, nil
		}
		baseFilter.UserID = p.UserID
		baseFilter.AllUserSummaries = true
		baseFilter.IncludeUnconfirmed = true
	default:
		return res, nil
	}

	type fusedEntry struct {
		sessionID      string
		score          float64
		matchedQueries int
	}
	fused := map[string]*fusedEntry{}
	for _, q := range queries {
		hits, err := s.searchOneQuery(ctx, q, baseFilter, candidateLimit)
		if err != nil {
			return nil, err
		}
		for i, h := range hits {
			rank := float64(i + 1)
			weight := 1.0
			if h.partial {
				weight = searchPartialWeight
			}
			entry := fused[h.sessionID]
			if entry == nil {
				entry = &fusedEntry{sessionID: h.sessionID}
				fused[h.sessionID] = entry
			}
			entry.score += weight / (searchRRFK + rank)
			entry.matchedQueries++
		}
	}
	if len(fused) == 0 {
		return res, nil
	}

	ids := make([]string, 0, len(fused))
	for id := range fused {
		ids = append(ids, id)
	}
	records, err := s.st.GetSessionSummaryRecords(ctx, ids)
	if err != nil {
		return nil, err
	}

	type rankedRecord struct {
		entry *fusedEntry
		rec   *store.SessionSummaryRecord
		date  time.Time
	}
	ranked := make([]rankedRecord, 0, len(records))
	for id, entry := range fused {
		rec := records[id]
		if rec == nil || rec.Summary == nil {
			continue
		}
		ok, err := s.canReadSummaryRecord(ctx, p, rec, userDisabled, agentDisabled, projectPerms)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		date := rec.StartedAt
		if date.IsZero() {
			date = rec.Summary.CreatedAt
		}
		ranked = append(ranked, rankedRecord{entry: entry, rec: rec, date: date})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].entry.score != ranked[j].entry.score {
			return ranked[i].entry.score > ranked[j].entry.score
		}
		if ranked[i].entry.matchedQueries != ranked[j].entry.matchedQueries {
			return ranked[i].entry.matchedQueries > ranked[j].entry.matchedQueries
		}
		if !ranked[i].date.Equal(ranked[j].date) {
			return ranked[i].date.After(ranked[j].date)
		}
		return ranked[i].entry.sessionID < ranked[j].entry.sessionID
	})
	if len(ranked) > limit {
		ranked = ranked[:limit]
	}

	agentFacing := p.IsAgent()
	for _, r := range ranked {
		sum := r.rec.Summary
		hit := SearchHit{
			SessionID: sum.SessionID,
			ProjectID: sum.ProjectID,
			Repo:      r.rec.Repo,
			Date:      r.date,
			Title:     oneLine(sum.Title),
			Status:    sum.Status,
			Outcome:   oneLine(sum.Body.Outcome),
			Snippet:   extractSummarySnippet(sum, queries),
			Score:     r.entry.score,
		}
		fitSearchHitBudget(&hit, MaxSearchHitTokens)
		if agentFacing {
			hit.Repo = inject.EscapeContent(hit.Repo)
			hit.Title = inject.EscapeContent(hit.Title)
			hit.Outcome = inject.EscapeContent(hit.Outcome)
			hit.Snippet = inject.EscapeContent(hit.Snippet)
		}
		res.Items = append(res.Items, hit)
	}
	return res, nil
}

type ftsQueryHit struct {
	sessionID string
	partial   bool
}

func (s *Service) searchOneQuery(ctx context.Context, query string, base store.SessionSummarySearchFilter, candidateLimit int) ([]ftsQueryHit, error) {
	exactFilter := base
	exactFilter.Any = false
	exactFilter.Limit = candidateLimit
	exact, err := s.st.SearchSessionSummaries(ctx, query, exactFilter)
	if err != nil {
		if errors.Is(err, domain.ErrInvalid) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]ftsQueryHit, 0, len(exact))
	seen := make(map[string]bool, len(exact))
	for _, h := range exact {
		if seen[h.SessionID] {
			continue
		}
		seen[h.SessionID] = true
		out = append(out, ftsQueryHit{sessionID: h.SessionID, partial: false})
	}
	if len(out) >= candidateLimit {
		return out, nil
	}
	anyFilter := base
	anyFilter.Any = true
	anyFilter.Limit = candidateLimit
	partial, err := s.st.SearchSessionSummaries(ctx, query, anyFilter)
	if err != nil {
		if errors.Is(err, domain.ErrInvalid) {
			return out, nil
		}
		return nil, err
	}
	for _, h := range partial {
		if seen[h.SessionID] {
			continue
		}
		seen[h.SessionID] = true
		out = append(out, ftsQueryHit{sessionID: h.SessionID, partial: true})
		if len(out) >= candidateLimit {
			break
		}
	}
	return out, nil
}

func normalizeSearchQueries(raw []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, q := range raw {
		q = strings.TrimSpace(q)
		if q == "" {
			continue
		}
		if utf8.RuneCountInString(q) > MaxQueryRunes {
			return nil, domain.InvalidFieldf("queries", "each query must be at most %d characters", MaxQueryRunes)
		}
		key := strings.ToLower(q)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, q)
	}
	if len(out) == 0 {
		return nil, domain.InvalidFieldf("queries", "at least one non-empty query is required")
	}
	if len(out) > MaxSearchQueries {
		return nil, domain.InvalidFieldf("queries", "at most %d queries are allowed", MaxSearchQueries)
	}
	return out, nil
}

// extractSummarySnippet picks the best matching non-keyword text span from sum.
// Body.Keywords is intentionally excluded because keywords are index-only and
// must never be returned to agents.
func extractSummarySnippet(sum *store.SessionSummary, queries []string) string {
	var candidates []string
	add := func(label, text string) {
		text = oneLine(text)
		if text == "" {
			return
		}
		if label != "" {
			candidates = append(candidates, label+": "+text)
		} else {
			candidates = append(candidates, text)
		}
	}
	add("goal", sum.Body.Goal)
	for _, d := range sum.Body.Decisions {
		txt := oneLine(d.Decision)
		if r := oneLine(d.Reason); r != "" {
			txt += " — " + r
		}
		add("decision", txt)
	}
	for _, p := range sum.Body.Pitfalls {
		var parts []string
		if v := oneLine(p.Symptom); v != "" {
			parts = append(parts, v)
		}
		if v := oneLine(p.Cause); v != "" {
			parts = append(parts, v)
		}
		if v := oneLine(p.Fix); v != "" {
			parts = append(parts, "fix: "+v)
		}
		if len(parts) > 0 {
			add("pitfall", strings.Join(parts, "; "))
		}
	}
	for _, item := range sum.Body.OpenItems {
		add("open", item)
	}
	if len(sum.Body.Files) > 0 {
		add("files", strings.Join(sum.Body.Files, ", "))
	}
	add("", sum.Body.Outcome)
	add("", sum.Title)

	if len(candidates) == 0 {
		return ""
	}

	var terms []string
	seenTerm := map[string]bool{}
	var phrases []string
	for _, q := range queries {
		lq := strings.ToLower(strings.TrimSpace(q))
		if lq != "" {
			phrases = append(phrases, lq)
		}
		for _, t := range textseg.QueryTerms(q) {
			lt := strings.ToLower(t)
			if !seenTerm[lt] {
				seenTerm[lt] = true
				terms = append(terms, lt)
			}
		}
	}

	bestIdx, bestScore := 0, -1
	for i, cand := range candidates {
		lc := strings.ToLower(cand)
		tokSet := map[string]bool{}
		for _, tok := range textseg.IndexTokens(cand) {
			tokSet[tok] = true
		}
		score := 0
		for _, ph := range phrases {
			if strings.Contains(lc, ph) {
				score += 5
			}
		}
		for _, t := range terms {
			if tokSet[t] || strings.Contains(lc, t) {
				score += 2
			}
		}
		if score > bestScore {
			bestScore = score
			bestIdx = i
		}
	}
	return candidates[bestIdx]
}

// fitSearchHitBudget keeps one SearchHit within maxTokens (~120 tokens) across
// metadata, title, one-line outcome, and matched snippet.
func fitSearchHitBudget(hit *SearchHit, maxTokens int) {
	if maxTokens <= 0 {
		return
	}
	metaTokens := tokens.Estimate(hit.SessionID) + tokens.Estimate(hit.Status) + tokens.Estimate(hit.Repo) + 8
	avail := maxTokens - metaTokens
	if avail < 30 {
		avail = 30
	}
	titleCap := min(32, avail/3)
	hit.Title = truncateToTokens(hit.Title, titleCap)
	rem := avail - tokens.Estimate(hit.Title)
	outcomeCap := min(40, rem/2)
	hit.Outcome = truncateToTokens(hit.Outcome, outcomeCap)
	rem -= tokens.Estimate(hit.Outcome)
	if rem < 12 {
		rem = 12
	}
	hit.Snippet = truncateToTokens(hit.Snippet, rem)
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateToTokens(s string, maxTokens int) string {
	if maxTokens <= 0 || s == "" {
		return ""
	}
	if tokens.Estimate(s) <= maxTokens {
		return s
	}
	rs := []rune(s)
	lo, hi := 0, len(rs)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		cand := strings.TrimSpace(string(rs[:mid])) + "..."
		if tokens.Estimate(cand) <= maxTokens {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	if lo <= 0 {
		return ""
	}
	return strings.TrimSpace(string(rs[:lo])) + "..."
}
