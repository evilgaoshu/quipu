//go:build qdrant

// Qdrant vs SQLite retrieval evaluation comparing Pure Vector, Old Hybrid (AND),
// New Hybrid (SQLite FTS5 OR+BM25 vs Qdrant Dense+Sparse IDF), and legacy v1.0
// dense-only Qdrant collection fallback (Qdrant Dense + SQLite FTS5 OR+BM25).
//
// Guarded behind build tag `qdrant` and env var `QUIPU_TEST_QDRANT_URL` so
// default `go test ./...` never touches the network.
//
// Uses the committed gemini-embedding-2 fixtures by default (deterministic, fast,
// zero model API calls). Set QUIPU_EVAL_LIVE=1 with ~/.config/quipu/dev.env to
// embed via the live gateway instead.
//
//	QUIPU_TEST_QDRANT_URL=http://127.0.0.1:16333 \
//	  go test -tags qdrant -count=1 -v -run 'TestRetrieval.*QdrantEval' ./evals/retrieval/
package retrieval

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/evals/evalkit"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/index"
	"github.com/evilgaoshu/quipu/internal/provider"
)

func TestRetrievalQdrantEval(t *testing.T) {
	runBackendComparison(t, "70/51 baseline", FixturePath, dataset, false)
}

func TestRetrievalHardQdrantEval(t *testing.T) {
	runBackendComparison(t, "hard 400/150", HardFixturePath, hardDataset, true)
}

