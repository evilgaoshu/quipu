package routeb

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/evals/realsession"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/extract"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/rulesync"
	"github.com/evilgaoshu/quipu/internal/secrets"
	"github.com/evilgaoshu/quipu/internal/server"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
	"github.com/evilgaoshu/quipu/internal/textseg"
	"github.com/evilgaoshu/quipu/internal/tokens"
)

// RunOptions configures a Route B daily replay + rulesync dry-run evaluation.
type RunOptions struct {
	DataDir      string
	RepoDir      string
	OutDir       string
	Project      string
	Provider     string // openai | gemini (default openai for DeepSeek)
	BaseURL      string
	APIKey       string
	LLMModel     string
	EmbedModel   string // optional; empty = FTS5 keyword fallback
	MaxTokens    int
	Timezone     string // default Asia/Shanghai (UTC+8)
	MaxSessions  int
	AllowInRepo  bool
	ConfigMutate func(*config.Config)
	Progress     func(msg string)
}

// SessionRecord stores the extraction result for one replayed session.
type SessionRecord struct {
	SessionKey      string            `json:"session_key"`
	Source          string            `json:"source"`
	IsSubagent      bool              `json:"is_subagent"`
	Project         string            `json:"project"`
	DayLocal        string            `json:"day_local"`
	StartedAt       time.Time         `json:"started_at"`
	EndedAt         time.Time         `json:"ended_at"`
	SizeBytes       int64             `json:"size_bytes"`
	Messages        int               `json:"messages"`
	SessionTokens   int               `json:"session_tokens"`
	Status          string            `json:"status"`
	Error           string            `json:"error,omitempty"`
	Chunks          int               `json:"chunks"`
	Proposed        int               `json:"proposed"`
	Created         int               `json:"created"`
	PendingReview   int               `json:"pending_review"`
	UpdateProposed  int               `json:"update_proposed"`
	ArchiveProposed int               `json:"archive_proposed"`
	Duplicates      int               `json:"duplicates"`
	Skipped         int               `json:"skipped"`
	PoisonFlagged   int               `json:"poison_flagged"`
	LLMCalls        int               `json:"llm_calls"`
	InputTokens     int               `json:"input_tokens"`
	OutputTokens    int               `json:"output_tokens"`
	DurationMS      int64             `json:"duration_ms"`
	Outcomes        []extract.Outcome `json:"outcomes,omitempty"`
}

// DiffEntry represents one added or modified rule line in a daily PR diff.
type DiffEntry struct {
	RowID         string        `json:"row_id"`
	Repo          string        `json:"repo"`
	Date          string        `json:"date"`
	CommitSHA     string        `json:"commit_sha"`
	TargetFile    string        `json:"target_file"`
	DiffOp        string        `json:"diff_op"` // add | modify
	MemoryID      string        `json:"memory_id"`
	Kind          string        `json:"kind"`
	Mode          string        `json:"mode"`
	Trust         string        `json:"trust"`
	Content       string        `json:"content"`
	RenderedLine  string        `json:"rendered_line"`
	PrevContent   string        `json:"prev_content,omitempty"`
	SessionKey    string        `json:"session_key"`
	SessionSource string        `json:"session_source"`
	IsSubagent    bool          `json:"is_subagent"`
	Evidence      string        `json:"evidence"`
	Overlap       OverlapResult `json:"overlap"`
}

// DailySnapshot summarizes the end-of-day rulesync dry-run for one calendar day.
type DailySnapshot struct {
	Date                  string         `json:"date"`
	Repo                  string         `json:"repo"`
	CommitSHA             string         `json:"commit_sha"`
	CommitTime            string         `json:"commit_time,omitempty"`
	ExistingRuleFiles     map[string]int `json:"existing_rule_files"`
	SessionsCount         int            `json:"sessions_count"`
	SessionsOK            int            `json:"sessions_ok"`
	SessionsFailed        int            `json:"sessions_failed"`
	SessionTokens         int            `json:"session_tokens"`
	LLMCalls              int            `json:"llm_calls"`
	InputTokens           int            `json:"input_tokens"`
	OutputTokens          int            `json:"output_tokens"`
	ReviewQueueItemsDay   int            `json:"review_queue_items_day"`
	PendingReviewDay      int            `json:"pending_review_day"`
	UpdateProposedDay     int            `json:"update_proposed_day"`
	ArchiveProposedDay    int            `json:"archive_proposed_day"`
	ActiveMemoriesTotal   int            `json:"active_memories_total"`
	PendingMemoriesTotal  int            `json:"pending_memories_total"`
	PRAddedEntries        int            `json:"pr_added_entries"`
	PRModifiedEntries     int            `json:"pr_modified_entries"`
	PRRemovedEntries      int            `json:"pr_removed_entries"`
	PRTotalChangedEntries int            `json:"pr_total_changed_entries"`
	PRAddedMarkdownLines  int            `json:"pr_added_markdown_lines"`
	OverlapCounts         map[string]int `json:"overlap_counts"`
	SecretHits            int            `json:"secret_hits"`
	FullBlock             string         `json:"full_block"`
	UnifiedDiff           string         `json:"unified_diff"`
	Changes               []DiffEntry    `json:"changes"`
}

