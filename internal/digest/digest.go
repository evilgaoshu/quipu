// Package digest decides what the daily review digest does with one pending
// review item (docs/design-review-digest.md, sections 2 and 3).
//
// Decide is a pure function of its Input: no database, clock or network.
// Nothing executes its decisions yet. It fails closed: whatever it cannot
// read or does not know goes to a person.
package digest

import (
	"bytes"
	"encoding/json"
	"math"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/poison"
)

// Action is what to do with a review item.
type Action string

// Actions.
const (
	// Accept activates the pending memory of an add; its trust stays agent.
	Accept Action = "accept"
	// Reject rejects the review. Only for an add whose memory is still
	// pending does this delete (softly) a memory.
	Reject Action = "reject"
	// Supersede closes the review and leaves the memory alone.
	Supersede Action = "supersede"
	// Person leaves the item pending for a person.
	Person Action = "person"
)

// Rule names why an Action was chosen.
type Rule string

// Rules of automatic actions.
const (
	RuleTargetDeleted Rule = "target_deleted" // reject
	RuleMemoryExpired Rule = "memory_expired" // reject
	RuleDuplicate     Rule = "duplicate"      // reject
	RuleNew           Rule = "new"            // accept
	RuleExpired       Rule = "expired"        // reject or supersede; see Details.Held
)

// Rules that hand an item to a person and never let it expire.
const (
	RuleReviewNotPending Rule = "review_not_pending"
	RuleUndone           Rule = "undone"
	RuleBeforeSince      Rule = "before_since" // also: since or creation time unknown
	RuleUnknownTime      Rule = "unknown_time"
	RuleUnknownOp        Rule = "unknown_op"
)

// Rules that hand an item to a person until it expires.
const (
	RuleMissingMemory     Rule = "missing_memory"
	RuleUnknownState      Rule = "unknown_memory_state"
	RuleUnreadable        Rule = "unreadable_proposal"
	RulePoison            Rule = "poison"
	RuleHumanMemory       Rule = "human_memory"
	RuleDestructive       Rule = "destructive_op"
	RuleSupersedes        Rule = "supersedes"
	RuleConflict          Rule = "conflict"
	RulePinned            Rule = "pinned"
	RuleAddNotPending     Rule = "add_not_pending"
	RuleVersionChanged    Rule = "version_changed"
	RuleUnsignalled       Rule = "unsignalled" // reported only when nothing above applies
	RuleSimilarityUnknown Rule = "similarity_unknown"
	RuleSimilar           Rule = "similar"
	RuleMaterialChange    Rule = "material_change"
	RuleUpdate            Rule = "update"
)

// Mode is how similarity scores were computed.
type Mode string

// Similarity modes.
const (
	ModeVector  Mode = "vector"  // cosine similarity
	ModeKeyword Mode = "keyword" // term Jaccard
)

// Keyword-mode thresholds, the same as extraction uses without embeddings.
const (
	KeywordDuplicate = 0.8
	KeywordConflict  = 0.5
)

// Thresholds apply to vector mode (capture.dedupe_threshold and
// conflict_threshold).
type Thresholds struct {
	Dedupe   float64 `json:"dedupe"`
	Conflict float64 `json:"conflict"`
}

// DefaultThresholds are the configuration defaults.
func DefaultThresholds() Thresholds { return Thresholds{Dedupe: 0.92, Conflict: 0.85} }

// Neighbor is another memory of the same project compared with the one under
// review.
type Neighbor struct {
	MemoryID    string
	Status      domain.MemoryStatus // ignored in Input.Batch
	ContentHash string
	// Score is the similarity; NaN when it is not known.
	Score float64
	// SameMaterial is true only if the two contents were compared and differ
	// in no material token.
	SameMaterial bool
}

// Similarity is the result of looking for neighbours of the memory under
// review. An empty Mode means the lookup did not run or failed; a lookup that
// found nothing still sets Mode.
type Similarity struct {
	Mode      Mode
	Neighbors []Neighbor
}

// Input is everything a decision depends on.
type Input struct {
	Review domain.Review
	// Memory is the current state of the reviewed memory, nil if it no longer
	// exists.
	Memory *domain.Memory
	// Similar is only read for add reviews.
	Similar Similarity
	// Batch holds memories that are not indexed yet, such as those accepted
	// earlier in the same run. Their Score is term overlap, whatever
	// Similar.Mode is.
	Batch      []Neighbor
	Thresholds Thresholds
	Now        time.Time
	// ExpireDays is how long an item may wait for a person; 0 is forever.
	ExpireDays int
	// Since is when the project turned the digest on.
	Since time.Time
	// Undone marks an item whose automatic decision a person has undone.
	Undone bool
}

