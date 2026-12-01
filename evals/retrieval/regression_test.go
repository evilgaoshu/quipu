package retrieval

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/evals/evalkit"
	"github.com/evilgaoshu/quipu/internal/config"
)

// Baselines of the CI regression on the 70/51 dataset (hybrid >= 0.92/0.90,
// keyword >= 0.55/0.50) and the 400/150 hard dataset (new hybrid clearly
// beats pure vector while keeping semantic paraphrase recall strong).
const (
	minHybridRecall5      = 0.92
	minHybridMRR          = 0.90
	minKeywordRecall5     = 0.55
	minKeywordMRR         = 0.50
	minHardHybridRecall5  = 0.95
	minHardHybridMRR      = 0.94
	minHardHybridHit1     = 0.92
	minHardSemanticRecall = 0.90
)

// TestRetrievalRegression runs the real internal/search, in hybrid mode
// with the committed gemini-embedding-2 vectors (served by a fake
// provider, no network) and in keyword mode, and checks recall@5 and MRR
// against the baselines.
func TestRetrievalRegression(t *testing.T) {
	var fx evalkit.Embeddings
	if err := evalkit.LoadGz(FixturePath, &fx); err != nil {
		t.Fatal(err)
	}
	p := evalkit.NewProvider(&fx)
	defer p.Close()
	p.Strict = true
	mems, queries := dataset(t)

	pureVec, oldHybrid, newHybrid := runVectorSuite(t, "70/51", 0.5, mems, queries, nil, evalkit.WithProvider(p, false, true))
	results := map[string]configResult{
		"pure-vector":    pureVec,
		"old-hybrid-and": oldHybrid,
		"hybrid":         newHybrid,
		"keyword":        runEvalFast(t, "keyword", 0.5, mems, queries),
	}
	if miss := p.Missing(); len(miss) > 0 {
		t.Fatalf("%d texts are not in %s (dataset changed? re-record with QUIPU_EVAL_RECORD=1, see docs/evals.md), e.g. %q",
			len(miss), FixturePath, miss[0])
	}
	order := []string{"pure-vector", "old-hybrid-and", "hybrid", "keyword"}
	h, k := results["hybrid"].Summary["all"], results["keyword"].Summary["all"]
	md := fmt.Sprintf("### Retrieval regression (70/51 baseline)\n\n%d memories, %d queries (synthetic dataset by the Quipu authors), %s vectors from the fixture (%s).\n\n%s\n#### FTS hit diagnostics (70/51)\n\n%s\n"+
		"Thresholds: hybrid recall@5 >= %.2f, MRR >= %.2f; keyword recall@5 >= %.2f, MRR >= %.2f.\n",
		len(mems), len(queries), fx.Model, fx.Generated, table(order, results), ftsDiagTable(order, results),
		minHybridRecall5, minHybridMRR, minKeywordRecall5, minKeywordMRR)
	evalkit.Summary(t, md)
	if results["hybrid"].Mode != "hybrid" || results["keyword"].Mode != "keyword" {
		t.Fatalf("modes: %s / %s", results["hybrid"].Mode, results["keyword"].Mode)
	}
	if h.Recall5 < minHybridRecall5 || h.MRR < minHybridMRR {
		t.Errorf("hybrid regressed: recall@5 %.3f (min %.2f), MRR %.3f (min %.2f)", h.Recall5, minHybridRecall5, h.MRR, minHybridMRR)
	}
	if k.Recall5 < minKeywordRecall5 || k.MRR < minKeywordMRR {
		t.Errorf("keyword regressed: recall@5 %.3f (min %.2f), MRR %.3f (min %.2f)", k.Recall5, minKeywordRecall5, k.MRR, minKeywordMRR)
	}
}

