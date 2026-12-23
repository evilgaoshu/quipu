package service

// Structured signals in a review's "proposed" JSON, so that the review digest
// can classify items without reading free text (docs/design-review-digest.md
// §2). Create, Propose and an agent's queued change mark their items; imports
// do not, so that an item without the marker always goes to a person.

import (
	"strings"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/secrets"
)

const (
	signalsKey         = "signals"
	conflictKey        = "conflict"
	suggestedPinnedKey = "suggested_pinned"

	signalsVersion   = 1
	maxConflictIDLen = 64
	// unknownConflict is stored when a conflict was reported without any
	// usable id, so that the report is never lost.
	unknownConflict = "unknown"
)

func markSignals(proposed map[string]any) { proposed[signalsKey] = signalsVersion }

// conflictSignal cleans the ids of conflicting memories reported by the
// extraction model (untrusted output; they need not exist). It returns nil
// only when nothing was reported.
func conflictSignal(reported []string) []string {
	if len(reported) == 0 {
		return nil
	}
	out := []string{}
	seen := map[string]bool{}
	for _, raw := range reported {
		id, _ := secrets.Redact(strings.TrimSpace(cleanID(raw)))
		id = domain.TruncateRunes(id, maxConflictIDLen)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if out = append(out, id); len(out) == MaxRelationsPerWrite {
			break
		}
	}
	if len(out) == 0 {
		return []string{unknownConflict}
	}
	return out
}
