package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/poison"
	"github.com/evilgaoshu/quipu/internal/secrets"
	"github.com/evilgaoshu/quipu/internal/store"
)

// MemoryService implements memory CRUD with versioning, soft delete, restore,
// and the trust rules of design §3.3.
type MemoryService struct {
	base
	mu    sync.RWMutex
	hooks []MemoryHook
	// names resolves actor display names (UserService.ActorNames).
	names      func(ctx context.Context, actors []domain.Actor) (map[domain.Actor]string, error)
	retain     string
	retainDays int
	now        func() time.Time
}

// MemoryEvent describes a committed-in-transaction change to a memory.
type MemoryEvent struct {
	Op       domain.VersionOp // create, update, archive, delete, restore; "purge" for hard delete
	Memory   *domain.Memory   // state after the change (before, for purge)
	Previous *domain.Memory   // state before the change (nil for create)
	Actor    domain.Actor
}

// OpPurge is the MemoryEvent op for hard deletes (not a version op).
const OpPurge domain.VersionOp = "purge"

// MemoryHook runs inside the transaction that changes a memory. Returning an
// error aborts the change. This is the outbox extension point: the retrieval
// milestone registers a hook that enqueues an index job with q.
type MemoryHook func(ctx context.Context, q *store.Q, ev MemoryEvent) error

// AddHook registers a hook. Call during application wiring, before serving.
func (s *MemoryService) AddHook(h MemoryHook) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hooks = append(s.hooks, h)
}

func (s *MemoryService) runHooks(ctx context.Context, q *store.Q, ev MemoryEvent) error {
	s.mu.RLock()
	hooks := s.hooks
	s.mu.RUnlock()
	for _, h := range hooks {
		if err := h(ctx, q, ev); err != nil {
			return err
		}
	}
	return nil
}

// CreateMemoryInput describes a new memory.
type CreateMemoryInput struct {
	ProjectID string            `json:"project_id"`
	Content   string            `json:"content"`
	Kind      domain.MemoryKind `json:"kind"`
	Mode      domain.MemoryMode `json:"mode,omitempty"` // default auto
	Scope     domain.Scope      `json:"scope"`
	// Source is provenance supplied by the caller. For agent principals
	// Source.AgentID is always overwritten with the calling agent.
	Source    domain.Source `json:"source"`
	ExpiresAt *time.Time    `json:"expires_at,omitempty"`
	// AutoCaptured marks memories produced by automatic extraction; they go
	// to review when the project's auto_capture_review policy is on.
	AutoCaptured bool `json:"-"`
	// ForceReview queues the new memory for review regardless of policy
	// (extraction uses it for suspected conflicts with existing memories).
	ForceReview bool   `json:"-"`
	Reason      string `json:"reason,omitempty"`
	// Supersedes lists memories the new one replaces (relation supersedes;
	// needs update on their projects). An agent superseding a
	// human-confirmed memory always goes to review. When the new memory
	// waits for review the relations are proposed and recorded on approval.
	Supersedes []string `json:"supersedes,omitempty"`
	// Related lists memories to link with a related relation (same
	// recording rules; read permission suffices).
	Related []string `json:"-"`
	// ConflictsWith and SuggestedPinned are extraction's findings, recorded
	// as signals on the add review. REST and MCP callers cannot set them.
	ConflictsWith   []string `json:"-"`
	SuggestedPinned bool     `json:"-"`
}

// MaxBatchIDs bounds ListMemoriesInput.IDs (GET /v1/memories?ids=).
const MaxBatchIDs = 200

// MaxRelationsPerWrite bounds Supersedes/Related of one write.
const MaxRelationsPerWrite = 10

// MutationResult is the outcome of a change. When Review is non-nil the
// change was not applied but queued for human review, and Memory is the
// unchanged current state.
type MutationResult struct {
	Memory *domain.Memory `json:"memory"`
	Review *domain.Review `json:"review,omitempty"`
	// Redacted lists the secret types removed from the written text
	// (internal/secrets); the memory was stored with "[REDACTED:<type>]"
	// markers instead of the values.
	Redacted []string `json:"redacted,omitempty"`
	// PoisonFlags lists the poisoning detector rules triggered by the write
	// (internal/poison). Under poison_defense=review the write was routed to
	// the review queue; under warn it was only flagged and audited.
	PoisonFlags []string `json:"poison_flags,omitempty"`
}

// Queued reports whether the change went to the review queue.
func (r *MutationResult) Queued() bool { return r.Review != nil }

