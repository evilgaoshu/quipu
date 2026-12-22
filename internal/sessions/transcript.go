package sessions

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/inject"
	"github.com/evilgaoshu/quipu/internal/store"
	"github.com/evilgaoshu/quipu/internal/textseg"
	"github.com/evilgaoshu/quipu/internal/tokens"
)

const (
	transcriptContextRadius      = 1
	transcriptContextMaxTokens   = 300
	transcriptMatchEntryMaxToken = 1400
	transcriptBatchSize          = 10000
)

// TranscriptSearchInput specifies a keyword search within one session's raw
// transcript chunks.
type TranscriptSearchInput struct {
	SessionID string
	Query     string
	Page      int // 1-based; 0 defaults to 1
}

// TranscriptEntry is one raw (redacted) event within a matched context hunk.
type TranscriptEntry struct {
	Seq       int64     `json:"seq"`
	Role      string    `json:"role"`
	Content   string    `json:"content"`
	Matched   bool      `json:"matched,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// TranscriptMatch groups one or more matched events with their surrounding
// context events.
type TranscriptMatch struct {
	MatchSeq int64             `json:"match_seq"`
	Entries  []TranscriptEntry `json:"entries"`
}

// TranscriptSearchResult is one page of raw transcript search matches (~2000
// tokens per page).
type TranscriptSearchResult struct {
	SessionID      string            `json:"session_id"`
	Query          string            `json:"query"`
	Page           int               `json:"page"`
	TotalPages     int               `json:"total_pages"`
	HasMore        bool              `json:"has_more"`
	NextPage       int               `json:"next_page,omitempty"`
	TotalMatches   int               `json:"total_matches"`
	Expired        bool              `json:"expired"`
	ExpiredMessage string            `json:"expired_message,omitempty"`
	Matches        []TranscriptMatch `json:"matches"`
	Notice         string            `json:"notice,omitempty"`
}

// SearchTranscript searches raw redacted transcript events of a single session
// and returns matched excerpts with surrounding context, paginated at ~2000
// tokens per page.
//
// Only the session's owner (ActorUser) and producing agent (ActorAgent) may
// read raw transcripts. Agents that only hold the sessions permission are
// rejected with the identical domain.ErrNotFound error as non-existent
// sessions.
func (s *Service) SearchTranscript(ctx context.Context, p *domain.Principal, in TranscriptSearchInput) (*TranscriptSearchResult, error) {
	if err := requirePrincipal(p); err != nil {
		return nil, err
	}
	query := strings.TrimSpace(in.Query)
	if query == "" {
		return nil, domain.InvalidFieldf("query", "query is required")
	}
	if utf8.RuneCountInString(query) > MaxQueryRunes {
		return nil, domain.InvalidFieldf("query", "query must be at most %d characters", MaxQueryRunes)
	}
	page := in.Page
	if page < 0 {
		return nil, domain.InvalidFieldf("page", "page must be >= 1")
	}
	if page == 0 {
		page = 1
	}

	sessionID := strings.TrimSpace(in.SessionID)
	if sessionID == "" {
		return nil, sessionNotFoundErr()
	}

	userDisabled, agentDisabled, err := s.callerStatus(ctx, p)
	if err != nil {
		return nil, err
	}
	if userDisabled || agentDisabled {
		return nil, sessionNotFoundErr()
	}

	owners, err := s.st.SessionOwners(ctx, []string{sessionID})
	if err != nil {
		return nil, err
	}
	own, ok := owners[sessionID]
	if !ok || !authz.CanReadSessionOwner(p, own.AgentID, own.OwnerUserID) {
		return nil, sessionNotFoundErr()
	}

	sess, err := s.st.GetHarnessSession(ctx, sessionID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, sessionNotFoundErr()
		}
		return nil, err
	}

	rawEvents, err := s.loadAllSessionEvents(ctx, sessionID)
	if err != nil {
		return nil, err
	}

	now := s.currentTime()
	var cutoff time.Time
	if s.cfg.RetainDays > 0 {
		cutoff = now.AddDate(0, 0, -s.cfg.RetainDays)
	}
	liveEvents := make([]store.SessionEvent, 0, len(rawEvents))
	for _, ev := range rawEvents {
		if s.cfg.Retain == config.RetainNone && ev.Seq <= sess.ExtractedSeq {
			continue
		}
		if !cutoff.IsZero() && !ev.CreatedAt.IsZero() && ev.CreatedAt.Before(cutoff) {
			continue
		}
		liveEvents = append(liveEvents, ev)
	}

	res := &TranscriptSearchResult{
		SessionID: sessionID,
		Query:     query,
		Page:      page,
		Matches:   []TranscriptMatch{},
	}
	if p.IsAgent() {
		res.Notice = ReferenceNotice
	}

	allExpired := len(liveEvents) == 0 && (len(rawEvents) > 0 ||
		sess.ExtractedSeq > 0 ||
		sess.LastEventOffset > 0 ||
		s.cfg.Retain == config.RetainNone ||
		(!cutoff.IsZero() && !sess.LastSeenAt.IsZero() && sess.LastSeenAt.Before(cutoff)))
	partialExpired := len(liveEvents) > 0 && (len(liveEvents) < len(rawEvents) || liveEvents[0].Seq > 1)

	if allExpired {
		res.Expired = true
		res.ExpiredMessage = "Raw transcript for this session has expired or been removed under the retention policy."
		return res, nil
	}
	if partialExpired {
		res.Expired = true
		res.ExpiredMessage = "Earlier raw transcript chunks for this session have expired or been removed; searching remaining chunks only."
	}
	if len(liveEvents) == 0 {
		return res, nil
	}

	matchedIdxs := matchTranscriptEvents(liveEvents, query)
	res.TotalMatches = len(matchedIdxs)
	if len(matchedIdxs) == 0 {
		return res, nil
	}

	hunks := buildTranscriptHunks(liveEvents, matchedIdxs, query, p.IsAgent())
	pages := paginateTranscriptHunks(hunks, TranscriptPageTokenBudget)
	res.TotalPages = len(pages)
	if page <= len(pages) {
		res.Matches = pages[page-1]
		if page < len(pages) {
			res.HasMore = true
			res.NextPage = page + 1
		}
	}
	return res, nil
}

func (s *Service) loadAllSessionEvents(ctx context.Context, sessionID string) ([]store.SessionEvent, error) {
	var all []store.SessionEvent
	var afterSeq int64
	for {
		batch, err := s.st.ListSessionEvents(ctx, sessionID, afterSeq, transcriptBatchSize)
		if err != nil {
			return nil, err
		}
		if len(batch) == 0 {
			break
		}
		all = append(all, batch...)
		if len(batch) < transcriptBatchSize {
			break
		}
		afterSeq = batch[len(batch)-1].Seq
	}
	return all, nil
}

func matchTranscriptEvents(events []store.SessionEvent, query string) []int {
	rawLower := strings.ToLower(strings.TrimSpace(query))
	terms := textseg.QueryTerms(query)
	lowerTerms := make([]string, len(terms))
	for i, t := range terms {
		lowerTerms[i] = strings.ToLower(t)
	}

	var exactIdxs, anyIdxs []int
	for i, ev := range events {
		lc := strings.ToLower(ev.Content)
		if rawLower != "" && strings.Contains(lc, rawLower) {
			exactIdxs = append(exactIdxs, i)
			continue
		}
		if len(lowerTerms) == 0 {
			continue
		}
		tokSet := map[string]bool{}
		for _, tok := range textseg.IndexTokens(ev.Content) {
			tokSet[tok] = true
		}
		matched := 0
		for _, lt := range lowerTerms {
			if tokSet[lt] || strings.Contains(lc, lt) {
				matched++
			}
		}
		if matched == len(lowerTerms) {
			exactIdxs = append(exactIdxs, i)
		} else if matched > 0 {
			anyIdxs = append(anyIdxs, i)
		}
	}
	if len(exactIdxs) > 0 {
		return exactIdxs
	}
	return anyIdxs
}

func buildTranscriptHunks(events []store.SessionEvent, matchedIdxs []int, query string, agentFacing bool) []TranscriptMatch {
	matchedSet := make(map[int]bool, len(matchedIdxs))
	for _, idx := range matchedIdxs {
		matchedSet[idx] = true
	}

	type span struct {
		start    int
		end      int
		matchSeq int64
	}
	var spans []span
	for _, idx := range matchedIdxs {
		lo := max(0, idx-transcriptContextRadius)
		hi := min(len(events)-1, idx+transcriptContextRadius)
		if len(spans) > 0 && lo <= spans[len(spans)-1].end {
			if hi > spans[len(spans)-1].end {
				spans[len(spans)-1].end = hi
			}
			continue
		}
		spans = append(spans, span{start: lo, end: hi, matchSeq: events[idx].Seq})
	}

	needles := transcriptNeedles(query)
	out := make([]TranscriptMatch, 0, len(spans))
	for _, sp := range spans {
		entries := make([]TranscriptEntry, 0, sp.end-sp.start+1)
		for i := sp.start; i <= sp.end; i++ {
			ev := events[i]
			isMatch := matchedSet[i]
			content := ev.Content
			if isMatch {
				content = excerptAroundMatch(content, needles, transcriptMatchEntryMaxToken)
			} else {
				content = truncateToTokens(content, transcriptContextMaxTokens)
			}
			if agentFacing {
				content = inject.EscapeContent(content)
			}
			entries = append(entries, TranscriptEntry{
				Seq:       ev.Seq,
				Role:      ev.Role,
				Content:   content,
				Matched:   isMatch,
				CreatedAt: ev.CreatedAt,
			})
		}
		out = append(out, splitOversizedMatch(sp.matchSeq, entries, TranscriptPageTokenBudget)...)
	}
	return out
}

// splitOversizedMatch splits a dense merged match hunk into chunks that each
// fit within pageBudget tokens so pagination stays bounded even when many
// consecutive events match.
func splitOversizedMatch(defaultMatchSeq int64, entries []TranscriptEntry, pageBudget int) []TranscriptMatch {
	if len(entries) == 0 {
		return nil
	}
	full := TranscriptMatch{MatchSeq: defaultMatchSeq, Entries: entries}
	if pageBudget <= 0 || estimateMatchTokens(full) <= pageBudget {
		return []TranscriptMatch{full}
	}
	var out []TranscriptMatch
	var cur []TranscriptEntry
	curTokens := 10
	flush := func() {
		if len(cur) == 0 {
			return
		}
		matchSeq := cur[0].Seq
		for _, e := range cur {
			if e.Matched {
				matchSeq = e.Seq
				break
			}
		}
		out = append(out, TranscriptMatch{MatchSeq: matchSeq, Entries: cur})
		cur = nil
		curTokens = 10
	}
	for _, e := range entries {
		et := tokens.Estimate(e.Role) + tokens.Estimate(e.Content) + 8
		if len(cur) > 0 && curTokens+et > pageBudget {
			flush()
		}
		cur = append(cur, e)
		curTokens += et
	}
	flush()
	return out
}

func transcriptNeedles(query string) []string {
	var out []string
	if raw := strings.ToLower(strings.TrimSpace(query)); raw != "" {
		out = append(out, raw)
	}
	for _, t := range textseg.QueryTerms(query) {
		lt := strings.ToLower(t)
		if lt != "" {
			out = append(out, lt)
		}
	}
	return out
}

// excerptAroundMatch extracts a window of content centered on the first match
// when content exceeds maxTokens.
func excerptAroundMatch(content string, needles []string, maxTokens int) string {
	if maxTokens <= 0 || tokens.Estimate(content) <= maxTokens {
		return content
	}
	lc := strings.ToLower(content)
	bytePos := -1
	for _, n := range needles {
		if idx := strings.Index(lc, n); idx >= 0 {
			bytePos = idx
			break
		}
	}
	rs := []rune(content)
	center := 0
	if bytePos > 0 && bytePos <= len(lc) {
		center = utf8.RuneCountInString(lc[:bytePos])
		if center >= len(rs) {
			center = len(rs) - 1
		}
	}

	// Binary search window half-width in runes around center.
	lo, hi := 1, len(rs)
	best := ""
	for lo <= hi {
		half := (lo + hi) / 2
		start := max(0, center-half)
		end := min(len(rs), center+half)
		var b strings.Builder
		if start > 0 {
			b.WriteString("...")
		}
		b.WriteString(strings.TrimSpace(string(rs[start:end])))
		if end < len(rs) {
			b.WriteString("...")
		}
		cand := b.String()
		if tokens.Estimate(cand) <= maxTokens {
			best = cand
			lo = half + 1
		} else {
			hi = half - 1
		}
	}
	if best == "" {
		return truncateToTokens(content, maxTokens)
	}
	return best
}

func paginateTranscriptHunks(hunks []TranscriptMatch, pageBudget int) [][]TranscriptMatch {
	if len(hunks) == 0 {
		return nil
	}
	if pageBudget <= 0 {
		return [][]TranscriptMatch{hunks}
	}
	var pages [][]TranscriptMatch
	var cur []TranscriptMatch
	curTokens := 0
	for _, h := range hunks {
		hTokens := estimateMatchTokens(h)
		if len(cur) > 0 && curTokens+hTokens > pageBudget {
			pages = append(pages, cur)
			cur = nil
			curTokens = 0
		}
		cur = append(cur, h)
		curTokens += hTokens
	}
	if len(cur) > 0 {
		pages = append(pages, cur)
	}
	return pages
}

func estimateMatchTokens(m TranscriptMatch) int {
	total := 10
	for _, e := range m.Entries {
		total += tokens.Estimate(e.Role) + tokens.Estimate(e.Content) + 8
	}
	return total
}
