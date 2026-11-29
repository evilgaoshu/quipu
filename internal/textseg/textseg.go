// Package textseg prepares text for SQLite FTS5 keyword search.
//
// FTS5's unicode61 tokenizer splits on non-alphanumeric characters, which
// works for English but treats a whole run of Chinese/Japanese/Korean
// characters (no spaces) as one token, so CJK queries almost never match.
// SegmentForFTS rewrites every CJK run as space-separated overlapping
// bigrams ("提交信息" -> "提交 交信 信息"); a single-character run is kept as
// is. Non-CJK text is left unchanged. The same segmentation is applied to
// queries by MatchQuery, whose terms are AND-ed.
package textseg

import (
	"strings"
	"unicode"
)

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
		quoted[i] = `"` + strings.ReplaceAll(t, `"`, `""`) + `"`
	}
	return strings.Join(quoted, " AND ")
}
