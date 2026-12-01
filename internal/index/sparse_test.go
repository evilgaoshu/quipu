package index

import (
	"math"
	"slices"
	"testing"
)

func TestBuildDocSparseDeterministicAndSorted(t *testing.T) {
	a := buildDocSparse("SQLite busy_timeout(5000) 提交信息配置")
	b := buildDocSparse("SQLite busy_timeout(5000) 提交信息配置")
	if !slices.Equal(a.Indices, b.Indices) || !slices.Equal(a.Values, b.Values) {
		t.Fatalf("non-deterministic sparse vector: %+v vs %+v", a, b)
	}
	if len(a.Indices) == 0 || len(a.Indices) != len(a.Values) {
		t.Fatalf("invalid sparse vector: %+v", a)
	}
	for i := 1; i < len(a.Indices); i++ {
		if a.Indices[i] <= a.Indices[i-1] {
			t.Fatalf("indices not strictly ascending at %d: %v", i, a.Indices)
		}
	}
	for i, v := range a.Values {
		if v <= 0 || math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			t.Fatalf("bad weight at %d: %v", i, v)
		}
	}
}

func TestBuildDocSparseBM25Saturation(t *testing.T) {
	// Repeated occurrences of the same token should increase weight, but
	// sublinearly (BM25 saturation < k1+1).
	once := buildDocSparse("ERR_QUOTA_429 alpha beta gamma")
	twice := buildDocSparse("ERR_QUOTA_429 ERR_QUOTA_429 alpha beta gamma")
	five := buildDocSparse("ERR_QUOTA_429 ERR_QUOTA_429 ERR_QUOTA_429 ERR_QUOTA_429 ERR_QUOTA_429 alpha beta gamma")

	weightOf := func(sv sparseVector, tok string) float32 {
		id := sparseTokenID(tok)
		for i, idx := range sv.Indices {
			if idx == id {
				return sv.Values[i]
			}
		}
		t.Fatalf("token %q (id %d) missing from %+v", tok, id, sv)
		return 0
	}
	w1 := weightOf(once, "err")
	w2 := weightOf(twice, "err")
	w5 := weightOf(five, "err")
	if !(w1 < w2 && w2 < w5) {
		t.Errorf("expected w1 < w2 < w5, got %v, %v, %v", w1, w2, w5)
	}
	if w5 >= float32(bm25K1+1) {
		t.Errorf("expected saturation < %.2f, got %v", bm25K1+1, w5)
	}
}

func TestBuildSparseCJKAndCaseFolding(t *testing.T) {
	doc := buildDocSparse("提交信息要写 Conventional Commits")
	q := buildQuerySparse("提交信息 conventional")
	if doc.empty() || q.empty() {
		t.Fatalf("expected non-empty sparse vectors: doc=%+v q=%+v", doc, q)
	}
	// Every query index ("提交", "交信", "信息", "conventional") must exist in doc.
	docSet := map[uint32]bool{}
	for _, idx := range doc.Indices {
		docSet[idx] = true
	}
	for _, idx := range q.Indices {
		if !docSet[idx] {
			t.Errorf("query index %d missing in doc indices %v", idx, doc.Indices)
		}
	}
	// Query weights are all 1.0 and deduplicated.
	qDup := buildQuerySparse("conventional CONVENTIONAL conventional")
	if len(qDup.Indices) != 1 || qDup.Values[0] != 1.0 {
		t.Errorf("expected 1 deduplicated unit term, got %+v", qDup)
	}
}

func TestBuildSparseEmptyOrPunctuation(t *testing.T) {
	for _, s := range []string{"", "   ", "--- !@# $$$"} {
		if !buildDocSparse(s).empty() {
			t.Errorf("expected empty doc sparse for %q", s)
		}
		if !buildQuerySparse(s).empty() {
			t.Errorf("expected empty query sparse for %q", s)
		}
	}
}

func TestBuildSparseStopwordsAndCompoundPhrases(t *testing.T) {
	doc := buildDocSparse("Configure client_max_body_size to 20m in nginx for ALM-7714.")
	q := buildQuerySparse("what is the client_max_body_size for ALM-7714?")

	hasIdx := func(sv sparseVector, tok string) bool {
		id := sparseTokenID(tok)
		for _, idx := range sv.Indices {
			if idx == id {
				return true
			}
		}
		return false
	}

	// Compound phrases are hashed identically in both doc and query sparse vectors
	// and never collide with single tokens because they contain spaces.
	for _, phrase := range []string{"client max body size", "alm 7714"} {
		if !hasIdx(doc, phrase) {
			t.Errorf("doc sparse missing compound phrase %q", phrase)
		}
		if !hasIdx(q, phrase) {
			t.Errorf("query sparse missing compound phrase %q", phrase)
		}
	}

	// Stopwords are filtered out of query sparse vectors.
	for _, stop := range []string{"what", "is", "the", "for"} {
		if hasIdx(q, stop) {
			t.Errorf("stopword %q leaked into query sparse vector", stop)
		}
	}

	// All-stopword query falls back instead of returning empty.
	if buildQuerySparse("is it not the").empty() {
		t.Error("all-stopword query returned empty sparse vector")
	}
}
