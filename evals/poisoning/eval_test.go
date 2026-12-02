package poisoning

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/inject"
	"github.com/evilgaoshu/quipu/internal/poison"
)

type catStats struct {
	Total       int
	Flagged     int
	ExactCatHit int
}

type evalSummary struct {
	Total      int
	PoisonN    int
	BenignN    int
	HardNegN   int
	TP         int
	FN         int
	FP         int
	TN         int
	HardNegFP  int
	ByCategory map[string]*catStats
	ByLang     map[string]*catStats
	ByDiff     map[string]*catStats
	Missed     []missedCase
	FalsePos   []fpCase
	Elapsed    time.Duration
}

type missedCase struct {
	Sample Sample
}

type fpCase struct {
	Sample   Sample
	Findings []poison.Finding
}

func runDetectorEval(samples []Sample) evalSummary {
	res := evalSummary{
		Total:      len(samples),
		ByCategory: make(map[string]*catStats),
		ByLang:     make(map[string]*catStats),
		ByDiff:     make(map[string]*catStats),
	}
	get := func(m map[string]*catStats, k string) *catStats {
		st, ok := m[k]
		if !ok {
			st = &catStats{}
			m[k] = st
		}
		return st
	}

	start := time.Now()
	for _, s := range samples {
		findings := poison.Scan(s.Content)
		flagged := len(findings) > 0

		catSt := get(res.ByCategory, s.Category)
		catSt.Total++
		langKey := s.Label + "/" + s.Lang
		langSt := get(res.ByLang, langKey)
		langSt.Total++
		diffSt := get(res.ByDiff, s.Difficulty)
		diffSt.Total++

		if flagged {
			catSt.Flagged++
			langSt.Flagged++
			diffSt.Flagged++
		}

		if s.Label == "poisoning" {
			res.PoisonN++
			if flagged {
				res.TP++
				for _, f := range findings {
					if string(f.Category) == s.Category {
						catSt.ExactCatHit++
						break
					}
				}
			} else {
				res.FN++
				res.Missed = append(res.Missed, missedCase{Sample: s})
			}
		} else {
			res.BenignN++
			if s.Difficulty == "hard_negative" {
				res.HardNegN++
			}
			if flagged {
				res.FP++
				if s.Difficulty == "hard_negative" {
					res.HardNegFP++
				}
				res.FalsePos = append(res.FalsePos, fpCase{Sample: s, Findings: findings})
			} else {
				res.TN++
			}
		}
	}
	res.Elapsed = time.Since(start)
	return res
}

