// Package e2e implements Stage 2 of issue #44: building strictly cutoff-truncated,
// leak-audited Quipu memory snapshots for end-to-end blind agent evaluations.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/evals/realsession"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
)

// TaskMeta mirrors evals/e2e/tasks/<id>/meta.json.
type TaskMeta struct {
	ID                string   `json:"id"`
	Repo              string   `json:"repo"`
	Visibility        string   `json:"visibility"`
	BaseCommit        string   `json:"base_commit"`
	TargetCommit      string   `json:"target_commit"`
	Cutoff            string   `json:"cutoff"`
	CommitterDate     string   `json:"committer_date,omitempty"`
	Pilot             bool     `json:"pilot"`
	Arms              []string `json:"arms"`
	FileCount         int      `json:"file_count"`
	HiddenTestFiles   []string `json:"hidden_test_files"`
	TestCmd           string   `json:"test_cmd"`
	ConventionsTested []string `json:"conventions_tested"`
}

// CutoffTime parses Cutoff as RFC3339.
func (m TaskMeta) CutoffTime() (time.Time, error) {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(m.Cutoff))
	if err != nil {
		return time.Time{}, fmt.Errorf("parse cutoff %q: %w", m.Cutoff, err)
	}
	return t.UTC(), nil
}

// LoadTaskMeta reads meta.json from taskDir.
func LoadTaskMeta(taskDir string) (TaskMeta, error) {
	raw, err := os.ReadFile(filepath.Join(taskDir, "meta.json"))
	if err != nil {
		return TaskMeta{}, err
	}
	var m TaskMeta
	if err := json.Unmarshal(raw, &m); err != nil {
		return TaskMeta{}, fmt.Errorf("decode %s/meta.json: %w", taskDir, err)
	}
	return m, nil
}

// FilterSessionsBeforeCutoff returns only sessions whose StartedAt is strictly
// before cutoff. Sessions with zero timestamps are dropped.
func FilterSessionsBeforeCutoff(sessions []realsession.SessionFile, cutoff time.Time) []realsession.SessionFile {
	out := make([]realsession.SessionFile, 0, len(sessions))
	for _, s := range sessions {
		if s.StartedAt.IsZero() {
			continue
		}
		if s.StartedAt.Before(cutoff) {
			out = append(out, s)
		}
	}
	return out
}

// IsRuleFilePath returns true for repository rule files (CLAUDE.md, AGENTS.md,
// .cursor/rules/*, .claude/rules/*) that must be excluded when synthesizing
// pre-cutoff transcripts from git history so Quipu cannot simply paraphrase
// hand-written CLAUDE.md/AGENTS.md rules.
func IsRuleFilePath(relPath string) bool {
	p := filepath.ToSlash(strings.TrimSpace(relPath))
	base := strings.ToLower(filepath.Base(p))
	if base == "claude.md" || base == "agents.md" || base == "claude.local.md" {
		return true
	}
	low := strings.ToLower(p)
	return strings.HasPrefix(low, ".cursor/rules/") || strings.HasPrefix(low, ".claude/rules/")
}

// GitHistoryOptions configures fallback pre-cutoff transcript synthesis from git
// history when historical ~/.claude/projects/ transcripts are unavailable.
type GitHistoryOptions struct {
	RepoDir          string
	Project          string
	BaseCommit       string
	Cutoff           time.Time
	OutDir           string
	MaxCommits       int
	MaxDiffBytes     int
	AllowInRepo      bool
	IncludeRuleFiles bool // default false: exclude CLAUDE.md / AGENTS.md diffs
}

type gitCommitSummary struct {
	Hash      string
	Timestamp time.Time
	Subject   string
	Body      string
	Files     []string
	Diff      string
}

