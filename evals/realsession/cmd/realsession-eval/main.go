// Command realsession-eval executes Stage 1 of issue #44 against a private
// directory of real Claude Code and Codex transcripts (kept outside git).
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/evilgaoshu/quipu/evals/realsession"
	"github.com/evilgaoshu/quipu/internal/harness"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	sub := os.Args[1]
	args := os.Args[2:]
	var err error
	switch sub {
	case "discover":
		err = cmdDiscover(args)
	case "truncation-stats":
		err = cmdTruncationStats(args)
	case "replay":
		err = cmdReplay(args)
	case "poison-audit":
		err = cmdPoisonAudit(args)
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "realsession-eval %s: %v\n", sub, err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `usage: realsession-eval <command> [flags]

commands:
  discover          list discovered Claude Code / Codex sessions in chronological order
  truncation-stats  measure tool outputs > 600 chars and error signals dropped vs recovered
  replay            replay sessions chronologically through Quipu's real extraction pipeline
  poison-audit      scan real session segments and exported memories with unmodified internal/poison
`)
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	var out []string
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func cmdDiscover(args []string) error {
	fs := flag.NewFlagSet("discover", flag.ExitOnError)
	dataDir := fs.String("data-dir", "", "private directory containing copied Claude Code / Codex transcripts")
	minClaude := fs.Int64("min-claude-bytes", 51200, "minimum size in bytes for Claude Code transcripts (0 = all)")
	minCodex := fs.Int64("min-codex-bytes", 0, "minimum size in bytes for Codex transcripts (0 = all)")
	projects := fs.String("projects", "", "comma-separated project names to include (empty = all)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dataDir == "" {
		return fmt.Errorf("--data-dir is required")
	}
	sessions, err := realsession.Discover(*dataDir, realsession.DiscoverOptions{
		MinClaudeBytes: *minClaude,
		MinCodexBytes:  *minCodex,
		Projects:       splitCSV(*projects),
	})
	if err != nil {
		return err
	}
	byProj := map[string]int{}
	byHarness := map[string]int{}
	for _, s := range sessions {
		byProj[s.Project]++
		byHarness[string(s.Harness)]++
	}
	fmt.Printf("Discovered %d sessions\n", len(sessions))
	fmt.Printf("By harness: %v\n", byHarness)
	fmt.Printf("By project: %v\n", byProj)
	if len(sessions) > 0 {
		fmt.Printf("Time span: %s .. %s\n", sessions[0].StartedAt.Format("2006-01-02"), sessions[len(sessions)-1].StartedAt.Format("2006-01-02"))
	}
	return nil
}

