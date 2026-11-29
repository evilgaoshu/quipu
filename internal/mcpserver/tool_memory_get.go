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

// MemoryGetOutput wraps the memory.
type MemoryGetOutput struct {
	Memory  MemoryView    `json:"memory"`
	History []VersionView `json:"history,omitempty"`
}

func registerMemoryGet(s *mcp.Server, a *app.App) {
	AddTool(s, a, &mcp.Tool{
		Name:        "memory_get",
		Title:       "Get a memory",
		Description: `Fetch one memory by id: its content, kind, mode, trust (human = confirmed by a person), provenance (agent, session, repo, branch, excerpt) and current version (pass it as expected_version to memory_update). Set include_history to see earlier versions. Requires read permission on its project.`,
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
		out := MemoryGetOutput{Memory: memoryView(m)}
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