// RunSummary contains aggregate privacy-safe metrics across all replayed days.
type RunSummary struct {
	GeneratedAt            time.Time      `json:"generated_at"`
	Project                string         `json:"project"`
	Repo                   string         `json:"repo"`
	Provider               string         `json:"provider"`
	LLMModel               string         `json:"llm_model"`
	EmbedModel             string         `json:"embed_model"`
	Timezone               string         `json:"timezone"`
	ActiveDays             int            `json:"active_days"`
	SessionsTotal          int            `json:"sessions_total"`
	SessionsOK             int            `json:"sessions_ok"`
	SessionsFailed         int            `json:"sessions_failed"`
	SessionsEmpty          int            `json:"sessions_empty"`
	TotalMessages          int            `json:"total_messages"`
	TotalSessionTokens     int            `json:"total_session_tokens"`
	TotalChunks            int            `json:"total_chunks"`
	TotalLLMCalls          int            `json:"total_llm_calls"`
	TotalInputTokens       int            `json:"total_input_tokens"`
	TotalOutputTokens      int            `json:"total_output_tokens"`
	TotalActiveMemories    int            `json:"total_active_memories"`
	TotalPendingMemories   int            `json:"total_pending_memories"`
	TotalPRChanges         int            `json:"total_pr_changes"`
	MeanPRChangesPerDay    float64        `json:"mean_pr_changes_per_day"`
	MaxPRChangesPerDay     int            `json:"max_pr_changes_per_day"`
	MeanPRMarkdownLinesDay float64        `json:"mean_pr_markdown_lines_per_day"`
	MaxPRMarkdownLinesDay  int            `json:"max_pr_markdown_lines_per_day"`
	MeanReviewItemsPerDay  float64        `json:"mean_review_items_per_day"`
	MaxReviewItemsPerDay   int            `json:"max_review_items_per_day"`
	ByKind                 map[string]int `json:"by_kind"`
	ByOverlap              map[string]int `json:"by_overlap"`
	ByDay                  []DayBrief     `json:"by_day"`
}

// DayBrief is a privacy-safe per-day summary row for reports.
type DayBrief struct {
	Date                  string         `json:"date"`
	CommitSHA             string         `json:"commit_sha"`
	Sessions              int            `json:"sessions"`
	SessionTokens         int            `json:"session_tokens"`
	ReviewQueueItems      int            `json:"review_queue_items"`
	ActiveMemoriesTotal   int            `json:"active_memories_total"`
	PRAddedEntries        int            `json:"pr_added_entries"`
	PRModifiedEntries     int            `json:"pr_modified_entries"`
	PRRemovedEntries      int            `json:"pr_removed_entries"`
	PRTotalChangedEntries int            `json:"pr_total_changed_entries"`
	PRAddedMarkdownLines  int            `json:"pr_added_markdown_lines"`
	OverlapCounts         map[string]int `json:"overlap_counts"`
}