// Create stores a new memory (version 1). Requires write.
func (s *MemoryService) Create(ctx context.Context, p *domain.Principal, in CreateMemoryInput) (*MutationResult, error) {
	if err := requirePrincipal(p); err != nil {
		return nil, err
	}
	// Secrets never reach the store: redact before normalising (design §10.2).
	excerpt := in.Source.Excerpt
	redacted := secrets.RedactAll(&in.Content, &excerpt)
	content, err := domain.NormalizeContent(in.Content)
	if err != nil {
		return nil, err
	}
	if !in.Kind.Valid() {
		return nil, domain.InvalidFieldf("kind", "kind %q: want fact|preference|decision|procedure|note", in.Kind)
	}
	if in.Mode == "" {
		in.Mode = domain.ModeAuto
	}
	if !in.Mode.Valid() {
		return nil, domain.InvalidFieldf("mode", "mode %q: want pinned|auto|manual", in.Mode)
	}
	proj, err := s.st.GetProject(ctx, in.ProjectID)
	if err != nil {
		return nil, err
	}
	if err := s.az.Require(ctx, p, proj, domain.PermWrite); err != nil {
		return nil, err
	}
	now := domain.Now()
	src := in.Source
	src.Excerpt = domain.TruncateRunes(strings.TrimSpace(excerpt), domain.ExcerptLimit)
	if src.Repo != "" {
		src.Repo = domain.NormalizeGitRemote(src.Repo)
	}
	commit, err := domain.NormalizeCommit(src.Commit)
	if err != nil {
		return nil, err
	}
	src.Commit = commit
	trust := domain.TrustHuman
	if p.IsAgent() {
		src.AgentID = p.AgentID
		if src.Harness == "" {
			if ag, err := s.st.GetAgent(ctx, p.AgentID); err == nil && ag.Harness != "" {
				src.Harness = ag.Harness
			}
		}
		trust = domain.TrustAgent
	} else if p.Type == domain.ActorSystem && in.AutoCaptured {
		trust = domain.TrustAgent
	}
	if src.SessionID != "" && src.Excerpt != "" && src.ExcerptExpiresAt == nil {
		retain, retainDays, rnow := s.retentionConfig()
		switch {
		case retain == config.RetainNone:
			src.Excerpt = ""
			t := rnow
			src.ExcerptExpiresAt = &t
		case retainDays > 0:
			exp := rnow.AddDate(0, 0, retainDays)
			src.ExcerptExpiresAt = &exp
		}
	}
	policy := proj.Settings.Policy(proj.Kind)
	status := domain.StatusActive
	scope := in.Scope.Normalize()
	rels, touchesHuman, err := s.checkWriteRelations(ctx, p, in.Supersedes, in.Related)
	if err != nil {
		return nil, err
	}
	var (
		poisonFindings []poison.Finding
		poisonRules    []string
		poisonCats     []string
		poisonReview   bool
	)
	if (p.IsAgent() || in.AutoCaptured) && policy.PoisonDefense != domain.PoisonDefenseOff {
		poisonFindings = scanMemoryTexts(content, src, scope)
		if len(poisonFindings) > 0 {
			poisonRules = poison.Rules(poisonFindings)
			poisonCats = poison.CategoryStrings(poisonFindings)
			poisonReview = policy.PoisonDefense == domain.PoisonDefenseReview
		}
	}
	needsReview := in.ForceReview || (in.AutoCaptured && policy.AutoCaptureReview) || (p.IsAgent() && policy.AgentWriteReview) ||
		(p.IsAgent() && touchesHuman) || poisonReview
	if needsReview {
		status = domain.StatusPending
	}
	reason := in.Reason
	if len(poisonFindings) > 0 && needsReview {
		reason = appendReasonNote(reason, poison.Summary(poisonFindings))
	}
	m := &domain.Memory{
		ID:          domain.NewID(),
		ProjectID:   proj.ID,
		Content:     content,
		ContentHash: domain.ContentHash(content),
		Kind:        in.Kind,
		Mode:        in.Mode,
		Status:      status,
		Trust:       trust,
		Scope:       scope,
		Source:      src,
		CreatedBy:   p.Actor(),
		Version:     1,
		ExpiresAt:   in.ExpiresAt,
		CreatedAt:   now,
		UpdatedAt:   now,
		Redactions:  secrets.Markers(content, src.Excerpt),
	}
	res := &MutationResult{Memory: m, Redacted: redacted, PoisonFlags: poisonRules}
	err = s.st.InTx(ctx, func(q *store.Q) error {
		if err := q.InsertMemory(ctx, m); err != nil {
			return err
		}
		if err := s.insertVersion(ctx, q, m, domain.OpCreate, p, reason); err != nil {
			return err
		}
		meta := map[string]any{"version": m.Version, "content_hash": m.ContentHash, "content_len": len([]rune(m.Content)),
			"kind": m.Kind, "mode": m.Mode, "status": m.Status, "trust": m.Trust}
		if needsReview {
			prop := rels.proposal()
			if prop == nil {
				prop = map[string]any{}
			}
			markSignals(prop)
			if ids := conflictSignal(in.ConflictsWith); ids != nil {
				prop[conflictKey] = ids
			}
			if in.SuggestedPinned {
				prop[suggestedPinnedKey] = true
			}
			if len(poisonRules) > 0 {
				prop["poison_flags"] = poisonRules
				prop["poison_categories"] = poisonCats
			}
			rv, err := s.queueReview(ctx, q, p, m, "add", prop, reason, src.SessionID)
			if err != nil {
				return err
			}
			res.Review = rv
			meta["review_id"] = rv.ID
		} else if err := s.insertWriteRelations(ctx, q, p, m, rels, ""); err != nil {
			return err
		}
		if len(rels.supersedes) > 0 {
			meta["supersedes"] = rels.supersedes
		}
		if in.AutoCaptured {
			meta["auto_captured"] = true
		}
		if len(redacted) > 0 {
			meta["redactions"] = redacted
		}
		if len(poisonRules) > 0 {
			meta["poison_flags"] = poisonRules
			meta["poison_categories"] = poisonCats
			meta["poison_action"] = string(policy.PoisonDefense)
		}
		if src.SessionID != "" {
			meta["session_id"] = src.SessionID
		}
		if r := auditReason(reason); r != "" {
			meta["reason"] = r
		}
		if err := s.audit(ctx, q, p, "memory.create", "memory", m.ID, m.ProjectID, meta); err != nil {
			return err
		}
		return s.runHooks(ctx, q, MemoryEvent{Op: domain.OpCreate, Memory: m, Actor: p.Actor()})
	})
	if err != nil {
		return nil, err
	}
	if err := s.DecorateProvenance(ctx, p, res.Memory); err != nil {
		return nil, err
	}
	return res, nil
}

