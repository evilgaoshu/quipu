//go:build qdrant

package search_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/index"
	"github.com/evilgaoshu/quipu/internal/search"
	"github.com/evilgaoshu/quipu/internal/service"
)

// TestQdrantEndToEnd runs indexing, hybrid search, archive/purge and a
// full reindex with index.backend = "qdrant" against a real Qdrant
// (QUIPU_TEST_QDRANT_URL, see internal/index/qdrant_integration_test.go).
func TestQdrantEndToEnd(t *testing.T) {
	url := os.Getenv("QUIPU_TEST_QDRANT_URL")
	if url == "" {
		t.Skip("QUIPU_TEST_QDRANT_URL not set")
	}
	prefix := fmt.Sprintf("quipu_e2e_%d", time.Now().UnixNano())
	f := newFx(t, false)
	ctx := context.Background()
	qcfg := func(c *config.Config) {
		c.Embedding = embeddingConfig(f.srv, "gemini")
		c.Index = config.IndexConfig{Backend: "qdrant", QdrantURL: url, QdrantKey: os.Getenv("QUIPU_TEST_QDRANT_API_KEY"), QdrantPrefix: prefix}
	}
	f.a.Close()
	f.a = f.open(t, qcfg)
	locked := f.add(t, f.user, f.project.ID, "SQLite database is locked when tests run concurrently: use a single writer connection", domain.KindFact)
	f.add(t, f.user, f.project.ID, "Prefer pnpm over npm for frontend packages", domain.KindPreference)
	drain(t, f.a)
	res, err := f.a.Search.Search(ctx, f.user, search.Request{Query: "sqlite tests concurrently single writer"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != search.ModeHybrid || len(res.Items) == 0 || res.Items[0].Memory.ID != locked.ID || res.Items[0].Signals.VectorRank != 1 {
		t.Fatalf("hybrid via qdrant: %v %+v", ids(res), res.Items)
	}
	st, _ := f.a.Search.IndexStatus(ctx)
	if st.Indexed != 2 {
		t.Errorf("status = %+v", st)
	}
	// A kind change reaches the Qdrant payload through the index job, and
	// the kind filter is applied inside Qdrant (the vector leg still ranks
	// the memory first).
	decision := domain.KindDecision
	if _, err := f.a.Memories.Update(ctx, f.user, locked.ID, service.UpdateMemoryInput{Kind: &decision}); err != nil {
		t.Fatal(err)
	}
	drain(t, f.a)
	res, err = f.a.Search.Search(ctx, f.user, search.Request{Query: "sqlite tests concurrently single writer", Kinds: []domain.MemoryKind{domain.KindDecision}})
	if err != nil || len(res.Items) != 1 || res.Items[0].Memory.ID != locked.ID || res.Items[0].Signals.VectorRank != 1 {
		t.Fatalf("kind filter via qdrant: %v %+v", err, res)
	}
	res, _ = f.a.Search.Search(ctx, f.user, search.Request{Query: "sqlite tests concurrently single writer", Kinds: []domain.MemoryKind{domain.KindFact}})
	if contains(res, locked.Content) {
		t.Error("memory found under its old kind")
	}
	if spaces, _ := f.a.Index.Spaces(ctx); len(spaces) == 1 {
		if n := qdrantKindCount(t, url, prefix, spaces[0], "decision"); n != 1 {
			t.Errorf("qdrant points with kind=decision: %d", n)
		}
	}
	if _, err := f.a.Memories.Archive(ctx, f.user, locked.ID, ""); err != nil {
		t.Fatal(err)
	}
	drain(t, f.a)
	if res, _ := f.a.Search.Search(ctx, f.user, search.Request{Query: "sqlite tests concurrently single writer"}); contains(res, locked.Content) {
		t.Error("archived memory returned")
	}
	// Clearing the bookkeeping (as if vectors were lost) and reindexing
	// restores search completely.
	if _, err := f.a.Store.Exec(ctx, `DELETE FROM memory_embeddings`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.Search.Rebuild(ctx, true); err != nil {
		t.Fatal(err)
	}
	drain(t, f.a)
	res, _ = f.a.Search.Search(ctx, f.user, search.Request{Query: "pnpm packages yarn"})
	if len(res.Items) == 0 || res.Items[0].Signals.VectorRank != 1 {
		t.Errorf("after reindex: %+v", res.Items)
	}
	// Remove the test collection.
	idx := f.a.Index
	if spaces, err := idx.Spaces(ctx); err == nil {
		for _, s := range spaces {
			_ = idx.Retire(ctx, s.ID)
		}
	}
	_, _ = f.a.Store.Exec(ctx, `UPDATE embedding_spaces SET status = 'retired'`)
	if _, _, err := idx.Prune(ctx); err != nil {
		t.Errorf("prune: %v", err)
	}
}

// qdrantKindCount counts the points of a space's collection whose payload
// has the given kind.
func qdrantKindCount(t *testing.T, url, prefix string, s index.Space, kind string) int {
	t.Helper()
	body := fmt.Sprintf(`{"exact":true,"filter":{"must":[{"key":"kind","match":{"value":%q}}]}}`, kind)
	req, _ := http.NewRequest(http.MethodPost, url+"/collections/"+index.CollectionName(prefix, s.Model)+"/points/count", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("api-key", os.Getenv("QUIPU_TEST_QDRANT_API_KEY"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Result struct {
			Count int `json:"count"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out.Result.Count
}
