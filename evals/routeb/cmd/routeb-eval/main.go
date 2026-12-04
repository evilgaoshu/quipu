package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/evilgaoshu/quipu/evals/routeb"
)

func main() {
	var opts routeb.RunOptions
	flag.StringVar(&opts.DataDir, "data-dir", "", "directory containing private Antigravity JSONL transcripts")
	flag.StringVar(&opts.RepoDir, "repo-dir", "", "git repository directory for per-day CLAUDE.md/AGENTS.md snapshots")
	flag.StringVar(&opts.OutDir, "out-dir", "", "private output directory outside git (mode 0700)")
	flag.StringVar(&opts.Project, "project", "quipu", "project name")
	flag.StringVar(&opts.Provider, "provider", "openai", "LLM provider: openai or gemini")
	flag.StringVar(&opts.BaseURL, "base-url", "", "model gateway base URL (default from ~/.config/quipu/dev.env)")
	flag.StringVar(&opts.APIKey, "api-key", "", "model gateway API key (default from ~/.config/quipu/dev.env)")
	flag.StringVar(&opts.LLMModel, "llm-model", "deepseek-v4.1-flash", "LLM model name for extraction")
	flag.StringVar(&opts.EmbedModel, "embed-model", "", "optional embedding model (empty = FTS5 keyword fallback)")
	flag.IntVar(&opts.MaxTokens, "max-tokens", 8192, "max output tokens for extraction LLM")
	flag.StringVar(&opts.Timezone, "timezone", "Asia/Shanghai", "calendar-day slicing timezone")
	flag.IntVar(&opts.MaxSessions, "max-sessions", 0, "optional cap on replayed sessions (0 = all)")
	flag.Parse()

	if opts.DataDir == "" || opts.OutDir == "" {
		fmt.Fprintln(os.Stderr, "usage: routeb-eval --data-dir <dir> --out-dir <dir> [--repo-dir <git-repo>] [--llm-model deepseek-v4.1-flash]")
		os.Exit(2)
	}

	opts.Progress = func(msg string) {
		fmt.Fprintln(os.Stderr, msg)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	sum, err := routeb.Run(ctx, opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Done: %d days, %d/%d sessions ok, %d active memories, %d PR changes (mean %.1f/day, max %d/day)\n",
		sum.ActiveDays, sum.SessionsOK, sum.SessionsTotal, sum.TotalActiveMemories,
		sum.TotalPRChanges, sum.MeanPRChangesPerDay, sum.MaxPRChangesPerDay)
}
