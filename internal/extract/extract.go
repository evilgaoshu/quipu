// Package extract turns reported session fragments into memories
// (design §7.2). The extract_session job:
//
//  1. reads the session's unprocessed events (sessions.extracted_seq),
//     redacted at upload and redacted again here;
//  2. splits them into chunks of about [capture] chunk_tokens and, for each,
//     retrieves related existing memories and asks the LLM (prompt v2 from
//     evals/extraction) for proposals; output that is not valid JSON is
//     retried once and otherwise fails the job visibly (it is never treated
//     as "no memories");
//  3. applies every proposal through the policy engine (apply.go): secret
//     scan of content and evidence, exact and near-duplicate detection,
//     suspected-conflict detection, pinned -> auto, project policy
//     (extraction on/review/off, agent_write_review, trust=human protection),
//     full provenance;
//  4. with [capture] summaries (off by default), updates the session's rolling
//     summary in a call of its own (summary.go); a failure there is noted on
//     the run and never blocks memories;
//  5. records an extraction_runs row (tokens, duration, results), stores the
//     summary, if any, and advances the session cursor in one transaction; with
//     [capture] retain = "none" the raw fragments are deleted right away.
package extract

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/evilgaoshu/quipu/internal/capture"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/jobs"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/search"
	"github.com/evilgaoshu/quipu/internal/secrets"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
	"github.com/evilgaoshu/quipu/internal/tokens"
)

// Run statuses (extraction_runs.status).
const (
	RunOK      = "ok"
	RunFailed  = "failed"
	RunSkipped = "skipped"
)

// Extractor runs extract_session jobs.
type Extractor struct {
	st         *store.Store
	memories   *service.MemoryService
	capture    *capture.Service
	search     *search.Engine
	llm        func() provider.LLM
	cfg        config.CaptureConfig
	log        *slog.Logger
	now        func() time.Time
	submitting sync.Map // in-flight client lease IDs
}

// New returns an Extractor. llm returns the current LLM (nil when none is
// configured); se may be nil (keyword similarity only).
func New(st *store.Store, mem *service.MemoryService, cs *capture.Service, se *search.Engine,
	llm func() provider.LLM, cfg config.CaptureConfig, log *slog.Logger) *Extractor {
	if log == nil {
		log = slog.Default()
	}
	return &Extractor{st: st, memories: mem, capture: cs, search: se, llm: llm, cfg: cfg,
		log: log.With("component", "extract"), now: domain.Now}
}

// Register adds the job handler to q.
func (x *Extractor) Register(q *jobs.Queue) { q.Handle(capture.JobExtract, x.Handle) }

// Handle executes one extract_session job.
func (x *Extractor) Handle(ctx context.Context, j *jobs.Job) error {
	var pl capture.ExtractPayload
	if err := json.Unmarshal(j.Payload, &pl); err != nil || pl.SessionID == "" {
		return jobs.Permanent(fmt.Errorf("extract: bad payload %s", j.Payload))
	}
	run, err := x.Extract(ctx, pl.SessionID)
	if run != nil && run.Status == RunFailed && err == nil {
		err = errors.New(run.Error)
	}
	return err
}

// Proposal is one memory proposed by the LLM (prompt v2 output schema).
type Proposal struct {
	Op            string   `json:"op"`
	TargetID      *string  `json:"target_id"`
	Kind          string   `json:"kind"`
	Content       string   `json:"content"`
	Mode          string   `json:"mode"`
	Target        string   `json:"target"`
	Confidence    float64  `json:"confidence"`
	Evidence      string   `json:"evidence"`
	ConflictsWith []string `json:"conflicts_with"`
	Reason        string   `json:"reason"`
}

