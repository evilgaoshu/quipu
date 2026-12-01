package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

// Content limits (design §4.1).
const (
	MemorySoftLimit = 1000 // recommended maximum, in characters
	MemoryHardLimit = 4000 // enforced maximum, in characters
	ExcerptLimit    = 2000 // source excerpt maximum, in characters
)

// MemoryKind classifies a memory.
type MemoryKind string

// Memory kinds.
const (
	KindFact       MemoryKind = "fact"
	KindPreference MemoryKind = "preference"
	KindDecision   MemoryKind = "decision"
	KindProcedure  MemoryKind = "procedure"
	KindNote       MemoryKind = "note"
)

// Valid reports whether k is a known kind.
func (k MemoryKind) Valid() bool {
	switch k {
	case KindFact, KindPreference, KindDecision, KindProcedure, KindNote:
		return true
	}
	return false
}

// MemoryMode controls when a memory enters the context (design §4.2).
type MemoryMode string

// Memory modes.
const (
	ModePinned MemoryMode = "pinned" // always injected when scope matches
	ModeAuto   MemoryMode = "auto"   // injected by relevance
	ModeManual MemoryMode = "manual" // only reachable via search
)

// Valid reports whether m is a known mode.
func (m MemoryMode) Valid() bool {
	switch m {
	case ModePinned, ModeAuto, ModeManual:
		return true
	}
	return false
}

// MemoryStatus is the lifecycle state.
type MemoryStatus string

// Memory statuses.
const (
	StatusActive   MemoryStatus = "active"
	StatusPending  MemoryStatus = "pending" // waiting for review
	StatusArchived MemoryStatus = "archived"
	StatusDeleted  MemoryStatus = "deleted" // soft delete
)

// Valid reports whether s is a known status.
func (s MemoryStatus) Valid() bool {
	switch s {
	case StatusActive, StatusPending, StatusArchived, StatusDeleted:
		return true
	}
	return false
}

// Trust is the trust level (design §3.3).
type Trust string

// Trust levels.
const (
	TrustHuman Trust = "human" // created, edited or approved by a person
	TrustAgent Trust = "agent" // written by an agent, not confirmed
)

// Valid reports whether t is a known trust level.
func (t Trust) Valid() bool { return t == TrustHuman || t == TrustAgent }

// AtLeast reports whether t is at least min (human > agent).
func (t Trust) AtLeast(min Trust) bool { return min != TrustHuman || t == TrustHuman }

// Scope narrows where a memory is relevant for injection.
type Scope struct {
	Repos []string `json:"repos,omitempty"`
	Paths []string `json:"paths,omitempty"` // globs
	Tags  []string `json:"tags,omitempty"`
}

// IsZero reports whether the scope is empty (applies everywhere in the project).
func (s Scope) IsZero() bool { return len(s.Repos) == 0 && len(s.Paths) == 0 && len(s.Tags) == 0 }

// Normalize trims, drops empty entries and normalises repos.
func (s Scope) Normalize() Scope {
	clean := func(in []string, f func(string) string) []string {
		var out []string
		seen := map[string]bool{}
		for _, v := range in {
			v = strings.TrimSpace(v)
			if f != nil {
				v = f(v)
			}
			if v == "" || seen[v] {
				continue
			}
			seen[v] = true
			out = append(out, v)
		}
		return out
	}
	return Scope{
		Repos: clean(s.Repos, NormalizeGitRemote),
		Paths: clean(s.Paths, nil),
		Tags:  clean(s.Tags, strings.ToLower),
	}
}

// ExcerptStatus describes why Source.Excerpt is present or absent for the caller.
type ExcerptStatus string

// Excerpt statuses.
const (
	ExcerptAvailable  ExcerptStatus = "available"
	ExcerptExpired    ExcerptStatus = "expired"
	ExcerptRestricted ExcerptStatus = "restricted"
)

