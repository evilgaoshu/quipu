// Package textseg prepares text for SQLite FTS5 and Qdrant sparse keyword
// search.
//
// FTS5's unicode61 tokenizer splits on non-alphanumeric characters, which
// works for English but treats a whole run of Chinese/Japanese/Korean
// characters (no spaces) as one token, so CJK queries almost never match.
// SegmentForFTS rewrites every CJK run as space-separated overlapping
// bigrams ("提交信息" -> "提交 交信 信息"); a single-character run is kept as
// is. Non-CJK text is left unchanged.
//
// MatchQuery builds an AND expression over all terms (used for exact filters
// and the exact pass of keyword-only search). MatchAnyQuery builds a
// stopword-filtered OR expression with compound identifier phrases (used by
// hybrid search and keyword-only OR fallback). IndexTokens and QueryTerms
// expose the same tokenization to sparse-vector backends such as Qdrant.
package textseg

import (
	"sort"
	"strings"
	"unicode"
)

// MaxQueryTerms caps the number of terms emitted by QueryTerms / MatchAnyQuery
// so long prompts (up to search.MaxQueryLength) stay fast and bounded in both
// SQLite FTS5 and Qdrant sparse queries.
const MaxQueryTerms = 32

// IsCJK reports whether r belongs to a script written without spaces
// between words (Han, Hiragana, Katakana, Hangul).
func IsCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r)
}

// SegmentForFTS returns text with CJK runs replaced by overlapping bigrams,
// separated from neighbouring text by spaces. It is the value stored in
// memories.content_fts.
func SegmentForFTS(text string) string {
	var (
		b   strings.Builder
		run []rune
	)
	b.Grow(len(text) * 2)
	flush := func() {
		if len(run) == 0 {
			return
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		if len(run) == 1 {
			b.WriteRune(run[0])
		} else {
			for i := 0; i+1 < len(run); i++ {
				if i > 0 {
					b.WriteByte(' ')
				}
				b.WriteRune(run[i])
				b.WriteRune(run[i+1])
			}
		}
		b.WriteByte(' ')
		run = run[:0]
	}
	for _, r := range text {
		if IsCJK(r) {
			run = append(run, r)
			continue
		}
		flush()
		b.WriteRune(r)
	}
	flush()
	return strings.TrimSpace(collapseSpaces(b.String()))
}

// collapseSpaces turns runs of ASCII spaces we inserted into single spaces
// without touching other whitespace (newlines stay as separators).
func collapseSpaces(s string) string {
	if !strings.Contains(s, "  ") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := false
	for _, r := range s {
		if r == ' ' {
			if prevSpace {
				continue
			}
			prevSpace = true
		} else {
			prevSpace = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Terms segments a query and splits it into the tokens unicode61 would
// produce: maximal runs of letters, digits and marks.
func Terms(query string) []string {
	seg := SegmentForFTS(query)
	var terms []string
	seen := map[string]bool{}
	for _, t := range strings.FieldsFunc(seg, func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r))
	}) {
		k := strings.ToLower(t)
		if seen[k] {
			continue
		}
		seen[k] = true
		terms = append(terms, t)
	}
	return terms
}

// MatchQuery builds an FTS5 MATCH expression for a free-text query: every
// term is quoted (so FTS5 operators in user input are inert) and the terms
// are AND-ed. It returns "" when the query has no searchable terms; callers
// must then skip the FTS leg instead of running MATCH.
func MatchQuery(query string) string {
	terms := Terms(query)
	if len(terms) == 0 {
		return ""
	}
	quoted := make([]string, len(terms))
	for i, t := range terms {
		quoted[i] = quoteFTS(t)
	}
	return strings.Join(quoted, " AND ")
}

// maxCompoundPhrases caps the number of compound identifier phrases added to
// an FTS5 OR expression on long prompts.
const maxCompoundPhrases = 8

// MatchAnyQuery builds a stopword-filtered FTS5 MATCH expression whose terms
// (and extracted compound identifier phrases) are OR-ed and ranked by bm25.
// Every term and phrase is quoted so FTS5 operators in user input are inert.
// It returns "" when the query has no searchable terms.
func MatchAnyQuery(query string) string {
	terms := QueryTerms(query)
	if len(terms) == 0 {
		return ""
	}
	phrases := CompoundPhrases(query)
	if len(phrases) > maxCompoundPhrases {
		phrases = phrases[:maxCompoundPhrases]
	}
	parts := make([]string, 0, len(phrases)+len(terms))
	seen := make(map[string]bool, len(phrases)+len(terms))
	for _, p := range phrases {
		k := strings.ToLower(p)
		if seen[k] {
			continue
		}
		seen[k] = true
		parts = append(parts, quoteFTS(p))
	}
	for _, t := range terms {
		k := strings.ToLower(t)
		if seen[k] {
			continue
		}
		seen[k] = true
		parts = append(parts, quoteFTS(t))
	}
	return strings.Join(parts, " OR ")
}

func quoteFTS(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func isTokenRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r)
}