// Run executes chronological daily replay and end-of-day rulesync dry-runs.
func Run(ctx context.Context, opts RunOptions) (*RunSummary, error) {
	if opts.DataDir == "" {
		return nil, errors.New("DataDir is required")
	}
	if opts.OutDir == "" {
		return nil, errors.New("OutDir is required")
	}
	if !opts.AllowInRepo {
		if err := realsession.CheckNotInsideGitRepo(opts.OutDir); err != nil {
			return nil, err
		}
	}
	if opts.Project == "" {
		opts.Project = "quipu"
	}
	if opts.Timezone == "" {
		opts.Timezone = "Asia/Shanghai"
	}
	loc, err := time.LoadLocation(opts.Timezone)
	if err != nil {
		loc = time.FixedZone("UTC+8", 8*3600)
	}
	if opts.MaxTokens <= 0 {
		opts.MaxTokens = 8192
	}

	if err := os.MkdirAll(opts.OutDir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(opts.OutDir, 0o700); err != nil {
		return nil, err
	}

	sessions, err := DiscoverAntigravity(opts.DataDir, opts.Project, loc)
	if err != nil {
		return nil, fmt.Errorf("discover sessions: %w", err)
	}
	if len(sessions) == 0 {
		return nil, fmt.Errorf("no Antigravity JSONL transcripts found in %s", opts.DataDir)
	}
	if opts.MaxSessions > 0 && len(sessions) > opts.MaxSessions {
		sessions = sessions[:opts.MaxSessions]
	}

	repoRemote := "github.com/evilgaoshu/" + opts.Project
	if opts.RepoDir != "" {
		if gi, ok := harness.ReadGit(opts.RepoDir); ok && gi.Remote != "" {
			repoRemote = domain.NormalizeGitRemote(gi.Remote)
		}
	}

	dbHome := filepath.Join(opts.OutDir, "quipu-home")
	if err := os.MkdirAll(dbHome, 0o700); err != nil {
		return nil, err
	}
	cfg := config.Default(dbHome)
	cfg.Capture.ExtractTokens = 1 << 30 // extract cleanly at SessionEnd with real chunking
	cfg.Capture.Retain = config.RetainDays
	cfg.Capture.RetainDays = 90
	cfg.Capture.ExtractMaxTokens = opts.MaxTokens

	provName := opts.Provider
	llmModel := opts.LLMModel
	embedModel := opts.EmbedModel

	if opts.ConfigMutate != nil {
		opts.ConfigMutate(cfg)
		if provName == "" {
			provName = cfg.LLM.Provider
		}
		if llmModel == "" {
			llmModel = cfg.LLM.Model
		}
		if embedModel == "" {
			embedModel = cfg.Embedding.Model
		}
	} else {
		env, ok := provider.LoadTestEnv()
		baseURL := opts.BaseURL
		apiKey := opts.APIKey
		if ok {
			if baseURL == "" {
				baseURL = env.BaseURL
			}
			if apiKey == "" {
				apiKey = env.APIKey
			}
			if llmModel == "" {
				llmModel = env.LLMModel
			}
		}
		if baseURL == "" || apiKey == "" {
			return nil, errors.New("model gateway credentials not found: configure ~/.config/quipu/dev.env or pass --base-url / --api-key")
		}
		if provName == "" {
			provName = provider.OpenAI
		}
		if llmModel == "" {
			llmModel = "deepseek-v4.1-flash"
		}
		cfg.LLM = config.ProviderConfig{
			Provider:  provName,
			BaseURL:   baseURL,
			APIKey:    apiKey,
			Model:     llmModel,
			MaxTokens: opts.MaxTokens,
			Timeout:   config.Duration(240 * time.Second),
		}
		if embedModel != "" {
			cfg.Embedding = config.EmbeddingConfig{
				Provider: provName,
				BaseURL:  baseURL,
				APIKey:   apiKey,
				Model:    embedModel,
				Dim:      768,
				Timeout:  config.Duration(60 * time.Second),
			}
		}
	}

	a, err := app.New(ctx, cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		return nil, fmt.Errorf("init quipu app: %w", err)
	}
	defer a.Close()
	if err := a.Search.Start(ctx); err != nil {
		return nil, fmt.Errorf("start search: %w", err)
	}

	userPrincipal, err := ensureEvalUser(ctx, a)
	if err != nil {
		return nil, err
	}
	agentID, apiKey, err := ensureEvalAgent(ctx, a, userPrincipal)
	if err != nil {
		return nil, err
	}

	proj, err := ensureProject(ctx, a, userPrincipal, agentID, opts.Project, repoRemote)
	if err != nil {
		return nil, err
	}

	srv := httptest.NewServer(server.Handler(a))
	defer srv.Close()

	sessionsLogPath := filepath.Join(opts.OutDir, "sessions.jsonl")
	doneRecords, err := loadSessionRecords(sessionsLogPath)
	if err != nil {
		return nil, err
	}
	logFile, err := os.OpenFile(sessionsLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	defer logFile.Close()
	logEnc := json.NewEncoder(logFile)
	logEnc.SetEscapeHTML(false)

	// Group sessions by local calendar day (UTC+8).
	var days []string
	sessionsByDay := map[string][]SessionFile{}
	sessionMetaByKey := map[string]SessionFile{}
	for _, sf := range sessions {
		if _, ok := sessionsByDay[sf.DayLocal]; !ok {
			days = append(days, sf.DayLocal)
		}
		sessionsByDay[sf.DayLocal] = append(sessionsByDay[sf.DayLocal], sf)
		sessionMetaByKey[sf.SessionKey] = sf
	}
	sort.Strings(days)

	// Load already-completed daily snapshots so interrupted runs preserve exact
	// historical day snapshots rather than recomputing Day 1 from Day 3 DB state.
	snapshotsPath := filepath.Join(opts.OutDir, "daily_snapshots.json")
	savedSnaps, err := loadSnapshots(snapshotsPath)
	if err != nil {
		return nil, err
	}
	savedByDay := map[string]DailySnapshot{}
	for _, sn := range savedSnaps {
		savedByDay[sn.Date] = sn
	}

	prevActiveByID := map[string]string{} // memory_id -> content from previous day
	prevBlock := ""

	var (
		allRecords   []SessionRecord
		allSnapshots []DailySnapshot
		allChanges   []DiffEntry
		parseOpts    = harness.ParseOptions{ToolTruncation: harness.ToolTruncateHeadTail}
	)

	syncClient := &rulesync.Client{
		BaseURL:    srv.URL,
		APIKey:     apiKey,
		HTTPClient: srv.Client(),
	}

	sessionIdx := 0
	for _, day := range days {
		daySessions := sessionsByDay[day]
		var dayRecs []SessionRecord

		// Check if this entire day was already snapshotted in a prior run.
		if prevSnap, ok := savedByDay[day]; ok && allDaySessionsDone(daySessions, doneRecords) {
			for _, sf := range daySessions {
				sessionIdx++
				rec := doneRecords[sf.SessionKey]
				dayRecs = append(dayRecs, rec)
				allRecords = append(allRecords, rec)
			}
			allSnapshots = append(allSnapshots, prevSnap)
			allChanges = append(allChanges, prevSnap.Changes...)
			prevBlock = prevSnap.FullBlock
			prevActiveByID = reconstructActiveMap(prevActiveByID, prevSnap.Changes)
			if opts.Progress != nil {
				opts.Progress(fmt.Sprintf("[resume] day %s loaded from checkpoint (%d changes)", day, len(prevSnap.Changes)))
			}
			continue
		}

		for _, sf := range daySessions {
			sessionIdx++
			if prev, ok := doneRecords[sf.SessionKey]; ok && (prev.Status == extract.RunOK || prev.Status == extract.RunSkipped || prev.Status == "empty") {
				dayRecs = append(dayRecs, prev)
				allRecords = append(allRecords, prev)
				if opts.Progress != nil {
					opts.Progress(fmt.Sprintf("[%d/%d] %s %s (cached: %s)", sessionIdx, len(sessions), day, shortID(sf.SessionKey), prev.Status))
				}
				continue
			}

			var rec SessionRecord
			for attempt := 0; attempt < 3; attempt++ {
				rec = replayOneSession(ctx, srv.URL, apiKey, a, sf, repoRemote, parseOpts)
				if rec.Status != extract.RunFailed || (!strings.Contains(rec.Error, "rate_limited") && !strings.Contains(rec.Error, "429") && !strings.Contains(rec.Error, "timeout")) {
					break
				}
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(time.Duration(20*(attempt+1)) * time.Second):
				}
			}
			if err := logEnc.Encode(rec); err != nil {
				return nil, err
			}
			doneRecords[sf.SessionKey] = rec
			dayRecs = append(dayRecs, rec)
			allRecords = append(allRecords, rec)
			if opts.Progress != nil {
				opts.Progress(fmt.Sprintf("[%d/%d] %s %s status=%s msgs=%d tok=%d created=%d pending=%d upd=%d dup=%d calls=%d err=%s",
					sessionIdx, len(sessions), day, shortID(sf.SessionKey), rec.Status, rec.Messages, rec.SessionTokens,
					rec.Created, rec.PendingReview, rec.UpdateProposed, rec.Duplicates, rec.LLMCalls, rec.Error))
			}
		}

		// End-of-day snapshot: checkout day's last commit's CLAUDE.md / AGENTS.md and run unmodified rulesync.Sync.
		snap, curActiveByID, err := buildDailySnapshot(ctx, a, syncClient, proj, opts.RepoDir, repoRemote, day, loc, dayRecs, sessionMetaByKey, prevActiveByID, prevBlock)
		if err != nil {
			return nil, fmt.Errorf("daily snapshot %s: %w", day, err)
		}
		allSnapshots = append(allSnapshots, snap)
		allChanges = append(allChanges, snap.Changes...)
		prevActiveByID = curActiveByID
		prevBlock = snap.FullBlock

		// Persist snapshots incrementally after every day.
		if err := writeJSONFile(snapshotsPath, allSnapshots); err != nil {
			return nil, err
		}
		if opts.Progress != nil {
			opts.Progress(fmt.Sprintf("=== Day %s done: commit=%s active=%d pr_changes=%d (add=%d mod=%d rm=%d) overlap=%v ===",
				day, shortID(snap.CommitSHA), snap.ActiveMemoriesTotal, snap.PRTotalChangedEntries,
				snap.PRAddedEntries, snap.PRModifiedEntries, snap.PRRemovedEntries, snap.OverlapCounts))
		}
	}

	if err := writeChangesJSONL(filepath.Join(opts.OutDir, "daily_changes.jsonl"), allChanges); err != nil {
		return nil, err
	}

	summary := buildSummary(opts.Project, repoRemote, provName, llmModel, embedModel, opts.Timezone, allRecords, allSnapshots, allChanges)
	if err := writeJSONFile(filepath.Join(opts.OutDir, "summary.json"), summary); err != nil {
		return nil, err
	}
	return summary, nil
}

func buildDailySnapshot(
	ctx context.Context,
	a *app.App,
	syncClient *rulesync.Client,
	proj *domain.Project,
	repoDir, repoRemote, day string,
	loc *time.Location,
	dayRecs []SessionRecord,
	sessionMetaByKey map[string]SessionFile,
	prevActiveByID map[string]string,
	prevBlock string,
) (DailySnapshot, map[string]string, error) {
	commitSHA, commitTime, ruleFiles, err := readRuleFilesAtDayEnd(repoDir, day, loc)
	if err != nil {
		return DailySnapshot{}, nil, err
	}

	tmpDir, err := os.MkdirTemp("", "quipu-routeb-day-*")
	if err != nil {
		return DailySnapshot{}, nil, err
	}
	defer os.RemoveAll(tmpDir)

	if err := seedTempCheckout(tmpDir, repoRemote, ruleFiles); err != nil {
		return DailySnapshot{}, nil, err
	}

	// Parse existing CLAUDE.md / AGENTS.md for overlap measurement.
	var existingRuleLines []RuleLine
	existingCounts := map[string]int{}
	for name, body := range ruleFiles {
		parsed := ParseRuleDoc(name, body)
		existingRuleLines = append(existingRuleLines, parsed...)
		existingCounts[name] = len(strings.Split(strings.TrimRight(body, "\n"), "\n"))
	}
	targetFile := "CLAUDE.md"
	if _, ok := ruleFiles["CLAUDE.md"]; !ok {
		if _, ok2 := ruleFiles["AGENTS.md"]; ok2 {
			targetFile = "AGENTS.md"
		}
	}

	// Run unmodified rulesync.Sync in dry-run mode against the local isolated server.
	var (
		fullBlock   string
		secretHits  int
		selectedIDs []string
	)
	syncOpts := rulesync.Options{
		Dir:           tmpDir,
		ProjectRef:    proj.Name,
		Include:       "all",
		AllowPersonal: true,
		DryRun:        true,
	}
	if len(ruleFiles) == 0 {
		syncOpts.Files = []string{"CLAUDE.md"}
	}
	rep, serr := rulesync.Sync(ctx, syncClient, syncOpts)
	if serr != nil {
		var secErr *rulesync.SecretError
		if errors.As(serr, &secErr) {
			secretHits = len(secErr.Hits)
		} else {
			return DailySnapshot{}, nil, fmt.Errorf("rulesync.Sync: %w", serr)
		}
	} else {
		selectedIDs = rep.MemoryIDs
		for _, fr := range rep.Files {
			if fr.Block != "" {
				fullBlock = fr.Block
				break
			}
		}
	}

	// Load current active & pending memories directly from isolated SQLite for provenance.
	activeMems, err := a.Store.ListMemories(ctx, store.MemoryFilter{
		ProjectIDs: []string{proj.ID},
		Statuses:   []domain.MemoryStatus{domain.StatusActive},
		Limit:      100000,
	})
	if err != nil {
		return DailySnapshot{}, nil, err
	}
	pendingMems, err := a.Store.ListMemories(ctx, store.MemoryFilter{
		ProjectIDs: []string{proj.ID},
		Statuses:   []domain.MemoryStatus{domain.StatusPending},
		Limit:      100000,
	})
	if err != nil {
		return DailySnapshot{}, nil, err
	}

	// Filter active memories with the exact same rulesync.SelectMemories logic.
	inc, _ := rulesync.ParseInclude("all")
	selected := rulesync.SelectMemories(activeMems, inc, repoRemote, domain.Now())
	if fullBlock == "" && len(selected) > 0 {
		if blk, rerr := rulesync.RenderBlock(proj.ID, selected); rerr == nil {
			fullBlock = blk
		}
	}
	_ = selectedIDs

	// Build DB session ID -> external session key map.
	sessKeyByDBID := map[string]string{}
	if sessRows, err := a.Store.ListHarnessSessions(ctx, store.SessionFilter{Limit: 100000}); err == nil {
		for _, s := range sessRows {
			sessKeyByDBID[s.ID] = s.ExternalID
		}
	}

	curActiveByID := map[string]string{}
	for _, m := range selected {
		curActiveByID[m.ID] = m.Content
	}

	overlapCounts := map[string]int{
		string(OverlapExactOrNearDup): 0,
		string(OverlapPartial):        0,
		string(OverlapNovel):          0,
	}

	var (
		changes       []DiffEntry
		addedCount    int
		modifiedCount int
		removedCount  int
		rowSeq        int
	)
	for _, m := range selected {
		prevContent, existed := prevActiveByID[m.ID]
		if existed && prevContent == m.Content {
			continue
		}
		diffOp := "add"
		if existed {
			diffOp = "modify"
			modifiedCount++
		} else {
			addedCount++
		}
		rowSeq++
		sessKey := sessKeyByDBID[m.Source.SessionID]
		meta := sessionMetaByKey[sessKey]

		evidence := strings.TrimSpace(m.Source.Excerpt)
		if evidence == "" && m.Source.SessionID != "" {
			evidence = bestSessionSnippet(ctx, a.Store, m.Source.SessionID, m.Content)
		}
		evidence, _ = secrets.Redact(evidence)
		evidence = domain.TruncateRunes(strings.TrimSpace(evidence), 500)

		renderedLine := "- " + strings.ReplaceAll(strings.TrimSpace(m.Content), "\n", " ")
		ov := CheckOverlap(m.Content, existingRuleLines)
		overlapCounts[string(ov.Status)]++

		changes = append(changes, DiffEntry{
			RowID:         fmt.Sprintf("%s-%s-%03d", proj.Name, day, rowSeq),
			Repo:          proj.Name,
			Date:          day,
			CommitSHA:     commitSHA,
			TargetFile:    targetFile,
			DiffOp:        diffOp,
			MemoryID:      m.ID,
			Kind:          string(m.Kind),
			Mode:          string(m.Mode),
			Trust:         string(m.Trust),
			Content:       m.Content,
			RenderedLine:  renderedLine,
			PrevContent:   prevContent,
			SessionKey:    sessKey,
			SessionSource: meta.Source,
			IsSubagent:    meta.IsSubagent,
			Evidence:      evidence,
			Overlap:       ov,
		})
	}
	for id := range prevActiveByID {
		if _, ok := curActiveByID[id]; !ok {
			removedCount++
		}
	}

	unifiedDiff, addedMDLines := computeLineDiff(prevBlock, fullBlock)

	snap := DailySnapshot{
		Date:                  day,
		Repo:                  proj.Name,
		CommitSHA:             commitSHA,
		CommitTime:            commitTime,
		ExistingRuleFiles:     existingCounts,
		SessionsCount:         len(dayRecs),
		ActiveMemoriesTotal:   len(selected),
		PendingMemoriesTotal:  len(pendingMems),
		PRAddedEntries:        addedCount,
		PRModifiedEntries:     modifiedCount,
		PRRemovedEntries:      removedCount,
		PRTotalChangedEntries: addedCount + modifiedCount + removedCount,
		PRAddedMarkdownLines:  addedMDLines,
		OverlapCounts:         overlapCounts,
		SecretHits:            secretHits,
		FullBlock:             fullBlock,
		UnifiedDiff:           unifiedDiff,
		Changes:               changes,
	}
	for _, r := range dayRecs {
		switch r.Status {
		case extract.RunOK:
			snap.SessionsOK++
		case extract.RunFailed:
			snap.SessionsFailed++
		}
		snap.SessionTokens += r.SessionTokens
		snap.LLMCalls += r.LLMCalls
		snap.InputTokens += r.InputTokens
		snap.OutputTokens += r.OutputTokens
		snap.PendingReviewDay += r.PendingReview
		snap.UpdateProposedDay += r.UpdateProposed
		snap.ArchiveProposedDay += r.ArchiveProposed
		snap.ReviewQueueItemsDay += r.Created + r.PendingReview + r.UpdateProposed + r.ArchiveProposed
	}
	return snap, curActiveByID, nil
}

func readRuleFilesAtDayEnd(repoDir, day string, loc *time.Location) (string, string, map[string]string, error) {
	files := map[string]string{}
	if repoDir == "" {
		return "", "", files, nil
	}
	dayEnd := day + " 23:59:59 +0800"
	if loc != nil {
		if t, err := time.ParseInLocation("2006-01-02", day, loc); err == nil {
			eod := time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 0, loc)
			dayEnd = eod.Format(time.RFC3339)
		}
	}
	sha, err := gitOutput(repoDir, "rev-list", "-n", "1", "--before="+dayEnd, "HEAD")
	if err != nil || sha == "" {
		sha, err = gitOutput(repoDir, "rev-parse", "HEAD")
		if err != nil {
			return "", "", files, nil
		}
	}
	commitTime, _ := gitOutput(repoDir, "show", "-s", "--format=%ci", sha)
	for _, name := range rulesync.DefaultFiles {
		body, err := gitOutputRaw(repoDir, "show", sha+":"+name)
		if err == nil && len(body) > 0 {
			files[name] = body
		}
	}
	return sha, commitTime, files, nil
}

