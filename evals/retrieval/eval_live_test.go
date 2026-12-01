//go:build live

// Live retrieval eval through the real Go stack (service -> outbox -> job
// worker -> provider -> vector index -> internal/search), against the model
// gateway in ~/.config/quipu/dev.env:
//
//	go test -tags live -run TestRetrievalEval -v ./evals/retrieval/
//	go test -tags live -run TestRetrievalHardEval -v ./evals/retrieval/
//
// Re-recording offline fixtures:
//
//	QUIPU_EVAL_RECORD=1 go test -tags live -run TestRecordRetrievalFixture -v ./evals/retrieval/
//	QUIPU_EVAL_RECORD=1 go test -tags live -run TestRecordHardRetrievalFixture -v ./evals/retrieval/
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
	strategy  evalStrategy
	ftsWeight float64
}

func liveEmbedding(env provider.TestEnv, prov string) func(*config.Config) {
	return func(c *config.Config) {
		if prov == "" {
			return
		}
		c.Embedding = config.EmbeddingConfig{
			Provider: prov, BaseURL: env.BaseURL, APIKey: env.APIKey,
			Model: env.EmbedModel, Dim: 768, Timeout: config.Duration(60 * time.Second),
		}
	}
}

func TestRetrievalEval(t *testing.T) {
	env, ok := provider.LoadTestEnv()
	if !ok {
		t.Skip("QUIPU_TEST_BASE_URL / QUIPU_TEST_API_KEY not set")
	}
	mems, queries := dataset(t)
	configs := []evalConfig{
		{"hybrid-768 (default, fts_weight 0.5)", provider.Gemini, strategyEngine, 0.5},
		{"hybrid-768 (fts_weight 1.0)", provider.Gemini, strategyEngine, 1.0},
		{"old-hybrid-and-768 (fts_weight 0.5)", provider.Gemini, strategyOldHybridAND, 0.5},
		{"dense-768 (pure vector)", provider.Gemini, strategyPureVector, 0.5},
		{"hybrid-768 via openai format", provider.OpenAI, strategyEngine, 0.5},
		{"keyword only (no embedding)", "", strategyEngine, 0.5},
	}
	results := map[string]configResult{}
	var order []string
	only := os.Getenv("QUIPU_EVAL_ONLY") // substring filter on config names
	for _, c := range configs {
		if only != "" && !strings.Contains(c.name, only) {
			continue
		}
		results[c.name] = runEvalWithStrategy(t, c.name, c.strategy, c.ftsWeight, mems, queries, liveEmbedding(env, c.provider))
		order = append(order, c.name)
	}
	tbl := table(order, results)
	ftsTbl := ftsDiagTable(order, results)
	t.Log("\n" + tbl + "\n" + ftsTbl)
	if os.Getenv("QUIPU_EVAL_WRITE_REPORT") != "" {
		date := time.Now().UTC().Format("2006-01-02")
		out, _ := json.MarshalIndent(map[string]any{
			"dataset": map[string]int{"memories": len(mems), "queries": len(queries)},
			"model":   env.EmbedModel, "dim": 768, "results": results, "table": tbl, "fts_table": ftsTbl, "date": date,
		}, "", "  ")
		if err := os.WriteFile("results-go.json", append(out, '\n'), 0o644); err != nil {
			t.Error(err)
		}
		report := fmt.Sprintf("# Retrieval eval (live)\n\nDate: %s. Embedding model: %s, 768 dimensions. Dataset: %d memories, %d queries "+
			"(synthetic, written by the Quipu authors; see docs/research/embedding.md).\n\n%s\n## FTS hit diagnostics\n\n%s",
			date, env.EmbedModel, len(mems), len(queries), tbl, ftsTbl)
		if err := os.WriteFile("../reports/retrieval-live.md", []byte(report), 0o644); err != nil {
			t.Error(err)
		}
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

// TestRetrievalHardEval runs the 400-memory / 150-query hard eval against the
// live embedding gateway across Pure Vector, Old Hybrid (AND), Current Hybrid,
// and Keyword-only modes.
func TestRetrievalHardEval(t *testing.T) {
	env, ok := provider.LoadTestEnv()
	if !ok {
		t.Skip("QUIPU_TEST_BASE_URL / QUIPU_TEST_API_KEY not set")
	}
	mems, queries := hardDataset(t)
	configs := []evalConfig{
		{"dense-768 (pure vector)", provider.Gemini, strategyPureVector, 0.5},
		{"old-hybrid-and-768 (fts_weight 0.5)", provider.Gemini, strategyOldHybridAND, 0.5},
		{"hybrid-768 (default, fts_weight 0.5)", provider.Gemini, strategyEngine, 0.5},
		{"hybrid-768 (fts_weight 1.0)", provider.Gemini, strategyEngine, 1.0},
		{"keyword only (no embedding)", "", strategyEngine, 0.5},
	}
	results := map[string]configResult{}
	var order []string
	only := os.Getenv("QUIPU_EVAL_ONLY")
	for _, c := range configs {
		if only != "" && !strings.Contains(c.name, only) {
			continue
		}
		results[c.name] = runEvalWithStrategy(t, c.name, c.strategy, c.ftsWeight, mems, queries, liveEmbedding(env, c.provider))
		order = append(order, c.name)
	}
	tbl := hardTable(order, results)
	ftsTbl := ftsDiagTable(order, results)
	t.Log("\n" + tbl + "\n" + ftsTbl)
}

// TestRecordRetrievalFixture embeds every text of the 70/51 dataset through the
// live gateway and writes FixturePath.
func TestRecordRetrievalFixture(t *testing.T) {
	recordFixture(t, FixturePath, dataset)
}

// TestRecordHardRetrievalFixture embeds every active memory and query of the
// 400/150 hard dataset through the live gateway and writes HardFixturePath.
func TestRecordHardRetrievalFixture(t *testing.T) {
	recordFixture(t, HardFixturePath, hardDataset)
}

func recordFixture(t *testing.T, outPath string, load func(testing.TB) ([]memoryRow, []queryRow)) {
	t.Helper()
	if os.Getenv("QUIPU_EVAL_RECORD") == "" {
		t.Skip("set QUIPU_EVAL_RECORD=1 to re-record the fixture")
	}
	env, ok := provider.LoadTestEnv()
	if !ok {
		t.Skip("QUIPU_TEST_BASE_URL / QUIPU_TEST_API_KEY not set")
	}
	up, err := provider.NewEmbedder(provider.Settings{
		Kind: provider.KindEmbedding, Provider: provider.Gemini,
		BaseURL: env.BaseURL, APIKey: env.APIKey,
		Model: env.EmbedModel, Dim: 768,
		Timeout: 60 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	fx := evalkit.NewEmbeddings(env.EmbedModel, 768, time.Now().UTC().Format("2006-01-02"))
	p := evalkit.NewProvider(fx)
	defer p.Close()
	p.Upstream = up
	mems, queries := load(t)
	res := runEval(t, "record", 0.5, mems, queries, evalkit.WithProvider(p, false, true))
	if err := evalkit.SaveGz(outPath, fx); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s: %d texts; hybrid recall@5 %.3f MRR %.3f hit@1 %.3f",
		outPath, fx.Len(), res.Summary["all"].Recall5, res.Summary["all"].MRR, res.Summary["all"].Hit1)
}
