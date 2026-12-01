package search

import (
	"context"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/index"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
	"github.com/evilgaoshu/quipu/internal/textseg"
)

// hybridIndex is satisfied by index.Index backends that also implement
// index.HybridSearcher (e.g. Qdrant sparse vectors via points/query/batch).
type hybridIndex interface {
	HasSparse(ctx context.Context, spaceID int64) bool
	SearchHybrid(ctx context.Context, spaceID int64, vec []float32, query string, f index.Filter, k int) (dense []index.Hit, sparse []index.Hit, usedSparse bool, err error)
}

// keywordHit is a normalized keyword candidate from either SQLite FTS5 or an
// index backend's sparse leg. bm25 is >= 0 (higher is better).
type keywordHit struct {
	id      string
	bm25    float64
	partial bool
}

// Modes of a search result.
const (
	ModeHybrid  = "hybrid"
	ModeKeyword = "keyword"
)

// MaxQueryLength bounds queries, in characters.
const MaxQueryLength = 2000

// Request is a search request.
type Request struct {
	Query string `json:"query"`
	// ProjectIDs restricts the search; empty means every readable project.
	ProjectIDs []string            `json:"project_ids,omitempty"`
	Kinds      []domain.MemoryKind `json:"kinds,omitempty"`
	// Modes and Trusts filter results (empty: any).
	Modes  []domain.MemoryMode `json:"modes,omitempty"`
	Trusts []domain.Trust      `json:"trusts,omitempty"`
	// Statuses to search (default active). Only active memories are in the
	// vector index, so other statuses are found by keywords only. Agents
	// can never search deleted memories.
	Statuses []domain.MemoryStatus `json:"statuses,omitempty"`
	Limit    int                   `json:"limit,omitempty"` // default 10
	// NoTouch skips updating use_count / last_used_at.
	NoTouch bool `json:"-"`
}

// Signals explain why a memory was returned (for explainable injection).
// Ranks are 1-based; 0 means the leg did not return the memory.
type Signals struct {
	FTSRank int `json:"fts_rank,omitempty"`
	// FTSPartial marks keyword-mode hits that match only some query terms
	// (OR fallback when no embedding provider is available).
	FTSPartial  bool    `json:"fts_partial,omitempty"`
	VectorRank  int     `json:"vector_rank,omitempty"`
	VectorScore float32 `json:"vector_score,omitempty"`
	// Superseded: the memory has been replaced (Memory.SupersededBy) and
	// its score was multiplied by SupersededPenalty.
	Superseded bool `json:"superseded,omitempty"`
}

// SupersededPenalty multiplies the score of superseded memories.
const SupersededPenalty = 0.5

// Item is a search hit.
type Item struct {
	Memory  *domain.Memory `json:"memory"`
	Score   float64        `json:"score"`
	Signals Signals        `json:"signals"`
}

// Result is the search response.
type Result struct {
	// Mode is hybrid when the vector leg ran, keyword otherwise.
	Mode  string `json:"mode"`
	Items []Item `json:"items"`
	// Notice explains a degraded mode (e.g. the embedding call failed).
	Notice string `json:"notice,omitempty"`
}

