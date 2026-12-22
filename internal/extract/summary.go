package extract

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/poison"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/secrets"
	"github.com/evilgaoshu/quipu/internal/store"
	"github.com/evilgaoshu/quipu/internal/tokens"
)

const (
	// SummaryPromptVersion identifies the session summary prompt.
	SummaryPromptVersion = "v1"

	// MaxSummaryTokens caps the estimated token size of a stored session summary.
	MaxSummaryTokens = 800
	// MaxSummaryFiles caps the number of file paths stored in a session summary.
	MaxSummaryFiles = 20

	maxSummaryDecisions = 12
	maxSummaryPitfalls  = 12
	maxSummaryOpenItems = 12
	maxSummaryKeywords  = 30

	maxSummaryTitleRunes    = 200
	maxSummaryTextRunes     = 400
	maxSummaryItemRunes     = 250
	maxSummaryFileRunes     = 200
	maxSummaryOpenItemRunes = 200
	maxSummaryKeywordRunes  = 80
)

// SessionSummaryDraft is the object returned by the summary prompt.
// Skills are intentionally excluded: they are attached from session_skills on read.
type SessionSummaryDraft struct {
	Title     string                         `json:"title"`
	Goal      string                         `json:"goal"`
	Outcome   string                         `json:"outcome"`
	Status    string                         `json:"status"`
	Decisions []store.SessionSummaryDecision `json:"decisions"`
	Pitfalls  []store.SessionSummaryPitfall  `json:"pitfalls"`
	Files     []string                       `json:"files"`
	OpenItems []string                       `json:"open_items"`
	Keywords  []string                       `json:"keywords"`
}

// ParseSummary parses the reply to the summary prompt.
func ParseSummary(s string) (*SessionSummaryDraft, error) {
	var draft SessionSummaryDraft
	if err := decodeReply(s, &draft); err != nil {
		return nil, err
	}
	if isDraftEmpty(&draft) {
		return nil, &parseError{msg: "empty session summary", body: s}
	}
	return &draft, nil
}

// loadSummary returns the session's current summary and whether automatic
// extraction may update it. note explains a summary that waits for its owner.
// It is the one gate of [capture] summaries: while off, no summary is read,
// requested or stored.
func (x *Extractor) loadSummary(ctx context.Context, sess *store.HarnessSession, targets map[string]*target) (cur *store.SessionSummary, writable bool, note string, err error) {
	if !x.cfg.Summaries || !summaryAllowed(sess, targets) {
		return nil, false, "", nil
	}
	cur, err = x.st.GetSessionSummary(ctx, sess.ID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, true, "", nil
	}
	if err != nil {
		return nil, false, "", err
	}
	if writable = summaryWritable(cur); !writable && cur.EditedAt == nil {
		note = summaryAwaitsOwner
	}
	return cur, writable, note, nil
}

// summaryRequest renders the prompt that merges transcript into cur.
func summaryRequest(sess *store.HarnessSession, cur *store.SessionSummary, transcript string) (system, user string) {
	system, template := SummaryPrompt()
	return system, renderSummaryUser(template, sessionContext(sess), renderCurrentSummary(cur), transcript)
}

// summarize asks the LLM to update the summary with one chunk, the events
// fromSeq..throughSeq. It returns nil and a note when there is nothing to store;
// the previous summary then stays.
func (x *Extractor) summarize(ctx context.Context, llm provider.LLM, run *store.ExtractionRun, sess *store.HarnessSession,
	userID string, cur *store.SessionSummary, fromSeq, throughSeq int64, transcript string) (*store.SessionSummary, string) {
	system, user := summaryRequest(sess, cur, transcript)
	var draft *SessionSummaryDraft
	err := x.call(ctx, llm, run, system, user, `{"title": ..., "goal": ..., ...}`, func(s string) (err error) {
		draft, err = ParseSummary(s)
		return err
	})
	if err != nil {
		x.log.Warn("session summary skipped", "session", sess.ID, "err", err)
		return nil, err.Error()
	}
	return x.acceptSummary(draft, sess, userID, run.Model, cur, fromSeq, throughSeq)
}

// acceptSummary cleans a draft from the server's or a client's LLM. fromSeq is
// where the draft's chunk starts; a summary that continues cur keeps cur's.
func (x *Extractor) acceptSummary(draft *SessionSummaryDraft, sess *store.HarnessSession, userID, model string,
	cur *store.SessionSummary, fromSeq, throughSeq int64) (*store.SessionSummary, string) {
	if dropsContent(draft, cur) {
		return nil, "session summary has no content; kept the previous one"
	}
	sum, redactions, note := sanitizeSessionSummary(draft, sess, userID, model, throughSeq, x.now())
	if sum == nil {
		return nil, note
	}
	sum.FromSeq = fromSeq
	if cur != nil {
		sum.FromSeq = cur.FromSeq
	}
	if len(redactions) > 0 {
		x.log.Warn("session summary redacted secrets", "session", sess.ID, "types", redactions)
	}
	if sum.Poisoned() {
		x.log.Warn("session summary flagged for poisoning", "session", sess.ID, "rules", sum.PoisonFlags)
	}
	return sum, ""
}