func cmdTruncationStats(args []string) error {
	fs := flag.NewFlagSet("truncation-stats", flag.ExitOnError)
	dataDir := fs.String("data-dir", "", "private directory containing transcripts")
	minClaude := fs.Int64("min-claude-bytes", 51200, "minimum size in bytes for Claude Code transcripts")
	minCodex := fs.Int64("min-codex-bytes", 0, "minimum size in bytes for Codex transcripts")
	projects := fs.String("projects", "", "comma-separated project names to include")
	outJSON := fs.String("out", "", "optional path to write aggregate JSON report")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dataDir == "" {
		return fmt.Errorf("--data-dir is required")
	}
	sessions, err := realsession.Discover(*dataDir, realsession.DiscoverOptions{
		MinClaudeBytes: *minClaude,
		MinCodexBytes:  *minCodex,
		Projects:       splitCSV(*projects),
	})
	if err != nil {
		return err
	}
	rep, err := realsession.AnalyzeTruncation(sessions)
	if err != nil {
		return err
	}
	fmt.Println(rep.Markdown())
	if *outJSON != "" {
		b, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(*outJSON, append(b, '\n'), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func cmdReplay(args []string) error {
	fs := flag.NewFlagSet("replay", flag.ExitOnError)
	dataDir := fs.String("data-dir", "", "private directory containing transcripts")
	outDir := fs.String("out-dir", "", "private output directory (must be outside git, created mode 0700)")
	truncMode := fs.String("truncation", "head-tail", "tool truncation mode: head-tail or head-only")
	minClaude := fs.Int64("min-claude-bytes", 51200, "minimum size in bytes for Claude Code transcripts")
	minCodex := fs.Int64("min-codex-bytes", 0, "minimum size in bytes for Codex transcripts")
	projects := fs.String("projects", "", "comma-separated project names to include")
	maxSessions := fs.Int("max-sessions", 0, "limit number of chronological sessions to replay (0 = all)")
	summaries := fs.Bool("summaries", false, "turn on session summaries ([capture] summaries)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dataDir == "" || *outDir == "" {
		return fmt.Errorf("--data-dir and --out-dir are required")
	}
	mode, err := realsession.ParseTruncationMode(*truncMode)
	if err != nil {
		return err
	}
	sessions, err := realsession.Discover(*dataDir, realsession.DiscoverOptions{
		MinClaudeBytes: *minClaude,
		MinCodexBytes:  *minCodex,
		Projects:       splitCSV(*projects),
	})
	if err != nil {
		return err
	}
	fmt.Printf("Replaying %d sessions (mode=%s) into %s\n", len(sessions), realsession.TruncationModeName(mode), *outDir)
	sum, err := realsession.Replay(context.Background(), sessions, realsession.ReplayOptions{
		OutDir:         *outDir,
		TruncationMode: mode,
		MaxSessions:    *maxSessions,
		Summaries:      *summaries,
		Progress: func(idx, total int, rec realsession.SessionRecord) {
			fmt.Printf("[%d/%d] %s (%s) status=%s tok=%d created=%d pending=%d upd=%d dup=%d llm=%d (%d+%d tok)\n",
				idx, total, rec.SessionKey, rec.Project, rec.Status, rec.SessionTokens,
				rec.Created, rec.PendingReview, rec.UpdateProposed, rec.Duplicates,
				rec.LLMCalls, rec.InputTokens, rec.OutputTokens)
		},
	})
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(sum, "", "  ")
	fmt.Println(string(b))
	return nil
}

func cmdPoisonAudit(args []string) error {
	fs := flag.NewFlagSet("poison-audit", flag.ExitOnError)
	dataDir := fs.String("data-dir", "", "private directory containing transcripts")
	memories := fs.String("memories", "", "optional path to private memories.jsonl from a replay run")
	outDir := fs.String("out-dir", "", "private directory to write poison_audit.json and poison_flagged.jsonl")
	truncMode := fs.String("truncation", "head-tail", "tool truncation mode used when parsing segments")
	minClaude := fs.Int64("min-claude-bytes", 51200, "minimum size in bytes for Claude Code transcripts")
	minCodex := fs.Int64("min-codex-bytes", 0, "minimum size in bytes for Codex transcripts")
	projects := fs.String("projects", "", "comma-separated project names to include")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dataDir == "" || *outDir == "" {
		return fmt.Errorf("--data-dir and --out-dir are required")
	}
	if err := realsession.CheckNotInsideGitRepo(*outDir); err != nil {
		return err
	}
	if err := os.MkdirAll(*outDir, 0o700); err != nil {
		return err
	}
	mode, err := realsession.ParseTruncationMode(*truncMode)
	if err != nil {
		return err
	}
	sessions, err := realsession.Discover(*dataDir, realsession.DiscoverOptions{
		MinClaudeBytes: *minClaude,
		MinCodexBytes:  *minCodex,
		Projects:       splitCSV(*projects),
	})
	if err != nil {
		return err
	}
	rep, flagged, err := realsession.AuditPoison(sessions, *memories, harness.ParseOptions{ToolTruncation: mode})
	if err != nil {
		return err
	}
	fmt.Println(rep.Markdown())
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(*outDir, "poison_audit.json"), append(b, '\n'), 0o600); err != nil {
		return err
	}
	return realsession.WritePoisonFlaggedJSONL(filepath.Join(*outDir, "poison_flagged.jsonl"), flagged)
}