// Search runs a hybrid search for the principal. Results are re-checked
// against SQLite: only active memories in projects the principal can
// currently read are returned.
func (e *Engine) Search(ctx context.Context, p *domain.Principal, req Request) (*Result, error) {
	if p == nil || p.Type == "" {
		return nil, domain.Unauthenticatedf("authentication required")
	}
	query := strings.TrimSpace(req.Query)
	if query == "" {
		return nil, domain.Invalidf("query is required")
	}
	if utf8.RuneCountInString(query) > MaxQueryLength {
		return nil, domain.Invalidf("query must be at most %d characters", MaxQueryLength)
	}
	limit := req.Limit
	switch {
	case limit == 0:
		limit = 10
	case limit < 0 || limit > e.opts.MaxLimit:
		return nil, domain.Invalidf("limit must be between 1 and %d", e.opts.MaxLimit)
	}
	for _, k := range req.Kinds {
		if !k.Valid() {
			return nil, domain.InvalidFieldf("kinds", "kind %q: want fact|preference|decision|procedure|note", k)
		}
	}
	for _, m := range req.Modes {
		if !m.Valid() {
			return nil, domain.InvalidFieldf("modes", "mode %q: want pinned|auto|manual", m)
		}
	}
	for _, t := range req.Trusts {
		if !t.Valid() {
			return nil, domain.InvalidFieldf("trusts", "trust %q: want human|agent", t)
		}
	}
	statuses := []domain.MemoryStatus{domain.StatusActive}
	if len(req.Statuses) > 0 {
		statuses = nil
		for _, st := range req.Statuses {
			if !st.Valid() {
				return nil, domain.InvalidFieldf("statuses", "status %q: want active|pending|archived|deleted", st)
			}
			if st == domain.StatusDeleted && p.IsAgent() {
				continue
			}
			statuses = append(statuses, st)
		}
		if len(statuses) == 0 {
			return &Result{Mode: ModeKeyword, Items: []Item{}}, nil
		}
	}
	projects, err := e.readableProjects(ctx, p, req.ProjectIDs)
	if err != nil {
		return nil, err
	}
	res := &Result{Mode: ModeKeyword, Items: []Item{}}
	if len(projects) == 0 {
		return res, nil
	}

	var (
		kwHits           []keywordHit
		vecHits          []index.Hit
		vecErr           error
		vecRan           bool
		_, serving       = e.bindings()
		candidates       = e.opts.Candidates
		vectorCandidates = candidates
		legacyAND        = e.opts.FTSMode == FTSModeAND
		activeOnly       = len(statuses) == 1 && statuses[0] == domain.StatusActive
	)

	if serving != nil {
		hi, hasHybridIdx := e.idx.(hybridIndex)
		if hasHybridIdx && !legacyAND && activeOnly && hi.HasSparse(ctx, serving.space.ID) {
			vec, err := e.queryVector(ctx, serving, query)
			if err != nil {
				vecErr = err
			} else {
				var sparseHits []index.Hit
				var usedSparse bool
				vecHits, sparseHits, usedSparse, vecErr = hi.SearchHybrid(ctx, serving.space.ID, vec, query, vectorFilter(projects, req), vectorCandidates)
				if vecErr == nil {
					vecRan = true
					if usedSparse {
						kwHits = sparseToKeywordHits(sparseHits)
					} else {
						// Legacy dense-only collection: fall back to SQLite FTS5 OR+BM25.
						ftsHits, ftsErr := e.st.KeywordSearch(ctx, query, store.KeywordFilter{
							ProjectIDs: projects, Statuses: statuses, Limit: candidates, Any: true,
						})
						if err := checkFTSErr(ftsErr); err != nil {
							return nil, err
						}
						kwHits = ftsToKeywordHits(ftsHits, false)
					}
				}
			}
		} else {
			var (
				wg      sync.WaitGroup
				ftsHits []store.KeywordHit
				ftsErr  error
			)
			wg.Add(2)
			go func() {
				defer wg.Done()
				ftsHits, ftsErr = e.st.KeywordSearch(ctx, query, store.KeywordFilter{
					ProjectIDs: projects, Statuses: statuses, Limit: candidates, Any: !legacyAND,
				})
			}()
			go func() {
				defer wg.Done()
				vec, err := e.queryVector(ctx, serving, query)
				if err != nil {
					vecErr = err
					return
				}
				vecHits, vecErr = e.idx.Search(ctx, serving.space.ID, vec, vectorFilter(projects, req), vectorCandidates)
				vecRan = vecErr == nil
			}()
			wg.Wait()
			if err := checkFTSErr(ftsErr); err != nil {
				return nil, err
			}
			if ftsErr == nil {
				kwHits = ftsToKeywordHits(ftsHits, false)
			}
		}
	}

	if vecErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		e.log.Warn("vector search unavailable, using keyword results", "err", vecErr)
		res.Notice = "semantic search unavailable for this query; keyword results only"
	}
	if vecRan {
		res.Mode = ModeHybrid
	} else {
		// Keyword-only mode (no embedder, or degraded from vector error):
		// exact AND hits first (FTSPartial=false), then OR+BM25 fallback
		// (FTSPartial=true) when AND returns fewer than limit hits.
		var err error
		kwHits, err = e.keywordSearchOnly(ctx, query, projects, statuses, candidates, limit)
		if err != nil {
			return nil, err
		}
	}

	ids := collectCandidateIDs(vecHits, kwHits)
	if len(ids) == 0 {
		return res, nil
	}
	// Re-check against SQLite: status, project and permissions may have
	// changed since the index was written.
	mems, err := e.st.ListMemories(ctx, store.MemoryFilter{
		IDs: ids, ProjectIDs: projects, Statuses: statuses,
		Kinds: req.Kinds, Modes: req.Modes, Limit: len(ids),
	})
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*domain.Memory, len(mems))
	for _, m := range mems {
		if len(req.Trusts) > 0 && !trustIn(m.Trust, req.Trusts) {
			continue
		}
		byID[m.ID] = m
	}
	if len(byID) == 0 {
		return res, nil
	}

	var fused []fusedHit
	switch {
	case !vecRan:
		fused = e.fuseKeywordOnly(kwHits, byID)
	case legacyAND:
		fused = e.fuseLegacy(kwHits, vecHits, byID)
	default:
		fused = e.fuseHybrid(query, kwHits, vecHits, byID)
	}

	var used []string
	var items []Item
	for _, f := range fused {
		m, ok := byID[f.id]
		if !ok {
			continue
		}
		it := Item{Memory: m, Score: f.score, Signals: f.signals}
		if len(m.SupersededBy) > 0 {
			// Replaced by another memory (relation supersedes): still
			// findable, but ranked below current knowledge.
			it.Score *= SupersededPenalty
			it.Signals.Superseded = true
		}
		items = append(items, it)
	}
	sort.SliceStable(items, func(a, b int) bool {
		if items[a].Score != items[b].Score {
			return items[a].Score > items[b].Score
		}
		ra, rb := rankOr(items[a].Signals.VectorRank), rankOr(items[b].Signals.VectorRank)
		if ra != rb {
			return ra < rb
		}
		return rankOr(items[a].Signals.FTSRank) < rankOr(items[b].Signals.FTSRank)
	})
	for _, it := range items {
		res.Items = append(res.Items, it)
		used = append(used, it.Memory.ID)
		if len(res.Items) == limit {
			break
		}
	}
	if !req.NoTouch && len(used) > 0 {
		if err := e.st.MarkMemoriesUsed(ctx, used, domain.Now()); err != nil {
			e.log.Warn("search: update use_count", "err", err)
		}
	}
	if len(res.Items) > 0 {
		outMems := make([]*domain.Memory, len(res.Items))
		for i := range res.Items {
			outMems[i] = res.Items[i].Memory
		}
		e.mu.RLock()
		dec := e.decorate
		e.mu.RUnlock()
		var derr error
		if dec != nil {
			derr = dec(ctx, p, outMems...)
		} else {
			derr = service.DecorateMemories(ctx, e.st, e.az, "", 0, domain.Now(), p, outMems...)
		}
		if derr != nil {
			return nil, derr
		}
	}
	return res, nil
}