// IndexTokens returns all lowercased unicode61 tokens of SegmentForFTS(text)
// with multiplicity preserved (for BM25 term-frequency counting in sparse
// vector backends and exact token-boundary matching).
func IndexTokens(text string) []string {
	seg := SegmentForFTS(text)
	raw := strings.FieldsFunc(seg, func(r rune) bool { return !isTokenRune(r) })
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, len(raw))
	for i, t := range raw {
		out[i] = strings.ToLower(t)
	}
	return out
}

// QueryTerms extracts deduplicated, stopword-filtered query terms for OR and
// sparse-vector search. High-noise CJK particles are treated as boundaries
// before bigramming so they do not pollute adjacent bigrams. If every term is
// a stopword, QueryTerms falls back to Terms(query). Queries with more than
// MaxQueryTerms unique terms are capped, prioritizing identifier-like and
// longer terms.
func QueryTerms(query string) []string {
	raw := Terms(stripCJKParticles(query))
	var out []string
	if len(raw) > 0 {
		out = make([]string, 0, len(raw))
		for _, t := range raw {
			if IsStopword(t) {
				continue
			}
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		out = Terms(query)
	}
	if len(out) <= MaxQueryTerms {
		return out
	}
	return capQueryTerms(out, MaxQueryTerms)
}

func capQueryTerms(terms []string, limit int) []string {
	type ranked struct {
		idx  int
		tier int
		n    int
	}
	r := make([]ranked, len(terms))
	for i, t := range terms {
		tier := 2
		if IsIdentToken(t) {
			tier = 0
		} else if isPureASCII(t) && len(t) >= 3 {
			tier = 1
		}
		r[i] = ranked{idx: i, tier: tier, n: len(t)}
	}
	sort.Slice(r, func(a, b int) bool {
		if r[a].tier != r[b].tier {
			return r[a].tier < r[b].tier
		}
		if r[a].n != r[b].n {
			return r[a].n > r[b].n
		}
		return r[a].idx < r[b].idx
	})
	keep := r[:limit]
	sort.Slice(keep, func(a, b int) bool { return keep[a].idx < keep[b].idx })
	out := make([]string, limit)
	for i, k := range keep {
		out[i] = terms[k.idx]
	}
	return out
}

func isPureASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 128 {
			return false
		}
	}
	return len(s) > 0
}

// IsIdentToken reports whether tok looks like a code symbol, error code, or
// version/alphanumeric identifier (ALL_CAPS with len >= 5 such as
// ECONNREFUSED, CamelCase such as SetMaxOpenConns or IDCard, or mixed ASCII
// letters and digits such as E4096, v2, sha256, 04c).
func IsIdentToken(tok string) bool {
	if len(tok) == 0 {
		return false
	}
	var hasUpper, hasLower, hasDigit bool
	for _, r := range tok {
		if r >= 128 {
			return false
		}
		switch {
		case unicode.IsUpper(r):
			hasUpper = true
		case unicode.IsLower(r):
			hasLower = true
		case unicode.IsDigit(r):
			hasDigit = true
		}
	}
	if hasUpper && !hasLower && len(tok) >= 5 {
		return true
	}
	if hasUpper && hasLower {
		for _, r := range tok[1:] {
			if unicode.IsUpper(r) {
				return true
			}
		}
	}
	return (hasUpper || hasLower) && hasDigit
}

