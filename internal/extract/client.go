package extract

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/secrets"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
)

const (
	// MaxClientAttempts caps repeated failed/expired client leases on the exact
	// same chunk range so a broken local harness does not spin forever.
	MaxClientAttempts = 3
	// MaxClientProposals bounds the number of proposals accepted from a single
	// client extraction submission.
	MaxClientProposals = 100
	// DefaultClientLease is the fallback lease duration when capture.client_lease is 0.
	DefaultClientLease = 5 * time.Minute

	maxClientTokens     = 10_000_000
	maxClientDurationMS = 3_600_000
	maxClientModelLen   = 64
)

// ClaimInput requests the next pending extraction chunk for the calling agent.
type ClaimInput struct {
	SessionID string `json:"session_id,omitempty"`
	Harness   string `json:"harness,omitempty"`
}

// ClaimResult is a leased extraction work item rendered by the server.
type ClaimResult struct {
	LeaseID      string    `json:"lease_id"`
	LeaseToken   string    `json:"lease_token"`
	SessionID    string    `json:"session_id"`
	FromSeq      int64     `json:"from_seq"`
	ToSeq        int64     `json:"to_seq"`
	SystemPrompt string    `json:"system_prompt"`
	UserPrompt   string    `json:"user_prompt"`
	ExpiresAt    time.Time `json:"expires_at"`
	MoreChunks   bool      `json:"more_chunks"`
	// The summary prompts are for a second, separate LLM call. They are empty
	// when summaries are off or the session's summary must not be updated.
	SummarySystemPrompt string `json:"summary_system_prompt,omitempty"`
	SummaryUserPrompt   string `json:"summary_user_prompt,omitempty"`
}

// SubmitInput carries the untrusted raw output from a local headless harness
// execution. All security checks (secret redaction, deduplication, conflict
// detection, poisoning defense, review policy, provenance) run server-side.
type SubmitInput struct {
	LeaseToken   string `json:"lease_token"`
	RawOutput    string `json:"raw_output,omitempty"`
	Harness      string `json:"harness,omitempty"`
	Model        string `json:"model,omitempty"`
	InputTokens  int    `json:"input_tokens,omitempty"`
	OutputTokens int    `json:"output_tokens,omitempty"`
	DurationMS   int64  `json:"duration_ms,omitempty"`
	Error        string `json:"error,omitempty"`
	// SummaryOutput is the raw reply to the summary prompt, SummaryError why
	// there is none. Neither affects the memories in RawOutput.
	SummaryOutput string `json:"summary_output,omitempty"`
	SummaryError  string `json:"summary_error,omitempty"`
}

// SubmitResult reports the recorded extraction run and whether the session's
// extraction cursor advanced.
type SubmitResult struct {
	Run      *store.ExtractionRun `json:"run"`
	Advanced bool                 `json:"advanced"`
}

// ClientExtractionAllowed reports whether the server is configured to serve
// client extraction leases right now.
func (x *Extractor) ClientExtractionAllowed() bool {
	switch x.cfg.Extractor {
	case config.ExtractorClient:
		return true
	case config.ExtractorAuto:
		return x.llm == nil || x.llm() == nil
	default:
		return false
	}
}

func (x *Extractor) clientLease() time.Duration {
	if d := x.cfg.ClientLease.D(); d > 0 {
		return d
	}
	return DefaultClientLease
}