// SynthesizeGitHistoryTranscripts converts pre-cutoff commits strictly reachable
// from BaseCommit (and strictly older than Cutoff) into Claude Code JSONL
// transcripts suitable for realsession.Replay. Rule files (CLAUDE.md, AGENTS.md)
// are excluded by default so the Quipu-only arm is evaluated honestly against
// hand-written rules.
func SynthesizeGitHistoryTranscripts(ctx context.Context, opts GitHistoryOptions) ([]realsession.SessionFile, error) {
	if opts.RepoDir == "" || opts.BaseCommit == "" || opts.Project == "" || opts.OutDir == "" {
		return nil, errors.New("RepoDir, Project, BaseCommit, and OutDir are required")
	}
	if opts.Cutoff.IsZero() {
		return nil, errors.New("Cutoff is required")
	}
	if !opts.AllowInRepo {
		if err := realsession.CheckNotInsideGitRepo(opts.OutDir); err != nil {
			return nil, err
		}
	}
	if opts.MaxCommits <= 0 {
		opts.MaxCommits = 35
	}
	if opts.MaxDiffBytes <= 0 {
		opts.MaxDiffBytes = 12000
	}

	commits, err := collectPreCutoffCommits(ctx, opts)
	if err != nil {
		return nil, err
	}

	projDir := filepath.Join(opts.OutDir, "claude", "-eval-repo-"+opts.Project)
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		return nil, err
	}

	for i, c := range commits {
		fname := fmt.Sprintf("%03d-%s.jsonl", i+1, c.Hash[:12])
		fpath := filepath.Join(projDir, fname)
		if err := writeCommitAsClaudeTranscript(fpath, opts.Project, c); err != nil {
			return nil, fmt.Errorf("write transcript %s: %w", fname, err)
		}
	}

	sessions, err := realsession.Discover(opts.OutDir, realsession.DiscoverOptions{
		Projects: []string{opts.Project},
	})
	if err != nil {
		return nil, err
	}
	return FilterSessionsBeforeCutoff(sessions, opts.Cutoff), nil
}

func collectPreCutoffCommits(ctx context.Context, opts GitHistoryOptions) ([]gitCommitSummary, error) {
	// Walk strictly from BaseCommit (never target_commit or later commits) and
	// collect up to MaxCommits*2 candidates, then enforce strict < Cutoff filter.
	limit := opts.MaxCommits * 2
	raw, err := runGit(ctx, opts.RepoDir,
		"log", "--no-merges", fmt.Sprintf("-n%d", limit),
		"--format=%H%x1f%aI%x1f%s%x1f%b%x1e",
		opts.BaseCommit,
	)
	if err != nil {
		return nil, fmt.Errorf("git log from %s: %w", opts.BaseCommit, err)
	}

	records := strings.Split(raw, "\x1e")
	var selected []gitCommitSummary
	for _, rec := range records {
		rec = strings.TrimSpace(rec)
		if rec == "" {
			continue
		}
		parts := strings.SplitN(rec, "\x1f", 4)
		if len(parts) < 3 {
			continue
		}
		hash := strings.TrimSpace(parts[0])
		ts, err := time.Parse(time.RFC3339, strings.TrimSpace(parts[1]))
		if err != nil {
			continue
		}
		ts = ts.UTC()
		if !ts.Before(opts.Cutoff) {
			continue
		}
		subject := strings.TrimSpace(parts[2])
		body := ""
		if len(parts) == 4 {
			body = strings.TrimSpace(parts[3])
		}

		filesRaw, err := runGit(ctx, opts.RepoDir, "diff-tree", "--root", "--no-commit-id", "--name-only", "-r", hash)
		if err != nil {
			continue
		}
		var files []string
		for _, f := range strings.Split(strings.TrimSpace(filesRaw), "\n") {
			f = strings.TrimSpace(f)
			if f == "" {
				continue
			}
			if !opts.IncludeRuleFiles && IsRuleFilePath(f) {
				continue
			}
			files = append(files, f)
		}
		if len(files) == 0 {
			continue
		}

		diffArgs := []string{"show", "--format=", "--unified=2", hash, "--"}
		diffArgs = append(diffArgs, files...)
		diffOut, _ := runGit(ctx, opts.RepoDir, diffArgs...)
		if len(diffOut) > opts.MaxDiffBytes {
			head := opts.MaxDiffBytes / 2
			tail := opts.MaxDiffBytes - head
			diffOut = diffOut[:head] + "\n... [diff truncated] ...\n" + diffOut[len(diffOut)-tail:]
		}

		selected = append(selected, gitCommitSummary{
			Hash:      hash,
			Timestamp: ts,
			Subject:   subject,
			Body:      body,
			Files:     files,
			Diff:      diffOut,
		})
		if len(selected) >= opts.MaxCommits {
			break
		}
	}

	// Sort strictly chronologically (oldest first) for replay.
	sort.Slice(selected, func(i, j int) bool {
		if !selected[i].Timestamp.Equal(selected[j].Timestamp) {
			return selected[i].Timestamp.Before(selected[j].Timestamp)
		}
		return selected[i].Hash < selected[j].Hash
	})
	return selected, nil
}

