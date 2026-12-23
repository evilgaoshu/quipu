package extract

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/search"
	"github.com/evilgaoshu/quipu/internal/secrets"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
	"github.com/evilgaoshu/quipu/internal/textseg"
)

// Outcome actions.
const (
	ActCreated         = "created"
	ActPendingReview   = "pending_review"
	ActUpdateProposed  = "update_proposed"
	ActArchiveProposed = "archive_proposed"
	ActDuplicate       = "duplicate"
	ActSkipped         = "skipped"
)

// Keyword-mode similarity thresholds (term Jaccard), used when no
// embedding provider is configured.
const (
	keywordDuplicate = 0.8
	keywordConflict  = 0.5
)

// apply runs one proposal through the policy engine. The LLM only
// proposes; this decides what is stored, where, and whether a person must
// review it first.
func (x *Extractor) apply(ctx context.Context, p *domain.Principal, sess *store.HarnessSession,
	targets map[string]*target, pr Proposal, chunkAt time.Time) Outcome {
	op := strings.ToLower(strings.TrimSpace(pr.Op))
	if op == "" {
		op = "add"
	}
	out := Outcome{Op: op, Reason: strings.TrimSpace(pr.Reason)}
	content := strings.TrimSpace(pr.Content)
	evidence := strings.TrimSpace(pr.Evidence)
	// Third secret gate: the evidence is copied from the transcript by the
	// model and is the likeliest place for a leaked secret.
	out.Redactions = secrets.RedactAll(&content, &evidence)
	evidence = domain.TruncateRunes(evidence, 500)
	out.Content = content

	targetID := ""
	if pr.TargetID != nil {
		targetID = strings.TrimPrefix(strings.TrimSpace(*pr.TargetID), "m:")
	}
	var (
		resolvedDest   string
		resolvedTarget *target
		nearestDone    bool
		nearestMem     *domain.Memory
		nearestScore   float64
		nearestMode    string
	)
	switch op {
	case "update", "archive":
		if targetID == "" {
			if op == "archive" || content == "" {
				return skip(out, "no target_id")
			}
			resolvedDest, resolvedTarget = resolveTarget(targets, pr.Target)
			if resolvedTarget != nil {
				nearestMem, nearestScore, nearestMode = x.nearest(ctx, resolvedTarget.project.ID, content)
				nearestDone = true
				if nearestMem != nil {
					_, conflictAt := x.thresholds(nearestMode)
					if nearestScore >= conflictAt {
						note := fmt.Sprintf("target inferred from nearest m:%s", nearestMem.ID)
						out.Reason = appendNote(out.Reason, note)
						out.Note = note
						return x.propose(ctx, p, sess, targets, out, "update", nearestMem.ID, content)
					}
				}
			}
			op, out.Op = "add", "add" // no close neighbour: fall back to a new memory
			break
		}
		return x.propose(ctx, p, sess, targets, out, op, targetID, content)
	case "add":
	default:
		return skip(out, "unknown op "+op)
	}
	if content == "" {
		return skip(out, "empty content")
	}

	kind := domain.MemoryKind(strings.ToLower(strings.TrimSpace(pr.Kind)))
	if !kind.Valid() {
		kind = domain.KindNote
	}
	mode := domain.MemoryMode(strings.ToLower(strings.TrimSpace(pr.Mode)))
	var notes []string
	suggestedPinned := false
	switch mode {
	case domain.ModeAuto, domain.ModeManual:
	case domain.ModePinned:
		// pinned costs budget in every session; a person decides
		// (extraction-experiment.md §5.5).
		mode = domain.ModeAuto
		suggestedPinned = true
		notes = append(notes, "suggested pinned")
	default:
		mode = domain.ModeAuto
	}
	out.Kind, out.Mode = string(kind), string(mode)

	dest, t := resolvedDest, resolvedTarget
	if dest == "" {
		dest, t = resolveTarget(targets, pr.Target)
	}
	if t == nil {
		return skip(out, "no writable project with extraction enabled for target "+dest)
	}
	out.ProjectID = t.project.ID

	// Exact duplicate.
	contentHash := domain.ContentHash(content)
	if ms, err := x.st.FindMemoryByHash(ctx, t.project.ID, contentHash); err == nil {
		for _, m := range ms {
			if m.Status == domain.StatusActive || m.Status == domain.StatusPending {
				out.Action, out.MemoryID, out.Note = ActDuplicate, m.ID, "identical memory exists"
				return out
			}
		}
	}
	// Near duplicate or suspected conflict (vector neighbours, or keyword
	// overlap without embeddings).
	forceReview := false
	// Relations proposed with the memory: the memories the LLM says it
	// conflicts with are superseded once a person approves it; a memory
	// that is only similar is linked as related.
	var supersedes, related []string
	if !nearestDone {
		nearestMem, nearestScore, nearestMode = x.nearest(ctx, t.project.ID, content)
	}
	if nb, score, smode := nearestMem, nearestScore, nearestMode; nb != nil {
		dupAt, conflictAt := x.thresholds(smode)
		switch {
		case score >= dupAt:
			if contentHash != nb.ContentHash && hasMaterialChange(nb.Content, content) {
				out.Op = "update"
				note := fmt.Sprintf("material change vs m:%s (similarity %.2f)", nb.ID, score)
				out.Reason = appendNote(out.Reason, note)
				out.Note = note
				return x.propose(ctx, p, sess, targets, out, "update", nb.ID, content)
			}
			out.Action, out.MemoryID = ActDuplicate, nb.ID
			out.Note = fmt.Sprintf("near-duplicate of m:%s (similarity %.2f)", nb.ID, score)
			return out
		case score >= conflictAt && !contains(pr.ConflictsWith, nb.ID):
			forceReview = true
			notes = append(notes, fmt.Sprintf("possible conflict with m:%s (similarity %.2f)", nb.ID, score))
			related = append(related, nb.ID)
		}
	}
	if len(pr.ConflictsWith) > 0 {
		forceReview = true
		notes = append(notes, "conflicts with "+prefixed(pr.ConflictsWith))
		for _, raw := range pr.ConflictsWith {
			id := strings.TrimPrefix(strings.TrimSpace(raw), "m:")
			if m, err := x.memories.Get(ctx, p, id); err == nil && m.ProjectID == t.project.ID &&
				m.Status == domain.StatusActive && len(supersedes) < service.MaxRelationsPerWrite/2 {
				supersedes = append(supersedes, m.ID)
			}
		}
	}

	scope := domain.Scope{}
	if dest == "project" && sess.Repo != "" {
		// Repository knowledge stays with its repository even when it
		// lands in a global project.
		scope.Repos = []string{sess.Repo}
	}
	reason := out.Reason
	if len(notes) > 0 {
		reason = strings.TrimSpace(reason + " [" + strings.Join(notes, "; ") + "]")
	}
	var excerptExp *time.Time
	if evidence != "" {
		switch {
		case x.cfg.Retain == config.RetainNone:
			// Raw fragments are dropped right after extraction; keep only the
			// session reference, never an un-expired verbatim copy.
			evidence = ""
			now := x.now()
			excerptExp = &now
		case x.cfg.RetainDays > 0:
			base := chunkAt
			if base.IsZero() {
				base = x.now()
			}
			exp := base.AddDate(0, 0, x.cfg.RetainDays)
			excerptExp = &exp
		}
	}
	in := service.CreateMemoryInput{
		ProjectID: t.project.ID, Content: content, Kind: kind, Mode: mode, Scope: scope,
		Source: domain.Source{
			SessionID: sess.ID, Harness: sess.Harness, Repo: sess.Repo, Branch: sess.Branch,
			Commit: sess.Commit, Cwd: sess.Cwd, Excerpt: evidence, ExcerptExpiresAt: excerptExp,
		},
		AutoCaptured: true, ForceReview: forceReview, Reason: domain.TruncateRunes("auto-extracted: "+reason, 1000),
		Supersedes: supersedes, Related: related,
		ConflictsWith: pr.ConflictsWith, SuggestedPinned: suggestedPinned,
	}
	res, err := x.memories.Create(ctx, p, in)
	if err != nil && len(supersedes)+len(related) > 0 {
		// e.g. no update permission on the conflicting memory: keep the
		// memory (still reviewed), drop the proposed relations.
		in.Supersedes, in.Related = nil, nil
		res, err = x.memories.Create(ctx, p, in)
	}
	if err != nil {
		return skip(out, errText(err))
	}
	out.MemoryID = res.Memory.ID
	if len(res.PoisonFlags) > 0 {
		out.PoisonFlags = res.PoisonFlags
		notes = append(notes, "suspected poisoning ("+strings.Join(res.PoisonFlags, ", ")+")")
	}
	out.Note = strings.Join(notes, "; ")
	if res.Queued() {
		out.Action, out.ReviewID = ActPendingReview, res.Review.ID
	} else {
		out.Action = ActCreated
	}
	return out
}

