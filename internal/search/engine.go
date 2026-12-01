// Package search is hybrid retrieval (FTS5 + vectors, fused with RRF) and
// the indexing pipeline that keeps the vector index in sync with memories.
//
// # Indexing
//
// Every memory change enqueues an index_memory job in the same transaction
// (MemoryHook, outbox). The worker embeds active memories in batches and
// removes the vectors of archived, deleted, pending or purged ones.
//
// # Embedding spaces and model switches
//
// The engine keeps two bindings of (embedder, space):
//
//   - target: the configured embedder and its space, which may still be
//     'building';
//   - serving: the embedder used for queries and its active space.
//
// Normally they are the same. When the embedding model changes at runtime
// (settings), the new model's space is created as 'building' and a reindex
// job fills it while the previous embedder keeps serving queries from the
// old space; index jobs write to both. When the reindex completes, the new
// space is activated atomically and becomes the serving binding; the old
// space is retired (vectors kept until `quipu reindex --prune`). After a
// restart with a different model the old embedder is no longer available,
// so search runs in keyword mode until the rebuild completes.
package search

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/index"
	"github.com/evilgaoshu/quipu/internal/jobs"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Job types.
const (
	JobIndexMemory = "index_memory"
	JobReindex     = "reindex"
)

// Hybrid keyword matching modes.
const (
	FTSModeOR  = "or"
	FTSModeAND = "and"
)

// Options tune retrieval. Zero values use the defaults.
type Options struct {
	// RRFK is the RRF constant k (default 60).
	RRFK int
	// VectorWeight and FTSWeight weight the two RRF legs (defaults 1.0 and 0.5).
	VectorWeight float64
	FTSWeight    float64
	// FTSMode selects how the keyword leg matches terms in hybrid mode:
	// FTSModeOR (default, OR + BM25 with stopword filtering and compound
	// phrases) or FTSModeAND (legacy v1.0 AND-only behavior).
	FTSMode string
	// Candidates is the number of hits taken from each leg (default 50).
	Candidates int
	// QueryTimeout bounds the query embedding call; on timeout the search
	// falls back to keyword mode (default 5s).
	QueryTimeout time.Duration
	// MaxLimit caps Request.Limit (default 50).
	MaxLimit int
	// EmbedBatch is the number of memories embedded per provider call while
	// indexing (default 64).
	EmbedBatch int
}

func (o Options) withDefaults() Options {
	if o.RRFK <= 0 {
		o.RRFK = 60
	}
	if o.VectorWeight <= 0 {
		o.VectorWeight = 1
	}
	if o.FTSWeight <= 0 {
		o.FTSWeight = 0.5
	}
	if o.FTSMode == "" {
		o.FTSMode = FTSModeOR
	}
	if o.Candidates <= 0 {
		o.Candidates = 50
	}
	if o.QueryTimeout <= 0 {
		o.QueryTimeout = 5 * time.Second
	}
	if o.MaxLimit <= 0 {
		o.MaxLimit = 50
	}
	if o.EmbedBatch <= 0 {
		o.EmbedBatch = 64
	}
	return o
}

type binding struct {
	emb   provider.Embedder
	space index.Space
}

func (b *binding) model() provider.EmbeddingModel { return b.emb.Model() }

// Engine is the search and indexing engine.
type Engine struct {
	st   *store.Store
	az   *authz.Authorizer
	idx  index.Index
	q    *jobs.Queue
	reg  *provider.Registry
	log  *slog.Logger
	opts Options

	mu       sync.RWMutex
	target   *binding
	serving  *binding
	decorate func(ctx context.Context, p *domain.Principal, ms ...*domain.Memory) error

	cache    *queryCache
	progress progress
}

// SetMemoryDecorator registers the provenance decoration and excerpt-gating
// function applied to search results (MemoryService.DecorateProvenance).
func (e *Engine) SetMemoryDecorator(fn func(ctx context.Context, p *domain.Principal, ms ...*domain.Memory) error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.decorate = fn
}

// New builds the engine, registers its job handlers on q and listens for
// embedder changes on reg. It does not change the index; Start does.
func New(ctx context.Context, st *store.Store, az *authz.Authorizer, idx index.Index, q *jobs.Queue,
	reg *provider.Registry, log *slog.Logger, opts Options) (*Engine, error) {
	if log == nil {
		log = slog.Default()
	}
	e := &Engine{st: st, az: az, idx: idx, q: q, reg: reg, log: log.With("component", "search"),
		opts: opts.withDefaults(), cache: newQueryCache(512, 10*time.Minute)}
	if err := e.bindPassive(ctx); err != nil {
		return nil, err
	}
	q.HandleBatch(JobIndexMemory, e.opts.EmbedBatch, e.handleIndex)
	q.Handle(JobReindex, e.handleReindex)
	reg.OnEmbedderChange(func(old, new provider.Embedder) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := e.retarget(ctx, new, true, true); err != nil {
			e.log.Error("embedder change", "err", err)
		}
	})
	return e, nil
}

