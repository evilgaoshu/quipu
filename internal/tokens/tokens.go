// Package tokens estimates LLM token counts without a tokenizer.
//
// Injection budgets and extraction chunking only need a stable, slightly
// pessimistic estimate. Measured against common BPE tokenizers, English
// and code average about four characters per token, while CJK text is
// close to one token per character (often a little less), so the two are
// counted separately.
package tokens

import "unicode"

// Estimate returns the approximate number of tokens in s.
func Estimate(s string) int {
	cjk, other := 0, 0
	for _, r := range s {
		if IsCJK(r) {
			cjk++
		} else {
			other++
		}
	}
	return cjk + (other+3)/4
}

// IsCJK reports Han, kana, Hangul and full-width punctuation, which
// tokenize at roughly one token per character.
func IsCJK(r rune) bool {
	switch {
	case unicode.Is(unicode.Han, r), unicode.Is(unicode.Hiragana, r), unicode.Is(unicode.Katakana, r),
		unicode.Is(unicode.Hangul, r):
		return true
	case r >= 0x3000 && r <= 0x303F: // CJK symbols and punctuation
		return true
	case r >= 0xFF00 && r <= 0xFFEF: // full-width forms
		return true
	}
	return false
}
