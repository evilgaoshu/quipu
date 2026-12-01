package hooks

import (
	"context"
	"encoding/json"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// InjectionView is an injection_log row with a summary of each injected
// memory the caller can still read.
type InjectionView struct {
	*store.Injection
	// Memories maps memory id -> summary, for the injected memories
	// (memory_ids) and the candidates in details.dropped. Memories the
	// caller cannot read (or that were hard-deleted) are left out; their
	// ids stay in memory_ids and details.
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
	refs := make([][]string, len(rows))
	for i, r := range rows {
		injIDs = append(injIDs, r.ID)
		refs[i] = referencedMemoryIDs(r)
		for _, id := range refs[i] {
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
	for i, r := range rows {
		v := InjectionView{Injection: r, Memories: map[string]InjectedMemoryView{}}
		for _, id := range refs[i] {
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

// referencedMemoryIDs returns the injected memory ids followed by the ids in
// details.dropped, without duplicates. Unparseable details are ignored.
func referencedMemoryIDs(r *store.Injection) []string {
	var d struct {
		Dropped []struct {
			ID string `json:"id"`
		} `json:"dropped"`
	}
	if len(r.Details) > 0 {
		_ = json.Unmarshal(r.Details, &d)
	}
	if len(d.Dropped) == 0 {
		return r.MemoryIDs
	}
	seen := make(map[string]bool, len(r.MemoryIDs)+len(d.Dropped))
	out := make([]string, 0, len(r.MemoryIDs)+len(d.Dropped))
	for _, id := range r.MemoryIDs {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, dr := range d.Dropped {
		if dr.ID != "" && !seen[dr.ID] {
			seen[dr.ID] = true
			out = append(out, dr.ID)
		}
	}
	return out
}