// summaryAllowed reports whether sess takes part in summaries: not when its
// project turned extraction off, nor after it moved to another project, whose
// extraction must not see the summary of the first one either.
func summaryAllowed(sess *store.HarnessSession, targets map[string]*target) bool {
	_, moved := sess.Meta[store.MetaProjectChanged]
	return !moved && (targets["project"] != nil || sess.ProjectID == "")
}

const summaryAwaitsOwner = "session summary is flagged and waits for its owner"

// summaryWritable reports whether automatic extraction may replace s: not after
// a human edit, nor while a flagged summary waits for its owner, whose content
// the model has not seen and would drop.
func summaryWritable(s *store.SessionSummary) bool {
	return s == nil || (s.EditedAt == nil && (!s.Poisoned() || s.ConfirmedAt != nil))
}

// dropsContent reports whether a reply with nothing but a title or status would
// replace a summary that has content.
func dropsContent(d *SessionSummaryDraft, cur *store.SessionSummary) bool {
	if cur == nil {
		return false
	}
	bare := *d
	bare.Title = ""
	b := cur.Body
	return isDraftEmpty(&bare) && (b.Goal != "" || b.Outcome != "" ||
		len(b.Decisions)+len(b.Pitfalls)+len(b.Files)+len(b.OpenItems) > 0)
}

func isDraftEmpty(d *SessionSummaryDraft) bool {
	return strings.TrimSpace(d.Title) == "" &&
		strings.TrimSpace(d.Goal) == "" &&
		strings.TrimSpace(d.Outcome) == "" &&
		len(d.Decisions) == 0 &&
		len(d.Pitfalls) == 0 &&
		len(d.Files) == 0 &&
		len(d.OpenItems) == 0 &&
		len(d.Keywords) == 0
}

// renderCurrentSummary formats an existing summary for the next chunk's
// <current_summary> block. Human-edited summaries and unconfirmed poisoned
// summaries are omitted so edits are untouched and flagged text is never
// re-injected into the LLM prompt.
func renderCurrentSummary(s *store.SessionSummary) string {
	if s == nil || !summaryWritable(s) {
		return "(none)"
	}
	payload := SessionSummaryDraft{
		Title:     s.Title,
		Goal:      s.Body.Goal,
		Outcome:   s.Body.Outcome,
		Status:    s.Status,
		Decisions: s.Body.Decisions,
		Pitfalls:  s.Body.Pitfalls,
		Files:     s.Body.Files,
		OpenItems: s.Body.OpenItems,
		Keywords:  s.Body.Keywords,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return "(none)"
	}
	redacted, _ := secrets.Redact(string(b))
	return redacted
}

