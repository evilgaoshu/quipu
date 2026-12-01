// Package index is the vector index.
//
// Vectors live in embedding spaces: one space per (provider, model, dim).
// Exactly one space is active and answers queries. When the embedding model
// changes, vectors for the new model are written to a new space in state
// 'building'; once a background rebuild has filled it, Activate switches
// atomically (one transaction) and retires the old space. Retired vectors
// are kept until Prune (`quipu reindex --prune`), so switching back to a
// previous model only re-embeds what changed.
//
// The default implementation (NewSQLite) stores float32 vectors in SQLite
// and searches them by brute-force cosine similarity in memory, loading a
// space lazily on first use. The index is derived data: it can always be
// rebuilt from the memories table, and callers must re-check search hits
// against SQLite (status, permissions) before returning them.
//
// The Qdrant backend (NewQdrant, index.backend = "qdrant") keeps the same
// spaces and bookkeeping in SQLite and stores the vectors in one Qdrant
// collection per space, with the memory metadata that searches filter on
// (project, kind, mode, trust) as indexed payload.
//
// Vectors move between the backends without re-embedding: the Qdrant
// backend uploads vectors still stored in SQLite when it reconciles a
// space, and the SQLite backend copies vectors back from Qdrant when
// index.qdrant_url is still configured (see Open).
package index

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/store"
)

// SpaceStatus is the lifecycle state of a space.
type SpaceStatus string

// Space states.
const (
	SpaceBuilding SpaceStatus = "building"
	SpaceActive   SpaceStatus = "active"
	SpaceRetired  SpaceStatus = "retired"
)

// Space is an embedding space.
type Space struct {
	ID          int64                   `json:"id"`
	Model       provider.EmbeddingModel `json:"model"`
	Status      SpaceStatus             `json:"status"`
	CreatedAt   time.Time               `json:"created_at"`
	ActivatedAt *time.Time              `json:"activated_at,omitempty"`
	RetiredAt   *time.Time              `json:"retired_at,omitempty"`
	// Vectors is filled by Spaces.
	Vectors int `json:"vectors"`
}

// Item is a vector to store.
type Item struct {
	MemoryID string
	// ContentHash is the memory's content hash at embedding time. The write
	// is skipped when the memory is no longer active or its content changed
	// meanwhile (a newer index job will embed the new content).
	ContentHash string
	Vector      []float32
}

// Hit is a search result. For dense vector searches Score is cosine
// similarity ([-1, 1]); for sparse keyword searches (HybridSearcher) Score is
// positive IDF-BM25 (>= 0, higher is better).
type Hit struct {
	MemoryID string
	Score    float32
}

// HybridSearcher is an optional capability implemented by index backends that
// maintain a sparse keyword index alongside dense vectors (such as Qdrant
// sparse vectors with an IDF modifier). Callers fall back to SQLite FTS5 when
// the backend does not implement HybridSearcher, when HasSparse is false (for
// example a legacy v1.0 dense-only Qdrant collection), or when searching
// non-active memory statuses.
type HybridSearcher interface {
	// HasSparse reports whether spaceID currently supports sparse keyword
	// search. Returns false when unknown or unavailable.
	HasSparse(ctx context.Context, spaceID int64) bool
	// SearchHybrid runs dense vector search and sparse keyword search in a
	// single backend round trip. dense[i].Score is cosine similarity and
	// sparse[i].Score is positive IDF-BM25 (higher is better). When
	// usedSparse is false, callers must fall back to SQLite FTS5 for the
	// keyword leg.
	SearchHybrid(ctx context.Context, spaceID int64, vec []float32, query string, f Filter, k int) (dense []Hit, sparse []Hit, usedSparse bool, err error)
}

// Filter restricts a search. ProjectIDs is required: an empty list matches
// nothing.
//
// Kinds, Modes and Trusts are optional narrowing hints (empty: any). A
// backend may apply them before ranking (Qdrant payload filter) so that the
// k candidates are not spent on memories the caller drops anyway, or ignore
// them (SQLite). Either way the index is never trusted for filtering or
// authorization: callers re-check every hit against SQLite.
type Filter struct {
	ProjectIDs []string
	Kinds      []string
	Modes      []string
	Trusts     []string
}

