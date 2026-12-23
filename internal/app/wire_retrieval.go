package app

import (
	"context"

	"github.com/evilgaoshu/quipu/internal/index"
	"github.com/evilgaoshu/quipu/internal/jobs"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/search"
)

// RetrievalDeps is owned by the retrieval milestone (provider, index, search,
// jobs).
//
// Providers can change at runtime (Web UI settings), so use a.LLM() and
// a.Embedder() at the point of use; both return nil when not configured:
// without an embedding provider search falls back to FTS5 only, and without
// an LLM extraction is disabled.
type RetrievalDeps struct {
	// Providers resolves and hot-swaps the LLM and embedding providers.
	Providers *provider.Registry
	// Index is the vector index.
	Index index.Index
	// Jobs is the background job queue. Other areas register handlers with
	// a.Jobs.Handle / HandleBatch during init and enqueue with
	// a.Jobs.Enqueue(ctx, q, jobs.Job{...}) inside their transactions.
	Jobs *jobs.Queue
	// Schedules enqueues daily jobs. Register them during init with
	// a.Schedules.Daily(name, at, jobs.Job{...}).
	Schedules *jobs.Scheduler
	// Search is hybrid retrieval and the indexing pipeline.
	Search *search.Engine
}

// LLM returns the current LLM provider, or nil when none is configured.
func (d *RetrievalDeps) LLM() provider.LLM {
	if d.Providers == nil {
		return nil
	}
	return d.Providers.LLM()
}

// Embedder returns the current embedding provider, or nil.
func (d *RetrievalDeps) Embedder() provider.Embedder {
	if d.Providers == nil {
		return nil
	}
	return d.Providers.Embedder()
}

// initRetrieval builds the providers (config + provider_configs), the vector
// index, the job queue and the search engine, registers the outbox hook
// that enqueues an index job with every memory change, and registers the
// job worker and the daily scheduler as background tasks.
func (a *App) initRetrieval(ctx context.Context) error {
	reg := provider.NewRegistry(a.Store, a.Config, a.Logger)
	if err := reg.Load(ctx); err != nil {
		return err
	}
	idx, err := index.Open(a.Store, a.Config.Index, a.Logger)
	if err != nil {
		return err
	}
	q := jobs.New(a.Store, a.Logger, jobs.Options{})
	sc := a.Config.Search
	eng, err := search.New(ctx, a.Store, a.Authz, idx, q, reg, a.Logger, search.Options{
		RRFK: sc.RRFK, VectorWeight: sc.VectorWeight, FTSWeight: sc.FTSWeight, FTSMode: sc.FTSMode,
		Candidates: sc.Candidates, QueryTimeout: sc.QueryTimeout.D(),
	})
	if err != nil {
		return err
	}
	sched := jobs.NewScheduler(q, a.Logger)
	a.RetrievalDeps = RetrievalDeps{Providers: reg, Index: idx, Jobs: q, Schedules: sched, Search: eng}
	a.Memories.AddHook(eng.MemoryHook)
	a.AddBackground("jobs", func(ctx context.Context) error {
		if err := eng.Start(ctx); err != nil {
			a.Logger.Error("search: start", "err", err)
		}
		return q.Run(ctx)
	})
	a.AddBackground("job-schedules", sched.Run)
	return nil
}
