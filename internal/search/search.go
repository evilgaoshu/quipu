package search

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/index"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/store"
	"github.com/evilgaoshu/quipu/internal/textseg"
)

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
		wg               sync.WaitGroup
		ftsHits          []store.KeywordHit
		ftsErr           error
		vecHits          []index.Hit
		vecErr           error
		vecRan           bool
		_, serving       = e.bindings()
		candidates       = e.opts.Candidates
		vectorCandidates = candidates
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		ftsHits, ftsErr = e.st.KeywordSearch(ctx, query, store.KeywordFilter{ProjectIDs: projects, Statuses: statuses, Limit: candidates})
	}()
	if serving != nil {
		wg.Add(1)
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
	}
	wg.Wait()
	if ftsErr != nil {
		var de *domain.Error
		if !errors.As(ftsErr, &de) {
			return nil, ftsErr
		}
		// An unparseable FTS query only disables the keyword leg.
		ftsHits = nil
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
	}

	fused := e.fuse(ftsHits, vecHits)
	// Keyword mode only: when the AND query finds too little, fall back to
	// matching any term (bigram OR: recall 0.56 vs 0.12 for AND on the eval
	// set without embeddings). Never used for fusion, where OR hurts.
	if !vecRan && len(fused) < limit {
		partial, err := e.keywordAny(ctx, query, projects, statuses, candidates, fused)
		if err != nil {
			return nil, err
		}
		fused = append(fused, partial...)
	}
	if len(fused) == 0 {
		return res, nil
	}
	ids := make([]string, len(fused))
	for i, f := range fused {
		ids[i] = f.id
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
	sort.SliceStable(items, func(a, b int) bool { return items[a].Score > items[b].Score })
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

// keywordAny runs an FTS query matching any of the query's terms, ranked by
// bm25, excluding hits already found.
func (e *Engine) keywordAny(ctx context.Context, query string, projects []string, statuses []domain.MemoryStatus, limit int, have []fusedHit) ([]fusedHit, error) {
	terms := textseg.Terms(query)
	if len(terms) < 2 {
		return nil, nil // a single term was already tried with AND
	}
	quoted := make([]string, len(terms))
	for i, t := range terms {
		quoted[i] = `"` + strings.ReplaceAll(t, `"`, `""`) + `"`
	}
	args := []any{strings.Join(quoted, " OR ")}
	for _, p := range projects {
		args = append(args, p)
	}
	for _, st := range statuses {
		args = append(args, string(st))
	}
	args = append(args, limit)
	rows, err := e.st.Query(ctx, `SELECT m.id FROM memories_fts JOIN memories m ON m.seq = memories_fts.rowid
		WHERE memories_fts MATCH ? AND m.project_id IN (`+placeholders(len(projects))+`)
		  AND m.status IN (`+placeholders(len(statuses))+`)
		ORDER BY bm25(memories_fts), m.updated_at DESC LIMIT ?`, args...)
	if err != nil {
		if strings.Contains(err.Error(), "fts5") {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()
	seen := make(map[string]bool, len(have))
	for _, h := range have {
		seen[h.id] = true
	}
	k := float64(e.opts.RRFK)
	var out []fusedHit
	rank := len(have)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if seen[id] {
			continue
		}
		rank++
		out = append(out, fusedHit{id: id, score: e.opts.FTSWeight / (k + float64(rank)),
			signals: Signals{FTSRank: rank, FTSPartial: true}})
	}
	return out, rows.Err()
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

// fuse merges the legs with weighted reciprocal rank fusion:
// score = Σ w_leg / (k + rank_leg).
func (e *Engine) fuse(fts []store.KeywordHit, vec []index.Hit) []fusedHit {
	k := float64(e.opts.RRFK)
	byID := map[string]*fusedHit{}
	var order []string
	get := func(id string) *fusedHit {
		h := byID[id]
		if h == nil {
			h = &fusedHit{id: id}
			byID[id] = h
			order = append(order, id)
		}
		return h
	}
	for i, h := range vec {
		f := get(h.MemoryID)
		f.signals.VectorRank, f.signals.VectorScore = i+1, h.Score
		f.score += e.opts.VectorWeight / (k + float64(i+1))
	}
	for i, h := range fts {
		f := get(h.MemoryID)
		f.signals.FTSRank = i + 1
		f.score += e.opts.FTSWeight / (k + float64(i+1))
	}
	out := make([]fusedHit, 0, len(order))
	for _, id := range order {
		out = append(out, *byID[id])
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
