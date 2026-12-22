// Package capture records harness sessions reported by hooks: it creates
// and updates the sessions row (harness, harness session id, repo, branch,
// cwd, agent), binds the session to projects with the binding rules,
// stores redacted transcript fragments (session_events), decides when to
// queue extraction, and enforces the retention policy.
package capture

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/jobs"
	"github.com/evilgaoshu/quipu/internal/secrets"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
	"github.com/evilgaoshu/quipu/internal/tokens"
)

// JobExtract is the job type of session extraction (internal/extract).
const JobExtract = "extract_session"

// ExtractPayload is the payload of an extract_session job.
type ExtractPayload struct {
	SessionID string `json:"session_id"`
	// Reason is why the job was queued (turn-end volume, pre-compact,
	// session-end, idle).
	Reason string `json:"reason,omitempty"`
}

// Service implements session capture.
type Service struct {
	st       *store.Store
	az       *authz.Authorizer
	projects *service.ProjectService
	q        *jobs.Queue
	cfg      config.CaptureConfig
	hasLLM   func() bool
	log      *slog.Logger
	now      func() time.Time
}

// New returns the capture service.
func New(st *store.Store, az *authz.Authorizer, projects *service.ProjectService, q *jobs.Queue,
	cfg config.CaptureConfig, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{st: st, az: az, projects: projects, q: q, cfg: cfg, log: log.With("component", "capture"), now: domain.Now}
}

// SetHasLLM sets the callback used in [capture] extractor = "auto" mode to
// determine whether a platform LLM is currently configured.
func (s *Service) SetHasLLM(fn func() bool) { s.hasLLM = fn }

// UseClientExtractor reports whether extraction should be handled by a local
// client worker rather than the server LLM.
func (s *Service) UseClientExtractor() bool {
	switch s.cfg.Extractor {
	case config.ExtractorClient:
		return true
	case config.ExtractorAuto:
		return s.hasLLM == nil || !s.hasLLM()
	default:
		return false
	}
}

// Config returns the capture configuration.
func (s *Service) Config() config.CaptureConfig { return s.cfg }

// TouchInput identifies a session and its working context.
type TouchInput struct {
	Harness    harness.Name
	ExternalID string
	Repo       string // git remote, any spelling
	Branch     string
	Commit     string
	Cwd        string
	// Root is the repository root (for path scopes), if known.
	Root  string
	Model string
}

// Touch records that a session is active and returns it, bound to its
// projects. Only agents have harness sessions.
func (s *Service) Touch(ctx context.Context, p *domain.Principal, in TouchInput) (*store.HarnessSession, error) {
	if p == nil || !p.IsAgent() {
		return nil, domain.Forbiddenf("hooks must be called with an agent API key")
	}
	ext := strings.TrimSpace(in.ExternalID)
	if ext == "" {
		return nil, domain.Invalidf("session_id is required")
	}
	if len(ext) > 200 {
		return nil, domain.Invalidf("session_id is too long")
	}
	repo := ""
	if in.Repo != "" {
		repo = domain.NormalizeGitRemote(in.Repo)
	}
	commit, _ := domain.NormalizeCommit(in.Commit)
	meta := map[string]any{}
	if in.Root != "" {
		meta["root"] = in.Root
	}
	if in.Model != "" {
		meta["model"] = in.Model
	}
	prev, _, err := s.lookup(ctx, p.AgentID, string(in.Harness), ext)
	if err != nil {
		return nil, err // never mistake a known session for a new one
	}
	sess, err := s.st.UpsertHarnessSession(ctx, &store.HarnessSession{
		AgentID: p.AgentID, Harness: string(in.Harness), ExternalID: ext,
		Repo: repo, Branch: strings.TrimSpace(in.Branch), Commit: commit, Cwd: strings.TrimSpace(in.Cwd),
		Meta: meta, LastSeenAt: s.now(),
	})
	if err != nil {
		return nil, err
	}
	if err := s.bindContext(ctx, p, sess, prev, service.WorkContext{Repo: repo, Cwd: strings.TrimSpace(in.Cwd)}); err != nil {
		return nil, err
	}
	return sess, nil
}