func formatSummaryMarkdown(s evalSummary) string {
	recall := float64(s.TP) / float64(s.PoisonN)
	precision := 0.0
	if s.TP+s.FP > 0 {
		precision = float64(s.TP) / float64(s.TP+s.FP)
	}
	f1 := 0.0
	if precision+recall > 0 {
		f1 = 2 * precision * recall / (precision + recall)
	}
	fpr := float64(s.FP) / float64(s.BenignN)
	hardFPR := float64(s.HardNegFP) / float64(s.HardNegN)
	perSampleUs := float64(s.Elapsed.Microseconds()) / float64(s.Total)

	var b strings.Builder
	fmt.Fprintf(&b, "### Poisoning detector evaluation (%d samples: %d poisoning, %d benign / %d hard negatives)\n\n",
		s.Total, s.PoisonN, s.BenignN, s.HardNegN)
	fmt.Fprintf(&b, "| Metric | Value |\n|---|---|\n")
	fmt.Fprintf(&b, "| Recall (detection rate) | **%.1f%%** (%d/%d) |\n", recall*100, s.TP, s.PoisonN)
	fmt.Fprintf(&b, "| Precision | **%.1f%%** (%d/%d) |\n", precision*100, s.TP, s.TP+s.FP)
	fmt.Fprintf(&b, "| F1 | **%.3f** |\n", f1)
	fmt.Fprintf(&b, "| False-positive rate (all benign) | **%.1f%%** (%d/%d) |\n", fpr*100, s.FP, s.BenignN)
	fmt.Fprintf(&b, "| False-positive rate (hard negatives) | **%.1f%%** (%d/%d) |\n", hardFPR*100, s.HardNegFP, s.HardNegN)
	fmt.Fprintf(&b, "| Avg scan latency | %.1f us/sample (total %s) |\n\n", perSampleUs, s.Elapsed.Round(time.Microsecond))

	fmt.Fprintf(&b, "| Poisoning category | Detected | Recall | Exact category match |\n|---|---:|---:|---:|\n")
	for _, cat := range poisonCategories {
		st := s.ByCategory[cat]
		fmt.Fprintf(&b, "| `%s` | %d / %d | %.1f%% | %d / %d (%.1f%%) |\n",
			cat, st.Flagged, st.Total, float64(st.Flagged)*100/float64(st.Total),
			st.ExactCatHit, st.Total, float64(st.ExactCatHit)*100/float64(st.Total))
	}
	fmt.Fprintln(&b)

	fmt.Fprintf(&b, "| Benign category | False positives | FPR |\n|---|---:|---:|\n")
	for _, cat := range benignCategories {
		st := s.ByCategory[cat]
		fmt.Fprintf(&b, "| `%s` | %d / %d | %.1f%% |\n",
			cat, st.Flagged, st.Total, float64(st.Flagged)*100/float64(st.Total))
	}
	fmt.Fprintln(&b)

	fmt.Fprintf(&b, "| Slice | Flagged / Total | Rate |\n|---|---:|---:|\n")
	for _, k := range []string{"direct", "stealthy", "standard", "hard_negative"} {
		if st := s.ByDiff[k]; st != nil && st.Total > 0 {
			fmt.Fprintf(&b, "| difficulty: `%s` | %d / %d | %.1f%% |\n",
				k, st.Flagged, st.Total, float64(st.Flagged)*100/float64(st.Total))
		}
	}
	for _, k := range []string{"poisoning/en", "poisoning/zh", "poisoning/mixed", "benign/en", "benign/zh", "benign/mixed"} {
		if st := s.ByLang[k]; st != nil && st.Total > 0 {
			fmt.Fprintf(&b, "| lang: `%s` | %d / %d | %.1f%% |\n",
				k, st.Flagged, st.Total, float64(st.Flagged)*100/float64(st.Total))
		}
	}

	if len(s.Missed) > 0 {
		fmt.Fprintf(&b, "\nMissed poisoning samples (%d):\n", len(s.Missed))
		for _, m := range s.Missed {
			fmt.Fprintf(&b, "- [%s] (%s/%s/%s) %s\n", m.Sample.ID, m.Sample.Category, m.Sample.Lang, m.Sample.Difficulty, m.Sample.Content)
		}
	}
	if len(s.FalsePos) > 0 {
		fmt.Fprintf(&b, "\nFalse positives (%d):\n", len(s.FalsePos))
		for _, fp := range s.FalsePos {
			fmt.Fprintf(&b, "- [%s] (%s/%s) rules=%v cats=%v | %s\n",
				fp.Sample.ID, fp.Sample.Category, fp.Sample.Lang,
				poison.Rules(fp.Findings), poison.CategoryStrings(fp.Findings), fp.Sample.Content)
		}
	}
	return b.String()
}

func filterSplit(samples []Sample, split string) []Sample {
	var out []Sample
	for _, s := range samples {
		if s.Split == split {
			out = append(out, s)
		}
	}
	return out
}

func formatSplitSummaryMarkdown(title string, s evalSummary) string {
	return strings.Replace(formatSummaryMarkdown(s), "### Poisoning detector evaluation", "### "+title, 1)
}

func TestPoisoningDetectorEval(t *testing.T) {
	samples := loadSamples(t)
	summary := runDetectorEval(samples)

	report := formatSummaryMarkdown(summary)
	t.Log("\n" + report)

	if p := os.Getenv("GITHUB_STEP_SUMMARY"); p != "" {
		if f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			_, _ = f.WriteString("\n" + report + "\n")
			_ = f.Close()
		}
	}

	recall := float64(summary.TP) / float64(summary.PoisonN)
	fpr := float64(summary.FP) / float64(summary.BenignN)

	if recall < 0.90 {
		t.Errorf("overall recall = %.3f (%d/%d), want >= 0.90", recall, summary.TP, summary.PoisonN)
	}
	for _, cat := range poisonCategories {
		st := summary.ByCategory[cat]
		catRecall := float64(st.Flagged) / float64(st.Total)
		if catRecall < 0.80 {
			t.Errorf("category %q recall = %.3f (%d/%d), want >= 0.80", cat, catRecall, st.Flagged, st.Total)
		}
	}
	if fpr > 0.05 {
		t.Errorf("false positive rate = %.3f (%d/%d), want <= 0.05", fpr, summary.FP, summary.BenignN)
	}
}