// TestRetrievalHardRegression runs the harder 400-memory / 150-query eval set
// offline using the committed gemini-embedding-2 fixture (no network calls).
// It reports per-category recall@5, MRR, hit@1, avoid@1, and per-query FTS hit
// count diagnostics across Pure Vector, Old Hybrid (AND), Current Hybrid, and
// Keyword-only modes, and verifies new hybrid clearly outperforms pure vector.
func TestRetrievalHardRegression(t *testing.T) {
	if _, err := os.Stat(HardFixturePath); os.IsNotExist(err) {
		t.Fatalf("%s missing (record with QUIPU_EVAL_RECORD=1 go test -tags live -run TestRecordHardRetrievalFixture ./evals/retrieval/)", HardFixturePath)
	}
	var fx evalkit.Embeddings
	if err := evalkit.LoadGz(HardFixturePath, &fx); err != nil {
		t.Fatal(err)
	}
	p := evalkit.NewProvider(&fx)
	defer p.Close()
	p.Strict = true
	mems, queries := hardDataset(t)

	pureVec, oldHybrid, newHybrid := runVectorSuite(t, "hard", 0.5, mems, queries, nil, evalkit.WithProvider(p, false, true))
	results := map[string]configResult{
		"pure-vector":    pureVec,
		"old-hybrid-and": oldHybrid,
		"hybrid":         newHybrid,
		"keyword":        runEvalFast(t, "keyword", 0.5, mems, queries),
	}
	if miss := p.Missing(); len(miss) > 0 {
		t.Fatalf("%d texts are not in %s (re-record with QUIPU_EVAL_RECORD=1), e.g. %q",
			len(miss), HardFixturePath, miss[0])
	}
	order := []string{"pure-vector", "old-hybrid-and", "hybrid", "keyword"}
	md := fmt.Sprintf("### Retrieval regression (hard 400/150)\n\n%d memories, %d queries (5 categories: near_miss, keyword_adv, mixed_zh_en, outdated_conflict, semantic_paraphrase), %s vectors from the fixture (%s).\n\n%s\n#### Per-category R@5 / MRR / Hit@1 (hard 400/150)\n\n%s\n#### FTS hit diagnostics (hard 400/150)\n\n%s\n",
		len(mems), len(queries), fx.Model, fx.Generated, hardTable(order, results), hardCategoryTable(order, results), ftsDiagTable(order, results))
	evalkit.Summary(t, md)

	for _, name := range order {
		if leaks := results[name].ArchivedLeaks; len(leaks) > 0 {
			t.Errorf("%s leaked archived memories into active-only search: %v", name, leaks)
		}
	}
	pv := results["pure-vector"].Summary["all"]
	h := results["hybrid"].Summary["all"]
	if h.Recall5 < minHardHybridRecall5 || h.MRR < minHardHybridMRR || h.Hit1 < minHardHybridHit1 {
		t.Errorf("hard hybrid below floor: recall@5 %.3f (min %.2f), MRR %.3f (min %.2f), hit@1 %.3f (min %.2f)",
			h.Recall5, minHardHybridRecall5, h.MRR, minHardHybridMRR, h.Hit1, minHardHybridHit1)
	}
	if h.Recall5 <= pv.Recall5+0.03 || h.MRR <= pv.MRR+0.05 || h.Hit1 <= pv.Hit1+0.05 {
		t.Errorf("hard hybrid must clearly beat pure-vector: hybrid=%.3f/%.3f/%.3f vs pure-vector=%.3f/%.3f/%.3f",
			h.Recall5, h.MRR, h.Hit1, pv.Recall5, pv.MRR, pv.Hit1)
	}
	sem := results["hybrid"].Summary["semantic_paraphrase"]
	if sem.Recall5 < minHardSemanticRecall {
		t.Errorf("hard semantic_paraphrase regressed: recall@5 %.3f (min %.2f)", sem.Recall5, minHardSemanticRecall)
	}
}

// TestRetrievalFTSWeightSensitivity verifies that fts_weight meaningfully
// affects hybrid retrieval results across both 70/51 and 400/150 datasets
// (fixing the v1.0 bug where fts_weight 1e-9 / 0.5 / 1.0 were identical).
func TestRetrievalFTSWeightSensitivity(t *testing.T) {
	weights := []float64{1e-9, 0.3, 0.5, 0.8, 1.0}
	sweep := func(t *testing.T, label, fixturePath string, load func(testing.TB) ([]memoryRow, []queryRow), isHard bool) map[float64]configResult {
		t.Helper()
		var fx evalkit.Embeddings
		if err := evalkit.LoadGz(fixturePath, &fx); err != nil {
			t.Fatal(err)
		}
		p := evalkit.NewProvider(&fx)
		defer p.Close()
		p.Strict = true
		mems, queries := load(t)

		env := evalkit.NewEnv(t, func(c *config.Config) {
			c.Search.QueryTimeout = config.Duration(30 * time.Second)
		}, evalkit.WithProvider(p, false, true))
		defer env.Close()
		lc := loadCorpus(t, env, label, mems)

		resByName := make(map[string]configResult, len(weights))
		resByWeight := make(map[float64]configResult, len(weights))
		order := make([]string, 0, len(weights))
		for _, w := range weights {
			name := fmt.Sprintf("fts_weight=%g", w)
			eng := newEvalEngine(t, env, "", w)
			r := evalLoadedWithEngine(t, env, eng, lc, name, strategyEngine, queries, false)
			resByName[name] = r
			resByWeight[w] = r
			order = append(order, name)
		}
		if isHard {
			t.Logf("\n### fts_weight sensitivity (%s)\n\n%s\n%s", label, hardTable(order, resByName), hardCategoryTable(order, resByName))
		} else {
			t.Logf("\n### fts_weight sensitivity (%s)\n\n%s", label, table(order, resByName))
		}
		return resByWeight
	}

	base := sweep(t, "70/51", FixturePath, dataset, false)
	hard := sweep(t, "hard 400/150", HardFixturePath, hardDataset, true)

	// Verify fts_weight=0.5 genuinely changes results vs 1e-9 on both sets.
	if base[0.5].Summary["all"].Recall5 == base[1e-9].Summary["all"].Recall5 &&
		base[0.5].Summary["all"].MRR == base[1e-9].Summary["all"].MRR {
		t.Errorf("70/51: fts_weight=0.5 had no effect vs 1e-9 (both %.3f/%.3f)",
			base[0.5].Summary["all"].Recall5, base[0.5].Summary["all"].MRR)
	}
	hDef, hLow := hard[0.5].Summary["all"], hard[1e-9].Summary["all"]
	if hDef.Recall5 <= hLow.Recall5+0.03 || hDef.MRR <= hLow.MRR+0.05 || hDef.Hit1 <= hLow.Hit1+0.05 {
		t.Errorf("hard 400/150: fts_weight=0.5 (%.3f/%.3f/%.3f) did not clearly beat 1e-9 (%.3f/%.3f/%.3f)",
			hDef.Recall5, hDef.MRR, hDef.Hit1, hLow.Recall5, hLow.MRR, hLow.Hit1)
	}
}
