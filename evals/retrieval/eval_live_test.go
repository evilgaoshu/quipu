//go:build live

// Live retrieval eval through the real Go stack (service -> outbox -> job
// worker -> provider -> SQLite vector index -> internal/search), against
// the model gateway in ~/.config/quipu/dev.env:
//
//	go test -tags live -run TestRetrievalEval -v ./evals/retrieval/
//
// writes results-go.json and ../reports/retrieval-live.md.
//
//	QUIPU_EVAL_RECORD=1 go test -tags live -run TestRecordRetrievalFixture -v ./evals/retrieval/
//
// re-computes the vectors of the CI regression fixture (FixturePath).
package retrieval

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/evals/evalkit"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/provider"
)

type evalConfig struct {
	name      string
	provider  string // "" = no embedding (keyword only)
	ftsWeight float64
}

func liveEmbedding(env provider.TestEnv, prov string) func(*config.Config) {
	return func(c *config.Config) {
		if prov == "" {
			return
		}
		c.Embedding = config.EmbeddingConfig{Provider: prov, BaseURL: env.BaseURL, APIKey: env.APIKey,
			Model: env.EmbedModel, Dim: 768, Timeout: config.Duration(60 * time.Second)}
	}
}

func TestRetrievalEval(t *testing.T) {
	env, ok := provider.LoadTestEnv()
	if !ok {
		t.Skip("QUIPU_TEST_BASE_URL / QUIPU_TEST_API_KEY not set")
	}
	mems, queries := dataset(t)
	configs := []evalConfig{
		{"hybrid-768 (default, fts_weight 0.5)", provider.Gemini, 0.5},
		{"hybrid-768 (fts_weight 1.0)", provider.Gemini, 1.0},
		{"dense-768 (fts_weight ~0)", provider.Gemini, 1e-9},
		{"hybrid-768 via openai format", provider.OpenAI, 0.5},
		{"keyword only (no embedding)", "", 0.5},
	}
	results := map[string]configResult{}
	var order []string
	only := os.Getenv("QUIPU_EVAL_ONLY") // substring filter on config names
	for _, c := range configs {
		if only != "" && !strings.Contains(c.name, only) {
			continue
		}
		results[c.name] = runEval(t, c.name, c.ftsWeight, mems, queries, liveEmbedding(env, c.provider))
		order = append(order, c.name)
	}
	tbl := table(order, results)
	t.Log("\n" + tbl)
	date := time.Now().UTC().Format("2006-01-02")
	out, _ := json.MarshalIndent(map[string]any{
		"dataset": map[string]int{"memories": len(mems), "queries": len(queries)},
		"model":   env.EmbedModel, "dim": 768, "results": results, "table": tbl, "date": date,
	}, "", "  ")
	if err := os.WriteFile("results-go.json", append(out, '\n'), 0o644); err != nil {
		t.Error(err)
	}
	report := fmt.Sprintf("# Retrieval eval (live)\n\nDate: %s. Embedding model: %s, 768 dimensions. Dataset: %d memories, %d queries "+
		"(synthetic, written by the Quipu authors; see docs/research/embedding.md).\n\n%s", date, env.EmbedModel, len(mems), len(queries), tbl)
	if err := os.WriteFile("../reports/retrieval-live.md", []byte(report), 0o644); err != nil {
		t.Error(err)
	}

	r, ok := results[configs[0].name]
	if !ok {
		return
	}
	def := r.Summary["all"]
	if def.Recall5 < 0.88 || def.MRR < 0.85 {
		t.Errorf("default hybrid regressed: recall@5 %.3f MRR %.3f (research baseline 0.931 / 0.920)", def.Recall5, def.MRR)
	}
}

// TestRecordRetrievalFixture embeds every text the regression sends (the
// memories and the queries, exactly as Quipu passes them to the provider)
// through the live gateway, and writes FixturePath.
func TestRecordRetrievalFixture(t *testing.T) {
	if os.Getenv("QUIPU_EVAL_RECORD") == "" {
		t.Skip("set QUIPU_EVAL_RECORD=1 to re-record the fixture")
	}
	env, ok := provider.LoadTestEnv()
	if !ok {
		t.Skip("QUIPU_TEST_BASE_URL / QUIPU_TEST_API_KEY not set")
	}
	up, err := provider.NewEmbedder(provider.Settings{Kind: provider.KindEmbedding, Provider: provider.Gemini, BaseURL: env.BaseURL, APIKey: env.APIKey,
		Model: env.EmbedModel, Dim: 768})
	if err != nil {
		t.Fatal(err)
	}
	fx := evalkit.NewEmbeddings(env.EmbedModel, 768, time.Now().UTC().Format("2006-01-02"))
	p := evalkit.NewProvider(fx)
	defer p.Close()
	p.Upstream = up
	mems, queries := dataset(t)
	res := runEval(t, "record", 0.5, mems, queries, evalkit.WithProvider(p, false, true))
	if fx.Len() != len(mems)+len(queries) {
		t.Logf("fixture has %d texts for %d memories + %d queries (duplicates?)", fx.Len(), len(mems), len(queries))
	}
	if err := evalkit.SaveGz(FixturePath, fx); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s: %d texts; hybrid recall@5 %.3f MRR %.3f", FixturePath, fx.Len(), res.Summary["all"].Recall5, res.Summary["all"].MRR)
}
