package routeb

import (
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/evilgaoshu/quipu/internal/textseg"
)

// OverlapStatus classifies how a generated rule line relates to content
// already present in the repository's CLAUDE.md / AGENTS.md at that commit.
type OverlapStatus string

const (
	OverlapExactOrNearDup OverlapStatus = "exact_or_near_dup"
	OverlapPartial        OverlapStatus = "partial_overlap"
	OverlapNovel          OverlapStatus = "novel"
)

// RuleLine is one meaningful line or bullet parsed from an existing rule file.
type RuleLine struct {
	File    string          `json:"file"`
	LineNo  int             `json:"line_no"`
	Section string          `json:"section"`
	Text    string          `json:"text"`
	Norm    string          `json:"-"`
	Terms   map[string]bool `json:"-"`
}

// OverlapResult captures the best match between a generated rule line and
// existing repository rule files at the day's commit.
type OverlapResult struct {
	Status      OverlapStatus `json:"status"`
	Score       float64       `json:"score"`
	Containment float64       `json:"containment"`
	Jaccard     float64       `json:"jaccard"`
	BestFile    string        `json:"best_file,omitempty"`
	BestLineNo  int           `json:"best_line_no,omitempty"`
	BestSection string        `json:"best_section,omitempty"`
	BestLine    string        `json:"best_line,omitempty"`
	SharedTerms []string      `json:"shared_terms,omitempty"`
}

var (
	reQuipuComment = regexp.MustCompile(`\s*<!--\s*quipu:[^>]*-->\s*$`)
	reMarkdownMark = regexp.MustCompile("[`*_~#\\[\\]()>|]")
	reSpaces       = regexp.MustCompile(`\s+`)
)

// ParseRuleDoc extracts non-empty, non-managed-block lines from a rule file
// (CLAUDE.md / AGENTS.md) for overlap comparison.
func ParseRuleDoc(file, content string) []RuleLine {
	var (
		out     []RuleLine
		section string
		inFence bool
		inQuipu bool
	)
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	for i, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "<!-- quipu:begin") {
			inQuipu = true
			continue
		}
		if strings.HasPrefix(trimmed, "<!-- quipu:end") {
			inQuipu = false
			continue
		}
		if inQuipu {
			continue
		}
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			continue
		}
		if trimmed == "" || trimmed == "---" || strings.HasPrefix(trimmed, "|---") || strings.HasPrefix(trimmed, "| ---") {
			continue
		}
		if !inFence && strings.HasPrefix(trimmed, "#") {
			section = strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
			continue
		}
		norm := normalizeRuleText(trimmed)
		if utf8.RuneCountInString(norm) < 6 {
			continue
		}
		out = append(out, RuleLine{
			File:    file,
			LineNo:  i + 1,
			Section: section,
			Text:    trimmed,
			Norm:    norm,
			Terms:   termSet(norm),
		})
	}
	return out
}

// CheckOverlap compares a generated candidate rule against all parsed lines of
// existing CLAUDE.md / AGENTS.md files.
func CheckOverlap(candidate string, existing []RuleLine) OverlapResult {
	candNorm := normalizeRuleText(candidate)
	candTerms := termSet(candNorm)
	if len(existing) == 0 || len(candTerms) == 0 {
		return OverlapResult{Status: OverlapNovel}
	}

	var best OverlapResult
	best.Status = OverlapNovel

	for _, ex := range existing {
		if len(ex.Terms) == 0 {
			continue
		}
		shared := sharedTerms(candTerms, ex.Terms)
		if len(shared) == 0 {
			continue
		}
		containCand := float64(len(shared)) / float64(len(candTerms))
		containEx := float64(len(shared)) / float64(len(ex.Terms))
		containment := containCand
		if containEx > containment {
			containment = containEx
		}
		union := len(candTerms) + len(ex.Terms) - len(shared)
		jac := float64(len(shared)) / float64(union)
		// Weighted score favors both precision and coverage of the candidate.
		score := 0.6*containCand + 0.4*jac

		substrMatch := false
		if utf8.RuneCountInString(candNorm) >= 14 && utf8.RuneCountInString(ex.Norm) >= 14 {
			if strings.Contains(ex.Norm, candNorm) || strings.Contains(candNorm, ex.Norm) {
				substrMatch = true
				if score < 0.85 {
					score = 0.85
				}
			}
		}

		if score > best.Score || (score == best.Score && jac > best.Jaccard) {
			status := OverlapNovel
			switch {
			case substrMatch || containCand >= 0.65 || jac >= 0.45 || (containCand >= 0.55 && jac >= 0.40 && len(shared) >= 6):
				status = OverlapExactOrNearDup
			case containCand >= 0.35 || jac >= 0.22 || (containment >= 0.50 && len(shared) >= 4):
				status = OverlapPartial
			}
			if len(shared) > 12 {
				shared = shared[:12]
			}
			best = OverlapResult{
				Status:      status,
				Score:       round3(score),
				Containment: round3(containCand),
				Jaccard:     round3(jac),
				BestFile:    ex.File,
				BestLineNo:  ex.LineNo,
				BestSection: ex.Section,
				BestLine:    ex.Text,
				SharedTerms: shared,
			}
		}
	}
	return best
}

func normalizeRuleText(s string) string {
	s = reQuipuComment.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "- ")
	s = strings.TrimPrefix(s, "* ")
	s = reMarkdownMark.ReplaceAllString(s, " ")
	s = strings.ToLower(s)
	s = reSpaces.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func termSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, t := range textseg.Terms(s) {
		if utf8.RuneCountInString(t) < 2 {
			continue
		}
		out[t] = true
	}
	return out
}

func sharedTerms(a, b map[string]bool) []string {
	var out []string
	for t := range a {
		if b[t] {
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return out
}

func round3(v float64) float64 {
	return float64(int(v*1000+0.5)) / 1000
}
