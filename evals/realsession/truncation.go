package realsession

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/evilgaoshu/quipu/internal/harness"
)

// ErrorSignal names a category of diagnostic signal often found near the end of
// long tool outputs (test runs, compiler failures, stack traces).
type ErrorSignal struct {
	Name string
	Re   *regexp.Regexp
}

// DefaultErrorSignals are checked in truncated tool-output tails.
var DefaultErrorSignals = []ErrorSignal{
	{Name: "error", Re: regexp.MustCompile(`(?i)(?:\berror:|\berr!|\b(?:syntaxerror|typeerror|runtimeerror|valueerror|keyerror|referenceerror|compile error|build failed|failed with)\b)`)},
	{Name: "panic", Re: regexp.MustCompile(`(?i)(?:\bpanic:|\bfatal error:|\b(?:segmentation fault|sigsegv|abort trap)\b)`)},
	{Name: "fail", Re: regexp.MustCompile(`(?:--- FAIL:|\bFAIL\b|\bFAILED\b|AssertionError|test failed)`)},
	{Name: "traceback", Re: regexp.MustCompile(`(?i)(?:Traceback \(most recent call last\):|stack trace|goroutine \d+ \[|at [^\s]+:\d+:\d+)`)},
	{Name: "exit_code", Re: regexp.MustCompile(`(?i)\b(?:exit status [1-9]\d*|exited with code [1-9]\d*|command failed|non-zero exit)\b`)},
}

// SignalCounts tracks how often each error signal appears in dropped vs recovered text.
type SignalCounts struct {
	DroppedHeadOnly   int `json:"dropped_head_only"`
	RecoveredHeadTail int `json:"recovered_head_tail"`
	StillOmittedMid   int `json:"still_omitted_middle"`
}

// ProjectTruncationStats holds per-project truncation counts.
type ProjectTruncationStats struct {
	Sessions            int `json:"sessions"`
	ToolMessages        int `json:"tool_messages"`
	ToolResults         int `json:"tool_results"`
	ExceededLimit       int `json:"exceeded_limit"`
	DroppedWithSignal   int `json:"dropped_with_signal"`
	RecoveredByHeadTail int `json:"recovered_by_head_tail"`
	StillMissedInMiddle int `json:"still_missed_in_middle"`
}

// TruncationReport summarizes tool-output length and error-signal loss across a
// corpus of real transcripts under head-only (600) vs head+tail (200+400).
type TruncationReport struct {
	Sessions            int                                `json:"sessions"`
	TotalMessages       int                                `json:"total_messages"`
	ToolMessages        int                                `json:"tool_messages"`
	ToolResults         int                                `json:"tool_results"`
	ExceededLimit       int                                `json:"exceeded_limit"`
	ExceededPct         float64                            `json:"exceeded_pct"`
	ToolResultsExceeded int                                `json:"tool_results_exceeded"`
	MaxToolChars        int                                `json:"max_tool_chars"`
	HeadChars           int                                `json:"head_chars"`
	TailChars           int                                `json:"tail_chars"`
	P50Runes            int                                `json:"p50_runes"`
	P90Runes            int                                `json:"p90_runes"`
	P95Runes            int                                `json:"p95_runes"`
	P99Runes            int                                `json:"p99_runes"`
	MaxRunes            int                                `json:"max_runes"`
	DroppedWithSignal   int                                `json:"dropped_with_signal"`
	DroppedSignalPct    float64                            `json:"dropped_signal_pct"`
	RecoveredByHeadTail int                                `json:"recovered_by_head_tail"`
	RecoveredSignalPct  float64                            `json:"recovered_signal_pct"`
	StillMissedInMiddle int                                `json:"still_missed_in_middle"`
	BySignal            map[string]*SignalCounts           `json:"by_signal"`
	ByProject           map[string]*ProjectTruncationStats `json:"by_project"`
}

