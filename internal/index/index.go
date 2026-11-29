// Package index defines the vector index interface.
//
// Owned by the retrieval milestone (M2): the default implementation stores
// float32 vectors in SQLite and does brute-force cosine search in process;
// Qdrant is an optional backend. The index is always rebuildable from SQLite
// (`quipu reindex`), and search results must be re-checked against SQLite for
// status and permissions before being returned. This interface is a starting
// point and may be changed by that milestone.
package index

import "context"

// Hit is a search result.
type Hit struct {
	MemoryID string
	Score    float32
}

// Filter restricts a search.
type Filter struct {
	ProjectIDs []string
}

// Index stores and searches memory vectors.
type Index interface {
	Upsert(ctx context.Context, memoryID, projectID string, vec []float32) error
	Delete(ctx context.Context, memoryID string) error
	Search(ctx context.Context, vec []float32, f Filter, k int) ([]Hit, error)
}
