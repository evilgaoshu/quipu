package retrieval

import (
	"fmt"
	"testing"

	"github.com/evilgaoshu/quipu/evals/evalkit"
)

// Baselines of the CI regression (live results, docs/research/embedding.md:
// hybrid 0.931 / 0.920, keyword 0.559 / 0.528), with a little headroom.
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

	results := map[string]configResult{
		"hybrid":  runEval(t, "hybrid", 0.5, mems, queries, evalkit.WithProvider(p, false, true)),
		"keyword": runEval(t, "keyword", 0.5, mems, queries),
	}
	if miss := p.Missing(); len(miss) > 0 {
		t.Fatalf("%d texts are not in %s (dataset changed? re-record with QUIPU_EVAL_RECORD=1, see docs/evals.md), e.g. %q",
			len(miss), FixturePath, miss[0])
	}
	order := []string{"hybrid", "keyword"}
	h, k := results["hybrid"].Summary["all"], results["keyword"].Summary["all"]
	md := fmt.Sprintf("### Retrieval regression\n\n%d memories, %d queries (synthetic dataset by the Quipu authors), %s vectors from the fixture (%s).\n\n%s\n"+
		"Thresholds: hybrid recall@5 >= %.2f, MRR >= %.2f; keyword recall@5 >= %.2f, MRR >= %.2f.\n",
		len(mems), len(queries), fx.Model, fx.Generated, table(order, results), minHybridRecall5, minHybridMRR, minKeywordRecall5, minKeywordMRR)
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