// Get returns a memory. Requires read on its project. Agents never see
// deleted memories.
func (s *MemoryService) Get(ctx context.Context, p *domain.Principal, id string) (*domain.Memory, error) {
	if err := requirePrincipal(p); err != nil {
		return nil, err
	}
	m, err := s.st.GetMemory(ctx, id)
	if err != nil {
		return nil, err
	}
	if p.IsAgent() && m.Status == domain.StatusDeleted {
		return nil, domain.NotFoundf("memory not found")
	}
	if err := s.requireOnMemory(ctx, p, m, domain.PermRead); err != nil {
		return nil, err
	}
	if err := s.DecorateProvenance(ctx, p, m); err != nil {
		return nil, err
	}
	return m, nil
}

// requireOnMemory checks perm on the memory's project, reporting invisible
// memories as not found.
func (s *MemoryService) requireOnMemory(ctx context.Context, p *domain.Principal, m *domain.Memory, perm domain.Perm) error {
	return s.requireOnMemoryQ(ctx, s.st.Q, p, m, perm)
}

func (s *MemoryService) requireOnMemoryQ(ctx context.Context, q *store.Q, p *domain.Principal, m *domain.Memory, perm domain.Perm) error {
	_, err := s.requireProjectOnMemoryQ(ctx, q, p, m, perm)
	return err
}

func (s *MemoryService) requireProjectOnMemoryQ(ctx context.Context, q *store.Q, p *domain.Principal, m *domain.Memory, perm domain.Perm) (*domain.Project, error) {
	proj, err := q.GetProject(ctx, m.ProjectID)
	if err != nil {
		return nil, err
	}
	if err := s.az.Require(ctx, p, proj, perm); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, domain.NotFoundf("memory not found")
		}
		return nil, err
	}
	return proj, nil
}

// ListMemoriesInput filters List. ProjectIDs empty means every project the
// principal can read.
type ListMemoriesInput struct {
	ProjectIDs []string
	Statuses   []domain.MemoryStatus
	Kinds      []domain.MemoryKind
	Modes      []domain.MemoryMode
	Trust      domain.Trust
	// Query filters by keywords (FTS5, terms AND-ed); order stays by recency.
	Query  string
	Limit  int
	Offset int
	// Cursor continues a ListPage listing (next_cursor of the previous page).
	Cursor string
	// Stale keeps only stale (true) or non-stale (false) memories (decay,
	// domain.Policy.Stale); nil = no filter.
	Stale *bool
	// IDs restricts the listing to these memories (batch lookup).
	IDs []string
}

