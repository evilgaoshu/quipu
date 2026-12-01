package mcpserver

import (
	"strings"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

// ScopeInput narrows where a memory is injected automatically.
type ScopeInput struct {
	Repos []string `json:"repos,omitempty" jsonschema:"git remotes the memory applies to, e.g. github.com/org/repo; empty means every repository of the project"`
	Paths []string `json:"paths,omitempty" jsonschema:"path globs within the repository, e.g. internal/store/**"`
	Tags  []string `json:"tags,omitempty" jsonschema:"free-form lowercase tags, e.g. testing, release"`
}

func (s *ScopeInput) domain() *domain.Scope {
	if s == nil {
		return nil
	}
	return &domain.Scope{Repos: s.Repos, Paths: s.Paths, Tags: s.Tags}
}

// Write statuses reported by memory_add, memory_update and memory_archive.
const (
	statusCreated       = "created"
	statusUpdated       = "updated"
	statusArchived      = "archived"
	statusPendingReview = "pending_review"
	statusDuplicate     = "duplicate"
)

// MemoryWriteOutput is the result of a write tool.
type MemoryWriteOutput struct {
	Status      string      `json:"status" jsonschema:"created, updated, archived, pending_review (a person must approve; nothing changed yet) or duplicate (identical memory exists; nothing written)"`
	Memory      MemoryView  `json:"memory" jsonschema:"the memory after the call; for pending_review on an existing memory this is its unchanged current state"`
	ReviewID    string      `json:"review_id,omitempty" jsonschema:"id of the review item when status is pending_review"`
	Project     *projectRef `json:"project,omitempty" jsonschema:"the project written to (memory_add)"`
	Message     string      `json:"message" jsonschema:"human-readable summary of what happened"`
	Redacted    []string    `json:"redacted,omitempty" jsonschema:"secret types removed from the text before it was stored"`
	PoisonFlags []string    `json:"poison_flags,omitempty" jsonschema:"poisoning detection rules triggered by the write"`
}

func writeOutput(res *service.MutationResult, done, doneMsg string) MemoryWriteOutput {
	out := MemoryWriteOutput{Status: done, Memory: memoryView(res.Memory), Message: doneMsg}
	if res.Queued() {
		out.Status = statusPendingReview
		out.ReviewID = res.Review.ID
		out.Message = "The change was queued for human review (review " + res.Review.ID + "); the memory stays as it is until a person approves it."
	}
	return withPoisonNote(withRedactionNote(out, res), res)
}

// withRedactionNote tells the writer that secrets were removed.
func withRedactionNote(out MemoryWriteOutput, res *service.MutationResult) MemoryWriteOutput {
	if len(res.Redacted) > 0 {
		out.Redacted = res.Redacted
		out.Message += " Secrets were found and stored as [REDACTED:<type>] markers (" + strings.Join(res.Redacted, ", ") +
			"); never put credentials in memories."
	}
	return out
}

// withPoisonNote tells the writer when poisoning detection rules matched.
func withPoisonNote(out MemoryWriteOutput, res *service.MutationResult) MemoryWriteOutput {
	if len(res.PoisonFlags) > 0 {
		out.PoisonFlags = res.PoisonFlags
		out.Message += " Suspected instruction/poisoning patterns were flagged (" + strings.Join(res.PoisonFlags, ", ") + ")."
	}
	return out
}