// Source is a memory's provenance.
type Source struct {
	AgentID   string `json:"agent_id,omitempty"`
	AgentName string `json:"agent_name,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	// SessionAccessible reports whether the caller has permission to read
	// the source session (GET /v1/sessions/{session_id}). Derived at read time.
	SessionAccessible bool   `json:"session_accessible,omitempty"`
	Harness           string `json:"harness,omitempty"`
	Repo              string `json:"repo,omitempty"`
	Branch            string `json:"branch,omitempty"`
	Commit            string `json:"commit,omitempty"`
	Cwd               string `json:"cwd,omitempty"`
	Excerpt           string `json:"excerpt,omitempty"`
	// ExcerptStatus explains the state of Excerpt when an excerpt was
	// recorded ("available", "expired", or "restricted"). Derived at read time.
	ExcerptStatus ExcerptStatus `json:"excerpt_status,omitempty"`
	// ExcerptExpiresAt is when a session-backed excerpt expires under the
	// capture retention policy. Internal storage metadata.
	ExcerptExpiresAt *time.Time `json:"-"`
}

// Memory is a single short, self-contained statement.
type Memory struct {
	ID          string       `json:"id"`
	ProjectID   string       `json:"project_id"`
	Content     string       `json:"content"`
	ContentHash string       `json:"content_hash"`
	Kind        MemoryKind   `json:"kind"`
	Mode        MemoryMode   `json:"mode"`
	Status      MemoryStatus `json:"status"`
	Trust       Trust        `json:"trust"`
	Scope       Scope        `json:"scope"`
	Source      Source       `json:"source"`
	CreatedBy   Actor        `json:"created_by"`
	Version     int          `json:"version"`
	UseCount    int          `json:"use_count"`
	LastUsedAt  *time.Time   `json:"last_used_at,omitempty"`
	ExpiresAt   *time.Time   `json:"expires_at,omitempty"`
	CreatedAt   time.Time    `json:"created_at"`
	UpdatedAt   time.Time    `json:"updated_at"`
	DeletedAt   *time.Time   `json:"deleted_at,omitempty"`
	// Redactions lists the types of secrets that were removed from Content
	// or Source.Excerpt before storing ("[REDACTED:<type>]" markers). It is
	// derived from the stored text, not a column.
	Redactions []string `json:"redactions,omitempty"`
	// PromotedFrom is set on a memory created by promoting another memory
	// into a team project (design §3.4); PromotedTo lists the copies made
	// from this memory. Both are derived from memory_promotions.
	PromotedFrom *PromotionRef  `json:"promoted_from,omitempty"`
	PromotedTo   []PromotionRef `json:"promoted_to,omitempty"`
	// Stale marks an active mode=auto memory that has not been used or
	// changed for the project's decay_days (Policy.Stale). Derived.
	Stale bool `json:"stale,omitempty"`
	// SupersededBy lists the memories that replace this one (relations of
	// type supersedes whose source is active or archived). A superseded
	// memory is not injected and is ranked down in search. Derived.
	SupersededBy []string `json:"superseded_by,omitempty"`
}

// ClearDerived resets the fields computed at read time that do not belong
// in version snapshots (stale, superseded_by, derived source display fields).
func (m *Memory) ClearDerived() {
	m.Stale = false
	m.SupersededBy = nil
	m.Source.AgentName = ""
	m.Source.SessionAccessible = false
	m.Source.ExcerptStatus = ""
}

// RelationType is the type of a memory relation (design §4.4).
type RelationType string

// Relation types.
const (
	// RelSupersedes: from replaces to; to stops being injected and is
	// ranked down in search while from is active or archived.
	RelSupersedes RelationType = "supersedes"
	// RelRelated: an informational link.
	RelRelated RelationType = "related"
	// RelContradicts: the two memories disagree; a person should decide.
	RelContradicts RelationType = "contradicts"
)

// Valid reports whether t is a known relation type.
func (t RelationType) Valid() bool {
	return t == RelSupersedes || t == RelRelated || t == RelContradicts
}

// Relation is a directed link between two memories.
type Relation struct {
	FromID    string       `json:"from_id"`
	ToID      string       `json:"to_id"`
	Type      RelationType `json:"type"`
	CreatedBy Actor        `json:"created_by"`
	Note      string       `json:"note,omitempty"`
	CreatedAt time.Time    `json:"created_at"`
}

// RelationNoteLimit bounds Relation.Note, in characters.
const RelationNoteLimit = 500

// PromotionRef points at the other side of a promotion.
type PromotionRef struct {
	MemoryID  string    `json:"memory_id"`
	ProjectID string    `json:"project_id"`
	At        time.Time `json:"at"`
	Actor     Actor     `json:"actor"`
}

// VersionOp is the operation recorded in memory_versions.
type VersionOp string

// Version operations.
const (
	OpCreate  VersionOp = "create"
	OpUpdate  VersionOp = "update"
	OpArchive VersionOp = "archive"
	OpRestore VersionOp = "restore"
	OpDelete  VersionOp = "delete"
	OpApprove VersionOp = "approve"
	OpConfirm VersionOp = "confirm" // trust raised to human without other changes
	OpReject  VersionOp = "reject"  // a pending (proposed) memory was rejected in review
)

// MemoryVersion is an immutable snapshot taken after a change.
type MemoryVersion struct {
	ID        string    `json:"id"`
	MemoryID  string    `json:"memory_id"`
	Version   int       `json:"version"`
	Op        VersionOp `json:"op"`
	Snapshot  Memory    `json:"snapshot"`
	Actor     Actor     `json:"actor"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
}