// List returns memories in projects the principal can read.
func (s *MemoryService) List(ctx context.Context, p *domain.Principal, in ListMemoriesInput) ([]*domain.Memory, error) {
	f, ok, err := s.listFilter(ctx, p, in)
	if err != nil || !ok {
		return []*domain.Memory{}, err
	}
	out, err := s.st.ListMemories(ctx, f)
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []*domain.Memory{}
	}
	if err := s.DecorateProvenance(ctx, p, out...); err != nil {
		return nil, err
	}
	return out, nil
}

// listFilter checks permissions and builds the store filter. ok is false when
// the result is necessarily empty.
func (s *MemoryService) listFilter(ctx context.Context, p *domain.Principal, in ListMemoriesInput) (store.MemoryFilter, bool, error) {
	if err := requirePrincipal(p); err != nil {
		return store.MemoryFilter{}, false, err
	}
	readable, err := s.az.Accessible(ctx, p, domain.PermRead)
	if err != nil {
		return store.MemoryFilter{}, false, err
	}
	allowed := map[string]bool{}
	policies := map[string]domain.Policy{}
	for _, pa := range readable {
		allowed[pa.Project.ID] = true
		policies[pa.Project.ID] = pa.Project.Settings.Policy(pa.Project.Kind)
	}
	var ids []string
	if len(in.ProjectIDs) == 0 {
		for id := range allowed {
			ids = append(ids, id)
		}
	} else {
		for _, id := range in.ProjectIDs {
			if !allowed[id] {
				return store.MemoryFilter{}, false, domain.NotFoundf("project %s not found", id)
			}
			ids = append(ids, id)
		}
	}
	for _, st := range in.Statuses {
		if !st.Valid() {
			return store.MemoryFilter{}, false, domain.Invalidf("status %q: want active|pending|archived|deleted", st)
		}
	}
	for _, k := range in.Kinds {
		if !k.Valid() {
			return store.MemoryFilter{}, false, domain.Invalidf("kind %q: want fact|preference|decision|procedure|note", k)
		}
	}
	for _, m := range in.Modes {
		if !m.Valid() {
			return store.MemoryFilter{}, false, domain.Invalidf("mode %q: want pinned|auto|manual", m)
		}
	}
	if in.Trust != "" && !in.Trust.Valid() {
		return store.MemoryFilter{}, false, domain.Invalidf("trust %q: want human|agent", in.Trust)
	}
	if len(ids) == 0 {
		return store.MemoryFilter{}, false, nil
	}
	statuses := in.Statuses
	if p.IsAgent() {
		var keep []domain.MemoryStatus
		for _, st := range statuses {
			if st != domain.StatusDeleted {
				keep = append(keep, st)
			}
		}
		if len(statuses) > 0 && len(keep) == 0 {
			return store.MemoryFilter{}, false, nil
		}
		statuses = keep
	}
	f := store.MemoryFilter{
		ProjectIDs: ids, Statuses: statuses, Kinds: in.Kinds, Modes: in.Modes,
		Trust: in.Trust, Query: strings.TrimSpace(in.Query), Limit: in.Limit, Offset: in.Offset,
	}
	for _, id := range in.IDs {
		if id = cleanID(id); id != "" {
			f.IDs = append(f.IDs, id)
		}
	}
	if len(in.IDs) > 0 && len(f.IDs) == 0 {
		return store.MemoryFilter{}, false, nil
	}
	if len(f.IDs) > MaxBatchIDs {
		return store.MemoryFilter{}, false, domain.InvalidFieldf("ids", "at most %d ids", MaxBatchIDs)
	}
	if in.Stale != nil {
		now := domain.Now()
		f.Stale, f.StaleCutoffs = in.Stale, map[string]time.Time{}
		for _, id := range ids {
			if cut, ok := policies[id].StaleCutoff(now); ok {
				f.StaleCutoffs[id] = cut
			}
		}
	}
	if in.Cursor != "" {
		t, id, err := decodeCursor(in.Cursor)
		if err != nil {
			return store.MemoryFilter{}, false, err
		}
		f.UpdatedBefore, f.BeforeID, f.Offset = t, id, 0
	}
	return f, true, nil
}

// MemoryPage is one page of a memory listing.
type MemoryPage struct {
	Items      []*domain.Memory `json:"items"`
	NextCursor string           `json:"next_cursor,omitempty"`
}