// bindPassive binds to existing spaces without creating or switching any,
// so that short-lived processes (CLI) can search without side effects.
func (e *Engine) bindPassive(ctx context.Context) error {
	emb := e.reg.Embedder()
	if emb == nil {
		return nil
	}
	s, err := e.idx.Lookup(ctx, emb.Model())
	if err != nil || s == nil {
		return err
	}
	b := &binding{emb: emb, space: *s}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.target = b
	if s.Status == index.SpaceActive {
		e.serving = b
	}
	return nil
}

// Start brings the index in line with the configured embedder (creating
// its space if needed) and queues an incremental reindex that embeds
// memories missing from it. Called once by `quipu serve`.
func (e *Engine) Start(ctx context.Context) error {
	return e.retarget(ctx, e.reg.Embedder(), false, true)
}

// retarget points the target binding at emb. keepServing keeps the current
// serving binding (old embedder, still-active space) until the new space is
// built; it is false at startup, where no previous embedder exists.
// enqueue queues a background reindex of the target.
func (e *Engine) retarget(ctx context.Context, emb provider.Embedder, keepServing, enqueue bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	prev := e.target
	if emb == nil {
		e.target, e.serving = nil, nil
		if prev != nil && prev.space.Status == index.SpaceBuilding {
			_ = e.idx.Retire(ctx, prev.space.ID)
		}
		e.log.Info("no embedding provider: keyword search only")
		return nil
	}
	s, err := e.idx.EnsureSpace(ctx, emb.Model())
	if err != nil {
		return err
	}
	if prev != nil && prev.space.ID != s.ID && prev.space.Status == index.SpaceBuilding {
		if err := e.idx.Retire(ctx, prev.space.ID); err != nil {
			e.log.Warn("retire abandoned space", "space", prev.space.ID, "err", err)
		}
	}
	b := &binding{emb: emb, space: *s}
	e.target = b
	switch {
	case s.Status == index.SpaceActive:
		e.serving = b
	case keepServing && e.serving != nil && e.serving.space.Status == index.SpaceActive:
		e.log.Info("embedding model changed: rebuilding the index in the background, old model keeps serving",
			"old", e.serving.model().String(), "new", emb.Model().String())
	default:
		e.serving = nil
		e.log.Info("embedding model changed: rebuilding the index; keyword search until it completes",
			"model", emb.Model().String())
	}
	e.cache.clear()
	if !enqueue {
		return nil
	}
	_, err = e.enqueueReindex(ctx, nil, false)
	return err
}

// bindings returns the current bindings.
func (e *Engine) bindings() (target, serving *binding) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.target, e.serving
}

// writeBindings are the distinct bindings that index jobs write to.
func (e *Engine) writeBindings() []*binding {
	t, s := e.bindings()
	var out []*binding
	if t != nil {
		out = append(out, t)
	}
	if s != nil && (t == nil || s.space.ID != t.space.ID) {
		out = append(out, s)
	}
	return out
}

type indexPayload struct {
	MemoryID string `json:"memory_id"`
}

// reindexPayload: a reindex job always rebuilds the current target space.
type reindexPayload struct {
	// Force re-embeds every memory instead of only missing or stale ones.
	Force bool `json:"force,omitempty"`
}

// MemoryHook is the outbox hook: it enqueues an index job in the
// transaction of every memory change (register with a.Memories.AddHook).
func (e *Engine) MemoryHook(ctx context.Context, q *store.Q, ev service.MemoryEvent) error {
	if ev.Memory == nil {
		return nil
	}
	payload, _ := json.Marshal(indexPayload{MemoryID: ev.Memory.ID})
	if _, err := e.q.Enqueue(ctx, q, jobs.Job{Type: JobIndexMemory, Payload: payload, Priority: 10}); err != nil {
		return err
	}
	e.q.Notify()
	return nil
}

func (e *Engine) enqueueReindex(ctx context.Context, tx *store.Q, force bool) (int64, error) {
	payload, _ := json.Marshal(reindexPayload{Force: force})
	key := "reindex"
	if force {
		key = "reindex:force"
	}
	if _, err := e.q.Enqueue(ctx, tx, jobs.Job{Type: JobReindex, Payload: payload, DedupeKey: key, MaxAttempts: 8}); err != nil {
		return 0, err
	}
	e.q.Notify()
	info, err := e.q.FindActive(ctx, key)
	if err != nil || info == nil {
		return 0, err
	}
	return info.ID, nil
}
