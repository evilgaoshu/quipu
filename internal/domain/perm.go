package domain

import (
	"encoding/json"
	"strings"
)

// Perm is a set of agent permission bits on a project.
type Perm uint8

// Permission bits (design §3.1).
const (
	PermRead     Perm = 1 << iota // search and read on demand
	PermInject                    // automatically injected by hooks
	PermWrite                     // create memories
	PermUpdate                    // modify / archive / restore memories
	PermDelete                    // soft-delete memories
	PermSessions                  // read session summaries of the same user's other agents in a project (Experimental)

	PermNone Perm = 0
	// PermAll is the expansion of "all". It intentionally excludes opt-in
	// permissions such as PermSessions so existing "all" grants do not
	// silently gain them.
	PermAll = PermRead | PermInject | PermWrite | PermUpdate | PermDelete
	// PermValid is the set of every defined permission bit, used to validate
	// inputs and represent uncapped permissions (e.g. non-OAuth principals and
	// owner/admin/system ceilings).
	PermValid = PermAll | PermSessions
)

// AllPerms lists every single permission bit in canonical order.
var AllPerms = []Perm{PermRead, PermInject, PermWrite, PermUpdate, PermDelete, PermSessions}

var permNames = map[Perm]string{
	PermRead:     "read",
	PermInject:   "inject",
	PermWrite:    "write",
	PermUpdate:   "update",
	PermDelete:   "delete",
	PermSessions: "sessions",
}

// Has reports whether p contains every bit in q.
func (p Perm) Has(q Perm) bool { return p&q == q }

// Intersect returns p ∩ q.
func (p Perm) Intersect(q Perm) Perm { return p & q }

// Strings returns the permission names in canonical order.
func (p Perm) Strings() []string {
	out := []string{}
	for _, b := range AllPerms {
		if p&b != 0 {
			out = append(out, permNames[b])
		}
	}
	return out
}

func (p Perm) String() string {
	if p == PermNone {
		return "none"
	}
	return strings.Join(p.Strings(), ",")
}

// ParsePerm parses a single permission name.
func ParsePerm(s string) (Perm, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	for b, n := range permNames {
		if n == s {
			return b, nil
		}
	}
	return 0, Invalidf("unknown permission %q (want read|inject|write|update|delete|sessions)", s)
}

// ParsePerms parses a list of names. "all" expands to PermAll (and excludes
// opt-in permissions such as sessions).
func ParsePerms(names []string) (Perm, error) {
	var p Perm
	for _, n := range names {
		if strings.EqualFold(strings.TrimSpace(n), "all") {
			p |= PermAll
			continue
		}
		if strings.TrimSpace(n) == "" {
			continue
		}
		b, err := ParsePerm(n)
		if err != nil {
			return 0, err
		}
		p |= b
	}
	return p, nil
}

// KnownPerms is the lenient counterpart of ParsePerms for clients decoding
// server responses: names this version does not know (added by a newer
// server) are ignored instead of failing the whole response.
func KnownPerms(names []string) Perm {
	var p Perm
	for _, n := range names {
		if b, err := ParsePerms([]string{n}); err == nil {
			p |= b
		}
	}
	return p
}

// ParsePermList parses a comma-separated list such as "read,inject".
func ParsePermList(s string) (Perm, error) { return ParsePerms(strings.Split(s, ",")) }

// MarshalJSON encodes the set as a JSON array of names.
func (p Perm) MarshalJSON() ([]byte, error) { return json.Marshal(p.Strings()) }

// UnmarshalJSON decodes a JSON array of names.
func (p *Perm) UnmarshalJSON(b []byte) error {
	var names []string
	if err := json.Unmarshal(b, &names); err != nil {
		return Invalidf("permissions must be an array of strings")
	}
	v, err := ParsePerms(names)
	if err != nil {
		return err
	}
	*p = v
	return nil
}