// propose queues an update or archive of an existing memory for review.
func (x *Extractor) propose(ctx context.Context, p *domain.Principal, sess *store.HarnessSession,
	targets map[string]*target, out Outcome, op, id, content string) Outcome {
	m, err := x.memories.Get(ctx, p, id)
	if err != nil {
		return skip(out, "target "+id+": "+errText(err))
	}
	inTarget := false
	for _, t := range targets {
		if t.project.ID == m.ProjectID {
			inTarget = true
		}
	}
	if !inTarget {
		return skip(out, "target "+id+" is not in a project this session extracts into")
	}
	out.ProjectID, out.MemoryID, out.Kind, out.Mode = m.ProjectID, m.ID, string(m.Kind), string(m.Mode)
	if op == "update" && (content == "" || domain.ContentHash(content) == m.ContentHash) {
		return skip(out, "update does not change the content")
	}
	res, err := x.memories.Propose(ctx, p, m.ID, service.ProposeInput{
		Op: op, Content: content, SessionID: sess.ID,
		Reason: domain.TruncateRunes("auto-extracted: "+out.Reason, 1000),
	})
	if err != nil {
		return skip(out, errText(err))
	}
	out.ReviewID = res.Review.ID
	if len(res.PoisonFlags) > 0 {
		out.PoisonFlags = res.PoisonFlags
		pnote := "suspected poisoning (" + strings.Join(res.PoisonFlags, ", ") + ")"
		if out.Note != "" {
			out.Note += "; " + pnote
		} else {
			out.Note = pnote
		}
	}
	if op == "archive" {
		out.Action = ActArchiveProposed
	} else {
		out.Action = ActUpdateProposed
	}
	return out
}