// sanitizeSessionSummary redacts secrets, normalizes and bounds all fields to
// stay within MaxSummaryTokens, and runs rule-based poisoning detection.
// Poisoned summaries are still returned with PoisonFlags populated and
// ConfirmedAt left nil. Returns a nil summary and non-empty reason if nothing
// usable remains after cleaning.
func sanitizeSessionSummary(draft *SessionSummaryDraft, sess *store.HarnessSession,
	userID, model string, throughSeq int64, now time.Time) (*store.SessionSummary, []string, string) {
	if draft == nil {
		return nil, nil, "missing session summary"
	}

	// Collect pointers to every string field so secrets are redacted BEFORE
	// any truncation or poisoning scan can see them.
	d := *draft
	d.Decisions = append([]store.SessionSummaryDecision(nil), draft.Decisions...)
	d.Pitfalls = append([]store.SessionSummaryPitfall(nil), draft.Pitfalls...)
	d.Files = append([]string(nil), draft.Files...)
	d.OpenItems = append([]string(nil), draft.OpenItems...)
	d.Keywords = append([]string(nil), draft.Keywords...)

	ptrs := []*string{&d.Title, &d.Goal, &d.Outcome}
	for i := range d.Decisions {
		ptrs = append(ptrs, &d.Decisions[i].Decision, &d.Decisions[i].Reason)
	}
	for i := range d.Pitfalls {
		ptrs = append(ptrs, &d.Pitfalls[i].Symptom, &d.Pitfalls[i].Cause, &d.Pitfalls[i].Fix)
	}
	for i := range d.Files {
		ptrs = append(ptrs, &d.Files[i])
	}
	for i := range d.OpenItems {
		ptrs = append(ptrs, &d.OpenItems[i])
	}
	for i := range d.Keywords {
		ptrs = append(ptrs, &d.Keywords[i])
	}
	redactions := secrets.RedactAll(ptrs...)

	status := strings.ToLower(strings.TrimSpace(d.Status))
	if !store.ValidSummaryStatus(status) {
		status = store.SummaryStatusUnknown
	}

	title := cleanField(d.Title, maxSummaryTitleRunes)
	body := store.SessionSummaryBody{
		Goal:    cleanField(d.Goal, maxSummaryTextRunes),
		Outcome: cleanField(d.Outcome, maxSummaryTextRunes),
	}
	for _, dec := range d.Decisions {
		item := store.SessionSummaryDecision{
			Decision: cleanField(dec.Decision, maxSummaryItemRunes),
			Reason:   cleanField(dec.Reason, maxSummaryItemRunes),
		}
		if item.Decision == "" {
			continue
		}
		body.Decisions = append(body.Decisions, item)
		if len(body.Decisions) >= maxSummaryDecisions {
			break
		}
	}
	for _, pit := range d.Pitfalls {
		item := store.SessionSummaryPitfall{
			Symptom: cleanField(pit.Symptom, maxSummaryItemRunes),
			Cause:   cleanField(pit.Cause, maxSummaryItemRunes),
			Fix:     cleanField(pit.Fix, maxSummaryItemRunes),
		}
		if item.Symptom == "" && item.Cause == "" && item.Fix == "" {
			continue
		}
		body.Pitfalls = append(body.Pitfalls, item)
		if len(body.Pitfalls) >= maxSummaryPitfalls {
			break
		}
	}
	body.Files = cleanUniqueList(d.Files, MaxSummaryFiles, maxSummaryFileRunes, false)
	body.OpenItems = cleanUniqueList(d.OpenItems, maxSummaryOpenItems, maxSummaryOpenItemRunes, false)
	body.Keywords = cleanUniqueList(d.Keywords, maxSummaryKeywords, maxSummaryKeywordRunes, true)

	if title == "" {
		if body.Goal != "" {
			title = domain.TruncateRunes(body.Goal, 80)
		} else if body.Outcome != "" {
			title = domain.TruncateRunes(body.Outcome, 80)
		} else {
			return nil, redactions, "empty session summary"
		}
	}

	sum := &store.SessionSummary{
		SessionID:     sess.ID,
		UserID:        userID,
		ProjectID:     sess.ProjectID,
		Title:         title,
		Status:        status,
		Body:          body,
		ThroughSeq:    throughSeq,
		Model:         model,
		PromptVersion: SummaryPromptVersion,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	enforceSummaryTokenBudget(sum, MaxSummaryTokens)

	// Scan the final redacted text stored in the database for prompt-injection
	// or poisoning directives; keep ConfirmedAt nil when flagged (and always on
	// automatic extraction).
	var scanTexts []string
	scanTexts = append(scanTexts, sum.Title, sum.Body.Goal, sum.Body.Outcome)
	for _, dec := range sum.Body.Decisions {
		scanTexts = append(scanTexts, dec.Decision, dec.Reason)
	}
	for _, pit := range sum.Body.Pitfalls {
		scanTexts = append(scanTexts, pit.Symptom, pit.Cause, pit.Fix)
	}
	scanTexts = append(scanTexts, sum.Body.Files...)
	scanTexts = append(scanTexts, sum.Body.OpenItems...)
	scanTexts = append(scanTexts, sum.Body.Keywords...)
	if findings := poison.ScanAll(scanTexts...); len(findings) > 0 {
		sum.PoisonFlags = poison.Rules(findings)
	}
	sum.ConfirmedAt = nil
	return sum, redactions, ""
}

func cleanField(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return domain.TruncateRunes(s, maxRunes)
}

func cleanUniqueList(items []string, maxItems, maxRunes int, foldCase bool) []string {
	if len(items) == 0 || maxItems <= 0 {
		return nil
	}
	seen := make(map[string]bool, len(items))
	var out []string
	for _, raw := range items {
		v := cleanField(raw, maxRunes)
		if v == "" {
			continue
		}
		key := v
		if foldCase {
			key = strings.ToLower(v)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, v)
		if len(out) >= maxItems {
			break
		}
	}
	return out
}

// summaryListFloor is how many entries of each list survive while longer parts
// of an oversized summary can still be shortened.
const summaryListFloor = 3

// enforceSummaryTokenBudget shortens s to at most maxTokens. Entries come off
// the end, where the prompt puts the least important ones, and always from the
// list that exceeds its share the most, so that no kind of content disappears
// because another one is long.
func enforceSummaryTokenBudget(s *store.SessionSummary, maxTokens int) {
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
		share int // relative part of the budget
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
	trimLists(summaryListFloor)
	shrink(&b.Outcome, 400)
	shrink(&b.Goal, 200)
	trimLists(1)
	trimLists(0)
	shrink(&b.Outcome, 0)
	shrink(&b.Goal, 0)
	shrink(&s.Title, 1)
}

func formatSummaryNotes(notes []string) string {
	if len(notes) == 0 {
		return ""
	}
	msg := "session summary skipped: " + strings.Join(notes, "; ")
	msg, _ = secrets.Redact(msg)
	return domain.TruncateRunes(msg, 500)
}