// vectorFilter narrows the vector leg like the SQLite re-check below will,
// so that its candidates are not spent on memories dropped anyway.
func vectorFilter(projects []string, req Request) index.Filter {
	f := index.Filter{ProjectIDs: projects}
	for _, k := range req.Kinds {
		f.Kinds = append(f.Kinds, string(k))
	}
	for _, m := range req.Modes {
		f.Modes = append(f.Modes, string(m))
	}
	for _, t := range req.Trusts {
		f.Trusts = append(f.Trusts, string(t))
	}
	return f
}

// readableProjects returns the ids of the projects to search: requested
// ones (each must be readable) or all readable ones.
func (e *Engine) readableProjects(ctx context.Context, p *domain.Principal, requested []string) ([]string, error) {
	readable, err := e.az.Accessible(ctx, p, domain.PermRead)
	if err != nil {
		return nil, err
	}
	allowed := make(map[string]bool, len(readable))
	var all []string
	for _, pa := range readable {
		allowed[pa.Project.ID] = true
		all = append(all, pa.Project.ID)
	}
	if len(requested) == 0 {
		return all, nil
	}
	var out []string
	seen := map[string]bool{}
	for _, id := range requested {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		if !allowed[id] {
			return nil, domain.NotFoundf("project %s not found", id)
		}
		seen[id] = true
		out = append(out, id)
	}
	return out, nil
}