// ClaimClient leases the next unextracted chunk of one of the calling agent's
// sessions and renders the server-controlled prompt v2 (including related
// existing memories) and, with [capture] summaries, the summary prompt. Returns
// (nil, nil) when no claimable work exists.
func (x *Extractor) ClaimClient(ctx context.Context, p *domain.Principal, in ClaimInput) (*ClaimResult, error) {
	if p == nil || !p.IsAgent() {
		return nil, domain.Forbiddenf("client extraction requires an agent API key")
	}
	if !x.ClientExtractionAllowed() {
		mode := x.cfg.Extractor
		if mode == "" {
			mode = config.ExtractorServer
		}
		return nil, domain.Conflictf("client extraction is not active (capture.extractor=%s)", mode)
	}
	ap, err := x.agentPrincipal(ctx, p.AgentID)
	if err != nil {
		return nil, domain.Forbiddenf("%v", err)
	}

	now := x.now()
	var candidates []*store.HarnessSession
	if sid := strings.TrimSpace(in.SessionID); sid != "" {
		sess, err := x.st.GetHarnessSession(ctx, sid)
		if errors.Is(err, domain.ErrNotFound) || (err == nil && sess.AgentID != p.AgentID) {
			return nil, domain.NotFoundf("session not found")
		}
		if err != nil {
			return nil, err
		}
		candidates = []*store.HarnessSession{sess}
	} else {
		_, _ = x.st.ExpireExtractionLeases(ctx, now)
		candidates, err = x.st.PendingClientSessions(ctx, p.AgentID, now, 20)
		if err != nil {
			return nil, err
		}
	}

	for _, sess := range candidates {
		if sess.ProjectID == "" && sess.PersonalProjectID == "" {
			pid, personal := x.capture.Bind(ctx, ap, service.WorkContext{Repo: sess.Repo, Cwd: sess.Cwd})
			sess.ProjectID, sess.PersonalProjectID = pid, personal
			_ = x.st.SetSessionProjects(ctx, sess.ID, pid, personal)
		}
		targets := x.targets(ctx, sess)
		if len(targets) == 0 {
			continue
		}

		var (
			claimed    *store.ExtractionLease
			rawToken   string
			chunk      []store.SessionEvent
			moreChunks bool
			freshSess  *store.HarnessSession
		)
		err := x.st.InTx(ctx, func(q *store.Q) error {
			if _, err := q.ExpireExtractionLeases(ctx, now); err != nil {
				return err
			}
			s, err := q.GetHarnessSession(ctx, sess.ID)
			if err != nil {
				return err
			}
			active, err := q.HasActiveExtractionLease(ctx, s.ID, now)
			if err != nil || active {
				return err
			}
			events, err := q.ListSessionEvents(ctx, s.ID, s.ExtractedSeq, 0)
			if err != nil || len(events) == 0 {
				return err
			}
			hasUser := false
			for _, e := range events {
				if e.Role == "user" {
					hasUser = true
					break
				}
			}
			if !hasUser {
				return nil
			}
			chunks := chunkEvents(events, x.chunkTokens())
			c := chunks[0]
			fromSeq := s.ExtractedSeq
			toSeq := c[len(c)-1].Seq
			failed, err := q.CountFailedExtractionLeases(ctx, s.ID, fromSeq, toSeq)
			if err != nil {
				return err
			}
			if failed >= MaxClientAttempts {
				return nil
			}
			tok, err := randomLeaseToken()
			if err != nil {
				return err
			}
			chunkAt := now
			if len(c) > 0 && !c[0].CreatedAt.IsZero() {
				chunkAt = c[0].CreatedAt
			}
			lease := &store.ExtractionLease{
				ID:         domain.NewID(),
				SessionID:  s.ID,
				AgentID:    s.AgentID,
				LeaseToken: hashLeaseToken(tok),
				FromSeq:    fromSeq,
				ToSeq:      toSeq,
				ChunkAt:    chunkAt,
				Status:     store.LeaseStatusLeased,
				Attempts:   failed + 1,
				ClaimedAt:  now,
				ExpiresAt:  now.Add(x.clientLease()),
			}
			if err := q.InsertExtractionLease(ctx, lease); err != nil {
				return err
			}
			claimed = lease
			rawToken = tok
			chunk = c
			moreChunks = len(chunks) > 1
			freshSess = s
			return nil
		})
		if err != nil {
			return nil, err
		}
		if claimed == nil {
			continue
		}

		system, template := Prompt()
		transcript := renderEvents(chunk)
		existing := x.existing(ctx, targets, chunk)
		user := renderUser(template, sessionContext(freshSess), existing, transcript)
		work := &ClaimResult{
			LeaseID:      claimed.ID,
			LeaseToken:   rawToken,
			SessionID:    claimed.SessionID,
			FromSeq:      claimed.FromSeq,
			ToSeq:        claimed.ToSeq,
			SystemPrompt: system,
			UserPrompt:   user,
			ExpiresAt:    claimed.ExpiresAt,
			MoreChunks:   moreChunks,
		}
		cur, writable, _, err := x.loadSummary(ctx, freshSess, targets)
		if err != nil {
			x.log.Warn("load session summary for client claim", "session", freshSess.ID, "err", err)
		} else if writable {
			work.SummarySystemPrompt, work.SummaryUserPrompt = summaryRequest(freshSess, cur, transcript)
		}
		return work, nil
	}
	return nil, nil
}