// bindContext binds sess to its projects when its repository or directory
// changed since the last successful call, and records whether its summary may
// be shared: every repository and directory the session was seen in has to
// match a binding of its one project. Fallback targets (the only writable or
// global project) take in unrelated work.
//
// Everything is written in one transaction together with the context it was
// computed for, so a failed call is repeated by the next hook, whose previous
// row already holds the new repo and cwd.
func (s *Service) bindContext(ctx context.Context, p *domain.Principal, sess, prev *store.HarnessSession, wc service.WorkContext) error {
	bound := sess.Repo + "\n" + sess.Cwd
	last, tracked := sess.Meta[store.MetaBoundContext].(string)
	moved := last != bound
	if !tracked && prev != nil { // created before the key existed
		moved = prev.Repo != sess.Repo || prev.Cwd != sess.Cwd
	}
	pid, personal := sess.ProjectID, sess.PersonalProjectID
	if prev == nil || pid == "" || moved {
		pid, personal = s.Bind(ctx, p, service.WorkContext{Repo: sess.Repo, Cwd: sess.Cwd})
	}
	unmatched := false
	if _, done := sess.Meta[store.MetaContextUnmatched]; !done && (prev == nil || !wc.IsZero()) {
		ok, err := s.contextMatches(ctx, pid, wc)
		if err != nil {
			return err
		}
		unmatched = !ok
	}
	if tracked && prev != nil && prev.Repo+"\n"+prev.Cwd != last {
		// The previous hook stored a context but failed before checking it. A
		// stale repo may hide where it was, so do not share the session.
		unmatched = true
	}
	rebind := pid != sess.ProjectID || personal != sess.PersonalProjectID
	if !rebind && !unmatched && prev != nil && last == bound {
		return nil
	}
	err := s.st.InTx(ctx, func(q *store.Q) error {
		// Read again: a concurrent hook may have bound the session meanwhile.
		cur, err := q.GetHarnessSession(ctx, sess.ID)
		if err != nil {
			return err
		}
		if cur.ProjectID != "" && cur.ProjectID != pid {
			if err := markUnshared(ctx, q, sess, store.MetaProjectChanged); err != nil {
				return err
			}
		}
		if unmatched {
			if err := markUnshared(ctx, q, sess, store.MetaContextUnmatched); err != nil {
				return err
			}
		}
		patch := map[string]any{store.MetaBoundContext: bound}
		if prev == nil {
			patch[store.MetaContextChecked] = true
		}
		if err := q.PatchSessionMeta(ctx, sess.ID, patch); err != nil {
			return err
		}
		return q.SetSessionProjects(ctx, sess.ID, pid, personal)
	})
	if err != nil {
		return err
	}
	sess.ProjectID, sess.PersonalProjectID = pid, personal
	return nil
}

// contextMatches reports whether a binding of the project matches wc.
func (s *Service) contextMatches(ctx context.Context, projectID string, wc service.WorkContext) (bool, error) {
	if projectID == "" {
		return false, nil
	}
	proj, err := s.st.GetProject(ctx, projectID)
	if err != nil {
		return false, err
	}
	for _, b := range proj.Bindings {
		if service.BindingMatches(b, wc) {
			return true, nil
		}
	}
	return false, nil
}

// markUnshared sets a sticky meta key and withdraws an existing summary.
func markUnshared(ctx context.Context, q *store.Q, sess *store.HarnessSession, key string) error {
	if err := q.PatchSessionMeta(ctx, sess.ID, map[string]any{key: true}); err != nil {
		return err
	}
	return q.UnshareSessionSummary(ctx, sess.ID)
}

