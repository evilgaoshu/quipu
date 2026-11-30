package hooks

import (
	"context"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// InjectionView is an injection_log row with a summary of each injected
// memory the caller can still read.
type InjectionView struct {
	*store.Injection
	// Memories maps memory id -> summary. Memories the caller cannot read
	// (or that were hard-deleted) are left out; their ids stay in
	// memory_ids and details.
	Memories map[string]InjectedMemoryView `json:"memories"`
}

// InjectedMemoryView summarises an injected memory at read time.
type InjectedMemoryView struct {
	Kind      domain.MemoryKind   `json:"kind"`
	Mode      domain.MemoryMode   `json:"mode"`
	Status    domain.MemoryStatus `json:"status"`
	ProjectID string              `json:"project_id"`
	// Content is the current content, truncated to 200 characters.
	Content string `json:"content"`
	// Hit is set when the memory was used after this injection (see
	// docs/api.md "injection hit").
	Hit *store.InjectionHit `json:"hit,omitempty"`
}

// ContentPreview is the length of InjectedMemoryView.Content.
const ContentPreview = 200

func injectionViews(ctx context.Context, a *app.App, p *domain.Principal, rows []*store.Injection) ([]InjectionView, error) {
	out := make([]InjectionView, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	readable, err := a.Authz.Accessible(ctx, p, domain.PermRead)
	if err != nil {
		return nil, err
	}
	var projects []string
	for _, pa := range readable {
		projects = append(projects, pa.Project.ID)
	}
	seen := map[string]bool{}
	var ids, injIDs []string
	for _, r := range rows {
		injIDs = append(injIDs, r.ID)
		for _, id := range r.MemoryIDs {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	mems := map[string]*domain.Memory{}
	statuses := []domain.MemoryStatus{domain.StatusActive, domain.StatusPending, domain.StatusArchived}
	if !p.IsAgent() {
		statuses = append(statuses, domain.StatusDeleted)
	}
	for start := 0; start < len(ids) && len(projects) > 0; start += 500 {
		chunk := ids[start:min(start+500, len(ids))]
		ms, err := a.Store.ListMemories(ctx, store.MemoryFilter{IDs: chunk, ProjectIDs: projects, Statuses: statuses, Limit: 500})
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			mems[m.ID] = m
		}
	}
	hits, err := a.Store.InjectionHits(ctx, injIDs)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		v := InjectionView{Injection: r, Memories: map[string]InjectedMemoryView{}}
		for _, id := range r.MemoryIDs {
			m := mems[id]
			if m == nil {
				continue
			}
			iv := InjectedMemoryView{Kind: m.Kind, Mode: m.Mode, Status: m.Status, ProjectID: m.ProjectID,
				Content: domain.TruncateRunes(m.Content, ContentPreview)}
			if h, ok := hits[r.ID][id]; ok {
				h := h
				iv.Hit = &h
			}
			v.Memories[id] = iv
		}
		out = append(out, v)
	}
	return out, nil
}
