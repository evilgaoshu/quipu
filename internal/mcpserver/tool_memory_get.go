package mcpserver

import (
	"context"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
)

func init() { RegisterTools("memory_get", registerMemoryGet) }

// MemoryGetInput selects a memory.
type MemoryGetInput struct {
	ID             string `json:"id" jsonschema:"the memory id, e.g. from memory_search results or an injected [m:...] reference"`
	IncludeHistory bool   `json:"include_history,omitempty" jsonschema:"also return the version history (newest first)"`
}

// VersionView is one entry of a memory's history.
type VersionView struct {
	Version   int    `json:"version"`
	Op        string `json:"op" jsonschema:"create, update, archive, restore, delete, approve, confirm or reject"`
	ActorType string `json:"actor_type" jsonschema:"user, agent or system"`
	ActorID   string `json:"actor_id"`
	Reason    string `json:"reason,omitempty"`
	Content   string `json:"content"`
	CreatedAt string `json:"created_at"`
}

// RelationOut is a relation of the memory.
type RelationOut struct {
	Type      string `json:"type" jsonschema:"supersedes, related or contradicts"`
	Direction string `json:"direction" jsonschema:"outgoing: this memory -> other; incoming: other -> this memory (incoming supersedes means this memory is outdated)"`
	OtherID   string `json:"other_id"`
	Other     string `json:"other_content" jsonschema:"the other memory's content (truncated)"`
	Status    string `json:"other_status"`
	Effective bool   `json:"effective,omitempty" jsonschema:"for supersedes: the replacement is in effect"`
	Note      string `json:"note,omitempty"`
}

// MemoryGetOutput wraps the memory.
type MemoryGetOutput struct {
	Memory    MemoryView    `json:"memory"`
	Relations []RelationOut `json:"relations,omitempty"`
	History   []VersionView `json:"history,omitempty"`
}

func registerMemoryGet(s *mcp.Server, a *app.App) {
	AddTool(s, a, &mcp.Tool{
		Name:        "memory_get",
		Title:       "Get a memory",
		Description: `Fetch one memory by id: its content, kind, mode, trust (human = confirmed by a person), provenance (agent, harness, session, repo, branch, commit, and redacted excerpt when accessible and unexpired), current version (pass it as expected_version to memory_update) and relations to other memories (supersedes, related, contradicts; superseded_by lists replacements). Set include_history to see earlier versions. Requires read permission on its project.`,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, p *domain.Principal, in MemoryGetInput) (MemoryGetOutput, error) {
		id := strings.TrimPrefix(strings.TrimSpace(in.ID), "m:")
		if id == "" {
			return MemoryGetOutput{}, domain.Invalidf("id is required")
		}
		m, err := a.Memories.Get(ctx, p, id)
		if err != nil {
			return MemoryGetOutput{}, err
		}
		a.Stats.NoteAgentUse(ctx, p, m.ID)
		out := MemoryGetOutput{Memory: memoryView(m)}
		rels, err := a.Memories.Relations(ctx, p, m.ID)
		if err != nil {
			return MemoryGetOutput{}, err
		}
		for _, r := range rels {
			out.Relations = append(out.Relations, RelationOut{Type: string(r.Type), Direction: r.Direction, OtherID: r.Other.ID,
				Other: r.Other.Content, Status: string(r.Other.Status), Effective: r.Effective, Note: r.Note})
		}
		if in.IncludeHistory {
			vs, err := a.Memories.Versions(ctx, p, id)
			if err != nil {
				return MemoryGetOutput{}, err
			}
			for i := len(vs) - 1; i >= 0; i-- {
				v := vs[i]
				out.History = append(out.History, VersionView{
					Version: v.Version, Op: string(v.Op), ActorType: string(v.Actor.Type), ActorID: v.Actor.ID,
					Reason: v.Reason, Content: v.Snapshot.Content, CreatedAt: fmtTime(v.CreatedAt),
				})
			}
		}
		return out, nil
	})
}
