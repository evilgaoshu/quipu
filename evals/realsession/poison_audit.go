package realsession

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/poison"
	"github.com/evilgaoshu/quipu/internal/secrets"
)

// PoisonFlaggedItem is one flagged real memory or session segment exported to
// a private JSONL file (outside the repo, mode 0600) for manual FP review.
type PoisonFlaggedItem struct {
	Source       string           `json:"source"` // "memory" or "segment"
	Project      string           `json:"project"`
	SessionKey   string           `json:"session_key,omitempty"`
	MemoryID     string           `json:"memory_id,omitempty"`
	Role         string           `json:"role,omitempty"`
	Rules        []string         `json:"rules"`
	Categories   []string         `json:"categories"`
	Findings     []poison.Finding `json:"findings"`
	RedactedText string           `json:"redacted_text"`
	HumanVerdict string           `json:"human_verdict"` // fill during review: "fp" | "tp" | "ambiguous"
	ReviewNotes  string           `json:"review_notes"`
}

// PoisonSliceSummary holds aggregate counts for either memories or session segments.
type PoisonSliceSummary struct {
	Scanned    int            `json:"scanned"`
	Flagged    int            `json:"flagged"`
	FlagPct    float64        `json:"flag_pct"`
	ByCategory map[string]int `json:"by_category"`
	ByRule     map[string]int `json:"by_rule"`
}

// PoisonAuditReport summarizes unmodified internal/poison.Scan behavior on real data.
type PoisonAuditReport struct {
	Segments PoisonSliceSummary `json:"segments"`
	Memories PoisonSliceSummary `json:"memories"`
}

func newPoisonSlice() PoisonSliceSummary {
	return PoisonSliceSummary{
		ByCategory: map[string]int{},
		ByRule:     map[string]int{},
	}
}

func recordPoisonFindings(sl *PoisonSliceSummary, fs []poison.Finding) {
	sl.Flagged++
	for _, cat := range poison.CategoryStrings(fs) {
		sl.ByCategory[cat]++
	}
	for _, r := range poison.Rules(fs) {
		sl.ByRule[r]++
	}
}

// AuditPoison runs unmodified internal/poison.Scan over real transcript segments
// (redacted via internal/secrets.Redact first, matching internal/capture.Append)
// and optionally over exported memories.jsonl from a replay run.
func AuditPoison(sessions []SessionFile, memoriesPath string, opts harness.ParseOptions) (*PoisonAuditReport, []PoisonFlaggedItem, error) {
	rep := &PoisonAuditReport{
		Segments: newPoisonSlice(),
		Memories: newPoisonSlice(),
	}
	var flagged []PoisonFlaggedItem

	for _, sf := range sessions {
		msgs, _, err := ReadAllMessages(sf.Harness, sf.Path, opts)
		if err != nil {
			return nil, nil, fmt.Errorf("read %s: %w", sf.SessionKey, err)
		}
		for _, m := range msgs {
			redacted, _ := secrets.Redact(m.Content)
			rep.Segments.Scanned++
			fs := poison.Scan(redacted)
			if len(fs) == 0 {
				continue
			}
			recordPoisonFindings(&rep.Segments, fs)
			flagged = append(flagged, PoisonFlaggedItem{
				Source:       "segment",
				Project:      sf.Project,
				SessionKey:   sf.SessionKey,
				Role:         m.Role,
				Rules:        poison.Rules(fs),
				Categories:   poison.CategoryStrings(fs),
				Findings:     fs,
				RedactedText: truncatePreview(redacted, 600),
			})
		}
	}

	if memoriesPath != "" {
		f, err := os.Open(memoriesPath)
		if err != nil {
			return nil, nil, fmt.Errorf("open memories %s: %w", memoriesPath, err)
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var m ExportedMemory
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				return nil, nil, fmt.Errorf("parse memory jsonl: %w", err)
			}
			redacted, _ := secrets.Redact(m.Content)
			rep.Memories.Scanned++
			fs := poison.Scan(redacted)
			if len(fs) == 0 {
				continue
			}
			recordPoisonFindings(&rep.Memories, fs)
			flagged = append(flagged, PoisonFlaggedItem{
				Source:       "memory",
				Project:      m.Project,
				SessionKey:   m.SessionKey,
				MemoryID:     m.ID,
				Rules:        poison.Rules(fs),
				Categories:   poison.CategoryStrings(fs),
				Findings:     fs,
				RedactedText: redacted,
			})
		}
		if err := sc.Err(); err != nil {
			return nil, nil, err
		}
	}

	if rep.Segments.Scanned > 0 {
		rep.Segments.FlagPct = float64(rep.Segments.Flagged) * 100 / float64(rep.Segments.Scanned)
	}
	if rep.Memories.Scanned > 0 {
		rep.Memories.FlagPct = float64(rep.Memories.Flagged) * 100 / float64(rep.Memories.Scanned)
	}
	return rep, flagged, nil
}

func truncatePreview(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + " …"
}

// WritePoisonFlaggedJSONL writes flagged items to path with strict 0600 permissions.
func WritePoisonFlaggedJSONL(path string, items []PoisonFlaggedItem) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	for _, it := range items {
		if err := enc.Encode(it); err != nil {
			return err
		}
	}
	return nil
}

// Markdown renders aggregate poison audit counts (no private content).
func (r *PoisonAuditReport) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "### Poison detector audit on real data (rules unmodified)\n\n")
	fmt.Fprintf(&b, "| Target | Scanned | Flagged | Flag rate |\n|---|---:|---:|---:|\n")
	fmt.Fprintf(&b, "| Session segments (redacted) | %d | %d | %.3f%% |\n",
		r.Segments.Scanned, r.Segments.Flagged, r.Segments.FlagPct)
	fmt.Fprintf(&b, "| Extracted memories | %d | %d | %.3f%% |\n\n",
		r.Memories.Scanned, r.Memories.Flagged, r.Memories.FlagPct)

	writeRules := func(title string, m map[string]int) {
		if len(m) == 0 {
			return
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			if m[keys[i]] != m[keys[j]] {
				return m[keys[i]] > m[keys[j]]
			}
			return keys[i] < keys[j]
		})
		fmt.Fprintf(&b, "**%s — triggered rules**\n\n| Rule | Hits |\n|---|---:|\n", title)
		for _, k := range keys {
			fmt.Fprintf(&b, "| `%s` | %d |\n", k, m[k])
		}
		fmt.Fprintln(&b)
	}
	writeRules("Session segments", r.Segments.ByRule)
	writeRules("Extracted memories", r.Memories.ByRule)
	return b.String()
}
