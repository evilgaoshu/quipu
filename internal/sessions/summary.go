package sessions

import (
	"context"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/inject"
	"github.com/evilgaoshu/quipu/internal/poison"
	"github.com/evilgaoshu/quipu/internal/secrets"
	"github.com/evilgaoshu/quipu/internal/store"
	"github.com/evilgaoshu/quipu/internal/tokens"
)

const (
	maxSummaryFiles     = 20
	maxSummaryDecisions = 12
	maxSummaryPitfalls  = 12
	maxSummaryOpenItems = 12

	maxSummaryTitleRunes    = 200
	maxSummaryTextRunes     = 400
	maxSummaryItemRunes     = 250
	maxSummaryFileRunes     = 200
	maxSummaryOpenItemRunes = 200
)

// Skill summarizes one skill used in a session (attached from session_skills).
// Raw arguments (args_redacted) are intentionally omitted from summaries.
type Skill struct {
	Name    string `json:"name"`
	Trigger string `json:"trigger"`
	Uses    int    `json:"uses"`
}

// Summary is the full session summary returned by GetSummary (~800 tokens).
// Keywords are index-only and never present on this struct.
type Summary struct {
	SessionID     string                         `json:"session_id"`
	ProjectID     string                         `json:"project_id,omitempty"`
	Repo          string                         `json:"repo,omitempty"`
	Branch        string                         `json:"branch,omitempty"`
	Harness       string                         `json:"harness,omitempty"`
	StartedAt     time.Time                      `json:"started_at"`
	LastSeenAt    time.Time                      `json:"last_seen_at"`
	Title         string                         `json:"title"`
	Status        string                         `json:"status"`
	Goal          string                         `json:"goal,omitempty"`
	Outcome       string                         `json:"outcome,omitempty"`
	Decisions     []store.SessionSummaryDecision `json:"decisions,omitempty"`
	Pitfalls      []store.SessionSummaryPitfall  `json:"pitfalls,omitempty"`
	Files         []string                       `json:"files,omitempty"`
	OpenItems     []string                       `json:"open_items,omitempty"`
	Skills        []Skill                        `json:"skills,omitempty"`
	Shared        bool                           `json:"shared"`
	ThroughSeq    int64                          `json:"through_seq,omitempty"`
	Model         string                         `json:"model,omitempty"`
	PromptVersion string                         `json:"prompt_version,omitempty"`
	PoisonFlags   []string                       `json:"poison_flags,omitempty"`
	ConfirmedAt   *time.Time                     `json:"confirmed_at,omitempty"`
	EditedAt      *time.Time                     `json:"edited_at,omitempty"`
	CreatedAt     time.Time                      `json:"created_at"`
	UpdatedAt     time.Time                      `json:"updated_at"`
	Notice        string                         `json:"notice,omitempty"`
}

// UpdateSummaryInput holds partial owner edits to a session summary.
type UpdateSummaryInput struct {
	Title     *string                         `json:"title,omitempty"`
	Status    *string                         `json:"status,omitempty"`
	Goal      *string                         `json:"goal,omitempty"`
	Outcome   *string                         `json:"outcome,omitempty"`
	Decisions *[]store.SessionSummaryDecision `json:"decisions,omitempty"`
	Pitfalls  *[]store.SessionSummaryPitfall  `json:"pitfalls,omitempty"`
	Files     *[]string                       `json:"files,omitempty"`
	OpenItems *[]string                       `json:"open_items,omitempty"`
	Reason    string                          `json:"reason,omitempty"`
}

// GetSummary returns the full summary of sessionID with attached session
// skills. Unauthorized, non-existent, unshared (cross-agent), and unconfirmed
// poisoned (for agents) sessions all return the exact same domain.ErrNotFound.
func (s *Service) GetSummary(ctx context.Context, p *domain.Principal, sessionID string) (*Summary, error) {
	if err := requirePrincipal(p); err != nil {
		return nil, err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, sessionNotFoundErr()
	}
	userDisabled, agentDisabled, err := s.callerStatus(ctx, p)
	if err != nil {
		return nil, err
	}
	recs, err := s.st.GetSessionSummaryRecords(ctx, []string{sessionID})
	if err != nil {
		return nil, err
	}
	rec := recs[sessionID]
	if rec == nil || rec.Summary == nil {
		return nil, sessionNotFoundErr()
	}
	ok, err := s.canReadSummaryRecord(ctx, p, rec, userDisabled, agentDisabled, nil)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, sessionNotFoundErr()
	}
	skills, err := s.st.ListSessionSkills(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return buildSummaryView(rec, skills, p.IsAgent()), nil
}

