package retrieval

import (
	"fmt"
	"os"
	"testing"

	"github.com/evilgaoshu/quipu/evals/evalkit"
)

// Baselines of the CI regression on the 70/51 dataset (live results,
// docs/research/embedding.md: hybrid 0.931 / 0.920, keyword 0.559 / 0.528),
// with a little headroom.
const (
	minHybridRecall5  = 0.92
	minHybridMRR      = 0.90
	minKeywordRecall5 = 0.55
	minKeywordMRR     = 0.50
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

	pureVec, oldHybrid := runVectorAndOldHybrid(t, "pure-vector+old-hybrid", 0.5, mems, queries, evalkit.WithProvider(p, false, true))
	results := map[string]configResult{
		"pure-vector":    pureVec,
		"old-hybrid-and": oldHybrid,
		"hybrid":         runEval(t, "hybrid", 0.5, mems, queries, evalkit.WithProvider(p, false, true)),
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
// Keyword-only modes.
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

	pureVec, oldHybrid := runVectorAndOldHybrid(t, "pure-vector+old-hybrid", 0.5, mems, queries, evalkit.WithProvider(p, false, true))
	results := map[string]configResult{
		"pure-vector":    pureVec,
		"old-hybrid-and": oldHybrid,
		"hybrid":         runEval(t, "hybrid", 0.5, mems, queries, evalkit.WithProvider(p, false, true)),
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
	h := results["hybrid"].Summary["all"]
	if h.Recall5 < 0.80 || h.MRR < 0.70 {
		t.Errorf("hard hybrid below floor: recall@5 %.3f (min 0.80), MRR %.3f (min 0.70)", h.Recall5, h.MRR)
	}
	sem := results["hybrid"].Summary["semantic_paraphrase"]
	if sem.Recall5 < 0.85 {
		t.Errorf("hard semantic_paraphrase regressed: recall@5 %.3f (min 0.85)", sem.Recall5)
	}
}