// Index stores and searches memory vectors.
type Index interface {
	// Spaces lists every space with its vector count.
	Spaces(ctx context.Context) ([]Space, error)
	// Active returns the active space, or nil.
	Active(ctx context.Context) (*Space, error)
	// Lookup returns the space for a model, or nil.
	Lookup(ctx context.Context, m provider.EmbeddingModel) (*Space, error)
	// EnsureSpace returns the space for a model, creating it if needed. A
	// new space is active when no space is active yet, building otherwise;
	// a retired space is moved back to building.
	EnsureSpace(ctx context.Context, m provider.EmbeddingModel) (*Space, error)
	// Activate makes a space active and retires the previously active one,
	// atomically.
	Activate(ctx context.Context, spaceID int64) error
	// Retire retires a building space that is no longer wanted.
	Retire(ctx context.Context, spaceID int64) error
	// Prune deletes retired spaces and their vectors.
	Prune(ctx context.Context) (spaces, vectors int, err error)

	// Upsert stores vectors in a space and reports how many were written.
	Upsert(ctx context.Context, spaceID int64, items []Item) (int, error)
	// Delete removes the memories' vectors from every space.
	Delete(ctx context.Context, memoryIDs []string) error
	// Hashes returns memory id -> content hash for a space's vectors,
	// restricted to memoryIDs unless nil.
	Hashes(ctx context.Context, spaceID int64, memoryIDs []string) (map[string]string, error)
	// Search returns the k nearest vectors in a space.
	Search(ctx context.Context, spaceID int64, vec []float32, f Filter, k int) ([]Hit, error)
	// SyncMetadata refreshes the metadata stored with the current vectors
	// of memories in a space (project; for Qdrant also kind, mode and trust
	// in the payload) after a change that did not alter the content. Index
	// jobs call it for every changed memory (outbox), so the index follows
	// updates without re-embedding. Vectors found missing are forgotten so
	// that they are embedded again.
	SyncMetadata(ctx context.Context, spaceID int64, memoryIDs []string) error
}

// Open returns the index backend selected by cfg.
func Open(st *store.Store, cfg config.IndexConfig, log *slog.Logger) (Index, error) {
	switch cfg.Backend {
	case "", "sqlite":
		x := NewSQLite(st, log)
		if st == nil {
			return x, nil
		}
		// Bookkeeping rows left by the qdrant backend have no vector here.
		var n int
		if err := st.QueryRow(context.Background(), `SELECT count(*) FROM memory_embeddings WHERE length(vector) = 0`).Scan(&n); err != nil {
			return nil, fmt.Errorf("index: %w", err)
		}
		if n == 0 {
			return x, nil
		}
		if strings.TrimSpace(cfg.QdrantURL) != "" {
			// Qdrant is still configured: EnsureSpace copies the vectors
			// back instead of re-embedding them.
			remote, err := NewQdrant(st, QdrantOptions{URL: cfg.QdrantURL, APIKey: cfg.QdrantKey, Prefix: cfg.QdrantPrefix}, log)
			if err != nil {
				return nil, err
			}
			x.remote = remote
			return x, nil
		}
		// Otherwise drop them so that the next reindex embeds those
		// memories again.
		res, err := st.Exec(context.Background(), `DELETE FROM memory_embeddings WHERE length(vector) = 0`)
		if err != nil {
			return nil, fmt.Errorf("index: %w", err)
		}
		if n, _ := res.RowsAffected(); n > 0 && log != nil {
			log.Warn("index: vectors were stored in qdrant and index.qdrant_url is not set; they will be re-embedded", "count", n)
		}
		return x, nil
	case "qdrant":
		if cfg.QdrantURL == "" {
			return nil, fmt.Errorf("index.backend = \"qdrant\" needs index.qdrant_url")
		}
		return NewQdrant(st, QdrantOptions{
			URL:            cfg.QdrantURL,
			APIKey:         cfg.QdrantKey,
			Prefix:         cfg.QdrantPrefix,
			HNSWEf:         cfg.QdrantHNSWEf,
			ExactThreshold: cfg.QdrantExactThreshold,
		}, log)
	default:
		return nil, fmt.Errorf("unknown index.backend %q", cfg.Backend)
	}
}