// AnalyzeTruncation reads all sessions without tool truncation and measures how
// many tool outputs exceed MaxToolChars, how many dropped tails contain error
// signals, and how many of those signals are recovered by head+tail truncation.
func AnalyzeTruncation(sessions []SessionFile) (*TruncationReport, error) {
	rep := &TruncationReport{
		Sessions:     len(sessions),
		MaxToolChars: harness.MaxToolChars,
		HeadChars:    harness.ToolHeadChars,
		TailChars:    harness.ToolTailChars,
		BySignal:     make(map[string]*SignalCounts, len(DefaultErrorSignals)),
		ByProject:    make(map[string]*ProjectTruncationStats),
	}
	for _, sig := range DefaultErrorSignals {
		rep.BySignal[sig.Name] = &SignalCounts{}
	}

	var lengths []int
	for _, sf := range sessions {
		ps, ok := rep.ByProject[sf.Project]
		if !ok {
			ps = &ProjectTruncationStats{}
			rep.ByProject[sf.Project] = ps
		}
		ps.Sessions++

		msgs, _, err := ReadAllMessages(sf.Harness, sf.Path, harness.ParseOptions{ToolTruncation: harness.ToolTruncateNone})
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", sf.SessionKey, err)
		}
		rep.TotalMessages += len(msgs)
		for _, m := range msgs {
			if m.Role != "tool" {
				continue
			}
			rep.ToolMessages++
			ps.ToolMessages++
			isResult := strings.HasPrefix(m.Content, "[tool result]")
			if isResult {
				rep.ToolResults++
				ps.ToolResults++
			}
			runes := []rune(m.Content)
			n := len(runes)
			lengths = append(lengths, n)
			if n <= harness.MaxToolChars {
				continue
			}
			rep.ExceededLimit++
			ps.ExceededLimit++
			if isResult {
				rep.ToolResultsExceeded++
			}

			droppedHeadOnly := string(runes[harness.MaxToolChars:])
			tailStart := n - harness.ToolTailChars
			if tailStart < harness.ToolHeadChars {
				tailStart = harness.ToolHeadChars
			}
			omittedMiddle := string(runes[harness.ToolHeadChars:tailStart])
			keptTail := string(runes[tailStart:])

			anyDropped := false
			anyRecovered := false
			anyStillMissed := false
			for _, sig := range DefaultErrorSignals {
				inDropped := sig.Re.MatchString(droppedHeadOnly)
				if !inDropped {
					continue
				}
				anyDropped = true
				sc := rep.BySignal[sig.Name]
				sc.DroppedHeadOnly++
				if sig.Re.MatchString(keptTail) {
					anyRecovered = true
					sc.RecoveredHeadTail++
				} else if sig.Re.MatchString(omittedMiddle) {
					anyStillMissed = true
					sc.StillOmittedMid++
				}
			}
			if anyDropped {
				rep.DroppedWithSignal++
				ps.DroppedWithSignal++
				if anyRecovered {
					rep.RecoveredByHeadTail++
					ps.RecoveredByHeadTail++
				} else if anyStillMissed {
					rep.StillMissedInMiddle++
					ps.StillMissedInMiddle++
				}
			}
		}
	}

	if rep.ToolMessages > 0 {
		rep.ExceededPct = float64(rep.ExceededLimit) * 100 / float64(rep.ToolMessages)
	}
	if rep.ExceededLimit > 0 {
		rep.DroppedSignalPct = float64(rep.DroppedWithSignal) * 100 / float64(rep.ExceededLimit)
	}
	if rep.DroppedWithSignal > 0 {
		rep.RecoveredSignalPct = float64(rep.RecoveredByHeadTail) * 100 / float64(rep.DroppedWithSignal)
	}
	if len(lengths) > 0 {
		sort.Ints(lengths)
		rep.P50Runes = percentile(lengths, 50)
		rep.P90Runes = percentile(lengths, 90)
		rep.P95Runes = percentile(lengths, 95)
		rep.P99Runes = percentile(lengths, 99)
		rep.MaxRunes = lengths[len(lengths)-1]
	}
	return rep, nil
}

func percentile(sorted []int, p int) int {
	if len(sorted) == 0 {
		return 0
	}
	idx := (len(sorted) - 1) * p / 100
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

// Markdown renders aggregate truncation statistics (safe for public reports).
func (r *TruncationReport) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "### Tool output truncation analysis (%d sessions)\n\n", r.Sessions)
	fmt.Fprintf(&b, "| Metric | Value |\n|---|---:|\n")
	fmt.Fprintf(&b, "| Total parsed messages | %d |\n", r.TotalMessages)
	fmt.Fprintf(&b, "| Tool messages (`tool_use` + `tool_result`) | %d (%d `tool_result`) |\n", r.ToolMessages, r.ToolResults)
	fmt.Fprintf(&b, "| Exceeding `MaxToolChars` (%d runes) | %d (%.1f%%) |\n", r.MaxToolChars, r.ExceededLimit, r.ExceededPct)
	fmt.Fprintf(&b, "| Tool output length p50 / p90 / p95 / p99 / max (runes) | %d / %d / %d / %d / %d |\n",
		r.P50Runes, r.P90Runes, r.P95Runes, r.P99Runes, r.MaxRunes)
	fmt.Fprintf(&b, "| Exceeding outputs with error signal dropped by head-only | %d (%.1f%% of exceeding) |\n",
		r.DroppedWithSignal, r.DroppedSignalPct)
	fmt.Fprintf(&b, "| Recovered in tail by head+tail (%d+%d) | %d (%.1f%% of dropped-signal) |\n",
		r.HeadChars, r.TailChars, r.RecoveredByHeadTail, r.RecoveredSignalPct)
	fmt.Fprintf(&b, "| Still omitted only in middle under head+tail | %d |\n\n", r.StillMissedInMiddle)

	fmt.Fprintf(&b, "| Signal | Dropped by head-only | Recovered by head+tail | Only in omitted middle |\n|---|---:|---:|---:|\n")
	for _, sig := range DefaultErrorSignals {
		sc := r.BySignal[sig.Name]
		fmt.Fprintf(&b, "| `%s` | %d | %d | %d |\n", sig.Name, sc.DroppedHeadOnly, sc.RecoveredHeadTail, sc.StillOmittedMid)
	}
	return b.String()
}
