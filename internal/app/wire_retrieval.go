package app

import (
	"context"

	"github.com/evilgaoshu/quipu/internal/index"
	"github.com/evilgaoshu/quipu/internal/jobs"
	"github.com/evilgaoshu/quipu/internal/provider"
)

// RetrievalDeps is owned by the retrieval milestone (provider, index, search,
// jobs). All fields may be nil: without an embedding provider, search must
// fall back to FTS5 only, and without an LLM, extraction is disabled.
type RetrievalDeps struct {
	LLM      provider.LLM
	Embedder provider.Embedder
	Index    index.Index
	Jobs     jobs.Queue
}

// initRetrieval builds providers from a.Config.LLM / a.Config.Embedding, the
// index from a.Config.Index, the job queue and worker (a.AddBackground), and
// registers the outbox hook (a.Memories.AddHook).
func (a *App) initRetrieval(ctx context.Context) error { return nil }