// ListPage is List with keyset pagination (most recently updated first).
// Pass the returned NextCursor as in.Cursor to get the next page.
func (s *MemoryService) ListPage(ctx context.Context, p *domain.Principal, in ListMemoriesInput) (*MemoryPage, error) {
	page := &MemoryPage{Items: []*domain.Memory{}}
	limit := clampPage(in.Limit)
	in.Limit = limit + 1
	f, ok, err := s.listFilter(ctx, p, in)
	if err != nil || !ok {
		return page, err
	}
	rows, err := s.st.ListMemories(ctx, f)
	if err != nil {
		return nil, err
	}
	if len(rows) > limit {
		last := rows[limit-1]
		page.NextCursor = encodeCursor(last.UpdatedAt, last.ID)
		rows = rows[:limit]
	}
	if rows != nil {
		if err := s.DecorateProvenance(ctx, p, rows...); err != nil {
			return nil, err
		}
		page.Items = rows
	}
	return page, nil
}

// UpdateMemoryInput holds optional changes (nil = unchanged).
type UpdateMemoryInput struct {
	Content   *string            `json:"content,omitempty"`
	Kind      *domain.MemoryKind `json:"kind,omitempty"`
	Mode      *domain.MemoryMode `json:"mode,omitempty"`
	Scope     *domain.Scope      `json:"scope,omitempty"`
	ExpiresAt **time.Time        `json:"-"`
	// ExpectedVersion, when > 0, makes the update fail with ErrConflict if
	// the memory has changed since.
	ExpectedVersion int    `json:"expected_version,omitempty"`
	Reason          string `json:"reason,omitempty"`
}

// Update edits a memory. Requires update. An agent editing a trust=human
// memory produces a review item instead of a change.
func (s *MemoryService) Update(ctx context.Context, p *domain.Principal, id string, in UpdateMemoryInput) (*MutationResult, error) {
	var redacted []string
	if in.Content != nil {
		raw := *in.Content
		redacted = secrets.RedactAll(&raw)
		c, err := domain.NormalizeContent(raw)
		if err != nil {
			return nil, err
		}
		in.Content = &c
	}
	if in.Kind != nil && !in.Kind.Valid() {
		return nil, domain.InvalidFieldf("kind", "kind %q: want fact|preference|decision|procedure|note", *in.Kind)
	}
	if in.Mode != nil && !in.Mode.Valid() {
		return nil, domain.InvalidFieldf("mode", "mode %q: want pinned|auto|manual", *in.Mode)
	}
	if in.Scope != nil {
		sc := in.Scope.Normalize()
		in.Scope = &sc
	}
	proposed := map[string]any{}
	if in.Content != nil {
		proposed["content"] = *in.Content
	}
	if in.Kind != nil {
		proposed["kind"] = *in.Kind
	}
	if in.Mode != nil {
		proposed["mode"] = *in.Mode
	}
	if in.Scope != nil {
		proposed["scope"] = *in.Scope
	}
	if in.ExpiresAt != nil {
		proposed["expires_at"] = *in.ExpiresAt
	}
	if len(proposed) == 0 {
		return nil, domain.Invalidf("nothing to update")
	}
	res, err := s.mutate(ctx, p, id, mutation{
		op:              domain.OpUpdate,
		reviewOp:        "update",
		perm:            domain.PermUpdate,
		expectedVersion: in.ExpectedVersion,
		reason:          in.Reason,
		proposed:        proposed,
		scanTexts:       updateScanTexts(in.Content, in.Scope),
		apply: func(m *domain.Memory) error {
			if m.Status == domain.StatusDeleted {
				return domain.Conflictf("memory is deleted; restore it first")
			}
			if in.Content != nil {
				m.Content = *in.Content
				m.ContentHash = domain.ContentHash(m.Content)
			}
			if in.Kind != nil {
				m.Kind = *in.Kind
			}
			if in.Mode != nil {
				m.Mode = *in.Mode
			}
			if in.Scope != nil {
				m.Scope = *in.Scope
			}
			if in.ExpiresAt != nil {
				m.ExpiresAt = *in.ExpiresAt
			}
			m.Redactions = secrets.Markers(m.Content, m.Source.Excerpt)
			return nil
		},
	})
	if res != nil {
		res.Redacted = redacted
	}
	return res, err
}