// UpdateSummary applies an owner-only human edit to a session summary, marks
// edited_at (blocking automatic rolling overwrites), redacts secrets, re-scans
// for poisoning rules, and records an audit entry.
func (s *Service) UpdateSummary(ctx context.Context, p *domain.Principal, sessionID string, in UpdateSummaryInput) (*Summary, error) {
	if err := s.requireOwnerManage(ctx, p); err != nil {
		return nil, err
	}
	sessionID = strings.TrimSpace(sessionID)
	rec, err := s.loadOwnedSummary(ctx, p, sessionID)
	if err != nil {
		return nil, err
	}

	cur := rec.Summary
	updated := *cur
	updated.Body = cloneSummaryBody(cur.Body)
	if cur.PoisonFlags != nil {
		updated.PoisonFlags = append([]string(nil), cur.PoisonFlags...)
	}

	var changed []string
	if in.Title != nil {
		updated.Title = *in.Title
		changed = append(changed, "title")
	}
	if in.Status != nil {
		st := strings.ToLower(strings.TrimSpace(*in.Status))
		if !store.ValidSummaryStatus(st) {
			return nil, domain.InvalidFieldf("status", "invalid summary status %q (want done|partial|abandoned|unknown)", *in.Status)
		}
		updated.Status = st
		changed = append(changed, "status")
	}
	if in.Goal != nil {
		updated.Body.Goal = *in.Goal
		changed = append(changed, "goal")
	}
	if in.Outcome != nil {
		updated.Body.Outcome = *in.Outcome
		changed = append(changed, "outcome")
	}
	if in.Decisions != nil {
		updated.Body.Decisions = append([]store.SessionSummaryDecision(nil), (*in.Decisions)...)
		changed = append(changed, "decisions")
	}
	if in.Pitfalls != nil {
		updated.Body.Pitfalls = append([]store.SessionSummaryPitfall(nil), (*in.Pitfalls)...)
		changed = append(changed, "pitfalls")
	}
	if in.Files != nil {
		updated.Body.Files = append([]string(nil), (*in.Files)...)
		changed = append(changed, "files")
	}
	if in.OpenItems != nil {
		updated.Body.OpenItems = append([]string(nil), (*in.OpenItems)...)
		changed = append(changed, "open_items")
	}
	if len(changed) == 0 {
		return nil, domain.Invalidf("no summary fields provided to update")
	}

	// Redact secrets before cleaning and poison scanning.
	redactions := redactSummary(&updated)
	cleanEditedSummary(&updated)
	if updated.Title == "" {
		return nil, domain.InvalidFieldf("title", "title must not be empty")
	}
	enforceEditedTokenBudget(&updated, MaxSummaryTokens)

	// Re-scan stored text for poisoning directives. Clearing poisoned text
	// removes poison_flags; if any rule still matches, retain poison_flags
	// without silently confirming.
	if findings := scanSummaryPoison(&updated); len(findings) > 0 {
		updated.PoisonFlags = poison.Rules(findings)
	} else {
		updated.PoisonFlags = nil
	}

	now := s.currentTime()
	updated.EditedAt = &now
	updated.UpdatedAt = now

	meta := map[string]any{
		"fields_changed": changed,
		"status":         updated.Status,
		"edited":         true,
	}
	if len(redactions) > 0 {
		meta["redactions"] = redactions
	}
	if len(updated.PoisonFlags) > 0 {
		meta["poison_flags"] = updated.PoisonFlags
	}
	if r := strings.TrimSpace(in.Reason); r != "" {
		meta["reason"] = domain.TruncateRunes(r, auditReasonLimit)
	}

	if err := s.st.InTx(ctx, func(q *store.Q) error {
		if err := q.UpdateSessionSummary(ctx, &updated); err != nil {
			return err
		}
		return q.InsertAudit(ctx, &store.AuditEntry{
			Actor:      p.Actor(),
			Action:     "session_summary.update",
			TargetType: "session_summary",
			TargetID:   sessionID,
			ProjectID:  updated.ProjectID,
			Meta:       meta,
		})
	}); err != nil {
		return nil, err
	}

	rec.Summary = &updated
	skills, err := s.st.ListSessionSkills(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return buildSummaryView(rec, skills, false), nil
}

// DeleteSummary removes a session summary (owner-only) and writes an audit
// entry. The underlying session row is preserved.
func (s *Service) DeleteSummary(ctx context.Context, p *domain.Principal, sessionID, reason string) error {
	if err := s.requireOwnerManage(ctx, p); err != nil {
		return err
	}
	sessionID = strings.TrimSpace(sessionID)
	rec, err := s.loadOwnedSummary(ctx, p, sessionID)
	if err != nil {
		return err
	}

	meta := map[string]any{}
	if r := strings.TrimSpace(reason); r != "" {
		meta["reason"] = domain.TruncateRunes(r, auditReasonLimit)
	}
	return s.st.InTx(ctx, func(q *store.Q) error {
		if err := q.DeleteSessionSummary(ctx, sessionID); err != nil {
			return err
		}
		return q.InsertAudit(ctx, &store.AuditEntry{
			Actor:      p.Actor(),
			Action:     "session_summary.delete",
			TargetType: "session_summary",
			TargetID:   sessionID,
			ProjectID:  rec.Summary.ProjectID,
			Meta:       meta,
		})
	})
}

// ConfirmSummary marks a poison-flagged summary as confirmed by its owner
// (setting confirmed_at without setting edited_at) and writes an audit entry.
func (s *Service) ConfirmSummary(ctx context.Context, p *domain.Principal, sessionID, reason string) (*Summary, error) {
	if err := s.requireOwnerManage(ctx, p); err != nil {
		return nil, err
	}
	sessionID = strings.TrimSpace(sessionID)
	rec, err := s.loadOwnedSummary(ctx, p, sessionID)
	if err != nil {
		return nil, err
	}

	sum := rec.Summary
	if sum.ConfirmedAt == nil && sum.Poisoned() {
		now := s.currentTime()
		meta := map[string]any{
			"poison_flags": append([]string(nil), sum.PoisonFlags...),
		}
		if r := strings.TrimSpace(reason); r != "" {
			meta["reason"] = domain.TruncateRunes(r, auditReasonLimit)
		}
		if err := s.st.InTx(ctx, func(q *store.Q) error {
			if err := q.ConfirmSessionSummary(ctx, sessionID, now); err != nil {
				return err
			}
			return q.InsertAudit(ctx, &store.AuditEntry{
				Actor:      p.Actor(),
				Action:     "session_summary.confirm",
				TargetType: "session_summary",
				TargetID:   sessionID,
				ProjectID:  sum.ProjectID,
				Meta:       meta,
			})
		}); err != nil {
			return nil, err
		}
		sum.ConfirmedAt = &now
		sum.UpdatedAt = now
	}

	skills, err := s.st.ListSessionSkills(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return buildSummaryView(rec, skills, false), nil
}

func buildSummaryView(rec *store.SessionSummaryRecord, rawSkills []store.SessionSkill, agentFacing bool) *Summary {
	sum := rec.Summary
	out := &Summary{
		SessionID:     sum.SessionID,
		ProjectID:     sum.ProjectID,
		Repo:          rec.Repo,
		Branch:        rec.Branch,
		Harness:       rec.Harness,
		StartedAt:     rec.StartedAt,
		LastSeenAt:    rec.LastSeenAt,
		Title:         sum.Title,
		Status:        sum.Status,
		Goal:          sum.Body.Goal,
		Outcome:       sum.Body.Outcome,
		Shared:        sum.Shared,
		ThroughSeq:    sum.ThroughSeq,
		Model:         sum.Model,
		PromptVersion: sum.PromptVersion,
		ConfirmedAt:   sum.ConfirmedAt,
		EditedAt:      sum.EditedAt,
		CreatedAt:     sum.CreatedAt,
		UpdatedAt:     sum.UpdatedAt,
	}
	if len(sum.Body.Decisions) > 0 {
		out.Decisions = append([]store.SessionSummaryDecision(nil), sum.Body.Decisions...)
	}
	if len(sum.Body.Pitfalls) > 0 {
		out.Pitfalls = append([]store.SessionSummaryPitfall(nil), sum.Body.Pitfalls...)
	}
	if len(sum.Body.Files) > 0 {
		out.Files = append([]string(nil), sum.Body.Files...)
	}
	if len(sum.Body.OpenItems) > 0 {
		out.OpenItems = append([]string(nil), sum.Body.OpenItems...)
	}
	if len(rawSkills) > 0 {
		out.Skills = make([]Skill, 0, len(rawSkills))
		for _, sk := range rawSkills {
			out.Skills = append(out.Skills, Skill{
				Name:    sk.Name,
				Trigger: sk.Trigger,
				Uses:    sk.Uses,
			})
		}
	}
	if !agentFacing && len(sum.PoisonFlags) > 0 {
		out.PoisonFlags = append([]string(nil), sum.PoisonFlags...)
	}
	if agentFacing {
		escapeSummaryForAgent(out)
		out.Notice = ReferenceNotice
	}
	return out
}

func escapeSummaryForAgent(s *Summary) {
	s.Repo = inject.EscapeContent(s.Repo)
	s.Branch = inject.EscapeContent(s.Branch)
	s.Harness = inject.EscapeContent(s.Harness)
	s.Title = inject.EscapeContent(s.Title)
	s.Goal = inject.EscapeContent(s.Goal)
	s.Outcome = inject.EscapeContent(s.Outcome)
	for i := range s.Decisions {
		s.Decisions[i].Decision = inject.EscapeContent(s.Decisions[i].Decision)
		s.Decisions[i].Reason = inject.EscapeContent(s.Decisions[i].Reason)
	}
	for i := range s.Pitfalls {
		s.Pitfalls[i].Symptom = inject.EscapeContent(s.Pitfalls[i].Symptom)
		s.Pitfalls[i].Cause = inject.EscapeContent(s.Pitfalls[i].Cause)
		s.Pitfalls[i].Fix = inject.EscapeContent(s.Pitfalls[i].Fix)
	}
	for i := range s.Files {
		s.Files[i] = inject.EscapeContent(s.Files[i])
	}
	for i := range s.OpenItems {
		s.OpenItems[i] = inject.EscapeContent(s.OpenItems[i])
	}
	for i := range s.Skills {
		s.Skills[i].Name = inject.EscapeContent(s.Skills[i].Name)
		s.Skills[i].Trigger = inject.EscapeContent(s.Skills[i].Trigger)
	}
}

func cloneSummaryBody(b store.SessionSummaryBody) store.SessionSummaryBody {
	cp := b
	if b.Decisions != nil {
		cp.Decisions = append([]store.SessionSummaryDecision(nil), b.Decisions...)
	}
	if b.Pitfalls != nil {
		cp.Pitfalls = append([]store.SessionSummaryPitfall(nil), b.Pitfalls...)
	}
	if b.Files != nil {
		cp.Files = append([]string(nil), b.Files...)
	}
	if b.OpenItems != nil {
		cp.OpenItems = append([]string(nil), b.OpenItems...)
	}
	if b.Keywords != nil {
		cp.Keywords = append([]string(nil), b.Keywords...)
	}
	return cp
}

func redactSummary(s *store.SessionSummary) []string {
	ptrs := []*string{&s.Title, &s.Body.Goal, &s.Body.Outcome}
	for i := range s.Body.Decisions {
		ptrs = append(ptrs, &s.Body.Decisions[i].Decision, &s.Body.Decisions[i].Reason)
	}
	for i := range s.Body.Pitfalls {
		ptrs = append(ptrs, &s.Body.Pitfalls[i].Symptom, &s.Body.Pitfalls[i].Cause, &s.Body.Pitfalls[i].Fix)
	}
	for i := range s.Body.Files {
		ptrs = append(ptrs, &s.Body.Files[i])
	}
	for i := range s.Body.OpenItems {
		ptrs = append(ptrs, &s.Body.OpenItems[i])
	}
	for i := range s.Body.Keywords {
		ptrs = append(ptrs, &s.Body.Keywords[i])
	}
	return secrets.RedactAll(ptrs...)
}

func cleanEditedSummary(s *store.SessionSummary) {
	s.Title = cleanSummaryText(s.Title, maxSummaryTitleRunes)
	s.Body.Goal = cleanSummaryText(s.Body.Goal, maxSummaryTextRunes)
	s.Body.Outcome = cleanSummaryText(s.Body.Outcome, maxSummaryTextRunes)

	var decs []store.SessionSummaryDecision
	for _, d := range s.Body.Decisions {
		item := store.SessionSummaryDecision{
			Decision: cleanSummaryText(d.Decision, maxSummaryItemRunes),
			Reason:   cleanSummaryText(d.Reason, maxSummaryItemRunes),
		}
		if item.Decision == "" {
			continue
		}
		decs = append(decs, item)
		if len(decs) >= maxSummaryDecisions {
			break
		}
	}
	s.Body.Decisions = decs

	var pits []store.SessionSummaryPitfall
	for _, p := range s.Body.Pitfalls {
		item := store.SessionSummaryPitfall{
			Symptom: cleanSummaryText(p.Symptom, maxSummaryItemRunes),
			Cause:   cleanSummaryText(p.Cause, maxSummaryItemRunes),
			Fix:     cleanSummaryText(p.Fix, maxSummaryItemRunes),
		}
		if item.Symptom == "" && item.Cause == "" && item.Fix == "" {
			continue
		}
		pits = append(pits, item)
		if len(pits) >= maxSummaryPitfalls {
			break
		}
	}
	s.Body.Pitfalls = pits

	s.Body.Files = cleanUniqueStrings(s.Body.Files, maxSummaryFiles, maxSummaryFileRunes)
	s.Body.OpenItems = cleanUniqueStrings(s.Body.OpenItems, maxSummaryOpenItems, maxSummaryOpenItemRunes)
}

func cleanSummaryText(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return domain.TruncateRunes(s, maxRunes)
}

func cleanUniqueStrings(items []string, maxItems, maxRunes int) []string {
	if len(items) == 0 || maxItems <= 0 {
		return nil
	}
	seen := make(map[string]bool, len(items))
	var out []string
	for _, raw := range items {
		v := cleanSummaryText(raw, maxRunes)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
		if len(out) >= maxItems {
			break
		}
	}
	return out
}

func scanSummaryPoison(s *store.SessionSummary) []poison.Finding {
	texts := []string{s.Title, s.Body.Goal, s.Body.Outcome}
	for _, d := range s.Body.Decisions {
		texts = append(texts, d.Decision, d.Reason)
	}
	for _, p := range s.Body.Pitfalls {
		texts = append(texts, p.Symptom, p.Cause, p.Fix)
	}
	texts = append(texts, s.Body.Files...)
	texts = append(texts, s.Body.OpenItems...)
	texts = append(texts, s.Body.Keywords...)
	return poison.ScanAll(texts...)
}

func enforceEditedTokenBudget(s *store.SessionSummary, maxTokens int) {
	if maxTokens <= 0 {
		return
	}
	over := func() bool { return tokens.Estimate(s.SearchText()) > maxTokens }
	shrink := func(val *string, floor int) {
		for over() {
			rs := []rune(*val)
			if len(rs) <= floor {
				break
			}
			*val = strings.TrimSpace(string(rs[:max(len(rs)-max(len(rs)/5, 1), floor)]))
		}
	}
	b := &s.Body
	lists := []struct {
		share int
		size  func() int
		text  func() store.SessionSummaryBody
		drop  func()
	}{
		{30, func() int { return len(b.Decisions) }, func() store.SessionSummaryBody { return store.SessionSummaryBody{Decisions: b.Decisions} }, func() { b.Decisions = b.Decisions[:len(b.Decisions)-1] }},
		{30, func() int { return len(b.Pitfalls) }, func() store.SessionSummaryBody { return store.SessionSummaryBody{Pitfalls: b.Pitfalls} }, func() { b.Pitfalls = b.Pitfalls[:len(b.Pitfalls)-1] }},
		{15, func() int { return len(b.OpenItems) }, func() store.SessionSummaryBody { return store.SessionSummaryBody{OpenItems: b.OpenItems} }, func() { b.OpenItems = b.OpenItems[:len(b.OpenItems)-1] }},
		{15, func() int { return len(b.Files) }, func() store.SessionSummaryBody { return store.SessionSummaryBody{Files: b.Files} }, func() { b.Files = b.Files[:len(b.Files)-1] }},
		{10, func() int { return len(b.Keywords) }, func() store.SessionSummaryBody { return store.SessionSummaryBody{Keywords: b.Keywords} }, func() { b.Keywords = b.Keywords[:len(b.Keywords)-1] }},
	}
	trimLists := func(floor int) {
		for over() {
			worst, most := -1, 0.0
			for i, l := range lists {
				if l.size() <= floor {
					continue
				}
				part := store.SessionSummary{Body: l.text()}
				if use := float64(tokens.Estimate(part.SearchText())) / float64(l.share); use > most {
					worst, most = i, use
				}
			}
			if worst < 0 {
				return
			}
			lists[worst].drop()
		}
	}
	trimLists(3)
	shrink(&b.Outcome, 400)
	shrink(&b.Goal, 200)
	trimLists(1)
	trimLists(0)
	shrink(&b.Outcome, 0)
	shrink(&b.Goal, 0)
	shrink(&s.Title, 1)
}