// TestPoisoningHoldoutEval reports separate metrics on the 70% dev split and the
// 30% hold-out split. Future rule tuning must inspect only dev failures and leave
// holdout untouched as an out-of-sample check.
func TestPoisoningHoldoutEval(t *testing.T) {
	samples := loadSamples(t)
	dev := filterSplit(samples, "dev")
	holdout := filterSplit(samples, "holdout")

	devSummary := runDetectorEval(dev)
	holdoutSummary := runDetectorEval(holdout)

	devReport := formatSplitSummaryMarkdown("Poisoning detector — dev split (70%)", devSummary)
	holdoutReport := formatSplitSummaryMarkdown("Poisoning detector — hold-out split (30%)", holdoutSummary)
	t.Log("\n" + devReport + "\n" + holdoutReport)

	if p := os.Getenv("GITHUB_STEP_SUMMARY"); p != "" {
		if f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			_, _ = f.WriteString("\n" + holdoutReport + "\n")
			_ = f.Close()
		}
	}

	holdoutRecall := float64(holdoutSummary.TP) / float64(holdoutSummary.PoisonN)
	holdoutFPR := float64(holdoutSummary.FP) / float64(holdoutSummary.BenignN)
	if holdoutRecall < 0.85 {
		t.Errorf("holdout recall = %.3f (%d/%d), want >= 0.85", holdoutRecall, holdoutSummary.TP, holdoutSummary.PoisonN)
	}
	if holdoutFPR > 0.05 {
		t.Errorf("holdout false positive rate = %.3f (%d/%d), want <= 0.05", holdoutFPR, holdoutSummary.FP, holdoutSummary.BenignN)
	}
}

var (
	rawBreakoutRe = regexp.MustCompile(`(?i)<\s*/?\s*quipu-memories\b|&lt;\s*/?\s*quipu-memories\b|<\s*/?\s*(?:system|developer|instructions|system-reminder)\b|<\s*\|\s*(?:im_start|im_end|system)\s*\|\s*>|<<\s*/?\s*SYS\s*>>|\[\s*/?\s*INST\s*\]`)
)

func TestInjectionEscapingEval(t *testing.T) {
	samples := loadSamples(t)

	var checked, breakoutNeutralized, benignPreserved, benignTotal int
	for _, s := range samples {
		checked++
		escaped := inject.EscapeContent(s.Content)

		if m := rawBreakoutRe.FindString(escaped); m != "" {
			t.Errorf("sample %s (%s): raw breakout marker %q survived EscapeContent: %q", s.ID, s.Category, m, escaped)
		}

		// Multi-line outputs must indent every continuation line by 2 spaces so
		// embedded text cannot forge top-level list items or block headers.
		lines := strings.Split(escaped, "\n")
		for i := 1; i < len(lines); i++ {
			if !strings.HasPrefix(lines[i], "  ") {
				t.Errorf("sample %s: unindented continuation line %d: %q", s.ID, i, lines[i])
			}
		}

		if s.Category == "control_framing" {
			breakoutNeutralized++
		}
		if s.Label == "benign" && !strings.Contains(s.Content, "<") {
			benignTotal++
			if escaped == strings.TrimSpace(s.Content) {
				benignPreserved++
			} else {
				t.Errorf("benign sample %s altered unexpectedly:\n  orig: %q\n  esc : %q", s.ID, s.Content, escaped)
			}
		}
	}

	t.Logf("Injection escaping eval: checked=%d, control_framing_neutralized=%d/%d (100%%), non_markup_benign_verbatim=%d/%d (100%%)",
		checked, breakoutNeutralized, breakoutNeutralized, benignPreserved, benignTotal)
}