// Archive archives a memory (it stops being injected or returned by
// default). Requires update.
func (s *MemoryService) Archive(ctx context.Context, p *domain.Principal, id, reason string) (*MutationResult, error) {
	return s.mutate(ctx, p, id, mutation{
		op: domain.OpArchive, reviewOp: "archive", perm: domain.PermUpdate, reason: reason,
		proposed: map[string]any{"status": domain.StatusArchived},
		apply: func(m *domain.Memory) error {
			switch m.Status {
			case domain.StatusDeleted:
				return domain.Conflictf("memory is deleted")
			case domain.StatusArchived:
				return domain.Conflictf("memory is already archived")
			}
			m.Status = domain.StatusArchived
			return nil
		},
	})
}

// Delete soft-deletes a memory. Requires delete. Versions are kept and the
// memory can be restored.
func (s *MemoryService) Delete(ctx context.Context, p *domain.Principal, id, reason string) (*MutationResult, error) {
	return s.mutate(ctx, p, id, mutation{
		op: domain.OpDelete, reviewOp: "delete", perm: domain.PermDelete, reason: reason,
		proposed: map[string]any{"status": domain.StatusDeleted},
		apply: func(m *domain.Memory) error {
			if m.Status == domain.StatusDeleted {
				return domain.Conflictf("memory is already deleted")
			}
			now := domain.Now()
			m.Status = domain.StatusDeleted
			m.DeletedAt = &now
			return nil
		},
	})
}

// Restore makes the memory match a historical version (content, kind, mode,
// scope, expiry and status; a deleted status is restored as active). Restoring
// creates a new version. version = 0 restores the latest version that was not
// deleted, i.e. undeletes. Requires update (and delete to undelete).
func (s *MemoryService) Restore(ctx context.Context, p *domain.Principal, id string, version int, reason string) (*MutationResult, error) {
	if err := requirePrincipal(p); err != nil {
		return nil, err
	}
	target, err := s.findRestoreTarget(ctx, id, version)
	if err != nil {
		return nil, err
	}
	snap := target.Snapshot
	status := snap.Status
	if status == domain.StatusDeleted {
		status = domain.StatusActive
	}
	cur, err := s.st.GetMemory(ctx, id)
	if err != nil {
		return nil, err
	}
	perm := domain.PermUpdate
	if cur.Status == domain.StatusDeleted {
		perm |= domain.PermDelete
	}
	return s.mutate(ctx, p, id, mutation{
		op: domain.OpRestore, reviewOp: "restore", perm: perm, reason: reason,
		proposed: map[string]any{"version": target.Version},
		apply: func(m *domain.Memory) error {
			m.Content = snap.Content
			m.ContentHash = domain.ContentHash(snap.Content)
			m.Kind, m.Mode, m.Scope, m.ExpiresAt = snap.Kind, snap.Mode, snap.Scope, snap.ExpiresAt
			m.Status = status
			if status != domain.StatusDeleted {
				m.DeletedAt = nil
			}
			return nil
		},
	})
}

func (s *MemoryService) findRestoreTarget(ctx context.Context, id string, version int) (*domain.MemoryVersion, error) {
	if version > 0 {
		return s.st.GetVersion(ctx, id, version)
	}
	vs, err := s.st.ListVersions(ctx, id)
	if err != nil {
		return nil, err
	}
	for i := len(vs) - 1; i >= 0; i-- {
		if vs[i].Snapshot.Status != domain.StatusDeleted {
			return vs[i], nil
		}
	}
	return nil, domain.NotFoundf("no restorable version")
}

// Versions returns the version history, oldest first. Requires read.
func (s *MemoryService) Versions(ctx context.Context, p *domain.Principal, id string) ([]*domain.MemoryVersion, error) {
	if _, err := s.Get(ctx, p, id); err != nil {
		return nil, err
	}
	vs, err := s.st.ListVersions(ctx, id)
	if err != nil {
		return nil, err
	}
	snaps := make([]*domain.Memory, len(vs))
	for i := range vs {
		snaps[i] = &vs[i].Snapshot
	}
	if err := s.DecorateProvenance(ctx, p, snaps...); err != nil {
		return nil, err
	}
	return vs, nil
}

