package mcpserver

import (
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Plain JSON views of domain types for tool output schemas.

// ProjectView describes a project and the caller's permissions on it.
type ProjectView struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Kind        string   `json:"kind" jsonschema:"personal or team"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions" jsonschema:"effective permissions of the caller: read, inject, write, update, delete"`
	Bindings    []string `json:"bindings" jsonschema:"git remotes or paths this project applies to; empty means global"`
	Archived    bool     `json:"archived"`
}

// MemoryView is a memory with its provenance.
type MemoryView struct {
	ID        string       `json:"id"`
	ProjectID string       `json:"project_id"`
	Content   string       `json:"content"`
	Kind      string       `json:"kind" jsonschema:"fact, preference, decision, procedure or note"`
	Mode      string       `json:"mode" jsonschema:"pinned, auto or manual"`
	Status    string       `json:"status" jsonschema:"active, pending, archived or deleted"`
	Trust     string       `json:"trust" jsonschema:"human (confirmed by a person) or agent"`
	Scope     domain.Scope `json:"scope"`
	Source    SourceView   `json:"source"`
	Version   int          `json:"version"`
	CreatedAt string       `json:"created_at"`
	UpdatedAt string       `json:"updated_at"`
	ExpiresAt string       `json:"expires_at,omitempty"`
	// Redactions are secret types removed before storing.
	Redactions []string `json:"redactions,omitempty" jsonschema:"types of secrets that were replaced by [REDACTED:<type>] markers before storing"`
	// Stale and SupersededBy are derived (decay and relations).
	Stale        bool     `json:"stale,omitempty" jsonschema:"true when this auto memory has not been used for the project's decay period; check whether it is still accurate"`
	SupersededBy []string `json:"superseded_by,omitempty" jsonschema:"ids of memories that replace this one; prefer them, this one is outdated"`
}

// SourceView is a memory's provenance.
type SourceView struct {
	AgentID           string `json:"agent_id,omitempty"`
	AgentName         string `json:"agent_name,omitempty"`
	SessionID         string `json:"session_id,omitempty"`
	SessionAccessible bool   `json:"session_accessible,omitempty" jsonschema:"true when the caller has permission to read the source session"`
	Harness           string `json:"harness,omitempty"`
	Repo              string `json:"repo,omitempty"`
	Branch            string `json:"branch,omitempty"`
	Commit            string `json:"commit,omitempty" jsonschema:"git commit SHA at capture or write time"`
	Excerpt           string `json:"excerpt,omitempty" jsonschema:"redacted verbatim snippet from the source session (omitted if expired or caller lacks session read permission)"`
	ExcerptStatus     string `json:"excerpt_status,omitempty" jsonschema:"availability of excerpt when one was recorded: available, expired or restricted"`
}

func projectView(p *domain.Project, perms domain.Perm) ProjectView {
	v := ProjectView{
		ID:          p.ID,
		Name:        p.Name,
		Kind:        string(p.Kind),
		Description: p.Description,
		Permissions: perms.Strings(),
		Bindings:    []string{},
		Archived:    p.Archived(),
	}
	for _, b := range p.Bindings {
		v.Bindings = append(v.Bindings, string(b.Type)+":"+b.Pattern)
	}
	return v
}

func memoryView(m *domain.Memory) MemoryView {
	v := MemoryView{
		ID:        m.ID,
		ProjectID: m.ProjectID,
		Content:   m.Content,
		Kind:      string(m.Kind),
		Mode:      string(m.Mode),
		Status:    string(m.Status),
		Trust:     string(m.Trust),
		Scope:     m.Scope,
		Source: SourceView{
			AgentID: m.Source.AgentID, AgentName: m.Source.AgentName, SessionID: m.Source.SessionID,
			SessionAccessible: m.Source.SessionAccessible, Harness: m.Source.Harness,
			Repo: m.Source.Repo, Branch: m.Source.Branch, Commit: m.Source.Commit,
			Excerpt: m.Source.Excerpt, ExcerptStatus: string(m.Source.ExcerptStatus),
		},
		Version:      m.Version,
		CreatedAt:    fmtTime(m.CreatedAt),
		UpdatedAt:    fmtTime(m.UpdatedAt),
		Redactions:   m.Redactions,
		Stale:        m.Stale,
		SupersededBy: m.SupersededBy,
	}
	if m.ExpiresAt != nil {
		v.ExpiresAt = fmtTime(*m.ExpiresAt)
	}
	return v
}

func fmtTime(t time.Time) string { return store.FormatTime(t) }
