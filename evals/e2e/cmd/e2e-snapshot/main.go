// Command e2e-snapshot builds a strictly cutoff-truncated, leak-audited Quipu
// SQLite memory snapshot for one E2E blind evaluation task by reusing
// evals/realsession.Replay.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/evilgaoshu/quipu/evals/e2e"
	"github.com/evilgaoshu/quipu/evals/realsession"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "e2e-snapshot: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("e2e-snapshot", flag.ContinueOnError)
	taskDir := fs.String("task-dir", "", "task directory containing meta.json (required)")
	repoDir := fs.String("repo-dir", "", "local git repository checkout for git-history fallback and leak signature extraction")
	transcriptsDir := fs.String("transcripts-dir", "", "optional directory of real ~/.claude/projects/ transcripts (preferred over git-history)")
	outDir := fs.String("out-dir", "", "output snapshot directory outside any git repository (required)")
	maxCommits := fs.Int("max-commits", 35, "max pre-cutoff commits when using git-history fallback")
	maxSessions := fs.Int("max-sessions", 0, "optional cap on replayed sessions (0 = all)")
	truncMode := fs.String("truncation", "head-tail", "tool truncation mode: head-tail|head-only")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *taskDir == "" || *outDir == "" {
		return fmt.Errorf("--task-dir and --out-dir are required")
	}
	tm, err := realsession.ParseTruncationMode(*truncMode)
	if err != nil {
		return err
	}

	ctx := context.Background()
	start := time.Now()
	rep, err := e2e.BuildSnapshot(ctx, e2e.SnapshotOptions{
		TaskDir:        *taskDir,
		RepoDir:        *repoDir,
		TranscriptsDir: *transcriptsDir,
		OutDir:         *outDir,
		MaxCommits:     *maxCommits,
		MaxSessions:    *maxSessions,
		TruncationMode: tm,
		Progress: func(idx, total int, rec realsession.SessionRecord) {
			fmt.Fprintf(os.Stderr, "[%d/%d] %s (%s): status=%s created=%d dup=%d dur=%dms\n",
				idx, total, rec.SessionKey, rec.StartedAt.Format("2006-01-02T15:04"),
				rec.Status, rec.Created, rec.Duplicates, rec.DurationMS)
		},
	})
	if err != nil {
		return err
	}

	out, _ := json.MarshalIndent(map[string]any{
		"task_id":              rep.TaskID,
		"repo":                 rep.Repo,
		"cutoff":               rep.Cutoff,
		"session_source":       rep.SessionSource,
		"sessions_before":      rep.SessionsBefore,
		"active_auto_memories": rep.ActiveAutoCount,
		"leaks_found":          rep.LeakAudit.LeaksFound,
		"leaks_purged":         rep.LeakAudit.LeaksPurged,
		"elapsed_sec":          time.Since(start).Seconds(),
	}, "", "  ")
	fmt.Println(string(out))
	return nil
}