// Decision is the outcome for one review item.
type Decision struct {
	Action  Action  `json:"action"`
	Rule    Rule    `json:"rule"`
	Details Details `json:"details"`
}

// Details is the evidence behind a decision.
type Details struct {
	// Held is why an expired item had been left to a person.
	Held Rule `json:"held,omitempty"`
	// ExpiresAt is when an item left to a person will expire.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	// NeighborID, Score and InBatch describe the matched memory.
	NeighborID  string   `json:"neighbor_id,omitempty"`
	Score       float64  `json:"score,omitempty"`
	InBatch     bool     `json:"in_batch,omitempty"`
	Mode        Mode     `json:"mode,omitempty"`
	PoisonRules []string `json:"poison_rules,omitempty"`
}

// maxExpireDays keeps the expiry arithmetic from overflowing; longer
// periods mean never.
const maxExpireDays = 36500

// Decide applies the rules in order; the first that matches wins.
func Decide(in Input) Decision {
	r := &in.Review
	switch {
	case r.Status != domain.ReviewPending:
		return person(RuleReviewNotPending)
	case in.Undone:
		return person(RuleUndone)
	case in.Since.IsZero() || r.CreatedAt.IsZero() || r.CreatedAt.Before(in.Since):
		return person(RuleBeforeSince)
	case in.Now.IsZero():
		return person(RuleUnknownTime)
	}
	switch r.Op {
	case "add", "update", "archive", "delete", "restore", "unarchive":
	default:
		return person(RuleUnknownOp)
	}
	d := classify(&in)
	if d.Action == Person {
		return expire(&in, d)
	}
	return d
}

func person(r Rule) Decision { return Decision{Action: Person, Rule: r} }

// reviewed returns the memory the review is about, or nil.
func reviewed(in *Input) *domain.Memory {
	m, r := in.Memory, &in.Review
	if m == nil || m.ID == "" || m.ID != r.MemoryID || m.ProjectID != r.ProjectID {
		return nil
	}
	return m
}

// classify requires a known op.
func classify(in *Input) Decision {
	r, m := &in.Review, reviewed(in)
	if m == nil {
		return person(RuleMissingMemory)
	}
	if !m.Status.Valid() || !m.Trust.Valid() || !m.Mode.Valid() || !m.Kind.Valid() {
		return person(RuleUnknownState)
	}
	// 1. Void proposals. A restore targets a deleted memory on purpose.
	switch r.Op {
	case "update", "archive", "delete", "unarchive":
		if m.Status == domain.StatusDeleted {
			return Decision{Action: Reject, Rule: RuleTargetDeleted}
		}
	case "add":
		if m.Status == domain.StatusPending && m.Version == r.BaseVersion &&
			m.ExpiresAt != nil && !m.ExpiresAt.After(in.Now) {
			return Decision{Action: Reject, Rule: RuleMemoryExpired}
		}
	}
	// 2. Safety gate.
	if d, held := gate(r, m); held {
		return d
	}
	// 3-5. New memories.
	if r.Op == "add" {
		return compare(in, m)
	}
	// 6. Changes of existing memories.
	return person(RuleUpdate)
}

// proposal holds what the gate reads from reviews.proposed.
type proposal struct {
	signals         bool
	suggestedPinned bool
	conflict        []string
	supersedes      []string
	poisonFlags     []string
	content         string
	mode            domain.MemoryMode
	scope           domain.Scope
}

// parseProposed reports false for anything but a JSON object made of known
// keys with the expected types.
func parseProposed(raw json.RawMessage) (proposal, bool) {
	var (
		p      proposal
		fields map[string]json.RawMessage
		cats   []string
	)
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return p, false
	}
	for k, v := range fields {
		var dst any
		switch k {
		case "signals":
			p.signals = string(bytes.TrimSpace(v)) == "1"
			continue
		case "suggested_pinned":
			dst = &p.suggestedPinned
		case "conflict":
			dst = &p.conflict
		case "supersedes":
			dst = &p.supersedes
		case "poison_flags":
			dst = &p.poisonFlags
		case "poison_categories":
			dst = &cats
		case "content":
			dst = &p.content
		case "mode":
			dst = &p.mode
		case "scope":
			dst = &p.scope
		case "related", "kind", "status", "version", "expires_at":
			continue
		default:
			return p, false
		}
		if err := json.Unmarshal(v, dst); err != nil {
			return p, false
		}
	}
	p.poisonFlags = append(p.poisonFlags, cats...)
	return p, true
}