// Outcome is what the policy engine did with a proposal
// (extraction_runs.results).
type Outcome struct {
	Op        string `json:"op"`
	Action    string `json:"action"` // created | pending_review | update_proposed | archive_proposed | duplicate | skipped
	MemoryID  string `json:"memory_id,omitempty"`
	ReviewID  string `json:"review_id,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Mode      string `json:"mode,omitempty"`
	Content   string `json:"content,omitempty"`
	Reason    string `json:"reason,omitempty"`
	// Note explains a skip, a duplicate or a forced review.
	Note        string   `json:"note,omitempty"`
	Redactions  []string `json:"redactions,omitempty"`
	PoisonFlags []string `json:"poison_flags,omitempty"`
}

// Extract processes a session's pending events now and returns the run
// record. err is non-nil for failures the job queue should retry
// (provider timeouts, 5xx, 429); permanent failures are wrapped with
// jobs.Permanent.
func (x *Extractor) Extract(ctx context.Context, sessionID string) (*store.ExtractionRun, error) {
	start := x.now()
	sess, err := x.st.GetHarnessSession(ctx, sessionID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, jobs.Permanent(err)
	}
	if err != nil {
		return nil, err
	}
	run := &store.ExtractionRun{SessionID: sess.ID, AgentID: sess.AgentID, FromSeq: sess.ExtractedSeq}
	var outcomes []Outcome
	var newSummary *store.SessionSummary
	var summaryNotes []string
	finish := func(status, msg string, advanceTo int64) (*store.ExtractionRun, error) {
		if status == RunOK && msg == "" {
			msg = formatSummaryNotes(summaryNotes)
		}
		run.Status, run.Error = status, msg
		run.DurationMS = x.now().Sub(start).Milliseconds()
		if outcomes == nil {
			outcomes = []Outcome{}
		}
		run.Results, _ = json.Marshal(outcomes)
		err := x.st.InTx(ctx, func(q *store.Q) error {
			if status == RunOK && newSummary != nil {
				if _, err := q.UpsertSessionSummary(ctx, newSummary); err != nil {
					return err
				}
			}
			if err := q.InsertExtractionRun(ctx, run); err != nil {
				return err
			}
			return q.SetExtractedSeq(ctx, sess.ID, advanceTo, x.now())
		})
		if err != nil {
			return run, err
		}
		if advanceTo > 0 && x.cfg.Retain == config.RetainNone {
			if _, err := x.st.DeleteSessionEventsUpTo(ctx, sess.ID, advanceTo); err != nil {
				x.log.Warn("retain=none: delete extracted fragments", "session", sess.ID, "err", err)
			}
		}
		x.log.Info("extraction finished", "session", sess.ID, "status", status, "chunks", run.Chunks,
			"proposed", run.Proposed, "input_tokens", run.InputTokens, "output_tokens", run.OutputTokens,
			"ms", run.DurationMS, "error", msg)
		return run, nil
	}

	events, err := x.st.ListSessionEvents(ctx, sess.ID, sess.ExtractedSeq, 0)
	if err != nil {
		return nil, err
	}
	if len(events) == 0 {
		return finish(RunSkipped, "no new session events", 0)
	}
	last := events[len(events)-1].Seq
	run.ToSeq = last
	p, err := x.agentPrincipal(ctx, sess.AgentID)
	if err != nil {
		return finish(RunSkipped, err.Error(), last)
	}
	if sess.ProjectID == "" && sess.PersonalProjectID == "" {
		pid, personal := x.capture.Bind(ctx, p, service.WorkContext{Repo: sess.Repo, Cwd: sess.Cwd})
		sess.ProjectID, sess.PersonalProjectID = pid, personal
		_ = x.st.SetSessionProjects(ctx, sess.ID, pid, personal)
	}
	targets := x.targets(ctx, sess)
	if len(targets) == 0 {
		return finish(RunSkipped, "extraction is off for the session's projects (or none is writable)", last)
	}
	if x.cfg.Extractor == config.ExtractorClient {
		// Keep the fragments (subject to retention) for the client worker.
		return finish(RunSkipped, "extractor is set to client mode", 0)
	}
	llm := x.llm()
	if llm == nil {
		// Keep the fragments (subject to retention) for when an LLM is set up.
		return finish(RunSkipped, "no LLM provider configured", 0)
	}
	run.Model = llm.Name()
	hasUser := false
	for _, e := range events {
		if e.Role == "user" {
			hasUser = true
			break
		}
	}
	if !hasUser {
		return finish(RunSkipped, "no user messages in the new fragments", last)
	}

	summary, summarize, note, err := x.loadSummary(ctx, sess, targets)
	if err != nil {
		return nil, err
	}
	if note != "" {
		summaryNotes = append(summaryNotes, note)
	}

	system, template := Prompt()
	for _, chunk := range chunkEvents(events, x.chunkTokens()) {
		run.Chunks++
		transcript := renderEvents(chunk)
		existing := x.existing(ctx, targets, chunk)
		user := renderUser(template, sessionContext(sess), existing, transcript)
		var props []Proposal
		err := x.call(ctx, llm, run, system, user, `{"memories": [...]}`, func(s string) (err error) {
			props, err = ParseProposals(s)
			return err
		})
		if err != nil {
			var pe *parseError
			if errors.As(err, &pe) || !provider.IsRetryable(err) {
				_, ferr := finish(RunFailed, err.Error(), 0)
				if ferr != nil {
					return run, ferr
				}
				return run, jobs.Permanent(err)
			}
			// Transient (timeout, 429, 5xx): record and let the queue retry.
			_, _ = finish(RunFailed, err.Error(), 0)
			return run, err
		}
		run.Proposed += len(props)
		chunkAt := x.now()
		if len(chunk) > 0 && !chunk[0].CreatedAt.IsZero() {
			chunkAt = chunk[0].CreatedAt
		}
		for _, pr := range props {
			outcomes = append(outcomes, x.apply(ctx, p, sess, targets, pr, chunkAt))
		}
		if summarize {
			sum, note := x.summarize(ctx, llm, run, sess, p.UserID, summary, chunk[0].Seq, chunk[len(chunk)-1].Seq, transcript)
			if note != "" {
				summaryNotes = append(summaryNotes, fmt.Sprintf("chunk %d: %s", run.Chunks, note))
			}
			if sum != nil {
				newSummary, summary = sum, sum
				summarize = summaryWritable(sum) // leave a flagged one for its owner
			}
		}
	}
	return finish(RunOK, "", last)
}

func (x *Extractor) chunkTokens() int {
	if x.cfg.ChunkTokens > 0 {
		return x.cfg.ChunkTokens
	}
	return 12000
}

// agentPrincipal acts as the session's agent: extraction writes with the
// agent's grants and trust level (trust=agent, source.agent_id).
func (x *Extractor) agentPrincipal(ctx context.Context, agentID string) (*domain.Principal, error) {
	ag, err := x.st.GetAgent(ctx, agentID)
	if err != nil {
		return nil, fmt.Errorf("agent %s: %w", agentID, err)
	}
	if ag.DisabledAt != nil {
		return nil, fmt.Errorf("agent %s is disabled", ag.Name)
	}
	u, err := x.st.GetUser(ctx, ag.UserID)
	if err != nil {
		return nil, err
	}
	if u.DisabledAt != nil {
		return nil, fmt.Errorf("user %s is disabled", u.Username)
	}
	return &domain.Principal{Type: domain.ActorAgent, UserID: u.ID, Username: u.Username, IsAdmin: u.IsAdmin,
		AgentID: ag.ID, AgentName: ag.Name}, nil
}

// target is a project extraction may write to.
type target struct {
	project *domain.Project
	policy  domain.Policy
}

// targets: "project" and "personal" destinations with extraction enabled.
func (x *Extractor) targets(ctx context.Context, sess *store.HarnessSession) map[string]*target {
	out := map[string]*target{}
	for key, id := range map[string]string{"project": sess.ProjectID, "personal": sess.PersonalProjectID} {
		if id == "" {
			continue
		}
		proj, err := x.st.GetProject(ctx, id)
		if err != nil || proj.Archived() {
			continue
		}
		pol := proj.Settings.Policy(proj.Kind)
		if !pol.AutoCapture {
			continue
		}
		out[key] = &target{project: proj, policy: pol}
	}
	// One project for both roles when only one is enabled.
	if out["project"] == nil && out["personal"] != nil && sess.ProjectID == sess.PersonalProjectID {
		out["project"] = out["personal"]
	}
	return out
}

// chunkEvents splits events into chunks of at most max tokens (a single
// oversized event forms its own chunk).
func chunkEvents(evs []store.SessionEvent, max int) [][]store.SessionEvent {
	var out [][]store.SessionEvent
	var cur []store.SessionEvent
	n := 0
	for _, e := range evs {
		t := e.Tokens
		if t == 0 {
			t = tokens.Estimate(e.Content)
		}
		if len(cur) > 0 && n+t > max {
			out = append(out, cur)
			cur, n = nil, 0
		}
		cur = append(cur, e)
		n += t
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// renderEvents formats events as "[role] text" lines (the format the
// extraction experiment used), redacting again before the LLM sees them.
func renderEvents(evs []store.SessionEvent) string {
	var b strings.Builder
	for _, e := range evs {
		c, _ := secrets.Redact(e.Content)
		b.WriteString("[")
		b.WriteString(e.Role)
		b.WriteString("] ")
		b.WriteString(c)
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

func sessionContext(sess *store.HarnessSession) string {
	var lines []string
	add := func(k, v string) {
		if v != "" {
			lines = append(lines, k+": "+v)
		}
	}
	add("harness", sess.Harness)
	add("repo", sess.Repo)
	add("branch", sess.Branch)
	add("cwd", sess.Cwd)
	return strings.Join(lines, "\n")
}

// existing lists memories related to the chunk in the target projects, for
// the LLM to update instead of duplicating.
func (x *Extractor) existing(ctx context.Context, targets map[string]*target, chunk []store.SessionEvent) string {
	var pids []string
	seen := map[string]bool{}
	for _, t := range targets {
		if !seen[t.project.ID] {
			seen[t.project.ID] = true
			pids = append(pids, t.project.ID)
		}
	}
	var q []string
	for _, e := range chunk {
		if e.Role == "user" {
			q = append(q, e.Content)
		}
	}
	query := domain.TruncateRunes(strings.Join(q, "\n"), 1500)
	var mems []*domain.Memory
	if x.search != nil && strings.TrimSpace(query) != "" {
		sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		res, err := x.search.Search(sctx, domain.SystemPrincipal(), search.Request{Query: query, ProjectIDs: pids, Limit: 15, NoTouch: true})
		cancel()
		if err == nil {
			for _, it := range res.Items {
				mems = append(mems, it.Memory)
			}
		}
	}
	if len(mems) == 0 {
		return "(none)"
	}
	var b strings.Builder
	for _, m := range mems {
		fmt.Fprintf(&b, "- id=%s kind=%s mode=%s trust=%s: %s\n", m.ID, m.Kind, m.Mode, m.Trust, strings.ReplaceAll(m.Content, "\n", " "))
	}
	return strings.TrimSpace(b.String())
}

// parseError is an LLM reply that is not the expected JSON.
type parseError struct {
	msg  string
	body string
}

func (e *parseError) Error() string {
	return "extraction output is not valid JSON (" + e.msg + "): " + domain.TruncateRunes(e.body, 300)
}

// call sends one prompt and hands the reply to parse, retrying once when parse
// rejects it. shape describes the expected JSON object.
func (x *Extractor) call(ctx context.Context, llm provider.LLM, run *store.ExtractionRun, system, user, shape string, parse func(string) error) error {
	temp := 0.2
	maxTokens := x.cfg.ExtractMaxTokens
	if maxTokens <= 0 {
		maxTokens = 8192
	}
	req := provider.ChatRequest{System: system, Messages: []provider.Message{{Role: "user", Content: user}},
		MaxTokens: maxTokens, Temperature: &temp, JSON: true}
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		resp, err := llm.Chat(provider.WithPurpose(ctx, provider.PurposeExtract), req)
		run.LLMCalls++
		if err != nil {
			return err
		}
		run.InputTokens += resp.InputTokens
		run.OutputTokens += resp.OutputTokens
		if lastErr = parse(resp.Content); lastErr == nil {
			return nil
		}
		x.log.Warn("extraction output unparseable, retrying", "attempt", attempt+1, "err", lastErr)
		req.Messages = []provider.Message{{Role: "user", Content: user},
			{Role: "assistant", Content: domain.TruncateRunes(resp.Content, 2000)},
			{Role: "user", Content: "That reply was not the required JSON object. Reply again with only the JSON object " + shape + ", no prose and no markdown fences."}}
	}
	return lastErr
}

// ParseProposals parses the LLM output: a JSON object {"memories": [...]},
// optionally wrapped in a markdown fence. An empty list is a valid answer;
// anything unparseable is an error, never "no memories".
func ParseProposals(s string) ([]Proposal, error) {
	var out struct {
		Memories *[]Proposal `json:"memories"`
	}
	if err := decodeReply(s, &out); err != nil {
		return nil, err
	}
	if out.Memories == nil {
		return nil, &parseError{msg: `missing "memories"`, body: s}
	}
	return *out.Memories, nil
}

// decodeReply decodes the single JSON object of an LLM reply into out.
func decodeReply(s string, out any) error {
	t := strings.TrimSpace(s)
	if strings.HasPrefix(t, "```") {
		t = strings.TrimPrefix(t, "```json")
		t = strings.TrimPrefix(t, "```")
		t = strings.TrimSuffix(strings.TrimSpace(t), "```")
		t = strings.TrimSpace(t)
	}
	if t == "" {
		return &parseError{msg: "empty reply", body: s}
	}
	if !strings.HasPrefix(t, "{") {
		// Tolerate prose around a single JSON object.
		i, j := strings.Index(t, "{"), strings.LastIndex(t, "}")
		if i < 0 || j <= i {
			return &parseError{msg: "no JSON object", body: s}
		}
		t = t[i : j+1]
	}
	if err := json.Unmarshal([]byte(t), out); err != nil {
		return &parseError{msg: err.Error(), body: s}
	}
	return nil
}
