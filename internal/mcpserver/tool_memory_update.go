package mcpserver

import (
	"context"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

func init() { RegisterTools("memory_update", registerMemoryUpdate) }

// MemoryUpdateInput describes a change to a memory.
type MemoryUpdateInput struct {
	ID              string      `json:"id" jsonschema:"the memory id (from memory_search, memory_get or an injected [m:...] reference)"`
	Content         string      `json:"content,omitempty" jsonschema:"the complete new content (replaces the old text; it is not appended)"`
	Kind            string      `json:"kind,omitempty" jsonschema:"new kind: fact | preference | decision | procedure | note"`
	Mode            string      `json:"mode,omitempty" jsonschema:"new mode: pinned | auto | manual"`
	Scope           *ScopeInput `json:"scope,omitempty" jsonschema:"new scope (replaces the old one)"`
	Reason          string      `json:"reason" jsonschema:"why the memory is changing, e.g. 'the build moved to Go 1.25'; required, shown to reviewers and in the history"`
	ExpectedVersion int         `json:"expected_version,omitempty" jsonschema:"the version you read; the update fails if the memory changed since"`
}

func registerMemoryUpdate(s *mcp.Server, a *app.App) {
	AddTool(s, a, &mcp.Tool{
		Name:  "memory_update",
		Title: "Update a memory",
		Description: `Correct or refine an existing memory when it is outdated or wrong. Pass the full new content and a reason; prefer this over adding a second, contradicting memory.

Memories confirmed by a person (trust=human) are never changed directly: the change is queued for human review, status is "pending_review" and the memory stays unchanged until approved. Every change creates a new version that can be restored. Requires update permission.`,
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptrFalse()},
	}, func(ctx context.Context, p *domain.Principal, in MemoryUpdateInput) (MemoryWriteOutput, error) {
		id := strings.TrimPrefix(strings.TrimSpace(in.ID), "m:")
		if id == "" {
			return MemoryWriteOutput{}, domain.Invalidf("id is required")
		}
		if strings.TrimSpace(in.Reason) == "" {
			return MemoryWriteOutput{}, domain.Invalidf("reason is required: say why the memory is changing")
		}
		up := service.UpdateMemoryInput{Scope: in.Scope.domain(), Reason: in.Reason, ExpectedVersion: in.ExpectedVersion}
		if in.Content != "" {
			up.Content = &in.Content
		}
		if k := strings.ToLower(strings.TrimSpace(in.Kind)); k != "" {
			kind := domain.MemoryKind(k)
			up.Kind = &kind
		}
		if m := strings.ToLower(strings.TrimSpace(in.Mode)); m != "" {
			mode := domain.MemoryMode(m)
			up.Mode = &mode
		}
		res, err := a.Memories.Update(ctx, p, id, up)
		if err == nil {
			a.Stats.NoteAgentUse(ctx, p, id)
		}
		if err != nil {
			return MemoryWriteOutput{}, err
		}
		return writeOutput(res, statusUpdated, "Memory "+id+" updated to version "+itoa(res.Memory.Version)+"."), nil
	})
}