func seedTempCheckout(dir, repoRemote string, ruleFiles map[string]string) error {
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		return err
	}
	gitCfg := fmt.Sprintf("[core]\n\trepositoryformatversion = 0\n[remote \"origin\"]\n\turl = https://%s.git\n", repoRemote)
	if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte(gitCfg), 0o600); err != nil {
		return err
	}
	for name, body := range ruleFiles {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func gitOutput(dir string, args ...string) (string, error) {
	s, err := gitOutputRaw(dir, args...)
	return strings.TrimSpace(s), err
}

func gitOutputRaw(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func bestSessionSnippet(ctx context.Context, st *store.Store, dbSessionID, memContent string) string {
	events, err := st.ListSessionEvents(ctx, dbSessionID, 0, 0)
	if err != nil || len(events) == 0 {
		return ""
	}
	wantTerms := map[string]bool{}
	for _, t := range textseg.Terms(strings.ToLower(memContent)) {
		wantTerms[t] = true
	}
	bestText := ""
	bestScore := -1.0
	for _, ev := range events {
		if ev.Role != "user" && ev.Role != "assistant" {
			continue
		}
		evTerms := map[string]bool{}
		for _, t := range textseg.Terms(strings.ToLower(ev.Content)) {
			evTerms[t] = true
		}
		shared := 0
		for t := range wantTerms {
			if evTerms[t] {
				shared++
			}
		}
		score := float64(shared)
		if len(wantTerms) > 0 {
			score /= float64(len(wantTerms))
		}
		if score > bestScore {
			bestScore = score
			bestText = fmt.Sprintf("[%s] %s", ev.Role, strings.TrimSpace(ev.Content))
		}
	}
	return bestText
}

func computeLineDiff(prevBlock, curBlock string) (string, int) {
	prevLines := map[string]bool{}
	if prevBlock != "" {
		for _, l := range strings.Split(prevBlock, "\n") {
			prevLines[l] = true
		}
	}
	curLines := map[string]bool{}
	var diffBuf strings.Builder
	added := 0
	if curBlock != "" {
		for _, l := range strings.Split(curBlock, "\n") {
			curLines[l] = true
			if !prevLines[l] {
				diffBuf.WriteString("+ " + l + "\n")
				added++
			}
		}
	}
	if prevBlock != "" {
		for _, l := range strings.Split(prevBlock, "\n") {
			if !curLines[l] {
				diffBuf.WriteString("- " + l + "\n")
			}
		}
	}
	return strings.TrimRight(diffBuf.String(), "\n"), added
}

func replayOneSession(ctx context.Context, baseURL, apiKey string, a *app.App, sf SessionFile, repoRemote string, parseOpts harness.ParseOptions) SessionRecord {
	rec := SessionRecord{
		SessionKey: sf.SessionKey,
		Source:     sf.Source,
		IsSubagent: sf.IsSubagent,
		Project:    sf.Project,
		DayLocal:   sf.DayLocal,
		StartedAt:  sf.StartedAt,
		EndedAt:    sf.EndedAt,
		SizeBytes:  sf.SizeBytes,
	}

	msgs, err := ParseAntigravityTranscript(sf.Path, parseOpts)
	if err != nil {
		rec.Status = extract.RunFailed
		rec.Error = fmt.Sprintf("parse transcript: %v", err)
		return rec
	}
	if len(msgs) == 0 {
		rec.Status = "empty"
		return rec
	}
	rec.Messages = len(msgs)
	for _, m := range msgs {
		rec.SessionTokens += tokens.Estimate(m.Content)
	}

	hookPath := fmt.Sprintf("/v1/hooks/%s?client=1", harness.ClaudeCode)
	cwd := "/eval/" + sf.Project
	startEvent := harness.HookEventName(harness.ClaudeCode, harness.SessionStart)
	turnEvent := harness.HookEventName(harness.ClaudeCode, harness.TurnEnd)
	endEvent := harness.HookEventName(harness.ClaudeCode, harness.SessionEnd)

	var startReply struct {
		SessionID string `json:"session_id"`
	}
	if err := postHook(ctx, baseURL+hookPath, apiKey, map[string]any{
		"session_id":      sf.SessionKey,
		"cwd":             cwd,
		"hook_event_name": startEvent,
		"quipu":           map[string]any{"repo": repoRemote, "branch": "main", "client": "routeb-eval"},
	}, &startReply); err != nil {
		rec.Status = extract.RunFailed
		rec.Error = fmt.Sprintf("SessionStart: %v", err)
		return rec
	}

	// Upload in batches <= MaxBatchChars just like real hook client.
	const maxBatchMsgs = 150
	for i := 0; i < len(msgs); i += maxBatchMsgs {
		end := i + maxBatchMsgs
		if end > len(msgs) {
			end = len(msgs)
		}
		if err := postHook(ctx, baseURL+hookPath, apiKey, map[string]any{
			"session_id":      sf.SessionKey,
			"cwd":             cwd,
			"hook_event_name": turnEvent,
			"quipu": map[string]any{
				"repo":        repoRemote,
				"branch":      "main",
				"transcript":  true,
				"messages":    msgs[i:end],
				"offset_from": int64(i),
				"offset_to":   int64(end),
			},
		}, nil); err != nil {
			rec.Status = extract.RunFailed
			rec.Error = fmt.Sprintf("TurnEnd: %v", err)
			return rec
		}
	}

	if err := postHook(ctx, baseURL+hookPath, apiKey, map[string]any{
		"session_id":      sf.SessionKey,
		"cwd":             cwd,
		"hook_event_name": endEvent,
		"reason":          "other",
		"quipu":           map[string]any{"repo": repoRemote, "branch": "main", "transcript": true},
	}, nil); err != nil {
		rec.Status = extract.RunFailed
		rec.Error = fmt.Sprintf("SessionEnd: %v", err)
		return rec
	}

	if err := drainJobs(ctx, a); err != nil {
		rec.Status = extract.RunFailed
		rec.Error = fmt.Sprintf("drain jobs: %v", err)
		return rec
	}

	runs, err := a.Store.ListExtractionRuns(ctx, startReply.SessionID, 20)
	if err != nil {
		rec.Status = extract.RunFailed
		rec.Error = fmt.Sprintf("list extraction runs: %v", err)
		return rec
	}
	if len(runs) == 0 {
		rec.Status = extract.RunSkipped
		return rec
	}
	rec.Status = runs[0].Status
	rec.Error = runs[0].Error
	for _, r := range runs {
		rec.Chunks += r.Chunks
		rec.Proposed += r.Proposed
		rec.LLMCalls += r.LLMCalls
		rec.InputTokens += r.InputTokens
		rec.OutputTokens += r.OutputTokens
		rec.DurationMS += r.DurationMS
		var outs []extract.Outcome
		if json.Unmarshal(r.Results, &outs) == nil {
			for _, o := range outs {
				rec.Outcomes = append(rec.Outcomes, o)
				switch o.Action {
				case extract.ActCreated:
					rec.Created++
				case extract.ActPendingReview:
					rec.PendingReview++
				case extract.ActUpdateProposed:
					rec.UpdateProposed++
				case extract.ActArchiveProposed:
					rec.ArchiveProposed++
				case extract.ActDuplicate:
					rec.Duplicates++
				case extract.ActSkipped:
					rec.Skipped++
				}
				if len(o.PoisonFlags) > 0 {
					rec.PoisonFlagged++
				}
			}
		}
	}
	return rec
}

func ensureEvalUser(ctx context.Context, a *app.App) (*domain.Principal, error) {
	u, err := a.Store.GetUserByUsername(ctx, "eval")
	if err == nil {
		return service.PrincipalFor(u), nil
	}
	res, err := a.Users.Bootstrap(ctx, "eval")
	if err != nil {
		return nil, fmt.Errorf("bootstrap eval user: %w", err)
	}
	return service.PrincipalFor(res.User), nil
}

func ensureEvalAgent(ctx context.Context, a *app.App, user *domain.Principal) (string, string, error) {
	agents, err := a.Agents.List(ctx, user)
	if err != nil {
		return "", "", err
	}
	for _, ag := range agents {
		if ag.Name == "routeb@eval" {
			_, key, err := a.Agents.CreateKey(ctx, user, ag.ID, service.CreateKeyInput{Name: "replay-resume"})
			if err != nil {
				return "", "", err
			}
			return ag.ID, key, nil
		}
	}
	ag, err := a.Agents.Create(ctx, user, service.CreateAgentInput{Name: "routeb@eval", Harness: string(harness.ClaudeCode)})
	if err != nil {
		return "", "", err
	}
	_, key, err := a.Agents.CreateKey(ctx, user, ag.ID, service.CreateKeyInput{Name: "replay"})
	if err != nil {
		return "", "", err
	}
	return ag.ID, key, nil
}

func ensureProject(ctx context.Context, a *app.App, user *domain.Principal, agentID, name, repoRemote string) (*domain.Project, error) {
	existing, err := a.Projects.List(ctx, user)
	if err != nil {
		return nil, err
	}
	var proj *domain.Project
	for _, pa := range existing {
		if pa.Project.Name == name {
			proj = pa.Project
			break
		}
	}
	if proj == nil {
		proj, err = a.Projects.Create(ctx, user, service.CreateProjectInput{
			Kind:        domain.ProjectPersonal,
			Name:        name,
			Description: "Route B prototype eval project for " + name,
			Bindings: []service.BindingInput{
				{Type: domain.BindingGitRemote, Pattern: repoRemote},
			},
		})
		if err != nil {
			return nil, fmt.Errorf("create project %q: %w", name, err)
		}
	}
	perms := domain.PermRead | domain.PermInject | domain.PermWrite | domain.PermUpdate
	if _, err := a.Grants.Put(ctx, user, agentID, proj.ID, perms); err != nil {
		return nil, fmt.Errorf("grant project %q: %w", name, err)
	}
	return proj, nil
}

func postHook(ctx context.Context, url, key string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

func drainJobs(ctx context.Context, a *app.App) error {
	for i := 0; i < 2000; i++ {
		n, err := a.Jobs.RunOnce(ctx)
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
	}
	return errors.New("jobs did not drain after 2000 iterations")
}

func loadSessionRecords(path string) (map[string]SessionRecord, error) {
	out := map[string]SessionRecord{}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec SessionRecord
		if err := json.Unmarshal([]byte(line), &rec); err == nil && rec.SessionKey != "" {
			out[rec.SessionKey] = rec
		}
	}
	return out, sc.Err()
}

func loadSnapshots(path string) ([]DailySnapshot, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []DailySnapshot
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func allDaySessionsDone(daySessions []SessionFile, done map[string]SessionRecord) bool {
	for _, sf := range daySessions {
		rec, ok := done[sf.SessionKey]
		if !ok || (rec.Status != extract.RunOK && rec.Status != extract.RunSkipped && rec.Status != "empty") {
			return false
		}
	}
	return true
}

func reconstructActiveMap(prev map[string]string, changes []DiffEntry) map[string]string {
	out := make(map[string]string, len(prev)+len(changes))
	for k, v := range prev {
		out[k] = v
	}
	for _, ch := range changes {
		out[ch.MemoryID] = ch.Content
	}
	return out
}

func writeJSONFile(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}

func writeChangesJSONL(path string, changes []DiffEntry) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	for _, ch := range changes {
		if err := enc.Encode(ch); err != nil {
			return err
		}
	}
	return nil
}

func buildSummary(project, repo, prov, llmModel, embedModel, tz string, recs []SessionRecord, snaps []DailySnapshot, changes []DiffEntry) *RunSummary {
	sum := &RunSummary{
		GeneratedAt: time.Now().UTC(),
		Project:     project,
		Repo:        repo,
		Provider:    prov,
		LLMModel:    llmModel,
		EmbedModel:  embedModel,
		Timezone:    tz,
		ActiveDays:  len(snaps),
		ByKind:      map[string]int{},
		ByOverlap: map[string]int{
			string(OverlapExactOrNearDup): 0,
			string(OverlapPartial):        0,
			string(OverlapNovel):          0,
		},
	}
	for _, r := range recs {
		sum.SessionsTotal++
		switch r.Status {
		case extract.RunOK:
			sum.SessionsOK++
		case "empty":
			sum.SessionsEmpty++
		case extract.RunFailed:
			sum.SessionsFailed++
		}
		sum.TotalMessages += r.Messages
		sum.TotalSessionTokens += r.SessionTokens
		sum.TotalChunks += r.Chunks
		sum.TotalLLMCalls += r.LLMCalls
		sum.TotalInputTokens += r.InputTokens
		sum.TotalOutputTokens += r.OutputTokens
	}
	for _, ch := range changes {
		sum.ByKind[ch.Kind]++
		sum.ByOverlap[string(ch.Overlap.Status)]++
	}
	var totalChanges, totalMDLines, totalReview int
	for _, sn := range snaps {
		totalChanges += sn.PRTotalChangedEntries
		totalMDLines += sn.PRAddedMarkdownLines
		totalReview += sn.ReviewQueueItemsDay
		if sn.PRTotalChangedEntries > sum.MaxPRChangesPerDay {
			sum.MaxPRChangesPerDay = sn.PRTotalChangedEntries
		}
		if sn.PRAddedMarkdownLines > sum.MaxPRMarkdownLinesDay {
			sum.MaxPRMarkdownLinesDay = sn.PRAddedMarkdownLines
		}
		if sn.ReviewQueueItemsDay > sum.MaxReviewItemsPerDay {
			sum.MaxReviewItemsPerDay = sn.ReviewQueueItemsDay
		}
		sum.TotalActiveMemories = sn.ActiveMemoriesTotal
		sum.TotalPendingMemories = sn.PendingMemoriesTotal
		sum.ByDay = append(sum.ByDay, DayBrief{
			Date:                  sn.Date,
			CommitSHA:             shortID(sn.CommitSHA),
			Sessions:              sn.SessionsCount,
			SessionTokens:         sn.SessionTokens,
			ReviewQueueItems:      sn.ReviewQueueItemsDay,
			ActiveMemoriesTotal:   sn.ActiveMemoriesTotal,
			PRAddedEntries:        sn.PRAddedEntries,
			PRModifiedEntries:     sn.PRModifiedEntries,
			PRRemovedEntries:      sn.PRRemovedEntries,
			PRTotalChangedEntries: sn.PRTotalChangedEntries,
			PRAddedMarkdownLines:  sn.PRAddedMarkdownLines,
			OverlapCounts:         sn.OverlapCounts,
		})
	}
	sum.TotalPRChanges = totalChanges
	if len(snaps) > 0 {
		sum.MeanPRChangesPerDay = round3(float64(totalChanges) / float64(len(snaps)))
		sum.MeanPRMarkdownLinesDay = round3(float64(totalMDLines) / float64(len(snaps)))
		sum.MeanReviewItemsPerDay = round3(float64(totalReview) / float64(len(snaps)))
	}
	return sum
}

func shortID(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}
