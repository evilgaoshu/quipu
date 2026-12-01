package index

import (
	"hash/fnv"
	"sort"
	"strings"

	"github.com/evilgaoshu/quipu/internal/textseg"
)

// sparseVectorName is the named sparse vector slot created on new Qdrant
// collections with modifier "idf" (Qdrant >= 1.10).
const sparseVectorName = "bm25"

// BM25-TF parameters used for client-side document sparse weights. Paired with
// Qdrant's server-side IDF modifier ln((N - df + 0.5) / (df + 0.5) + 1), the
// dot product approximates standard Okapi/Lucene BM25.
const (
	bm25K1    = 1.2
	bm25B     = 0.75
	bm25AvgDL = 32.0
)

// sparseVector is Qdrant's REST representation of a sparse vector.
type sparseVector struct {
	Indices []uint32  `json:"indices"`
	Values  []float32 `json:"values"`
}

func (s sparseVector) empty() bool { return len(s.Indices) == 0 }

// maxSparseCompoundPhrases mirrors internal/textseg's compound phrase cap for
// OR queries so Qdrant sparse queries stay bounded on long prompts.
const maxSparseCompoundPhrases = 8

// docSparseTokens segments document text using internal/textseg (CJK
// overlapping bigrams + ASCII/identifier runs) and appends lowercased compound
// identifier phrases so Qdrant sparse vectors match SQLite FTS5 tokenization
// and phrase matching identically. Multiplicity is preserved for BM25-TF.
func docSparseTokens(text string) []string {
	tokens := textseg.IndexTokens(text)
	if len(tokens) == 0 {
		return nil
	}
	phrases := textseg.CompoundPhrases(text)
	if len(phrases) == 0 {
		return tokens
	}
	out := make([]string, len(tokens), len(tokens)+len(phrases))
	copy(out, tokens)
	for _, p := range phrases {
		out = append(out, strings.ToLower(p))
	}
	return out
}

// querySparseTokens extracts normalized, stopword-filtered, capped query terms
// plus lowercased compound identifier phrases via internal/textseg so Qdrant
// sparse retrieval matches SQLite FTS5 MatchAnyQuery identically.
func querySparseTokens(query string) []string {
	terms := textseg.QueryTerms(query)
	if len(terms) == 0 {
		return nil
	}
	phrases := textseg.CompoundPhrases(query)
	if len(phrases) > maxSparseCompoundPhrases {
		phrases = phrases[:maxSparseCompoundPhrases]
	}
	out := make([]string, 0, len(terms)+len(phrases))
	for _, p := range phrases {
		out = append(out, strings.ToLower(p))
	}
	for _, t := range terms {
		out = append(out, strings.ToLower(t))
	}
	return out
}

// sparseTokenID deterministically maps a normalized token to a uint32 sparse
// dimension index using 32-bit FNV-1a.
func sparseTokenID(tok string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(tok))
	return h.Sum32()
}

// buildDocSparse computes a BM25-TF weighted sparse vector for a memory's text.
// Indices are strictly ascending and unique.
func buildDocSparse(text string) sparseVector {
	return buildDocSparseFromTokens(docSparseTokens(text))
}

func buildDocSparseFromTokens(tokens []string) sparseVector {
	if len(tokens) == 0 {
		return sparseVector{}
	}
	tf := make(map[uint32]int, len(tokens))
	for _, tok := range tokens {
		tf[sparseTokenID(tok)]++
	}
	indices := make([]uint32, 0, len(tf))
	for idx := range tf {
		indices = append(indices, idx)
	}
	sort.Slice(indices, func(i, j int) bool { return indices[i] < indices[j] })
	dl := float64(len(tokens))
	norm := bm25K1 * (1 - bm25B + bm25B*dl/bm25AvgDL)
	vals := make([]float32, len(indices))
	for i, idx := range indices {
		f := float64(tf[idx])
		vals[i] = float32((f * (bm25K1 + 1)) / (f + norm))
	}
	return sparseVector{Indices: indices, Values: vals}
}

// buildQuerySparse computes a query sparse vector (unit weight per unique term;
// Qdrant applies the IDF modifier server-side). Indices are strictly ascending.
func buildQuerySparse(query string) sparseVector {
	return buildQuerySparseFromTokens(querySparseTokens(query))
}

func buildQuerySparseFromTokens(tokens []string) sparseVector {
	if len(tokens) == 0 {
		return sparseVector{}
	}
	seen := make(map[uint32]struct{}, len(tokens))
	indices := make([]uint32, 0, len(tokens))
	for _, tok := range tokens {
		id := sparseTokenID(tok)
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		indices = append(indices, id)
	}
	sort.Slice(indices, func(i, j int) bool { return indices[i] < indices[j] })
	vals := make([]float32, len(indices))
	for i := range vals {
		vals[i] = 1.0
	}
	return sparseVector{Indices: indices, Values: vals}
}