// SubmitClient verifies a lease, parses raw client output with ParseProposals,
// runs every proposal through the server-side policy engine (apply), records
// extraction_runs, stores the session summary if there is a usable one, and
// advances the session cursor.
func (x *Extractor) SubmitClient(ctx context.Context, p *domain.Principal, leaseID string, in SubmitInput) (*SubmitResult, error) {
	if p == nil || !p.IsAgent() {
		return nil, domain.Forbiddenf("client extraction requires an agent API key")
	}
	leaseID = strings.TrimSpace(leaseID)
	if leaseID == "" {
		return nil, domain.Invalidf("lease_id is required")
	}
	if strings.TrimSpace(in.LeaseToken) == "" {
		return nil, domain.Invalidf("lease_token is required")
	}

	if _, loaded := x.submitting.LoadOrStore(leaseID, struct{}{}); loaded {
		return nil, domain.Conflictf("extraction lease submission already in progress")
	}
	defer x.submitting.Delete(leaseID)

	now := x.now()
	lease, err := x.st.GetExtractionLease(ctx, leaseID)
	if errors.Is(err, domain.ErrNotFound) || (err == nil && lease.AgentID != p.AgentID) {
		return nil, domain.NotFoundf("extraction lease not found")
	}
	if err != nil {
		return nil, err
	}
	wantHash := hashLeaseToken(in.LeaseToken)
	if subtle.ConstantTimeCompare([]byte(wantHash), []byte(lease.LeaseToken)) != 1 {
		return nil, domain.Forbiddenf("invalid lease token")
	}
	if lease.Status != store.LeaseStatusLeased {
		return nil, domain.Conflictf("extraction lease is already %s", lease.Status)
	}
	if !now.Before(lease.ExpiresAt) {
		_, _ = x.st.FinishExtractionLease(ctx, lease.ID, store.LeaseStatusExpired, "lease expired", now)
		return nil, domain.Conflictf("extraction lease expired")
	}

	sess, err := x.st.GetHarnessSession(ctx, lease.SessionID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, domain.NotFoundf("session not found")
	}
	if err != nil {
		return nil, err
	}
	if sess.ExtractedSeq >= lease.ToSeq {
		_, _ = x.st.FinishExtractionLease(ctx, lease.ID, store.LeaseStatusExpired, "chunk already extracted", now)
		return nil, domain.Conflictf("session chunk already extracted")
	}

	inTok := clampInt(in.InputTokens, 0, maxClientTokens)
	outTok := clampInt(in.OutputTokens, 0, maxClientTokens)
	durMS := in.DurationMS
	if durMS <= 0 {
		durMS = now.Sub(lease.ClaimedAt).Milliseconds()
	}
	durMS = clampInt64(durMS, 0, maxClientDurationMS)
	modelLabel := formatClientModel(in.Harness, sess.Harness, in.Model)

	run := &store.ExtractionRun{
		SessionID:    sess.ID,
		AgentID:      sess.AgentID,
		FromSeq:      lease.FromSeq,
		ToSeq:        lease.ToSeq,
		Chunks:       1,
		LLMCalls:     1,
		Model:        modelLabel,
		InputTokens:  inTok,
		OutputTokens: outTok,
		DurationMS:   durMS,
		Results:      json.RawMessage("[]"),
	}

	finishFailed := func(errText string, llmCalls int) (*SubmitResult, error) {
		redacted, _ := secrets.Redact(strings.TrimSpace(errText))
		msg := domain.TruncateRunes(redacted, 500)
		run.Status = RunFailed
		run.Error = msg
		run.LLMCalls = llmCalls
		err := x.st.InTx(ctx, func(q *store.Q) error {
			ok, err := q.FinishExtractionLease(ctx, lease.ID, store.LeaseStatusFailed, msg, now)
			if err != nil {
				return err
			}
			if !ok {
				return domain.Conflictf("extraction lease is no longer active")
			}
			return q.InsertExtractionRun(ctx, run)
		})
		if err != nil {
			return nil, err
		}
		x.log.Warn("client extraction failed", "session", sess.ID, "lease", lease.ID, "model", run.Model, "error", msg)
		return &SubmitResult{Run: run, Advanced: false}, nil
	}

	if strings.TrimSpace(in.Error) != "" {
		calls := 0
		if inTok > 0 || outTok > 0 {
			calls = 1
		}
		return finishFailed(in.Error, calls)
	}

	props, perr := ParseProposals(in.RawOutput)
	if perr != nil {
		return finishFailed(perr.Error(), 1)
	}
	if len(props) > MaxClientProposals {
		props = props[:MaxClientProposals]
	}

	ap, err := x.agentPrincipal(ctx, sess.AgentID)
	if err != nil {
		return finishFailed(err.Error(), 1)
	}
	if sess.ProjectID == "" && sess.PersonalProjectID == "" {
		pid, personal := x.capture.Bind(ctx, ap, service.WorkContext{Repo: sess.Repo, Cwd: sess.Cwd})
		sess.ProjectID, sess.PersonalProjectID = pid, personal
		_ = x.st.SetSessionProjects(ctx, sess.ID, pid, personal)
	}
	targets := x.targets(ctx, sess)
	if len(targets) == 0 {
		run.Status = RunSkipped
		run.Error = "extraction is off for the session's projects (or none is writable)"
		err := x.st.InTx(ctx, func(q *store.Q) error {
			ok, err := q.FinishExtractionLease(ctx, lease.ID, store.LeaseStatusCompleted, "", now)
			if err != nil {
				return err
			}
			if !ok {
				return domain.Conflictf("extraction lease is no longer active")
			}
			if err := q.InsertExtractionRun(ctx, run); err != nil {
				return err
			}
			return q.SetExtractedSeq(ctx, sess.ID, lease.ToSeq, now)
		})
		if err != nil {
			return nil, err
		}
		return &SubmitResult{Run: run, Advanced: true}, nil
	}

	outcomes := make([]Outcome, 0, len(props))
	for _, pr := range props {
		outcomes = append(outcomes, x.apply(ctx, ap, sess, targets, pr, lease.ChunkAt))
	}
	newSummary, note, err := x.clientSummary(ctx, in, sess, targets, ap.UserID, modelLabel, lease)
	if err != nil {
		return nil, err
	}
	if note != "" {
		run.Error = formatSummaryNotes([]string{note})
	}
	if in.SummaryOutput != "" {
		run.LLMCalls++
	}
	run.Status = RunOK
	run.Proposed = len(props)
	run.Results, _ = json.Marshal(outcomes)

	err = x.st.InTx(ctx, func(q *store.Q) error {
		ok, err := q.FinishExtractionLease(ctx, lease.ID, store.LeaseStatusCompleted, "", now)
		if err != nil {
			return err
		}
		if !ok {
			return domain.Conflictf("extraction lease is no longer active")
		}
		if newSummary != nil {
			if _, err := q.UpsertSessionSummary(ctx, newSummary); err != nil {
				return err
			}
		}
		if err := q.InsertExtractionRun(ctx, run); err != nil {
			return err
		}
		return q.SetExtractedSeq(ctx, sess.ID, lease.ToSeq, now)
	})
	if err != nil {
		return nil, err
	}
	if x.cfg.Retain == config.RetainNone {
		if _, err := x.st.DeleteSessionEventsUpTo(ctx, sess.ID, lease.ToSeq); err != nil {
			x.log.Warn("retain=none: delete extracted fragments", "session", sess.ID, "err", err)
		}
	}
	x.log.Info("client extraction finished", "session", sess.ID, "lease", lease.ID, "model", run.Model,
		"proposed", run.Proposed, "input_tokens", run.InputTokens, "output_tokens", run.OutputTokens, "ms", run.DurationMS)
	return &SubmitResult{Run: run, Advanced: true}, nil
}