func checkFTSErr(err error) error {
	if err == nil {
		return nil
	}
	var de *domain.Error
	if errors.As(err, &de) {
		// An unparseable FTS query only disables the keyword leg.
		return nil
	}
	return err
}

func ftsToKeywordHits(hits []store.KeywordHit, partial bool) []keywordHit {
	if len(hits) == 0 {
		return nil
	}
	out := make([]keywordHit, len(hits))
	for i, h := range hits {
		out[i] = keywordHit{id: h.MemoryID, bm25: math.Max(0, -h.Score), partial: partial}
	}
	return out
}

func sparseToKeywordHits(hits []index.Hit) []keywordHit {
	if len(hits) == 0 {
		return nil
	}
	out := make([]keywordHit, len(hits))
	for i, h := range hits {
		out[i] = keywordHit{id: h.MemoryID, bm25: math.Max(0, float64(h.Score))}
	}
	return out
}

func collectCandidateIDs(vec []index.Hit, kw []keywordHit) []string {
	seen := make(map[string]bool, len(vec)+len(kw))
	out := make([]string, 0, len(vec)+len(kw))
	for _, h := range vec {
		if !seen[h.MemoryID] {
			seen[h.MemoryID] = true
			out = append(out, h.MemoryID)
		}
	}
	for _, h := range kw {
		if !seen[h.id] {
			seen[h.id] = true
			out = append(out, h.id)
		}
	}
	return out
}

// keywordSearchOnly runs keyword-only retrieval: exact AND matches first
// (FTSPartial=false), followed by OR+BM25 partial matches (FTSPartial=true)
// when exact matches are fewer than limit.
func (e *Engine) keywordSearchOnly(ctx context.Context, query string, projects []string, statuses []domain.MemoryStatus, candidates, limit int) ([]keywordHit, error) {
	exact, err := e.st.KeywordSearch(ctx, query, store.KeywordFilter{
		ProjectIDs: projects, Statuses: statuses, Limit: candidates, Any: false,
	})
	if err := checkFTSErr(err); err != nil {
		return nil, err
	}
	out := ftsToKeywordHits(exact, false)
	if len(out) >= limit {
		return out, nil
	}
	anyHits, err := e.st.KeywordSearch(ctx, query, store.KeywordFilter{
		ProjectIDs: projects, Statuses: statuses, Limit: candidates, Any: true,
	})
	if err := checkFTSErr(err); err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(out))
	for _, h := range out {
		seen[h.id] = true
	}
	for _, h := range anyHits {
		if seen[h.MemoryID] {
			continue
		}
		seen[h.MemoryID] = true
		out = append(out, keywordHit{id: h.MemoryID, bm25: math.Max(0, -h.Score), partial: true})
	}
	return out, nil
}

func trustIn(t domain.Trust, list []domain.Trust) bool {
	for _, x := range list {
		if x == t {
			return true
		}
	}
	return false
}

func (e *Engine) queryVector(ctx context.Context, b *binding, query string) ([]float32, error) {
	key := b.model().String() + "\x00" + query
	if v, ok := e.cache.get(key); ok {
		return v, nil
	}
	qctx, cancel := context.WithTimeout(ctx, e.opts.QueryTimeout)
	defer cancel()
	vs, err := b.emb.Embed(provider.WithPurpose(qctx, provider.PurposeQuery), []string{query})
	if err != nil {
		return nil, err
	}
	if len(vs) != 1 {
		return nil, errors.New("embedder returned no vector")
	}
	e.cache.put(key, vs[0])
	return vs[0], nil
}