func (x *Extractor) thresholds(smode string) (dupAt, conflictAt float64) {
	if smode == search.ModeKeyword {
		return keywordDuplicate, keywordConflict
	}
	return x.cfg.DedupeThreshold, x.cfg.ConflictThreshold
}

func resolveTarget(targets map[string]*target, raw string) (string, *target) {
	dest := "project"
	if strings.EqualFold(strings.TrimSpace(raw), "personal") {
		dest = "personal"
	}
	t := targets[dest]
	if t == nil {
		if dest == "personal" {
			t = targets["project"]
		} else {
			t = targets["personal"]
		}
	}
	return dest, t
}

func appendNote(reason, note string) string {
	if note == "" {
		return reason
	}
	return strings.TrimSpace(reason + " [" + note + "]")
}

// nearest returns the most similar active memory in the project, its
// similarity (cosine in hybrid mode, term Jaccard in keyword mode) and the
// mode used.
func (x *Extractor) nearest(ctx context.Context, projectID, content string) (*domain.Memory, float64, string) {
	if x.search == nil {
		return nil, 0, ""
	}
	sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := x.search.Search(sctx, domain.SystemPrincipal(), search.Request{
		Query: domain.TruncateRunes(content, search.MaxQueryLength), ProjectIDs: []string{projectID}, Limit: 5, NoTouch: true,
	})
	if err != nil || len(res.Items) == 0 {
		return nil, 0, ""
	}
	if res.Mode == search.ModeHybrid {
		var best *domain.Memory
		var score float64
		for _, it := range res.Items {
			if s := float64(it.Signals.VectorScore); it.Signals.VectorRank > 0 && s > score {
				best, score = it.Memory, s
			}
		}
		return best, score, search.ModeHybrid
	}
	terms := termSet(content)
	var best *domain.Memory
	var score float64
	for _, it := range res.Items {
		if s := jaccard(terms, termSet(it.Memory.Content)); s > score {
			best, score = it.Memory, s
		}
	}
	return best, score, search.ModeKeyword
}

func termSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, t := range textseg.Terms(strings.ToLower(s)) {
		out[t] = true
	}
	return out
}

func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for t := range a {
		if b[t] {
			inter++
		}
	}
	return float64(inter) / float64(len(a)+len(b)-inter)
}

func skip(o Outcome, note string) Outcome {
	o.Action, o.Note = ActSkipped, note
	return o
}

func errText(err error) string {
	var de *domain.Error
	if errors.As(err, &de) {
		return de.Msg
	}
	return err.Error()
}

func contains(list []string, id string) bool {
	for _, s := range list {
		if strings.TrimPrefix(strings.TrimSpace(s), "m:") == id {
			return true
		}
	}
	return false
}

func prefixed(ids []string) string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = "m:" + strings.TrimPrefix(strings.TrimSpace(id), "m:")
	}
	return strings.Join(out, ", ")
}
