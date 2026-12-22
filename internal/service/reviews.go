package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/secrets"
	"github.com/evilgaoshu/quipu/internal/store"
)

// ReviewService lists and decides review items: agent changes to
// human-confirmed memories, and memories written under a review policy
// (agent_write_review, auto_capture_review). Only users who can manage the
// project (personal owner, team owner/admin) review; agents never do.
type ReviewService struct {
	base
	mem *MemoryService
}

// ReviewView is a review item as shown to reviewers.
type ReviewView struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	MemoryID  string `json:"memory_id,omitempty"`
	// Action is add | update | archive | delete | restore.
	Action string `json:"action"`
	// Proposed holds the proposed field values (content, kind, mode, scope,
	// status, version). For action=add it is the pending memory's content.
	Proposed    json.RawMessage `json:"proposed"`
	BaseVersion int             `json:"base_version,omitempty"`
	// Current is the memory as it is now (nil if it no longer exists).
	Current *domain.Memory `json:"current,omitempty"`
	// Stale: the memory changed after the proposal was made.
	Stale        bool                `json:"stale"`
	ProposedBy   domain.Actor        `json:"proposed_by"`
	ProposerName string              `json:"proposer_name,omitempty"`
	SessionID    string              `json:"session_id,omitempty"`
	Reason       string              `json:"reason"`
	Status       domain.ReviewStatus `json:"status"`
	DecidedBy    string              `json:"decided_by,omitempty"`
	// DecidedByName is the reviewer's username.
	DecidedByName string     `json:"decided_by_name,omitempty"`
	DecidedAt     *time.Time `json:"decided_at,omitempty"`
	DecisionNote  string     `json:"decision_note,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	// Supersede records how an approved add review that proposed
	// supersedes relations was decided: true when they were recorded as
	// supersedes, false when approved with "supersede": false (recorded as
	// related). Absent for other reviews and for approvals made before
	// the field existed.
	Supersede *bool `json:"supersede,omitempty"`
}

// ListReviewsInput filters List.
type ListReviewsInput struct {
	// Status: pending (default), approved, rejected, superseded or "all".
	Status    string
	ProjectID string
	MemoryID  string
	SessionID string
	Limit     int
	Cursor    string
}

// ReviewPage is one page of reviews.
type ReviewPage struct {
	Items      []*ReviewView `json:"items"`
	NextCursor string        `json:"next_cursor,omitempty"`
}

// reviewableProjects returns the ids of projects the user may review.
func (s *ReviewService) reviewableProjects(ctx context.Context, p *domain.Principal) (map[string]bool, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	all, err := s.az.Accessible(ctx, p, domain.PermNone)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, pa := range all {
		if pa.CanManage {
			out[pa.Project.ID] = true
		}
	}
	return out, nil
}

// List returns review items in the projects the user can manage, newest first.
func (s *ReviewService) List(ctx context.Context, p *domain.Principal, in ListReviewsInput) (*ReviewPage, error) {
	allowed, err := s.reviewableProjects(ctx, p)
	if err != nil {
		return nil, err
	}
	f := store.ReviewFilter{MemoryID: in.MemoryID, SessionID: in.SessionID, Limit: clampPage(in.Limit) + 1}
	switch st := strings.TrimSpace(in.Status); st {
	case "", string(domain.ReviewPending):
		f.Statuses = []domain.ReviewStatus{domain.ReviewPending}
	case "all":
	case string(domain.ReviewApproved), string(domain.ReviewRejected), string(domain.ReviewSuperseded):
		f.Statuses = []domain.ReviewStatus{domain.ReviewStatus(st)}
	default:
		return nil, domain.Invalidf("status %q: want pending|approved|rejected|superseded|all", st)
	}
	if in.ProjectID != "" {
		if !allowed[in.ProjectID] {
			return nil, domain.NotFoundf("project not found")
		}
		f.ProjectIDs = []string{in.ProjectID}
	} else {
		for id := range allowed {
			f.ProjectIDs = append(f.ProjectIDs, id)
		}
	}
	if in.Cursor != "" {
		t, id, err := decodeCursor(in.Cursor)
		if err != nil {
			return nil, err
		}
		f.BeforeCreated, f.BeforeID = t, id
	}
	rows, err := s.st.ListReviews(ctx, f)
	if err != nil {
		return nil, err
	}
	page := &ReviewPage{Items: []*ReviewView{}}
	limit := clampPage(in.Limit)
	if len(rows) > limit {
		last := rows[limit-1]
		page.NextCursor = encodeCursor(last.CreatedAt, last.ID)
		rows = rows[:limit]
	}
	names := map[string]string{}
	currents := make([]*domain.Memory, 0, len(rows))
	for _, r := range rows {
		v, err := s.view(ctx, s.st.Q, r, names)
		if err != nil {
			return nil, err
		}
		if v.Current != nil {
			currents = append(currents, v.Current)
		}
		page.Items = append(page.Items, v)
	}
	if err := s.mem.DecorateProvenance(ctx, p, currents...); err != nil {
		return nil, err
	}
	return page, nil
}

// ReviewCount is the number of pending reviews the user can decide.
type ReviewCount struct {
	Pending   int            `json:"pending"`
	ByProject map[string]int `json:"by_project"`
}

// Count returns the number of pending reviews in the projects the user can
// manage (optionally one project).
func (s *ReviewService) Count(ctx context.Context, p *domain.Principal, projectID string) (*ReviewCount, error) {
	allowed, err := s.reviewableProjects(ctx, p)
	if err != nil {
		return nil, err
	}
	var ids []string
	if projectID != "" {
		if !allowed[projectID] {
			return nil, domain.NotFoundf("project not found")
		}
		ids = []string{projectID}
	} else {
		for id := range allowed {
			ids = append(ids, id)
		}
	}
	by, err := s.st.CountPendingReviews(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := &ReviewCount{ByProject: by}
	for _, n := range by {
		out.Pending += n
	}
	return out, nil
}

// Get returns one review item.
func (s *ReviewService) Get(ctx context.Context, p *domain.Principal, id string) (*ReviewView, error) {
	allowed, err := s.reviewableProjects(ctx, p)
	if err != nil {
		return nil, err
	}
	r, err := s.st.GetReview(ctx, id)
	if err != nil {
		return nil, err
	}
	if !allowed[r.ProjectID] {
		return nil, domain.NotFoundf("review not found")
	}
	v, err := s.view(ctx, s.st.Q, r, map[string]string{})
	if err != nil {
		return nil, err
	}
	if err := s.mem.DecorateProvenance(ctx, p, v.Current); err != nil {
		return nil, err
	}
	return v, nil
}

func (s *ReviewService) view(ctx context.Context, q *store.Q, r *domain.Review, names map[string]string) (*ReviewView, error) {
	v := &ReviewView{
		ID: r.ID, ProjectID: r.ProjectID, MemoryID: r.MemoryID, Action: r.Op, Proposed: r.Proposed,
		BaseVersion: r.BaseVersion, ProposedBy: r.Proposer, SessionID: r.SessionID, Reason: r.Reason,
		Status: r.Status, DecidedBy: r.DecidedBy, DecidedAt: r.DecidedAt, DecisionNote: r.DecisionNote,
		CreatedAt: r.CreatedAt, Supersede: r.Supersede,
	}
	if r.MemoryID != "" {
		m, err := q.GetMemory(ctx, r.MemoryID)
		if err == nil {
			v.Current = m
			v.Stale = r.BaseVersion > 0 && m.Version != r.BaseVersion && r.Status == domain.ReviewPending
		}
	}
	if r.Op == "add" && v.Current != nil {
		// The pending memory holds the proposed content; relations it
		// proposes (supersedes, related) are kept in the review.
		fields := map[string]any{}
		if len(r.Proposed) > 0 {
			_ = json.Unmarshal(r.Proposed, &fields)
		}
		for k, val := range map[string]any{"content": v.Current.Content, "kind": v.Current.Kind,
			"mode": v.Current.Mode, "scope": v.Current.Scope} {
			if _, ok := fields[k]; !ok {
				fields[k] = val
			}
		}
		b, err := json.Marshal(fields)
		if err != nil {
			return nil, err
		}
		v.Proposed = b
	}
	if len(v.Proposed) == 0 {
		v.Proposed = json.RawMessage("{}")
	}
	lookup := func(a domain.Actor) string {
		if a.ID == "" || a.Type == domain.ActorSystem {
			return ""
		}
		key := string(a.Type) + ":" + a.ID
		name, ok := names[key]
		if !ok {
			switch a.Type {
			case domain.ActorAgent:
				if ag, err := q.GetAgent(ctx, a.ID); err == nil {
					name = ag.Name
				}
			case domain.ActorUser:
				if u, err := q.GetUser(ctx, a.ID); err == nil {
					name = u.Username
				}
			}
			names[key] = name
		}
		return name
	}
	v.ProposerName = lookup(r.Proposer)
	if r.DecidedBy != "" {
		v.DecidedByName = lookup(domain.Actor{Type: domain.ActorUser, ID: r.DecidedBy})
	}
	return v, nil
}

// ApproveInput is the body of an approval.
type ApproveInput struct {
	Note string `json:"note,omitempty"`
	// EditedContent replaces the proposed content (add and update only).
	EditedContent *string `json:"edited_content,omitempty"`
	// Supersede applies to add reviews that propose supersedes relations
	// (memory_add with supersedes, or a conflict found by extraction): by
	// default (nil or true) they are recorded when the memory is approved;
	// false records them as related instead, so the old memories stay in
	// use.
	Supersede *bool `json:"supersede,omitempty"`
}

// Decision is the outcome of approving or rejecting a review.
type Decision struct {
	Review *ReviewView    `json:"review"`
	Memory *domain.Memory `json:"memory,omitempty"`
}

// proposal is the decoded "proposed" JSON of a review.
type proposal struct {
	Content   *string            `json:"content"`
	Kind      *domain.MemoryKind `json:"kind"`
	Mode      *domain.MemoryMode `json:"mode"`
	Scope     *domain.Scope      `json:"scope"`
	ExpiresAt *time.Time         `json:"expires_at"`
	Version   int                `json:"version"`
	// Relations proposed with a new memory (add reviews).
	Supersedes []string `json:"supersedes"`
	Related    []string `json:"related"`
}

// Approve applies a pending review. The change is recorded as made by the
// approving user, and the memory becomes trust=human.
func (s *ReviewService) Approve(ctx context.Context, p *domain.Principal, id string, in ApproveInput) (*Decision, error) {
	var edited *string
	if in.EditedContent != nil {
		raw := *in.EditedContent
		secrets.RedactAll(&raw)
		c, err := domain.NormalizeContent(raw)
		if err != nil {
			return nil, err
		}
		edited = &c
	}
	var relate func() error
	return s.decide(ctx, p, id, func(q *store.Q, r *domain.Review, m *domain.Memory) (domain.VersionOp, error) {
		var pr proposal
		if len(r.Proposed) > 0 {
			if err := json.Unmarshal(r.Proposed, &pr); err != nil {
				return "", domain.Invalidf("review %s has an unreadable proposal", r.ID)
			}
		}
		if edited != nil && r.Op != "add" && r.Op != "update" {
			return "", domain.Invalidf("edited_content only applies to add and update reviews")
		}
		var op domain.VersionOp
		switch r.Op {
		case "add":
			// The add stays decidable if the memory was archived (or
			// otherwise activated) meanwhile: approval is the newer,
			// explicit decision. A deleted one must be restored first.
			if m.Status == domain.StatusDeleted {
				return "", domain.Conflictf("memory is no longer pending (status %s)", m.Status)
			}
			m.Status, op = domain.StatusActive, domain.OpApprove
			w := writeRelations{supersedes: pr.Supersedes, related: pr.Related}
			if in.Supersede != nil && !*in.Supersede {
				w = writeRelations{related: append(append([]string{}, pr.Related...), pr.Supersedes...)}
			}
			if len(pr.Supersedes) > 0 {
				// Recorded with the decision (decide passes it on).
				sup := in.Supersede == nil || *in.Supersede
				r.Supersede = &sup
			}
			relate = func() error {
				return s.mem.insertWriteRelations(ctx, q, p, m, w, "approved in review "+r.ID)
			}
		case "update":
			if m.Status == domain.StatusDeleted {
				return "", domain.Conflictf("memory is deleted; restore it first")
			}
			if pr.Content != nil {
				m.Content = *pr.Content
			}
			if pr.Kind != nil && pr.Kind.Valid() {
				m.Kind = *pr.Kind
			}
			if pr.Mode != nil && pr.Mode.Valid() {
				m.Mode = *pr.Mode
			}
			if pr.Scope != nil {
				m.Scope = pr.Scope.Normalize()
			}
			if pr.ExpiresAt != nil {
				m.ExpiresAt = pr.ExpiresAt
			}
			op = domain.OpUpdate
		case "archive":
			if m.Status == domain.StatusDeleted {
				return "", domain.Conflictf("memory is deleted")
			}
			m.Status, op = domain.StatusArchived, domain.OpArchive
		case "delete":
			now := domain.Now()
			m.Status, m.DeletedAt, op = domain.StatusDeleted, &now, domain.OpDelete
		case "unarchive":
			if m.Status != domain.StatusArchived {
				return "", domain.Conflictf("memory is not archived (status %s)", m.Status)
			}
			m.Status, op = domain.StatusActive, domain.OpRestore
		case "restore":
			v, err := q.GetVersion(ctx, m.ID, pr.Version)
			if err != nil {
				return "", err
			}
			snap := v.Snapshot
			m.Content, m.Kind, m.Mode, m.Scope, m.ExpiresAt = snap.Content, snap.Kind, snap.Mode, snap.Scope, snap.ExpiresAt
			m.Status = snap.Status
			if m.Status == domain.StatusDeleted || m.Status == domain.StatusPending {
				m.Status = domain.StatusActive
			}
			m.DeletedAt = nil
			op = domain.OpRestore
		default:
			return "", domain.Invalidf("unsupported review action %q", r.Op)
		}
		if edited != nil {
			m.Content = *edited
		}
		m.ContentHash = domain.ContentHash(m.Content)
		m.Redactions = secrets.Markers(m.Content, m.Source.Excerpt)
		m.Trust = domain.TrustHuman
		return op, nil
	}, domain.ReviewApproved, in.Note, &relate)
}

// Reject declines a pending review. A rejected "add" leaves the proposed
// memory soft-deleted (status deleted, restorable by a person), whatever
// state it has been moved to since it was proposed.
func (s *ReviewService) Reject(ctx context.Context, p *domain.Principal, id, note string) (*Decision, error) {
	return s.decide(ctx, p, id, func(q *store.Q, r *domain.Review, m *domain.Memory) (domain.VersionOp, error) {
		if r.Op == "add" {
			// Recorded as a version even if already deleted, so that the
			// history shows the rejection.
			if m.Status != domain.StatusDeleted {
				now := domain.Now()
				m.Status, m.DeletedAt = domain.StatusDeleted, &now
			}
			return domain.OpReject, nil
		}
		return "", nil // nothing to change
	}, domain.ReviewRejected, note, nil)
}

// decide runs a decision in one transaction. apply mutates the memory and
// returns the version op to record ("" = memory unchanged).
func (s *ReviewService) decide(ctx context.Context, p *domain.Principal, id string,
	apply func(q *store.Q, r *domain.Review, m *domain.Memory) (domain.VersionOp, error),
	status domain.ReviewStatus, note string, after *func() error) (*Decision, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	note = strings.TrimSpace(note)
	out := &Decision{}
	err := s.st.InTx(ctx, func(q *store.Q) error {
		r, err := q.GetReview(ctx, id)
		if err != nil {
			return err
		}
		proj, err := q.GetProject(ctx, r.ProjectID)
		if err != nil {
			return err
		}
		if err := s.az.RequireManage(ctx, p, proj); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return domain.NotFoundf("review not found")
			}
			return err
		}
		if r.Status != domain.ReviewPending {
			return domain.Conflictf("review is already %s", r.Status)
		}
		if r.MemoryID == "" {
			return domain.Invalidf("review %s has no memory", r.ID)
		}
		m, err := q.GetMemory(ctx, r.MemoryID)
		if err != nil {
			return err
		}
		prev := *m
		op, err := apply(q, r, m)
		if err != nil {
			return err
		}
		now := domain.Now()
		if op != "" {
			m.Version = prev.Version + 1
			m.UpdatedAt = now
			if err := q.UpdateMemoryRow(ctx, m, prev.Version); err != nil {
				return err
			}
			reason := "review " + r.ID + " " + string(status)
			if r.Reason != "" {
				reason += ": " + r.Reason
			}
			if note != "" {
				reason += " (note: " + note + ")"
			}
			if err := s.mem.insertVersion(ctx, q, m, op, p, reason); err != nil {
				return err
			}
			if err := s.mem.runHooks(ctx, q, MemoryEvent{Op: op, Memory: m, Previous: &prev, Actor: p.Actor()}); err != nil {
				return err
			}
			// Follow-ups that need the applied change (relations proposed
			// with a new memory).
			if after != nil && *after != nil {
				if err := (*after)(); err != nil {
					return err
				}
			}
		}
		decider := p.UserID
		if p.Type == domain.ActorSystem {
			decider = ""
		}
		if err := q.DecideReview(ctx, r.ID, status, decider, note, r.Supersede, now); err != nil {
			return err
		}
		if op == domain.OpReject || op == domain.OpDelete {
			if err := q.SupersedeReviews(ctx, m.ID, r.ID, now); err != nil {
				return err
			}
		}
		meta := map[string]any{"memory_id": m.ID, "action": r.Op, "proposer": r.Proposer}
		if op != "" {
			for k, v := range memoryDiff(&prev, m) {
				meta[k] = v
			}
			meta["version"] = m.Version
		}
		if note != "" {
			meta["note"] = auditReason(note)
		}
		if err := s.audit(ctx, q, p, "review."+string(status), "review", r.ID, r.ProjectID, meta); err != nil {
			return err
		}
		r.Status, r.DecidedBy, r.DecidedAt, r.DecisionNote = status, decider, &now, note
		v, err := s.view(ctx, q, r, map[string]string{})
		if err != nil {
			return err
		}
		out.Review, out.Memory = v, m
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out.Review != nil {
		if err := s.mem.DecorateProvenance(ctx, p, out.Memory, out.Review.Current); err != nil {
			return nil, err
		}
	} else {
		if err := s.mem.DecorateProvenance(ctx, p, out.Memory); err != nil {
			return nil, err
		}
	}
	return out, nil
}