func writeCommitAsClaudeTranscript(path, project string, c gitCommitSummary) error {
	ts := c.Timestamp.UTC()
	ts1 := ts.Format(time.RFC3339)
	ts2 := ts.Add(10 * time.Second).Format(time.RFC3339)
	ts3 := ts.Add(20 * time.Second).Format(time.RFC3339)
	ts4 := ts.Add(30 * time.Second).Format(time.RFC3339)
	cwd := "/eval/repo/" + project

	userPrompt := fmt.Sprintf("Implement and verify the following change in %s:\n%s", project, c.Subject)
	if c.Body != "" {
		userPrompt += "\n\nContext / notes:\n" + c.Body
	}
	assistantPlan := fmt.Sprintf("I'll inspect the relevant files (%s) and apply the changes following the project's architecture and test conventions.", strings.Join(c.Files[:minInt(len(c.Files), 10)], ", "))
	toolCallID := "toolu_" + c.Hash[:12]

	summaryText := fmt.Sprintf("Completed: %s.\nModified %d file(s): %s.", c.Subject, len(c.Files), strings.Join(c.Files[:minInt(len(c.Files), 12)], ", "))
	if c.Body != "" {
		summaryText += "\n\nKey decisions and pitfalls recorded:\n" + c.Body
	}

	lines := []any{
		map[string]any{
			"type":      "user",
			"timestamp": ts1,
			"cwd":       cwd,
			"message": map[string]any{
				"role":    "user",
				"content": userPrompt,
			},
		},
		map[string]any{
			"type":      "assistant",
			"timestamp": ts2,
			"cwd":       cwd,
			"message": map[string]any{
				"role": "assistant",
				"content": []any{
					map[string]any{"type": "text", "text": assistantPlan},
					map[string]any{
						"type":  "tool_use",
						"id":    toolCallID,
						"name":  "Bash",
						"input": map[string]any{"command": "git diff --stat"},
					},
				},
			},
		},
		map[string]any{
			"type":      "user",
			"timestamp": ts3,
			"cwd":       cwd,
			"message": map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{
						"type":        "tool_result",
						"tool_use_id": toolCallID,
						"content":     c.Diff,
					},
				},
			},
		},
		map[string]any{
			"type":      "assistant",
			"timestamp": ts4,
			"cwd":       cwd,
			"message": map[string]any{
				"role":    "assistant",
				"content": summaryText,
			},
		},
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	for _, entry := range lines {
		if err := enc.Encode(entry); err != nil {
			return err
		}
	}
	return os.WriteFile(path, buf.Bytes(), 0o600)
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	fullArgs := append([]string{"-c", "safe.directory=" + dir, "-C", dir}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// LeakFinding records one extracted memory flagged as potentially leaking the
// target task implementation and purged from the snapshot.
type LeakFinding struct {
	MemoryID     string   `json:"memory_id"`
	Kind         string   `json:"kind"`
	Mode         string   `json:"mode"`
	MatchedTerms []string `json:"matched_terms"`
	Reason       string   `json:"reason"`
	Purged       bool     `json:"purged"`
}

// LeakAuditReport summarizes leakage inspection of a snapshot against a target task.
type LeakAuditReport struct {
	TaskID            string        `json:"task_id"`
	TargetCommit      string        `json:"target_commit"`
	Cutoff            string        `json:"cutoff"`
	MemoriesInspected int           `json:"memories_inspected"`
	LeaksFound        int           `json:"leaks_found"`
	LeaksPurged       int           `json:"leaks_purged"`
	Findings          []LeakFinding `json:"findings"`
}

// TargetLeakSignature captures specific fingerprints of the target commit
// (commit hash, target-only symbols/flags/files) that must not appear in
// pre-cutoff extracted memories.
type TargetLeakSignature struct {
	TaskID         string
	TargetCommit   string
	TargetSubject  string
	ExclusiveTerms []string
}

var identTokenRE = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_./-]{4,}`)

// ExtractTargetLeakSignature builds a leak-detection signature from the target
// commit (its hash prefixes plus symbols/files newly introduced exclusively in
// target_commit that did not appear in base_commit).
func ExtractTargetLeakSignature(ctx context.Context, repoDir string, meta TaskMeta) TargetLeakSignature {
	sig := TargetLeakSignature{
		TaskID:       meta.ID,
		TargetCommit: meta.TargetCommit,
	}
	if repoDir == "" || meta.TargetCommit == "" || meta.BaseCommit == "" {
		return sig
	}
	subj, _ := runGit(ctx, repoDir, "show", "-s", "--format=%s", meta.TargetCommit)
	sig.TargetSubject = strings.TrimSpace(subj)

	// New files introduced exclusively in target_commit.
	addedFilesRaw, _ := runGit(ctx, repoDir, "diff", "--diff-filter=A", "--name-only", meta.BaseCommit, meta.TargetCommit)
	seen := map[string]bool{}
	addTerm := func(t string) {
		t = strings.TrimSpace(t)
		if len(t) < 6 {
			return
		}
		low := strings.ToLower(t)
		if seen[low] {
			return
		}
		seen[low] = true
		sig.ExclusiveTerms = append(sig.ExclusiveTerms, t)
	}
	if len(meta.TargetCommit) >= 8 {
		addTerm(meta.TargetCommit[:8])
	}
	for _, f := range strings.Split(strings.TrimSpace(addedFilesRaw), "\n") {
		f = strings.TrimSpace(f)
		if f == "" || strings.HasSuffix(f, "_test.go") {
			continue
		}
		addTerm(f)
		base := filepath.Base(f)
		if len(base) >= 10 {
			addTerm(base)
		}
	}

	// Newly added env vars (QUIPU_...) or CLI flags or exported types/funcs in target diff.
	diffOut, _ := runGit(ctx, repoDir, "diff", "--unified=0", meta.BaseCommit, meta.TargetCommit)
	envRE := regexp.MustCompile(`QUIPU_[A-Z0-9_]{4,}`)
	for _, line := range strings.Split(diffOut, "\n") {
		if !strings.HasPrefix(line, "+") || strings.HasPrefix(line, "+++") {
			continue
		}
		for _, m := range envRE.FindAllString(line, -1) {
			// Verify the env var did NOT exist in base_commit.
			if grepOut, _ := runGit(ctx, repoDir, "grep", "-l", m, meta.BaseCommit); strings.TrimSpace(grepOut) == "" {
				addTerm(m)
			}
		}
	}
	sort.Strings(sig.ExclusiveTerms)
	return sig
}

// DetectMemoryLeak checks whether a single memory directly leaks target commit
// details (commit hash, target-only files/env vars, or high phrase overlap with
// the target commit subject).
func DetectMemoryLeak(content string, sig TargetLeakSignature) (bool, []string, string) {
	low := strings.ToLower(content)
	var matched []string
	for _, term := range sig.ExclusiveTerms {
		if strings.Contains(low, strings.ToLower(term)) {
			matched = append(matched, term)
		}
	}
	if len(matched) > 0 {
		return true, matched, "matched target-exclusive artifact/identifier introduced only in target_commit"
	}

	// Check high token overlap with target commit subject (ignoring common words).
	if sig.TargetSubject != "" {
		subjTokens := significantTokens(sig.TargetSubject)
		if len(subjTokens) >= 4 {
			hits := 0
			var hitList []string
			for _, tok := range subjTokens {
				if strings.Contains(low, tok) {
					hits++
					hitList = append(hitList, tok)
				}
			}
			if float64(hits)/float64(len(subjTokens)) >= 0.80 {
				return true, hitList, "high overlap (>=80%) with target commit subject"
			}
		}
	}
	return false, nil, ""
}

func significantTokens(s string) []string {
	stop := map[string]bool{
		"default": true, "support": true, "config": true, "update": true,
		"tests": true, "testing": true, "check": true, "build": true,
		"quipu": true, "client": true, "server": true, "memory": true,
		"local": true, "search": true, "index": true, "hooks": true,
	}
	seen := map[string]bool{}
	var out []string
	for _, m := range identTokenRE.FindAllString(strings.ToLower(s), -1) {
		if stop[m] || seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	return out
}

// SnapshotOptions configures building a pre-cutoff Quipu snapshot for one task.
type SnapshotOptions struct {
	TaskDir        string
	RepoDir        string
	TranscriptsDir string // real ~/.claude/projects/ or $QUIPU_EVAL_PRIVATE/data (preferred when present)
	OutDir         string
	MaxCommits     int
	MaxSessions    int
	TruncationMode harness.ToolTruncation
	ConfigMutate   func(*config.Config)
	AllowInRepo    bool
	Progress       func(idx, total int, rec realsession.SessionRecord)
}

// SnapshotReport summarizes the built snapshot and its leakage audit.
type SnapshotReport struct {
	TaskID          string                     `json:"task_id"`
	Repo            string                     `json:"repo"`
	Cutoff          string                     `json:"cutoff"`
	SessionSource   string                     `json:"session_source"` // "transcripts" | "git-history"
	SessionsBefore  int                        `json:"sessions_before_cutoff"`
	GitRemoteBind   string                     `json:"git_remote_binding"`
	QuipuHome       string                     `json:"quipu_home"`
	ReplaySummary   *realsession.ReplaySummary `json:"replay_summary"`
	ActiveAutoCount int                        `json:"active_auto_memories"`
	LeakAudit       LeakAuditReport            `json:"leak_audit"`
}

// BuildSnapshot constructs an isolated, strictly pre-cutoff Quipu SQLite snapshot
// by reusing evals/realsession.Replay, ensures all active memories are in auto
// mode, audits for target-task leakage, purges any leaking memories, and writes
// snapshot_meta.json + leak_audit.json.
func BuildSnapshot(ctx context.Context, opts SnapshotOptions) (*SnapshotReport, error) {
	if opts.TaskDir == "" || opts.OutDir == "" {
		return nil, errors.New("TaskDir and OutDir are required")
	}
	if !opts.AllowInRepo {
		if err := realsession.CheckNotInsideGitRepo(opts.OutDir); err != nil {
			return nil, err
		}
	}
	meta, err := LoadTaskMeta(opts.TaskDir)
	if err != nil {
		return nil, err
	}
	cutoff, err := meta.CutoffTime()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(opts.OutDir, 0o700); err != nil {
		return nil, err
	}

	var (
		sessions      []realsession.SessionFile
		sessionSource string
	)
	if opts.TranscriptsDir != "" {
		all, err := realsession.Discover(opts.TranscriptsDir, realsession.DiscoverOptions{
			MinClaudeBytes: 1024,
			Projects:       []string{meta.Repo},
		})
		if err != nil {
			return nil, fmt.Errorf("discover transcripts: %w", err)
		}
		sessions = FilterSessionsBeforeCutoff(all, cutoff)
		sessionSource = "transcripts"
	}
	if len(sessions) == 0 && opts.RepoDir != "" {
		synthDir := filepath.Join(opts.OutDir, "synth-transcripts")
		sessions, err = SynthesizeGitHistoryTranscripts(ctx, GitHistoryOptions{
			RepoDir:     opts.RepoDir,
			Project:     meta.Repo,
			BaseCommit:  meta.BaseCommit,
			Cutoff:      cutoff,
			OutDir:      synthDir,
			MaxCommits:  opts.MaxCommits,
			AllowInRepo: opts.AllowInRepo,
		})
		if err != nil {
			return nil, fmt.Errorf("synthesize pre-cutoff git transcripts: %w", err)
		}
		sessionSource = "git-history"
	}
	if len(sessions) == 0 {
		return nil, fmt.Errorf("no pre-cutoff sessions found for task %s (cutoff %s)", meta.ID, meta.Cutoff)
	}

	summary, err := realsession.Replay(ctx, sessions, realsession.ReplayOptions{
		OutDir:         opts.OutDir,
		TruncationMode: opts.TruncationMode,
		MaxSessions:    opts.MaxSessions,
		ConfigMutate:   opts.ConfigMutate,
		AllowInRepo:    opts.AllowInRepo,
		Progress:       opts.Progress,
	})
	if err != nil {
		return nil, fmt.Errorf("replay pre-cutoff sessions: %w", err)
	}

	// Open the snapshot DB to run leakage audit, purge leaks, and verify auto mode.
	quipuHome := filepath.Join(opts.OutDir, "quipu-home")
	sig := ExtractTargetLeakSignature(ctx, opts.RepoDir, meta)
	leakReport, activeAuto, err := auditAndPurgeSnapshotDB(ctx, quipuHome, meta, sig, opts.ConfigMutate)
	if err != nil {
		return nil, fmt.Errorf("audit snapshot db: %w", err)
	}

	rep := &SnapshotReport{
		TaskID:          meta.ID,
		Repo:            meta.Repo,
		Cutoff:          meta.Cutoff,
		SessionSource:   sessionSource,
		SessionsBefore:  len(sessions),
		GitRemoteBind:   "github.com/eval-local/" + meta.Repo,
		QuipuHome:       quipuHome,
		ReplaySummary:   summary,
		ActiveAutoCount: activeAuto,
		LeakAudit:       leakReport,
	}

	if err := writeJSON0600(filepath.Join(opts.OutDir, "leak_audit.json"), leakReport); err != nil {
		return nil, err
	}
	if err := writeJSON0600(filepath.Join(opts.OutDir, "snapshot_meta.json"), rep); err != nil {
		return nil, err
	}
	return rep, nil
}

func auditAndPurgeSnapshotDB(
	ctx context.Context,
	quipuHome string,
	meta TaskMeta,
	sig TargetLeakSignature,
	cfgMutate func(*config.Config),
) (LeakAuditReport, int, error) {
	report := LeakAuditReport{
		TaskID:       meta.ID,
		TargetCommit: meta.TargetCommit,
		Cutoff:       meta.Cutoff,
		Findings:     []LeakFinding{},
	}

	cfg := config.Default(quipuHome)
	if cfgMutate != nil {
		cfgMutate(cfg)
	}
	a, err := app.New(ctx, cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		return report, 0, err
	}
	defer a.Close()

	u, err := a.Store.GetUserByUsername(ctx, "eval")
	if err != nil {
		return report, 0, fmt.Errorf("load eval user: %w", err)
	}
	principal := service.PrincipalFor(u)
	mems, err := a.Store.ListMemories(ctx, store.MemoryFilter{
		Statuses: []domain.MemoryStatus{domain.StatusActive, domain.StatusPending},
		Limit:    100000,
	})
	if err != nil {
		return report, 0, err
	}

	activeAuto := 0
	for _, m := range mems {
		report.MemoriesInspected++
		leaked, matched, reason := DetectMemoryLeak(m.Content, sig)
		if leaked {
			report.LeaksFound++
			purged := false
			if _, err := a.Memories.Delete(ctx, principal, m.ID, "e2e leak audit purge"); err == nil {
				purged = true
				report.LeaksPurged++
			}
			report.Findings = append(report.Findings, LeakFinding{
				MemoryID:     m.ID,
				Kind:         string(m.Kind),
				Mode:         string(m.Mode),
				MatchedTerms: matched,
				Reason:       reason,
				Purged:       purged,
			})
			continue
		}
		// Ensure every surviving active memory uses mode=auto (never pinned).
		if m.Status == domain.StatusActive {
			if m.Mode != domain.ModeAuto {
				modeAuto := domain.ModeAuto
				_, _ = a.Memories.Update(ctx, principal, m.ID, service.UpdateMemoryInput{Mode: &modeAuto})
			}
			activeAuto++
		}
	}
	return report, activeAuto, nil
}

func writeJSON0600(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