func runBackendComparison(t *testing.T, label, fixturePath string, load func(testing.TB) ([]memoryRow, []queryRow), isHard bool) {
	t.Helper()
	qdrantURL := os.Getenv("QUIPU_TEST_QDRANT_URL")
	if qdrantURL == "" {
		t.Skip("QUIPU_TEST_QDRANT_URL not set")
	}
	qdrantKey := os.Getenv("QUIPU_TEST_QDRANT_API_KEY")

	var (
		embedMutate func(*config.Config)
		embedModel  provider.EmbeddingModel
	)
	if os.Getenv("QUIPU_EVAL_LIVE") != "" {
		env, ok := provider.LoadTestEnv()
		if !ok {
			t.Skip("QUIPU_EVAL_LIVE=1 requires QUIPU_TEST_BASE_URL / QUIPU_TEST_API_KEY")
		}
		embedModel = provider.EmbeddingModel{Provider: provider.Gemini, Model: env.EmbedModel, Dim: 768}
		embedMutate = func(c *config.Config) {
			c.Embedding = config.EmbeddingConfig{
				Provider: provider.Gemini, BaseURL: env.BaseURL, APIKey: env.APIKey,
				Model: env.EmbedModel, Dim: 768, Timeout: config.Duration(60 * time.Second),
			}
		}
	} else {
		var fx evalkit.Embeddings
		if err := evalkit.LoadGz(fixturePath, &fx); err != nil {
			t.Fatal(err)
		}
		p := evalkit.NewProvider(&fx)
		defer p.Close()
		p.Strict = true
		embedModel = provider.EmbeddingModel{Provider: provider.Gemini, Model: fx.Model, Dim: fx.Dim}
		embedMutate = evalkit.WithProvider(p, false, true)
	}

	mems, queries := load(t)
	results := map[string]configResult{}
	order := []string{
		"sqlite:pure-vector",
		"sqlite:old-hybrid-and",
		"sqlite:hybrid",
		"qdrant:pure-vector",
		"qdrant:old-hybrid-and",
		"qdrant:hybrid-sparse",
		"qdrant:hybrid-fts5-fallback",
	}

	results["sqlite:pure-vector"], results["sqlite:old-hybrid-and"], results["sqlite:hybrid"] =
		runVectorSuite(t, "sqlite", 0.5, mems, queries, nil, embedMutate)

	qdrantMut := func(prefix string) func(*config.Config) {
		return func(c *config.Config) {
			c.Index = config.IndexConfig{
				Backend:      "qdrant",
				QdrantURL:    qdrantURL,
				QdrantKey:    qdrantKey,
				QdrantPrefix: prefix,
			}
		}
	}

	// 1. Fresh Qdrant collection: unnamed dense + sparse_vectors.bm25 (modifier: idf).
	sparsePrefix := fmt.Sprintf("quipu_eval_sparse_%d", time.Now().UnixNano())
	results["qdrant:pure-vector"], results["qdrant:old-hybrid-and"], results["qdrant:hybrid-sparse"] =
		runVectorSuite(t, "qdrant-sparse", 0.5, mems, queries, func(env *evalkit.Env) {
			qi, ok := env.App.Index.(*index.Qdrant)
			if !ok {
				t.Fatalf("expected *index.Qdrant, got %T", env.App.Index)
			}
			spaces, err := qi.Spaces(env.Ctx)
			if err != nil || len(spaces) == 0 {
				t.Fatalf("qdrant sparse spaces = %+v %v", spaces, err)
			}
			if !qi.HasSparse(env.Ctx, spaces[0].ID) {
				t.Fatalf("new Qdrant collection reported HasSparse=false")
			}
		}, embedMutate, qdrantMut(sparsePrefix))

	// 2. Legacy v1.0 dense-only Qdrant collection (no sparse_vectors): must auto-detect
	// SparseVectors=false and fall back transparently to SQLite FTS5 OR+BM25.
	legacyPrefix := fmt.Sprintf("quipu_eval_legacy_%d", time.Now().UnixNano())
	legacyCol := index.CollectionName(legacyPrefix, embedModel)
	qdrantEvalHTTP(t, qdrantURL, qdrantKey, http.MethodPut, "/collections/"+legacyCol, map[string]any{
		"vectors": map[string]any{"size": embedModel.Dim, "distance": "Cosine"},
	})
	t.Cleanup(func() {
		qdrantEvalHTTP(t, qdrantURL, qdrantKey, http.MethodDelete, "/collections/"+legacyCol, nil)
	})
	_, _, results["qdrant:hybrid-fts5-fallback"] = runVectorSuite(t, "qdrant-legacy", 0.5, mems, queries, func(env *evalkit.Env) {
		qi, ok := env.App.Index.(*index.Qdrant)
		if !ok {
			t.Fatalf("expected *index.Qdrant, got %T", env.App.Index)
		}
		info, err := qi.Collection(env.Ctx, embedModel)
		if err != nil || info == nil || info.SparseVectors {
			t.Fatalf("legacy v1.0 collection info = %+v %v (want SparseVectors=false)", info, err)
		}
		spaces, err := qi.Spaces(env.Ctx)
		if err != nil || len(spaces) == 0 {
			t.Fatalf("qdrant legacy spaces = %+v %v", spaces, err)
		}
		if qi.HasSparse(env.Ctx, spaces[0].ID) {
			t.Fatalf("legacy v1.0 Qdrant collection reported HasSparse=true")
		}
	}, embedMutate, qdrantMut(legacyPrefix))

	var tbl string
	if isHard {
		tbl = hardTable(order, results) + "\n" + hardCategoryTable(order, results)
	} else {
		tbl = table(order, results)
	}
	t.Logf("\n### SQLite vs Qdrant (%s)\n\n%s\n%s", label, tbl, ftsDiagTable(order, results))

	for _, name := range order {
		if leaks := results[name].ArchivedLeaks; len(leaks) > 0 {
			t.Errorf("%s leaked archived memories into active-only search: %v", name, leaks)
		}
	}

	if isHard {
		qPV := results["qdrant:pure-vector"].Summary["all"]
		for _, name := range []string{"qdrant:hybrid-sparse", "qdrant:hybrid-fts5-fallback"} {
			qh := results[name].Summary["all"]
			if qh.Recall5 <= qPV.Recall5+0.03 || qh.MRR <= qPV.MRR+0.05 || qh.Hit1 <= qPV.Hit1+0.05 {
				t.Errorf("%s (%.3f/%.3f/%.3f) must clearly beat qdrant:pure-vector (%.3f/%.3f/%.3f)",
					name, qh.Recall5, qh.MRR, qh.Hit1, qPV.Recall5, qPV.MRR, qPV.Hit1)
			}
		}
	} else {
		for _, name := range []string{"qdrant:hybrid-sparse", "qdrant:hybrid-fts5-fallback"} {
			qh := results[name].Summary["all"]
			if qh.Recall5 < minHybridRecall5 || qh.MRR < minHybridMRR {
				t.Errorf("%s regressed on 70/51: recall@5 %.3f (min %.2f), MRR %.3f (min %.2f)",
					name, qh.Recall5, minHybridRecall5, qh.MRR, minHybridMRR)
			}
		}
	}
}

func qdrantEvalHTTP(t *testing.T, baseURL, apiKey, method, path string, body any) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, strings.TrimRight(baseURL, "/")+path, r)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if apiKey != "" {
		req.Header.Set("api-key", apiKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("qdrant %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 && !(method == http.MethodDelete && resp.StatusCode == http.StatusNotFound) {
		msg, _ := io.ReadAll(resp.Body)
		t.Fatalf("qdrant %s %s: HTTP %d: %s", method, path, resp.StatusCode, string(msg))
	}
}