// CompoundPhrases extracts space-joined multi-part identifier, file-path,
// flag, or code phrases joined by '_', '.', '-', '/', or ':' (for example
// "client_max_body_size" -> "client max body size", "ALM-7714" -> "ALM 7714",
// "src/api/request.ts" -> "src api request ts"). Non-CJK spans are scanned so
// identifiers adjacent to CJK text without spaces are still detected.
func CompoundPhrases(text string) []string {
	var out []string
	seen := map[string]bool{}
	spans := strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || IsCJK(r)
	})
	for _, span := range spans {
		span = strings.Trim(span, "`'\"()[]{},;!?。，！？：:")
		if !strings.ContainsAny(span, "_./-:") {
			continue
		}
		parts := strings.FieldsFunc(span, func(r rune) bool { return !isTokenRune(r) })
		if len(parts) < 2 {
			continue
		}
		alnum := 0
		for _, p := range parts {
			alnum += len(p)
		}
		if alnum < 3 {
			continue
		}
		phrase := strings.Join(parts, " ")
		k := strings.ToLower(phrase)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, phrase)
	}
	return out
}

// IsStopword reports whether term is a high-frequency English or CJK function
// word that adds noise to OR / sparse keyword queries.
func IsStopword(term string) bool {
	if term == "" {
		return false
	}
	if enStopwords[strings.ToLower(term)] {
		return true
	}
	return zhStopwords[term]
}

func stripCJKParticles(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '的', '了', '吗', '呢', '吧', '啊', '呀', '啦':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

var enStopwords = map[string]bool{
	"a": true, "an": true, "the": true, "and": true, "or": true, "but": true,
	"in": true, "on": true, "at": true, "to": true, "for": true, "of": true,
	"with": true, "by": true, "from": true, "as": true, "into": true, "about": true,
	"is": true, "are": true, "was": true, "were": true, "be": true, "been": true, "being": true,
	"am": true, "have": true, "has": true, "had": true, "do": true, "does": true, "did": true,
	"will": true, "would": true, "could": true, "should": true, "may": true, "might": true, "must": true, "can": true,
	"i": true, "you": true, "we": true, "they": true, "he": true, "she": true, "it": true,
	"my": true, "your": true, "our": true, "their": true, "me": true, "us": true, "them": true,
	"this": true, "that": true, "these": true, "those": true,
	"what": true, "which": true, "who": true, "where": true, "when": true, "why": true, "how": true,
	"if": true, "then": true, "than": true, "so": true, "not": true, "no": true, "nor": true,
	"all": true, "any": true, "some": true, "each": true, "every": true, "just": true, "only": true,
	"up": true, "out": true, "off": true, "over": true, "after": true, "before": true,
	"don": true, "doesn": true, "didn": true, "won": true, "isn": true, "aren": true, "wasn": true, "weren": true,
	"t": true, "s": true, "re": true, "ve": true, "ll": true, "d": true, "m": true,
}

var zhStopwords = map[string]bool{
	"的": true, "了": true, "在": true, "是": true, "我": true, "有": true, "和": true, "就": true,
	"不": true, "都": true, "一": true, "上": true, "也": true, "很": true, "到": true, "说": true,
	"要": true, "去": true, "你": true, "会": true, "着": true, "没有": true, "什么": true, "怎么": true,
	"怎样": true, "如何": true, "为什么": true, "为什": true, "可以": true, "能够": true, "需要": true,
	"不要": true, "不能": true, "不是": true, "是否": true, "吗": true, "呢": true, "吧": true, "啊": true,
	"把": true, "被": true, "让": true, "给": true, "用": true, "里": true, "中": true, "下": true,
	"一下": true, "一个": true, "这个": true, "那个": true, "哪些": true, "哪个": true,
}