// Purge permanently deletes a memory, its versions and reviews. Only users
// (never agents) with delete permission can purge. The audit log keeps a
// record without content.
func (s *MemoryService) Purge(ctx context.Context, p *domain.Principal, id, reason string) error {
	if err := requireUser(p); err != nil {
		return err
	}
	return s.st.InTx(ctx, func(q *store.Q) error {
		m, err := q.GetMemory(ctx, id)
		if err != nil {
			return err
		}
		if err := s.requireOnMemoryQ(ctx, q, p, m, domain.PermDelete); err != nil {
			return err
		}
		if err := s.runHooks(ctx, q, MemoryEvent{Op: OpPurge, Memory: m, Actor: p.Actor()}); err != nil {
			return err
		}
		if err := q.PurgeMemory(ctx, id); err != nil {
			return err
		}
		return s.audit(ctx, q, p, "memory.purge", "memory", id, m.ProjectID,
			map[string]any{"version": m.Version, "reason": auditReason(reason), "content_hash": m.ContentHash, "status": m.Status})
	})
}

type mutation struct {
	op              domain.VersionOp
	reviewOp        string
	perm            domain.Perm
	expectedVersion int
	reason          string
	proposed        map[string]any
	scanTexts       []string
	apply           func(*domain.Memory) error
	// action is the audit action; default "memory.<op>".
	action string
}