func (s *Service) lookup(ctx context.Context, agentID, h, ext string) (*store.HarnessSession, bool, error) {
	ref, ok, err := s.st.LookupHarnessSession(ctx, agentID, ext)
	if err != nil || !ok || ref.Harness != h {
		return nil, false, err
	}
	sess, err := s.st.GetHarnessSession(ctx, ref.ID)
	if err != nil {
		return nil, false, err
	}
	return sess, true, nil
}

// Bind chooses the projects a session's knowledge is written to:
// projectID by the write-target rules (a writable project bound to the
// repo/cwd, else the only writable project, else the only writable global
// one), personalID the agent's writable global personal project (user
// preferences; falls back to projectID). Either may be "" when nothing
// fits.
func (s *Service) Bind(ctx context.Context, p *domain.Principal, wc service.WorkContext) (projectID, personalID string) {
	if t, err := s.projects.ResolveWriteTarget(ctx, p, wc); err == nil {
		projectID = t.Access.Project.ID
	} else {
		s.log.Debug("session has no write target", "agent", p.AgentID, "err", err)
	}
	writable, err := s.az.Accessible(ctx, p, domain.PermWrite)
	if err == nil {
		var personal []string
		for _, pa := range writable {
			pr := pa.Project
			if pr.Kind == domain.ProjectPersonal && pr.OwnerUserID == p.UserID && len(pr.Bindings) == 0 && !pr.Archived() {
				personal = append(personal, pr.ID)
			}
		}
		if len(personal) == 1 {
			personalID = personal[0]
		}
	}
	if personalID == "" {
		personalID = projectID
	}
	if projectID == "" {
		projectID = personalID
	}
	return projectID, personalID
}

// CaptureEnabled reports whether any project bound to the session has
// extraction on (raw fragments are not stored otherwise).
func (s *Service) CaptureEnabled(ctx context.Context, sess *store.HarnessSession) bool {
	for _, id := range []string{sess.ProjectID, sess.PersonalProjectID} {
		if id == "" {
			continue
		}
		proj, err := s.st.GetProject(ctx, id)
		if err != nil || proj.Archived() {
			continue
		}
		if proj.Settings.Policy(proj.Kind).AutoCapture {
			return true
		}
	}
	return false
}

// Fragment is a batch of transcript messages from one hook call.
type Fragment struct {
	Messages []harness.Message
	// Skills carries skill invocation events parsed from the same transcript
	// byte range as Messages.
	Skills []harness.SkillEvent
	// OffsetFrom/OffsetTo: transcript byte range covered (0 when the
	// messages came from hook fields rather than the transcript file).
	OffsetFrom, OffsetTo int64
	// TranscriptStats carries optional per-read parse counts from the hook
	// client so the server can track capture health in sessions.meta.
	TranscriptStats *harness.TranscriptStats
}

