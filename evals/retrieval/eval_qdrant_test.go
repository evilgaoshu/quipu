//go:build qdrant

// Qdrant vs SQLite retrieval evaluation comparing Pure Vector, Old Hybrid (AND),
// and Current Hybrid on both backends.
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
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/evals/evalkit"
	"github.com/evilgaoshu/quipu/internal/config"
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

	var embedMutate func(*config.Config)
	if os.Getenv("QUIPU_EVAL_LIVE") != "" {
		env, ok := provider.LoadTestEnv()
		if !ok {
			t.Skip("QUIPU_EVAL_LIVE=1 requires QUIPU_TEST_BASE_URL / QUIPU_TEST_API_KEY")
		}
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
		"qdrant:hybrid",
	}

	results["sqlite:pure-vector"], results["sqlite:old-hybrid-and"] = runVectorAndOldHybrid(t, "sqlite:vec+old", 0.5, mems, queries, embedMutate)
	results["sqlite:hybrid"] = runEval(t, "sqlite:hybrid", 0.5, mems, queries, embedMutate)

	qdrantMut := func(tag string) func(*config.Config) {
		prefix := fmt.Sprintf("quipu_eval_%s_%d", tag, time.Now().UnixNano())
		return func(c *config.Config) {
			c.Index = config.IndexConfig{
				Backend:      "qdrant",
				QdrantURL:    qdrantURL,
				QdrantKey:    qdrantKey,
				QdrantPrefix: prefix,
			}
		}
	}
	results["qdrant:pure-vector"], results["qdrant:old-hybrid-and"] = runVectorAndOldHybrid(t, "qdrant:vec+old", 0.5, mems, queries, embedMutate, qdrantMut("vec"))
	results["qdrant:hybrid"] = runEvalFast(t, "qdrant:hybrid", 0.5, mems, queries, embedMutate, qdrantMut("hyb"))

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
}
