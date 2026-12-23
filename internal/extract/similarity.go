package extract

// The comparisons apply uses, exported for callers of internal/digest, which
// takes their results as input.

// Keyword-mode similarity thresholds (term Jaccard).
const (
	KeywordDuplicateThreshold = keywordDuplicate
	KeywordConflictThreshold  = keywordConflict
)

// MaterialChange reports whether two similar memories differ in a material
// token (numbers, flags, paths, tools, negations, ...).
func MaterialChange(oldText, newText string) bool { return hasMaterialChange(oldText, newText) }

// TermSet returns the lower-cased search terms of s.
func TermSet(s string) map[string]bool { return termSet(s) }

// Jaccard is the overlap of two term sets (0 when either is empty).
func Jaccard(a, b map[string]bool) float64 { return jaccard(a, b) }