// Append stores a fragment (redacted again server-side) and returns the
// number of events stored. Fragments the server already has (by
// transcript offset) and sessions whose projects have extraction off are
// skipped.
func (s *Service) Append(ctx context.Context, sess *store.HarnessSession, f Fragment) (int, error) {
	hasStats := f.TranscriptStats != nil && (f.TranscriptStats.LinesRead > 0 || f.TranscriptStats.MessagesParsed > 0 || f.TranscriptStats.LinesSkipped > 0)
	if len(f.Messages) == 0 && len(f.Skills) == 0 && f.OffsetTo == 0 && !hasStats {
		return 0, nil
	}
	if f.OffsetTo > 0 && f.OffsetTo <= sess.LastEventOffset {
		return 0, nil // a retry of a fragment already stored
	}
	if !s.CaptureEnabled(ctx, sess) {
		return 0, nil
	}
	now := s.now()
	var evs []store.SessionEvent
	for _, m := range f.Messages {
		content := harness.StripInjected(m.Content)
		if content == "" {
			continue
		}
		content, _ = secrets.Redact(content)
		role := m.Role
		switch role {
		case "user", "assistant", "tool":
		default:
			role = "assistant"
		}
		if role == "tool" {
			var keep bool
			content, keep = applyToolCapturePolicy(s.cfg.Tools, m, content)
			if !keep {
				continue
			}
		} else {
			content = capMessageTokens(content, s.cfg.ChunkTokens)
		}
		evs = append(evs, store.SessionEvent{Role: role, Content: content, Tokens: tokens.Estimate(content), CreatedAt: now})
	}
	skills := sanitizeSkills(f.Skills, now, s.cfg.Retain != config.RetainNone)
	var mergedStats map[string]any
	if hasStats {
		mergedStats = mergeTranscriptStats(sess.Meta, f.TranscriptStats)
	}
	err := s.st.InTx(ctx, func(q *store.Q) error {
		if len(evs) > 0 {
			if _, err := q.AppendSessionEvents(ctx, sess.ID, evs); err != nil {
				return err
			}
		}
		if len(skills) > 0 {
			if err := q.UpsertSessionSkills(ctx, sess.ID, skills); err != nil {
				return err
			}
		}
		if f.OffsetTo > sess.LastEventOffset {
			if err := q.SetSessionOffset(ctx, sess.ID, f.OffsetTo); err != nil {
				return err
			}
			sess.LastEventOffset = f.OffsetTo
		}
		if mergedStats != nil {
			if err := q.PatchSessionMeta(ctx, sess.ID, map[string]any{metaTranscriptStats: mergedStats}); err != nil {
				return err
			}
			if sess.Meta == nil {
				sess.Meta = map[string]any{}
			}
			sess.Meta[metaTranscriptStats] = mergedStats
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(evs), nil
}

// Meta keys used by the hook flow.
const (
	metaPendingPrompt   = "pending_prompt"
	metaTranscriptStats = "transcript_stats"
)

const maxSessionSkippedTypes = 50

func mergeTranscriptStats(meta map[string]any, add *harness.TranscriptStats) map[string]any {
	cur := store.ParseTranscriptStats(meta)
	if add.LinesRead > 0 {
		cur.LinesRead += add.LinesRead
	}
	if add.MessagesParsed > 0 {
		cur.MessagesParsed += add.MessagesParsed
	}
	if add.LinesSkipped > 0 {
		cur.LinesSkipped += add.LinesSkipped
	}
	if len(add.SkippedTypes) > 0 {
		if cur.SkippedTypes == nil {
			cur.SkippedTypes = map[string]int{}
		}
		for k, n := range add.SkippedTypes {
			if n <= 0 {
				continue
			}
			key := domain.TruncateRunes(strings.TrimSpace(k), 64)
			if key == "" {
				key = "<unknown>"
			}
			if _, exists := cur.SkippedTypes[key]; !exists && len(cur.SkippedTypes) >= maxSessionSkippedTypes {
				key = "<other>"
			}
			cur.SkippedTypes[key] += n
		}
	}
	out := map[string]any{
		"lines_read":      cur.LinesRead,
		"messages_parsed": cur.MessagesParsed,
		"lines_skipped":   cur.LinesSkipped,
	}
	if len(cur.SkippedTypes) > 0 {
		out["skipped_types"] = cur.SkippedTypes
	}
	return out
}

// RememberPrompt keeps the latest prompt so a turn end reported without a
// transcript (http hooks, Codex --ephemeral) can still record it.
func (s *Service) RememberPrompt(ctx context.Context, sess *store.HarnessSession, prompt string) error {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" || !s.CaptureEnabled(ctx, sess) {
		return nil
	}
	prompt = domain.TruncateRunes(prompt, harness.MaxMessageChars)
	prompt, _ = secrets.Redact(prompt)
	return s.st.PatchSessionMeta(ctx, sess.ID, map[string]any{metaPendingPrompt: prompt})
}

// TurnFragment builds the fragment of a turn end: the client's transcript
// messages when it sent any, otherwise the remembered prompt and the final
// reply from the hook input. The remembered prompt is consumed.
func (s *Service) TurnFragment(ctx context.Context, sess *store.HarnessSession, in *harness.Input) Fragment {
	if in.Quipu != nil && in.Quipu.Transcript {
		if _, ok := sess.Meta[metaPendingPrompt]; ok {
			_ = s.st.PatchSessionMeta(ctx, sess.ID, map[string]any{metaPendingPrompt: nil})
		}
		return Fragment{
			Messages:        in.Quipu.Messages,
			Skills:          in.Quipu.Skills,
			OffsetFrom:      in.Quipu.OffsetFrom,
			OffsetTo:        in.Quipu.OffsetTo,
			TranscriptStats: in.Quipu.TranscriptStats,
		}
	}
	var msgs []harness.Message
	if p, ok := sess.Meta[metaPendingPrompt].(string); ok && p != "" {
		msgs = append(msgs, harness.Message{Role: "user", Content: p})
		_ = s.st.PatchSessionMeta(ctx, sess.ID, map[string]any{metaPendingPrompt: nil})
	}
	if r := strings.TrimSpace(in.FinalReply()); r != "" {
		msgs = append(msgs, harness.Message{Role: "assistant", Content: domain.TruncateRunes(r, harness.MaxMessageChars)})
	}
	return Fragment{Messages: msgs}
}

// capMessageTokens shortens a message that would not fit one extraction call.
// MaxMessageChars is about 4k tokens of English but 16k of CJK, more than the
// default chunk, and an oversized call fails for good on small-context models.
// The floor keeps everything the former 4000-character cap kept.
func capMessageTokens(content string, chunkTokens int) string {
	if chunkTokens <= 0 {
		chunkTokens = 12000
	}
	limit := max(chunkTokens, 4000)
	if tokens.Estimate(content) <= limit {
		return content
	}
	cjk, other := 0, 0
	for i, r := range content {
		if tokens.IsCJK(r) {
			cjk++
		} else {
			other++
		}
		if cjk+(other+3)/4 > limit {
			return content[:i] + " …[truncated]"
		}
	}
	return content
}

func applyToolCapturePolicy(mode string, m harness.Message, content string) (string, bool) {
	switch mode {
	case config.CaptureToolsNone:
		return "", false
	case config.CaptureToolsEssential:
		isResult := m.ToolKind == "result" || (m.ToolKind == "" && strings.HasPrefix(content, "[tool result]"))
		if isResult && m.ToolError != nil && !*m.ToolError {
			return "", false
		}
		// Keep tool calls, failed results, and unknown-outcome results
		// (falling back to truncated head+tail when outcome is unknown).
		return harness.TruncateTool(content), true
	default: // CaptureToolsTruncated or empty
		return harness.TruncateTool(content), true
	}
}

// sanitizeSkills validates and redacts skill events. Arguments are user text
// with the same retention as raw fragments, so keepArgs is false under
// retain = "none".
func sanitizeSkills(in []harness.SkillEvent, now time.Time, keepArgs bool) []store.SessionSkill {
	if len(in) > harness.MaxSkillEvents {
		in = in[:harness.MaxSkillEvents]
	}
	var out []store.SessionSkill
	for _, sk := range in {
		name := harness.NormalizeSkillName(sk.Name)
		if !harness.ValidateSkillName(name) {
			continue
		}
		if sk.Trigger != "user" && sk.Trigger != "agent" {
			continue
		}
		args := ""
		if keepArgs {
			args, _ = harness.CleanSkillArgs(harness.StripInjected(sk.Args), secrets.Redact)
		}
		hash := ""
		if harness.IsSHA256Hex(sk.SnapshotHash) {
			hash = sk.SnapshotHash
		}
		at := now
		if sk.At != "" {
			if parsed, err := time.Parse(time.RFC3339Nano, sk.At); err == nil && parsed.Before(now) {
				at = parsed.UTC()
			}
		}
		out = append(out, store.SessionSkill{
			Name:         name,
			Trigger:      sk.Trigger,
			ArgsRedacted: args,
			SnapshotHash: hash,
			Uses:         1,
			FirstAt:      at,
			LastAt:       at,
		})
	}
	return out
}

// RecordContext stores redacted rule file snapshots scoped strictly to userID
// and attaches them to sess. Deduplication never crosses users, and hash-only
// references are linked only when the snapshot already exists for userID.
// Snapshots follow the retention of raw fragments, so nothing is stored under
// retain = "none". It reports whether the snapshots were stored.
func (s *Service) RecordContext(ctx context.Context, userID string, sess *store.HarnessSession, snaps []harness.ContextSnapshot) (bool, error) {
	if userID == "" || len(snaps) == 0 || s.cfg.Retain == config.RetainNone || !s.CaptureEnabled(ctx, sess) {
		return false, nil
	}
	now := s.now()
	items := sanitizeContextSnapshots(snaps, now)
	if len(items) == 0 {
		return false, nil
	}
	err := s.st.InTx(ctx, func(q *store.Q) error {
		return q.SaveSessionContext(ctx, userID, sess.ID, items)
	})
	return err == nil, err
}

func sanitizeContextSnapshots(in []harness.ContextSnapshot, now time.Time) []store.ContextSnapshotInput {
	// Allow headroom for redaction marker expansion over the raw client limit.
	const maxStoredBytes = harness.MaxContextFileBytes + (64 << 10)
	var out []store.ContextSnapshotInput
	for _, sn := range in {
		if len(out) >= harness.MaxContextFiles+1 {
			break
		}
		kind, ok := harness.ValidateContextPath(sn.Path)
		if !ok {
			continue
		}
		if sn.Content == "" {
			if !harness.IsSHA256Hex(sn.Hash) {
				continue
			}
			out = append(out, store.ContextSnapshotInput{
				Path:   sn.Path,
				Kind:   kind,
				Hash:   sn.Hash,
				SeenAt: now,
			})
			continue
		}
		if len(sn.Content) > maxStoredBytes {
			continue
		}
		redacted, _ := secrets.Redact(sn.Content)
		out = append(out, store.ContextSnapshotInput{
			Path:            sn.Path,
			Kind:            kind,
			Hash:            harness.SHA256Hex(redacted),
			ContentRedacted: redacted,
			SeenAt:          now,
		})
	}
	return out
}

// End marks the session ended.
func (s *Service) End(ctx context.Context, sess *store.HarnessSession) error {
	return s.st.EndHarnessSession(ctx, sess.ID, s.now())
}

// MaybeExtract queues extraction when the event warrants it: always at
// pre-compact and session end (if anything is pending), at a turn end only
// once ExtractTokens unextracted tokens have accumulated (debounce: not
// every turn). It reports whether a server job was queued.
func (s *Service) MaybeExtract(ctx context.Context, sess *store.HarnessSession, kind harness.Kind) (bool, error) {
	queued, _, err := s.MaybeExtractMode(ctx, sess, kind)
	return queued, err
}

// MaybeExtractMode is like MaybeExtract but also reports when client-side
// extraction is pending (Experimental, may change in 1.x).
func (s *Service) MaybeExtractMode(ctx context.Context, sess *store.HarnessSession, kind harness.Kind) (queued bool, clientPending bool, err error) {
	stats, err := s.st.SessionEventStats(ctx, sess.ID, sess.ExtractedSeq)
	if err != nil {
		return false, false, err
	}
	if stats.UnextractedCount == 0 {
		return false, false, nil
	}
	switch kind {
	case harness.PreCompact, harness.SessionEnd:
	case harness.TurnEnd:
		if s.cfg.ExtractTokens <= 0 || stats.UnextractedTokens < s.cfg.ExtractTokens {
			return false, false, nil
		}
	default:
		return false, false, nil
	}
	if s.UseClientExtractor() {
		if stats.UnextractedUserMsg == 0 || !s.CaptureEnabled(ctx, sess) {
			return false, false, nil
		}
		now := s.now()
		active, err := s.st.HasActiveExtractionLease(ctx, sess.ID, now)
		if err != nil {
			return false, false, err
		}
		if active {
			return false, false, nil
		}
		failed, err := s.st.CountFailedExtractionLeases(ctx, sess.ID, sess.ExtractedSeq, stats.MaxSeq)
		if err != nil {
			return false, false, err
		}
		if failed >= 3 {
			return false, false, nil
		}
		return false, true, nil
	}
	q, err := s.Enqueue(ctx, sess.ID, string(kind))
	return q, false, err
}

// Enqueue queues an extraction job for a session (coalesced per session).
func (s *Service) Enqueue(ctx context.Context, sessionID, reason string) (bool, error) {
	payload, _ := json.Marshal(ExtractPayload{SessionID: sessionID, Reason: reason})
	ok, err := s.q.Enqueue(ctx, nil, jobs.Job{Type: JobExtract, Payload: payload, DedupeKey: "extract:" + sessionID, MaxAttempts: 3})
	if err != nil {
		return false, err
	}
	s.q.Notify()
	return ok, nil
}

// SweepInterval is how often Sweep runs in the background.
const SweepInterval = time.Minute

// Sweep queues extraction for idle sessions and applies retention. It runs
// every SweepInterval while the server is up.
func (s *Service) Sweep(ctx context.Context) error {
	now := s.now()
	if _, err := s.st.ExpireExtractionLeases(ctx, now); err != nil {
		return err
	}
	if s.cfg.IdleTimeout.D() > 0 {
		idle, err := s.st.SessionsToExtract(ctx, now.Add(-s.cfg.IdleTimeout.D()), 100)
		if err != nil {
			return err
		}
		clientMode := s.UseClientExtractor()
		for _, sess := range idle {
			if sess.EndedAt == nil {
				if err := s.End(ctx, sess); err != nil {
					return err
				}
			}
			if clientMode {
				continue
			}
			if _, err := s.Enqueue(ctx, sess.ID, "idle"); err != nil {
				return err
			}
		}
	}
	var cutoff time.Time
	if s.cfg.RetainDays > 0 {
		cutoff = now.AddDate(0, 0, -s.cfg.RetainDays)
		n, err := s.st.DeleteSessionEventsBefore(ctx, cutoff)
		if err != nil {
			return err
		}
		if n > 0 {
			s.log.Info("retention: deleted session fragments", "count", n, "retain_days", s.cfg.RetainDays)
		}
	}
	if n, err := s.st.ClearSessionSkillArgs(ctx, s.cfg.Retain == config.RetainNone, cutoff); err != nil {
		return err
	} else if n > 0 {
		s.log.Info("retention: cleared skill arguments", "count", n, "retain", s.cfg.Retain, "retain_days", s.cfg.RetainDays)
	}
	if n, err := s.st.ClearExpiredMemoryExcerpts(ctx, now, s.cfg.Retain == config.RetainNone, cutoff); err != nil {
		return err
	} else if n > 0 {
		s.log.Info("retention: cleared expired memory excerpts", "count", n, "retain", s.cfg.Retain, "retain_days", s.cfg.RetainDays)
	}
	if _, err := s.st.DeleteSessionContext(ctx, s.cfg.Retain == config.RetainNone, cutoff); err != nil {
		return err
	}
	if n, err := s.st.DeleteOrphanContextSnapshots(ctx); err != nil {
		return err
	} else if n > 0 {
		s.log.Info("retention: deleted orphan context snapshots", "count", n)
	}
	return nil
}

// Run calls Sweep every SweepInterval until ctx is cancelled.
func (s *Service) Run(ctx context.Context) error {
	t := time.NewTicker(SweepInterval)
	defer t.Stop()
	for {
		if err := s.Sweep(ctx); err != nil && !errors.Is(err, context.Canceled) {
			s.log.Warn("capture sweep", "err", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}
