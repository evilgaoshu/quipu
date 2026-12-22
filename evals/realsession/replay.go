package realsession

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/extract"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/server"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
	"github.com/evilgaoshu/quipu/internal/tokens"
)

// ReplayOptions controls a chronological real-session replay run.
type ReplayOptions struct {
	OutDir         string
	TruncationMode harness.ToolTruncation
	MaxSessions    int
	// Summaries turns on [capture] summaries, which is off by default.
	Summaries bool
	// ConfigMutate optionally overrides the Quipu config (used by tests to wire
	// an evalkit fake provider; when nil, provider.LoadTestEnv() is used).
	ConfigMutate func(*config.Config)
	// AllowInRepo bypasses the safety guard that refuses to write private replay
	// outputs inside a git repository. Only for unit tests using synthetic data.
	AllowInRepo bool
	// Progress, if non-nil, is called after each session completes.
	Progress func(idx, total int, rec SessionRecord)
}

// SessionRecord captures the real pipeline outcome of one replayed session.
type SessionRecord struct {
	SessionKey      string            `json:"session_key"`
	Project         string            `json:"project"`
	Harness         string            `json:"harness"`
	StartedAt       time.Time         `json:"started_at"`
	SizeBytes       int64             `json:"size_bytes"`
	TruncationMode  string            `json:"truncation_mode"`
	Messages        int               `json:"messages"`
	SessionTokens   int               `json:"session_tokens"`
	Status          string            `json:"status"` // ok | failed | skipped | empty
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

// ExportedMemory is one memory stored by the replay pipeline, exported to
// private memories.jsonl (0600) for LLM judging, clustering, and poison audit.
type ExportedMemory struct {
	ID         string    `json:"id"`
	ProjectID  string    `json:"project_id"`
	Project    string    `json:"project"`
	Kind       string    `json:"kind"`
	Mode       string    `json:"mode"`
	Status     string    `json:"status"`
	Trust      string    `json:"trust"`
	Content    string    `json:"content"`
	SessionKey string    `json:"session_key,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	Vector     []float32 `json:"vector,omitempty"`
}

// ReplaySummary contains aggregate, privacy-safe metrics for a replay run.
type ReplaySummary struct {
	GeneratedAt       time.Time                      `json:"generated_at"`
	TruncationMode    string                         `json:"truncation_mode"`
	SessionsTotal     int                            `json:"sessions_total"`
	SessionsOK        int                            `json:"sessions_ok"`
	SessionsFailed    int                            `json:"sessions_failed"`
	SessionsEmpty     int                            `json:"sessions_empty"`
	TotalMessages     int                            `json:"total_messages"`
	TotalSessionTok   int                            `json:"total_session_tokens"`
	TotalChunks       int                            `json:"total_chunks"`
	TotalLLMCalls     int                            `json:"total_llm_calls"`
	TotalInputTokens  int                            `json:"total_input_tokens"`
	TotalOutputTokens int                            `json:"total_output_tokens"`
	TotalCreated      int                            `json:"total_created"`
	TotalPendingRev   int                            `json:"total_pending_review"`
	TotalUpdateProp   int                            `json:"total_update_proposed"`
	TotalArchiveProp  int                            `json:"total_archive_proposed"`
	TotalDuplicates   int                            `json:"total_duplicates"`
	TotalSkipped      int                            `json:"total_skipped"`
	TotalPoisonFlag   int                            `json:"total_poison_flagged"`
	StoredMemories    int                            `json:"stored_memories"`
	MemoriesPer10kTok float64                        `json:"memories_per_10k_tokens"`
	ActiveDays        int                            `json:"active_days"`
	ReviewItemsPerDay float64                        `json:"review_items_per_active_day"`
	ByProject         map[string]*ProjectReplayStats `json:"by_project"`
}

// ProjectReplayStats summarizes one project's replay metrics.
type ProjectReplayStats struct {
	Sessions          int     `json:"sessions"`
	SessionTokens     int     `json:"session_tokens"`
	Created           int     `json:"created"`
	PendingReview     int     `json:"pending_review"`
	UpdateProposed    int     `json:"update_proposed"`
	Duplicates        int     `json:"duplicates"`
	MemoriesPer10kTok float64 `json:"memories_per_10k_tokens"`
}

// TruncationModeName formats a ToolTruncation value for logs and JSON.
func TruncationModeName(m harness.ToolTruncation) string {
	switch m {
	case harness.ToolTruncateHeadOnly:
		return "head-only"
	case harness.ToolTruncateNone:
		return "none"
	default:
		return "head-tail"
	}
}

// ParseTruncationMode parses "head-tail" or "head-only".
func ParseTruncationMode(s string) (harness.ToolTruncation, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "head-tail", "headtail":
		return harness.ToolTruncateHeadTail, nil
	case "head-only", "headonly", "legacy":
		return harness.ToolTruncateHeadOnly, nil
	default:
		return harness.ToolTruncateHeadTail, fmt.Errorf("unknown truncation mode %q (want head-tail|head-only)", s)
	}
}

// CheckNotInsideGitRepo refuses to write real-session private outputs inside a git worktree.
func CheckNotInsideGitRepo(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	cur := abs
	for {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return fmt.Errorf("refusing to write private eval artifacts inside git repository (%s); pass a directory outside git (e.g. $QUIPU_EVAL_PRIVATE/...)", cur)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return nil
		}
		cur = parent
	}
}

// Replay runs sessions chronologically into one isolated local Quipu SQLite DB
// (one project per repo), using the real transcript parser, HTTP hook endpoints,
// capture service, job queue, and extractor.
func Replay(ctx context.Context, sessions []SessionFile, opts ReplayOptions) (*ReplaySummary, error) {
	if opts.OutDir == "" {
		return nil, errors.New("OutDir is required")
	}
	if !opts.AllowInRepo {
		if err := CheckNotInsideGitRepo(opts.OutDir); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(opts.OutDir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(opts.OutDir, 0o700); err != nil {
		return nil, err
	}

	if opts.MaxSessions > 0 && len(sessions) > opts.MaxSessions {
		sessions = sessions[:opts.MaxSessions]
	}

	dbHome := filepath.Join(opts.OutDir, "quipu-home")
	if err := os.MkdirAll(dbHome, 0o700); err != nil {
		return nil, err
	}
	cfg := config.Default(dbHome)
	cfg.Capture.ExtractTokens = 1 << 30 // extract cleanly at SessionEnd with real chunking
	cfg.Capture.Retain = config.RetainDays
	cfg.Capture.Summaries = opts.Summaries
	if opts.ConfigMutate != nil {
		opts.ConfigMutate(cfg)
	} else {
		env, ok := provider.LoadTestEnv()
		if !ok {
			return nil, errors.New("model gateway credentials not found: set QUIPU_TEST_BASE_URL and QUIPU_TEST_API_KEY or configure ~/.config/quipu/dev.env")
		}
		cfg.LLM = config.ProviderConfig{
			Provider:  provider.Gemini,
			BaseURL:   env.BaseURL,
			APIKey:    env.APIKey,
			Model:     env.LLMModel,
			MaxTokens: 8192,
			Timeout:   config.Duration(240 * time.Second),
		}
		cfg.Embedding = config.EmbeddingConfig{
			Provider: provider.Gemini,
			BaseURL:  env.BaseURL,
			APIKey:   env.APIKey,
			Model:    env.EmbedModel,
			Dim:      768,
			Timeout:  config.Duration(60 * time.Second),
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

	// Ensure one project per repository and grant the eval agent full permissions.
	projectByName := map[string]*domain.Project{}
	projectNameByID := map[string]string{}
	existingProjects, err := a.Projects.List(ctx, userPrincipal)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	for _, pa := range existingProjects {
		projectByName[pa.Project.Name] = pa.Project
		projectNameByID[pa.Project.ID] = pa.Project.Name
	}

	perms := domain.PermRead | domain.PermInject | domain.PermWrite | domain.PermUpdate
	for _, sf := range sessions {
		proj, ok := projectByName[sf.Project]
		if !ok {
			proj, err = a.Projects.Create(ctx, userPrincipal, service.CreateProjectInput{
				Kind:        domain.ProjectPersonal,
				Name:        sf.Project,
				Description: "Real-session eval project for " + sf.Project,
				Bindings: []service.BindingInput{
					{Type: domain.BindingGitRemote, Pattern: "github.com/eval-local/" + sf.Project},
				},
			})
			if err != nil {
				return nil, fmt.Errorf("create project %q: %w", sf.Project, err)
			}
			projectByName[sf.Project] = proj
			projectNameByID[proj.ID] = sf.Project
		}
		if _, err := a.Grants.Put(ctx, userPrincipal, agentID, proj.ID, perms); err != nil {
			return nil, fmt.Errorf("grant project %q: %w", sf.Project, err)
		}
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
	enc := json.NewEncoder(logFile)
	enc.SetEscapeHTML(false)

	modeName := TruncationModeName(opts.TruncationMode)
	parseOpts := harness.ParseOptions{ToolTruncation: opts.TruncationMode}
	sessionKeyByDBSessionID := map[string]string{}

	allRecords := make([]SessionRecord, 0, len(sessions))
	for i, sf := range sessions {
		if prev, ok := doneRecords[sf.SessionKey]; ok && (prev.Status == extract.RunOK || prev.Status == extract.RunSkipped || prev.Status == "empty") {
			allRecords = append(allRecords, prev)
			if opts.Progress != nil {
				opts.Progress(i+1, len(sessions), prev)
			}
			continue
		}

		var rec SessionRecord
		var dbSessID string
		for attempt := 0; attempt < 3; attempt++ {
			rec, dbSessID = replayOneSession(ctx, srv.URL, apiKey, a, sf, parseOpts, modeName)
			if rec.Status != extract.RunFailed || (!strings.Contains(rec.Error, "rate_limited") && !strings.Contains(rec.Error, "429")) {
				break
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(45*(attempt+1)) * time.Second):
			}
		}
		if dbSessID != "" {
			sessionKeyByDBSessionID[dbSessID] = sf.SessionKey
		}
		if err := enc.Encode(rec); err != nil {
			return nil, err
		}
		allRecords = append(allRecords, rec)
		if opts.Progress != nil {
			opts.Progress(i+1, len(sessions), rec)
		}
	}

	// Export stored memories + L2-normalized embeddings for judging and clustering.
	exportedMems, err := exportMemories(ctx, a, userPrincipal, projectNameByID, sessionKeyByDBSessionID)
	if err != nil {
		return nil, err
	}
	memoriesPath := filepath.Join(opts.OutDir, "memories.jsonl")
	if err := writeMemoriesJSONL(memoriesPath, exportedMems); err != nil {
		return nil, err
	}

	summary := summarizeReplay(allRecords, len(exportedMems), modeName)
	summaryBytes, err := json.MarshalIndent(summary, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(opts.OutDir, "summary.json"), append(summaryBytes, '\n'), 0o600); err != nil {
		return nil, err
	}

	// Run unmodified internal/poison audit on both replayed segments and extracted memories.
	poisonRep, flagged, err := AuditPoison(sessions, memoriesPath, parseOpts)
	if err != nil {
		return nil, err
	}
	pb, err := json.MarshalIndent(poisonRep, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(opts.OutDir, "poison_audit.json"), append(pb, '\n'), 0o600); err != nil {
		return nil, err
	}
	if err := WritePoisonFlaggedJSONL(filepath.Join(opts.OutDir, "poison_flagged.jsonl"), flagged); err != nil {
		return nil, err
	}

	return summary, nil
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
		if ag.Name == "realsession@eval" {
			_, key, err := a.Agents.CreateKey(ctx, user, ag.ID, service.CreateKeyInput{Name: "replay-resume"})
			if err != nil {
				return "", "", err
			}
			return ag.ID, key, nil
		}
	}
	ag, err := a.Agents.Create(ctx, user, service.CreateAgentInput{Name: "realsession@eval", Harness: string(harness.ClaudeCode)})
	if err != nil {
		return "", "", err
	}
	_, key, err := a.Agents.CreateKey(ctx, user, ag.ID, service.CreateKeyInput{Name: "replay"})
	if err != nil {
		return "", "", err
	}
	return ag.ID, key, nil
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

func replayOneSession(ctx context.Context, baseURL, apiKey string, a *app.App, sf SessionFile, parseOpts harness.ParseOptions, modeName string) (SessionRecord, string) {
	rec := SessionRecord{
		SessionKey:     sf.SessionKey,
		Project:        sf.Project,
		Harness:        string(sf.Harness),
		StartedAt:      sf.StartedAt,
		SizeBytes:      sf.SizeBytes,
		TruncationMode: modeName,
	}

	// Read transcript incrementally using real internal/harness parser.
	type batch struct {
		msgs       []harness.Message
		offsetFrom int64
		offsetTo   int64
	}
	var (
		batches []batch
		offset  int64
	)
	for {
		rr, err := harness.ReadTranscriptWithOptions(sf.Harness, sf.Path, offset, parseOpts)
		if err != nil {
			rec.Status = extract.RunFailed
			rec.Error = fmt.Sprintf("read transcript: %v", err)
			return rec, ""
		}
		if len(rr.Messages) > 0 {
			for _, m := range rr.Messages {
				rec.SessionTokens += tokens.Estimate(m.Content)
			}
			rec.Messages += len(rr.Messages)
			batches = append(batches, batch{msgs: rr.Messages, offsetFrom: offset, offsetTo: rr.Offset})
		}
		if rr.Offset <= offset {
			break
		}
		offset = rr.Offset
		if !rr.More {
			break
		}
	}
	if rec.Messages == 0 {
		rec.Status = "empty"
		return rec, ""
	}

	hookPath := fmt.Sprintf("/v1/hooks/%s?client=1", sf.Harness)
	repo := "github.com/eval-local/" + sf.Project
	cwd := "/eval/" + sf.Project
	startEvent := harness.HookEventName(sf.Harness, harness.SessionStart)
	turnEvent := harness.HookEventName(sf.Harness, harness.TurnEnd)
	endEvent := harness.HookEventName(sf.Harness, harness.SessionEnd)

	var startReply struct {
		SessionID string `json:"session_id"`
	}
	if err := postHook(ctx, baseURL+hookPath, apiKey, map[string]any{
		"session_id":      sf.SessionKey,
		"cwd":             cwd,
		"hook_event_name": startEvent,
		"quipu":           map[string]any{"repo": repo, "branch": "main", "client": "realsession-eval"},
	}, &startReply); err != nil {
		rec.Status = extract.RunFailed
		rec.Error = fmt.Sprintf("SessionStart: %v", err)
		return rec, ""
	}

	for _, b := range batches {
		if err := postHook(ctx, baseURL+hookPath, apiKey, map[string]any{
			"session_id":      sf.SessionKey,
			"cwd":             cwd,
			"hook_event_name": turnEvent,
			"quipu": map[string]any{
				"repo":        repo,
				"branch":      "main",
				"transcript":  true,
				"messages":    b.msgs,
				"offset_from": b.offsetFrom,
				"offset_to":   b.offsetTo,
			},
		}, nil); err != nil {
			rec.Status = extract.RunFailed
			rec.Error = fmt.Sprintf("TurnEnd: %v", err)
			return rec, startReply.SessionID
		}
	}

	if err := postHook(ctx, baseURL+hookPath, apiKey, map[string]any{
		"session_id":      sf.SessionKey,
		"cwd":             cwd,
		"hook_event_name": endEvent,
		"reason":          "other",
		"quipu":           map[string]any{"repo": repo, "branch": "main", "transcript": true},
	}, nil); err != nil {
		rec.Status = extract.RunFailed
		rec.Error = fmt.Sprintf("SessionEnd: %v", err)
		return rec, startReply.SessionID
	}

	if err := drainJobs(ctx, a); err != nil {
		rec.Status = extract.RunFailed
		rec.Error = fmt.Sprintf("drain jobs: %v", err)
		return rec, startReply.SessionID
	}

	runs, err := a.Store.ListExtractionRuns(ctx, startReply.SessionID, 20)
	if err != nil {
		rec.Status = extract.RunFailed
		rec.Error = fmt.Sprintf("list extraction runs: %v", err)
		return rec, startReply.SessionID
	}
	if len(runs) == 0 {
		rec.Status = extract.RunSkipped
		return rec, startReply.SessionID
	}
	// ListExtractionRuns returns runs newest-first; the latest run determines
	// final status/error so a successful retry supersedes an earlier failure.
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
	return rec, startReply.SessionID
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

func exportMemories(ctx context.Context, a *app.App, user *domain.Principal, projectNameByID, sessionKeyByDBID map[string]string) ([]ExportedMemory, error) {
	// Load all memories across all projects (active + pending).
	mems, err := a.Store.ListMemories(ctx, store.MemoryFilter{
		Statuses: []domain.MemoryStatus{domain.StatusActive, domain.StatusPending},
		Limit:    100000,
	})
	if err != nil {
		return nil, fmt.Errorf("list memories: %w", err)
	}
	_ = user

	// Load L2-normalized vectors from active embedding space (if any).
	vecs := loadActiveVectors(ctx, a.Store)

	// Map DB session ID -> external session_key for sessions created in earlier resumed runs too.
	sessRows, err := a.Store.ListHarnessSessions(ctx, store.SessionFilter{Limit: 100000})
	if err == nil {
		for _, s := range sessRows {
			if _, ok := sessionKeyByDBID[s.ID]; !ok {
				sessionKeyByDBID[s.ID] = s.ExternalID
			}
		}
	}

	out := make([]ExportedMemory, 0, len(mems))
	for _, m := range mems {
		out = append(out, ExportedMemory{
			ID:         m.ID,
			ProjectID:  m.ProjectID,
			Project:    projectNameByID[m.ProjectID],
			Kind:       string(m.Kind),
			Mode:       string(m.Mode),
			Status:     string(m.Status),
			Trust:      string(m.Trust),
			Content:    m.Content,
			SessionKey: sessionKeyByDBID[m.Source.SessionID],
			CreatedAt:  m.CreatedAt.UTC(),
			Vector:     vecs[m.ID],
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func loadActiveVectors(ctx context.Context, st *store.Store) map[string][]float32 {
	out := map[string][]float32{}
	rows, err := st.DB().QueryContext(ctx, `
		SELECT e.memory_id, e.vector
		FROM memory_embeddings e
		JOIN embedding_spaces s ON s.id = e.space_id
		WHERE s.status = 'active'`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var blob []byte
		if err := rows.Scan(&id, &blob); err != nil || len(blob) == 0 || len(blob)%4 != 0 {
			continue
		}
		v := make([]float32, len(blob)/4)
		for i := range v {
			v[i] = math.Float32frombits(binary.LittleEndian.Uint32(blob[i*4 : i*4+4]))
		}
		out[id] = v
	}
	return out
}

func writeMemoriesJSONL(path string, mems []ExportedMemory) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	for _, m := range mems {
		if err := enc.Encode(m); err != nil {
			return err
		}
	}
	return nil
}

func summarizeReplay(recs []SessionRecord, storedCount int, modeName string) *ReplaySummary {
	sum := &ReplaySummary{
		GeneratedAt:    time.Now().UTC(),
		TruncationMode: modeName,
		SessionsTotal:  len(recs),
		StoredMemories: storedCount,
		ByProject:      map[string]*ProjectReplayStats{},
	}
	activeDays := map[string]bool{}
	var teamReviewItems int
	for _, r := range recs {
		ps, ok := sum.ByProject[r.Project]
		if !ok {
			ps = &ProjectReplayStats{}
			sum.ByProject[r.Project] = ps
		}
		ps.Sessions++
		ps.SessionTokens += r.SessionTokens
		ps.Created += r.Created
		ps.PendingReview += r.PendingReview
		ps.UpdateProposed += r.UpdateProposed
		ps.Duplicates += r.Duplicates

		switch r.Status {
		case extract.RunOK:
			sum.SessionsOK++
		case "empty":
			sum.SessionsEmpty++
		case extract.RunFailed:
			sum.SessionsFailed++
		}
		sum.TotalMessages += r.Messages
		sum.TotalSessionTok += r.SessionTokens
		sum.TotalChunks += r.Chunks
		sum.TotalLLMCalls += r.LLMCalls
		sum.TotalInputTokens += r.InputTokens
		sum.TotalOutputTokens += r.OutputTokens
		sum.TotalCreated += r.Created
		sum.TotalPendingRev += r.PendingReview
		sum.TotalUpdateProp += r.UpdateProposed
		sum.TotalArchiveProp += r.ArchiveProposed
		sum.TotalDuplicates += r.Duplicates
		sum.TotalSkipped += r.Skipped
		sum.TotalPoisonFlag += r.PoisonFlagged

		if !r.StartedAt.IsZero() && r.Messages > 0 {
			activeDays[r.StartedAt.UTC().Format("2006-01-02")] = true
		}
		// Under team defaults (extraction=review, agent_write_review=on), every
		// non-duplicate proposal that would be created, queued, updated, or
		// archived enters the review queue.
		teamReviewItems += r.Created + r.PendingReview + r.UpdateProposed + r.ArchiveProposed
	}
	producedTotal := sum.TotalCreated + sum.TotalPendingRev + sum.TotalUpdateProp
	if sum.TotalSessionTok > 0 {
		sum.MemoriesPer10kTok = float64(producedTotal) * 10000.0 / float64(sum.TotalSessionTok)
	}
	sum.ActiveDays = len(activeDays)
	if sum.ActiveDays > 0 {
		sum.ReviewItemsPerDay = float64(teamReviewItems) / float64(sum.ActiveDays)
	}
	for _, ps := range sum.ByProject {
		if ps.SessionTokens > 0 {
			ps.MemoriesPer10kTok = float64(ps.Created+ps.PendingReview+ps.UpdateProposed) * 10000.0 / float64(ps.SessionTokens)
		}
	}
	return sum
}