type fusedHit struct {
	id      string
	score   float64
	signals Signals
}

// fuseKeywordOnly scores keyword-only hits in leg order (exact AND hits first,
// then OR+BM25 partial hits).
func (e *Engine) fuseKeywordOnly(kw []keywordHit, byID map[string]*domain.Memory) []fusedHit {
	k := float64(e.opts.RRFK)
	out := make([]fusedHit, 0, len(kw))
	rank := 0
	for _, h := range kw {
		if _, ok := byID[h.id]; !ok {
			continue
		}
		rank++
		out = append(out, fusedHit{
			id:      h.id,
			score:   e.opts.FTSWeight / (k + float64(rank)),
			signals: Signals{FTSRank: rank, FTSPartial: h.partial},
		})
	}
	return out
}

// fuseLegacy merges the legs with unweighted reciprocal rank fusion:
// score = Σ w_leg / (k + rank_leg) (legacy FTSModeAND behavior).
func (e *Engine) fuseLegacy(kw []keywordHit, vec []index.Hit, byID map[string]*domain.Memory) []fusedHit {
	k := float64(e.opts.RRFK)
	byHit := map[string]*fusedHit{}
	var order []string
	get := func(id string) *fusedHit {
		h := byHit[id]
		if h == nil {
			h = &fusedHit{id: id}
			byHit[id] = h
			order = append(order, id)
		}
		return h
	}
	for i, h := range vec {
		if _, ok := byID[h.MemoryID]; !ok {
			continue
		}
		f := get(h.MemoryID)
		f.signals.VectorRank, f.signals.VectorScore = i+1, h.Score
		f.score += e.opts.VectorWeight / (k + float64(i+1))
	}
	for i, h := range kw {
		if _, ok := byID[h.id]; !ok {
			continue
		}
		f := get(h.id)
		f.signals.FTSRank = i + 1
		f.score += e.opts.FTSWeight / (k + float64(i+1))
	}
	return sortFused(byHit, order)
}

