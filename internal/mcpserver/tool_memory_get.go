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
	ID string `json:"id" jsonschema:"the memory id, e.g. from memory_search results or an injected [m:...] reference"`
}

// MemoryGetOutput wraps the memory.
type MemoryGetOutput struct {
	Memory MemoryView `json:"memory"`
}

func registerMemoryGet(s *mcp.Server, a *app.App) {
	AddTool(s, a, &mcp.Tool{
		Name:        "memory_get",
		Title:       "Get a memory",
		Description: "Fetch one memory by id, including its content, provenance (agent, session, repo, branch, excerpt) and version number. Requires read permission on its project.",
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
		return MemoryGetOutput{Memory: memoryView(m)}, nil
	})
}