// clientSummary turns the client's summary reply into a storable summary. note
// says why there is none.
func (x *Extractor) clientSummary(ctx context.Context, in SubmitInput, sess *store.HarnessSession, targets map[string]*target,
	userID, model string, lease *store.ExtractionLease) (sum *store.SessionSummary, note string, err error) {
	cur, writable, note, err := x.loadSummary(ctx, sess, targets)
	if err != nil || !writable {
		return nil, note, err
	}
	if strings.TrimSpace(in.SummaryOutput) == "" {
		if msg := strings.TrimSpace(in.SummaryError); msg != "" {
			return nil, "client: " + msg, nil
		}
		return nil, "the client sent none (an older quipu version does not support it)", nil
	}
	draft, err := ParseSummary(in.SummaryOutput)
	if err != nil {
		return nil, err.Error(), nil
	}
	var fromSeq int64
	if cur == nil {
		// The first event of the leased chunk. lease.FromSeq is the cursor
		// before it, which would hide events retention removed unprocessed.
		events, err := x.st.ListSessionEvents(ctx, sess.ID, lease.FromSeq, 1)
		if err != nil {
			return nil, "", err
		}
		if len(events) > 0 && events[0].Seq <= lease.ToSeq {
			fromSeq = events[0].Seq
		}
	}
	sum, note = x.acceptSummary(draft, sess, userID, model, cur, fromSeq, lease.ToSeq)
	return sum, note, nil
}

func randomLeaseToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate lease token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func hashLeaseToken(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

func formatClientModel(reqHarness, sessHarness, model string) string {
	h := ""
	if parsed, err := harness.Parse(reqHarness); err == nil {
		h = string(parsed)
	} else if parsed, err := harness.Parse(sessHarness); err == nil {
		h = string(parsed)
	} else {
		h = "unknown"
	}
	m := sanitizeModelName(model)
	if m == "" {
		return "client:" + h
	}
	return "client:" + h + "/" + m
}

func sanitizeModelName(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '-' || r == '_' || r == '.' || r == ':' {
			b.WriteRune(r)
			if b.Len() >= maxClientModelLen {
				break
			}
		}
	}
	return b.String()
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampInt64(v, lo, hi int64) int64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