// ReviewStatus is the state of a review item.
type ReviewStatus string

// Review statuses.
const (
	ReviewPending    ReviewStatus = "pending"
	ReviewApproved   ReviewStatus = "approved"
	ReviewRejected   ReviewStatus = "rejected"
	ReviewSuperseded ReviewStatus = "superseded"
)

// Review is a proposed change waiting for a human decision.
type Review struct {
	ID           string          `json:"id"`
	ProjectID    string          `json:"project_id"`
	MemoryID     string          `json:"memory_id,omitempty"`
	Op           string          `json:"op"` // add | update | archive | delete | restore
	Proposed     json.RawMessage `json:"proposed"`
	BaseVersion  int             `json:"base_version,omitempty"`
	Proposer     Actor           `json:"proposer"`
	SessionID    string          `json:"session_id,omitempty"`
	Reason       string          `json:"reason"`
	Status       ReviewStatus    `json:"status"`
	DecidedBy    string          `json:"decided_by,omitempty"`
	DecidedAt    *time.Time      `json:"decided_at,omitempty"`
	DecisionNote string          `json:"decision_note,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
	// Supersede is how an approved add review with proposed supersedes was
	// decided (true: recorded as supersedes, false: as related); nil
	// otherwise. Shown in the ReviewView only.
	Supersede *bool `json:"-"`
}

// NormalizeContent trims and validates memory content.
func NormalizeContent(s string) (string, error) {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	if s == "" {
		return "", InvalidFieldf("content", "content must not be empty")
	}
	if n := utf8.RuneCountInString(s); n > MemoryHardLimit {
		return "", InvalidFieldf("content", "content is %d characters; the limit is %d", n, MemoryHardLimit)
	}
	if !utf8.ValidString(s) {
		return "", InvalidFieldf("content", "content must be valid UTF-8")
	}
	return s, nil
}

// ContentHash returns the SHA-256 hex digest of content with whitespace
// collapsed and case folded, for exact-duplicate detection.
func ContentHash(content string) string {
	norm := strings.ToLower(strings.Join(strings.Fields(content), " "))
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:])
}

// NormalizeCommit trims, lowercases and validates a git commit SHA (4-64
// hexadecimal characters). An empty string is allowed and returned as "".
func NormalizeCommit(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "", nil
	}
	if len(s) < 4 || len(s) > 64 {
		return "", InvalidFieldf("source.commit", "commit must be 4 to 64 hexadecimal characters")
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return "", InvalidFieldf("source.commit", "commit must be hexadecimal")
		}
	}
	return s, nil
}

// TruncateRunes shortens s to at most n characters.
func TruncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}
