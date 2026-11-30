package mcpserver

import (
	"context"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
)

func init() { RegisterTools("memory_archive", registerMemoryArchive) }

// MemoryArchiveInput selects a memory to archive.
type MemoryArchiveInput struct {
	ID     string `json:"id" jsonschema:"the memory id"`
	Reason string `json:"reason" jsonschema:"why the memory no longer applies; required"`
}

func registerMemoryArchive(s *mcp.Server, a *app.App) {
	AddTool(s, a, &mcp.Tool{
		Name:  "memory_archive",
		Title: "Archive a memory",
		Description: `Retire a memory that no longer applies (obsolete fact, reversed decision). Archived memories are no longer injected or returned by default but stay in the history and can be restored by a person.

To correct a memory rather than retire it, use memory_update. Archiving a memory confirmed by a person (trust=human) is queued for human review (status "pending_review"). Requires update permission.`,
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptrFalse()},
	}, func(ctx context.Context, p *domain.Principal, in MemoryArchiveInput) (MemoryWriteOutput, error) {
		id := strings.TrimPrefix(strings.TrimSpace(in.ID), "m:")
		if id == "" {
			return MemoryWriteOutput{}, domain.Invalidf("id is required")
		}
		if strings.TrimSpace(in.Reason) == "" {
			return MemoryWriteOutput{}, domain.Invalidf("reason is required: say why the memory no longer applies")
		}
		res, err := a.Memories.Archive(ctx, p, id, in.Reason)
		if err == nil {
			a.Stats.NoteAgentUse(ctx, p, id)
		}
		if err != nil {
			return MemoryWriteOutput{}, err
		}
		return writeOutput(res, statusArchived, "Memory "+id+" archived."), nil
	})
}

func itoa(n int) string { return strconv.Itoa(n) }