// mutate is the single path for changing an existing memory: permission
// check, trust rule, optimistic concurrency, version snapshot, audit and
// hooks.
func (s *MemoryService) mutate(ctx context.Context, p *domain.Principal, id string, mu mutation) (*MutationResult, error) {
	if err := requirePrincipal(p); err != nil {
		return nil, err
	}
	var res *MutationResult
	err := s.st.InTx(ctx, func(q *store.Q) error {
		var err error
		res, err = s.mutateQ(ctx, q, p, id, mu)
		return err
	})
	if err != nil {
		return nil, err
	}
	if res != nil && res.Memory != nil {
		if err := s.DecorateProvenance(ctx, p, res.Memory); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// mutateQ is mutate inside the caller's transaction.
func (s *MemoryService) mutateQ(ctx context.Context, q *store.Q, p *domain.Principal, id string, mu mutation) (*MutationResult, error) {
	res := &MutationResult{}
	m, err := q.GetMemory(ctx, id)
	if err != nil {
		return nil, err
	}
	if p.IsAgent() && m.Status == domain.StatusDeleted && mu.op != domain.OpRestore {
		return nil, domain.NotFoundf("memory not found")
	}
	proj, err := s.requireProjectOnMemoryQ(ctx, q, p, m, mu.perm)
	if err != nil {
		return nil, err
	}
	if mu.expectedVersion > 0 && m.Version != mu.expectedVersion {
		return nil, domain.Conflictf("memory is at version %d, expected %d", m.Version, mu.expectedVersion)
	}
	action := mu.action
	if action == "" {
		action = "memory." + string(mu.op)
	}
	policy := proj.Settings.Policy(proj.Kind)
	var (
		poisonFindings []poison.Finding
		poisonRules    []string
		poisonCats     []string
		poisonReview   bool
	)
	if p.IsAgent() && len(mu.scanTexts) > 0 && policy.PoisonDefense != domain.PoisonDefenseOff {
		poisonFindings = poison.ScanAll(mu.scanTexts...)
		if len(poisonFindings) > 0 {
			poisonRules = poison.Rules(poisonFindings)
			poisonCats = poison.CategoryStrings(poisonFindings)
			poisonReview = policy.PoisonDefense == domain.PoisonDefenseReview
			res.PoisonFlags = poisonRules
		}
	}
	// Agents cannot silently overwrite human-confirmed memories, and
	// suspected poisoning edits are queued under poison_defense=review.
	if p.IsAgent() && (m.Trust == domain.TrustHuman || poisonReview) {
		prop := make(map[string]any, len(mu.proposed)+3)
		for k, v := range mu.proposed {
			prop[k] = v
		}
		markSignals(prop)
		reviewReason := mu.reason
		if len(poisonRules) > 0 {
			prop["poison_flags"] = poisonRules
			prop["poison_categories"] = poisonCats
			reviewReason = appendReasonNote(reviewReason, poison.Summary(poisonFindings))
		}
		rv, err := s.queueReview(ctx, q, p, m, mu.reviewOp, prop, reviewReason, "")
		if err != nil {
			return nil, err
		}
		meta := map[string]any{"memory_id": m.ID, "action": mu.reviewOp, "base_version": m.Version, "fields": sortedKeys(mu.proposed)}
		if len(poisonRules) > 0 {
			meta["poison_flags"] = poisonRules
			meta["poison_categories"] = poisonCats
			meta["poison_action"] = string(policy.PoisonDefense)
		}
		if r := auditReason(reviewReason); r != "" {
			meta["reason"] = r
		}
		if err := s.audit(ctx, q, p, "review.create", "review", rv.ID, m.ProjectID, meta); err != nil {
			return nil, err
		}
		res.Memory, res.Review = m, rv
		return res, nil
	}
	prev := *m
	if err := mu.apply(m); err != nil {
		return nil, err
	}
	if p.IsAgent() {
		if err := s.keepUnapproved(ctx, q, &prev, m); err != nil {
			return nil, err
		}
	}
	if p.IsUser() {
		// A person editing a memory confirms it.
		m.Trust = domain.TrustHuman
	}
	m.Version = prev.Version + 1
	m.UpdatedAt = domain.Now()
	if err := q.UpdateMemoryRow(ctx, m, prev.Version); err != nil {
		return nil, err
	}
	if err := s.insertVersion(ctx, q, m, mu.op, p, mu.reason); err != nil {
		return nil, err
	}
	meta := memoryDiff(&prev, m)
	meta["version"] = m.Version
	if len(poisonRules) > 0 {
		meta["poison_flags"] = poisonRules
		meta["poison_categories"] = poisonCats
		meta["poison_action"] = string(policy.PoisonDefense)
	}
	if r := auditReason(mu.reason); r != "" {
		meta["reason"] = r
	}
	if err := s.audit(ctx, q, p, action, "memory", m.ID, m.ProjectID, meta); err != nil {
		return nil, err
	}
	res.Memory = m
	if err := s.runHooks(ctx, q, MemoryEvent{Op: mu.op, Memory: m, Previous: &prev, Actor: p.Actor()}); err != nil {
		return nil, err
	}
	return res, nil
}

func (s *MemoryService) insertVersion(ctx context.Context, q *store.Q, m *domain.Memory, op domain.VersionOp, p *domain.Principal, reason string) error {
	snap := *m
	snap.ClearDerived()
	if snap.Source.SessionID != "" {
		// Never copy session transcript excerpts into immutable version
		// snapshots so retention expiry leaves no stale copy behind.
		snap.Source.Excerpt = ""
		snap.Redactions = secrets.Markers(snap.Content)
	}
	return q.InsertVersion(ctx, &domain.MemoryVersion{
		ID:        domain.NewID(),
		MemoryID:  m.ID,
		Version:   m.Version,
		Op:        op,
		Snapshot:  snap,
		Actor:     p.Actor(),
		Reason:    strings.TrimSpace(reason),
		CreatedAt: m.UpdatedAt,
	})
}

func (s *MemoryService) queueReview(ctx context.Context, q *store.Q, p *domain.Principal, m *domain.Memory, op string, proposed map[string]any, reason, sessionID string) (*domain.Review, error) {
	raw := json.RawMessage("{}")
	if len(proposed) > 0 {
		b, err := json.Marshal(proposed)
		if err != nil {
			return nil, err
		}
		raw = b
	}
	rv := &domain.Review{
		ID:          domain.NewID(),
		ProjectID:   m.ProjectID,
		MemoryID:    m.ID,
		Op:          op,
		Proposed:    raw,
		BaseVersion: m.Version,
		Proposer:    p.Actor(),
		SessionID:   sessionID,
		Reason:      strings.TrimSpace(reason),
		Status:      domain.ReviewPending,
		CreatedAt:   domain.Now(),
	}
	if err := q.InsertReview(ctx, rv); err != nil {
		return nil, err
	}
	return rv, nil
}

// scanMemoryTexts scans every persisted/injected text field of a memory so
// payloads cannot be smuggled through source or scope metadata.
func scanMemoryTexts(content string, src domain.Source, scope domain.Scope) []poison.Finding {
	texts := make([]string, 0, 6+len(scope.Repos)+len(scope.Paths)+len(scope.Tags))
	texts = append(texts, content, src.Excerpt, src.Repo, src.Branch, src.Cwd, src.Harness)
	texts = append(texts, scope.Repos...)
	texts = append(texts, scope.Paths...)
	texts = append(texts, scope.Tags...)
	return poison.ScanAll(texts...)
}

func updateScanTexts(content *string, scope *domain.Scope) []string {
	var texts []string
	if content != nil {
		texts = append(texts, *content)
	}
	if scope != nil {
		texts = append(texts, scope.Repos...)
		texts = append(texts, scope.Paths...)
		texts = append(texts, scope.Tags...)
	}
	return texts
}

func appendReasonNote(reason, note string) string {
	reason = strings.TrimSpace(reason)
	note = strings.TrimSpace(note)
	if note == "" {
		return reason
	}
	if reason == "" {
		return note
	}
	if strings.Contains(reason, note) {
		return reason
	}
	return domain.TruncateRunes(reason+" ["+note+"]", 1000)
}