// scanTexts lists the texts that are stored or injected with the memory, as
// the write path does, plus the proposed replacements.
func scanTexts(m *domain.Memory, p proposal) []string {
	s := m.Source
	texts := []string{m.Content, s.Excerpt, s.Repo, s.Branch, s.Cwd, s.Harness, p.content}
	for _, sc := range []domain.Scope{m.Scope, p.scope} {
		texts = append(texts, sc.Repos...)
		texts = append(texts, sc.Paths...)
		texts = append(texts, sc.Tags...)
	}
	return texts
}

// gate is section 3.1: held is true if the item must go to a person.
func gate(r *domain.Review, m *domain.Memory) (d Decision, held bool) {
	p, ok := parseProposed(r.Proposed)
	if !ok {
		return person(RuleUnreadable), true
	}
	// The project's poison_defense setting deliberately does not apply here.
	found := poison.Rules(poison.ScanAll(scanTexts(m, p)...))
	var rule Rule
	switch {
	case len(found) > 0 || len(p.poisonFlags) > 0:
		d = person(RulePoison)
		d.Details.PoisonRules = found
		return d, true
	case m.Trust == domain.TrustHuman:
		rule = RuleHumanMemory
	case r.Op != "add" && r.Op != "update":
		rule = RuleDestructive
	case len(p.supersedes) > 0:
		rule = RuleSupersedes
	case len(p.conflict) > 0:
		rule = RuleConflict
	case p.suggestedPinned || m.Mode == domain.ModePinned || p.mode == domain.ModePinned:
		rule = RulePinned
	case r.Op == "add" && m.Status != domain.StatusPending:
		rule = RuleAddNotPending
	case m.Version != r.BaseVersion:
		rule = RuleVersionChanged
	case !p.signals:
		rule = RuleUnsignalled
	default:
		return Decision{}, false
	}
	return person(rule), true
}

func finite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

// compare is rules 3 to 5 for an add that passed the gate.
func compare(in *Input, m *domain.Memory) Decision {
	mode := in.Similar.Mode
	dupAt, conflictAt := KeywordDuplicate, KeywordConflict
	switch mode {
	case ModeKeyword:
	case ModeVector:
		dupAt, conflictAt = in.Thresholds.Dedupe, in.Thresholds.Conflict
		// Written so that NaN fails.
		if !(dupAt > 0 && dupAt <= 1 && conflictAt >= 0 && conflictAt <= 1) {
			return person(RuleSimilarityUnknown)
		}
	default:
		return person(RuleSimilarityUnknown)
	}

	hash := domain.ContentHash(m.Content)
	var dup, changed, similar *Details
	unknown := false
	consider := func(n Neighbor, inBatch bool, dupAt, conflictAt float64) {
		if n.MemoryID == m.ID {
			return
		}
		if !finite(n.Score) {
			unknown = true
			return
		}
		d := &Details{NeighborID: n.MemoryID, Score: n.Score, InBatch: inBatch, Mode: mode}
		better := func(cur *Details) bool { return cur == nil || d.Score > cur.Score }
		switch {
		case n.ContentHash == hash || n.Score >= dupAt && n.SameMaterial:
			if better(dup) {
				dup = d
			}
		case n.Score >= dupAt:
			if better(changed) {
				changed = d
			}
		case n.Score >= conflictAt:
			if better(similar) {
				similar = d
			}
		}
	}
	for _, n := range in.Similar.Neighbors {
		if n.Status == domain.StatusActive {
			consider(n, false, dupAt, conflictAt)
		}
	}
	for _, n := range in.Batch {
		consider(n, true, KeywordDuplicate, KeywordConflict)
	}

	switch {
	case unknown:
		return person(RuleSimilarityUnknown)
	case dup != nil:
		return Decision{Action: Reject, Rule: RuleDuplicate, Details: *dup}
	case changed != nil:
		return Decision{Action: Person, Rule: RuleMaterialChange, Details: *changed}
	case similar != nil:
		return Decision{Action: Person, Rule: RuleSimilar, Details: *similar}
	}
	return Decision{Action: Accept, Rule: RuleNew, Details: Details{Mode: mode}}
}

// expire turns an item that has waited longer than ExpireDays into a
// rejection, or closes it if it is an add whose memory is no longer pending.
func expire(in *Input, d Decision) Decision {
	if in.ExpireDays <= 0 || in.ExpireDays > maxExpireDays {
		return d
	}
	at := in.Review.CreatedAt.Add(time.Duration(in.ExpireDays) * 24 * time.Hour)
	if !in.Now.After(at) {
		d.Details.ExpiresAt = &at
		return d
	}
	out := Decision{Action: Reject, Rule: RuleExpired, Details: d.Details}
	out.Details.Held = d.Rule
	if m := reviewed(in); in.Review.Op == "add" && (m == nil || m.Status != domain.StatusPending) {
		out.Action = Supersede
	}
	return out
}