// fuseHybrid merges dense vectors and OR+BM25 keyword hits (from either SQLite
// FTS5 or Qdrant sparse vectors) with score-aware reciprocal rank fusion:
//
//   - Vector leg: VectorWeight * (0.2 + 0.8*clamp(cos, 0, 1)) / (k + vecRank)
//     Preserves dense cosine confidence margins so clear semantic winners
//     (e.g. cross-lingual queries) are not dethroned by weak partial keyword
//     hits, while near-miss dense ties remain easy for keywords to resolve.
//   - Keyword leg: FTSWeight * quality / (k + kwRank)
//     where quality = coverage * (bm25 / topBM25). Scale-invariant across
//     SQLite FTS5 BM25 and Qdrant IDF-BM25; rewards exact compound identifier
//     phrases and code tokens while attenuating stray single-word overlaps.
func (e *Engine) fuseHybrid(query string, kw []keywordHit, vec []index.Hit, byID map[string]*domain.Memory) []fusedHit {
	k := float64(e.opts.RRFK)
	byHit := map[string]*fusedHit{}
	var order []string
	get := func(id string) *fusedHit {
		h := byHit[id]
		if h == nil {
			h = &fusedHit{id: id}
			byHit[id] = h
			order = append(order, id)
		}
		return h
	}
	for i, h := range vec {
		if _, ok := byID[h.MemoryID]; !ok {
			continue
		}
		f := get(h.MemoryID)
		f.signals.VectorRank, f.signals.VectorScore = i+1, h.Score
		vs := clamp01(float64(h.Score))
		f.score += e.opts.VectorWeight * (0.2 + 0.8*vs) / (k + float64(i+1))
	}

	if len(kw) == 0 {
		return sortFused(byHit, order)
	}
	topBM25 := 0.0
	for _, h := range kw {
		if _, ok := byID[h.id]; !ok {
			continue
		}
		if h.bm25 > topBM25 {
			topBM25 = h.bm25
		}
	}
	qTerms := textseg.QueryTerms(query)
	qLower := make([]string, len(qTerms))
	qIdent := make([]bool, len(qTerms))
	for i, t := range qTerms {
		qLower[i] = strings.ToLower(t)
		qIdent[i] = textseg.IsIdentToken(t)
	}
	qPhrases := textseg.CompoundPhrases(query)
	qPhrasesLower := make([]string, len(qPhrases))
	for i, p := range qPhrases {
		qPhrasesLower[i] = " " + strings.ToLower(p) + " "
	}

	for i, h := range kw {
		m, ok := byID[h.id]
		if !ok {
			continue
		}
		f := get(h.id)
		f.signals.FTSRank = i + 1

		relBM25 := 1.0
		if topBM25 > 0 {
			relBM25 = h.bm25 / topBM25
		}

		docTokens := textseg.IndexTokens(m.Content)
		docSet := make(map[string]bool, len(docTokens))
		for _, dt := range docTokens {
			docSet[dt] = true
		}
		matched := 0
		identMatched := false
		for j, qt := range qLower {
			if docSet[qt] {
				matched++
				if qIdent[j] {
					identMatched = true
				}
			}
		}
		phraseMatched := false
		if len(qPhrasesLower) > 0 && len(docTokens) > 0 {
			normDoc := " " + strings.Join(docTokens, " ") + " "
			for _, lp := range qPhrasesLower {
				if strings.Contains(normDoc, lp) {
					phraseMatched = true
					break
				}
			}
		}

		totalTerms := len(qLower)
		if totalTerms == 0 {
			totalTerms = 1
		}
		f.signals.FTSPartial = matched < len(qLower)

		cov := float64(matched) / float64(totalTerms)
		if matched == 0 && !phraseMatched {
			// Diacritic-folded or fallback match: give a small non-zero floor.
			cov = 1.0 / float64(totalTerms)
			if totalTerms > 2 {
				cov *= cov
			}
		} else if phraseMatched {
			if cov < 0.9 {
				cov = 0.9
			}
		} else if identMatched {
			if cov < 0.7 {
				cov = 0.7
			}
		} else if matched < 2 && cov < 0.5 {
			cov *= cov
		}

		f.score += (e.opts.FTSWeight * cov * relBM25) / (k + float64(i+1))
	}
	return sortFused(byHit, order)
}

func sortFused(byHit map[string]*fusedHit, order []string) []fusedHit {
	out := make([]fusedHit, 0, len(order))
	for _, id := range order {
		out = append(out, *byHit[id])
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].score != out[b].score {
			return out[a].score > out[b].score
		}
		// Tie: prefer the better vector rank, then the better FTS rank.
		ra, rb := rankOr(out[a].signals.VectorRank), rankOr(out[b].signals.VectorRank)
		if ra != rb {
			return ra < rb
		}
		return rankOr(out[a].signals.FTSRank) < rankOr(out[b].signals.FTSRank)
	})
	return out
}

func clamp01(x float64) float64 {
	if x < 0 {
		return 0
	}
	if x > 1 {
		return 1
	}
	return x
}

func rankOr(r int) int {
	if r == 0 {
		return 1 << 30
	}
	return r
}

// queryCache is a small TTL cache of query embeddings (hooks often repeat
// the same prompt).
type queryCache struct {
	mu    sync.Mutex
	cap   int
	ttl   time.Duration
	items map[string]cacheEntry
	order []string
}

type cacheEntry struct {
	v  []float32
	at time.Time
}

func newQueryCache(capacity int, ttl time.Duration) *queryCache {
	return &queryCache{cap: capacity, ttl: ttl, items: map[string]cacheEntry{}}
}

func (c *queryCache) get(k string) ([]float32, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.items[k]
	if !ok || time.Since(e.at) > c.ttl {
		return nil, false
	}
	return e.v, true
}

func (c *queryCache) put(k string, v []float32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.items[k]; !ok {
		c.order = append(c.order, k)
	}
	c.items[k] = cacheEntry{v: v, at: time.Now()}
	for len(c.order) > c.cap {
		delete(c.items, c.order[0])
		c.order = c.order[1:]
	}
}

func (c *queryCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items = map[string]cacheEntry{}
	c.order = nil
}
