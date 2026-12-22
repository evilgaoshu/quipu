package domain

import (
	"strings"
	"time"
	"unicode/utf8"
)

// ActorType identifies who performed an action.
type ActorType string

// Actor types.
const (
	ActorUser   ActorType = "user"
	ActorAgent  ActorType = "agent"
	ActorSystem ActorType = "system"
)

// Actor is a (type, id) pair recorded in versions, reviews and the audit log.
type Actor struct {
	Type ActorType `json:"type"`
	ID   string    `json:"id"`
}

// Principal is the authenticated caller of a request.
//
//   - Agent principals come from an API key (Bearer qp_...). UserID is the
//     agent's owner; permissions are Grant ∩ the owner's role.
//   - User principals come from a Web session or the local CLI; permissions
//     are the user's role permissions.
type Principal struct {
	Type      ActorType `json:"type"`
	UserID    string    `json:"user_id"`
	Username  string    `json:"username,omitempty"`
	IsAdmin   bool      `json:"is_admin,omitempty"`
	AgentID   string    `json:"agent_id,omitempty"`
	AgentName string    `json:"agent_name,omitempty"`
	KeyID     string    `json:"key_id,omitempty"`
	// OAuthGrantID is set when the agent authenticated with an OAuth access
	// token (internal/oauth); OAuthScope then caps its permissions on every
	// project (effective = Grant ∩ role ∩ OAuthScope).
	OAuthGrantID string `json:"-"`
	OAuthScope   Perm   `json:"-"`
}

// PermCap returns the cap an OAuth token puts on the principal's
// permissions, or PermValid (no cap) when it has none.
func (p *Principal) PermCap() Perm {
	if p == nil || p.OAuthGrantID == "" {
		return PermValid
	}
	return p.OAuthScope
}

// IsAgent reports whether the principal is an agent.
func (p *Principal) IsAgent() bool { return p != nil && p.Type == ActorAgent }

// IsUser reports whether the principal is a user.
func (p *Principal) IsUser() bool { return p != nil && p.Type == ActorUser }

// Actor returns the actor recorded for changes made by this principal.
func (p *Principal) Actor() Actor {
	if p.Type == ActorAgent {
		return Actor{Type: ActorAgent, ID: p.AgentID}
	}
	if p.Type == ActorSystem {
		return Actor{Type: ActorSystem, ID: p.UserID}
	}
	return Actor{Type: ActorUser, ID: p.UserID}
}

// SystemPrincipal is used for internal jobs; it bypasses authorization and
// must never be derived from request input.
func SystemPrincipal() *Principal { return &Principal{Type: ActorSystem} }

// User is a person.
type User struct {
	ID          string     `json:"id"`
	Username    string     `json:"username"`
	DisplayName string     `json:"display_name"`
	Email       string     `json:"email,omitempty"`
	IsAdmin     bool       `json:"is_admin"`
	HasPassword bool       `json:"has_password"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	DisabledAt  *time.Time `json:"disabled_at,omitempty"`
	// MustChangePassword is set while the user signs in with a password
	// someone else chose (quipu init, an administrator); the Web UI then
	// only allows changing it.
	MustChangePassword bool `json:"must_change_password,omitempty"`
	// TOTPEnabled reports a confirmed two-factor authenticator.
	TOTPEnabled bool `json:"totp_enabled,omitempty"`
}

// Role is a team member role.
type Role string

// Team roles (design §3.2).
const (
	RoleOwner  Role = "owner"
	RoleAdmin  Role = "admin"
	RoleMember Role = "member"
	RoleViewer Role = "viewer"
)

// Valid reports whether r is a known role.
func (r Role) Valid() bool {
	switch r {
	case RoleOwner, RoleAdmin, RoleMember, RoleViewer:
		return true
	}
	return false
}

// Team is a group of users.
type Team struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	ArchivedAt  *time.Time `json:"archived_at,omitempty"`
}

// TeamMember is a user's membership in a team.
type TeamMember struct {
	TeamID    string    `json:"team_id"`
	UserID    string    `json:"user_id"`
	Role      Role      `json:"role"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Agent is a client identity owned by a user ("Claude Code on my laptop").
type Agent struct {
	ID          string     `json:"id"`
	UserID      string     `json:"user_id"`
	Name        string     `json:"name"`
	Harness     string     `json:"harness"`
	Description string     `json:"description"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	DisabledAt  *time.Time `json:"disabled_at,omitempty"`
}

// APIKey is the stored (non-secret) part of an agent API key.
type APIKey struct {
	ID         string     `json:"id"`
	AgentID    string     `json:"agent_id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

// Active reports whether the key can authenticate at time now.
func (k *APIKey) Active(now time.Time) bool {
	if k.RevokedAt != nil {
		return false
	}
	return k.ExpiresAt == nil || now.Before(*k.ExpiresAt)
}

// Grant is an agent's permission set on a project.
type Grant struct {
	AgentID   string    `json:"agent_id"`
	ProjectID string    `json:"project_id"`
	Perms     Perm      `json:"perms"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ValidateName checks a short display name (user, agent, project, team).
func ValidateName(what, name string) (string, error) {
	name = strings.TrimSpace(name)
	field := "name"
	if what == "user" {
		field = "username"
	}
	if name == "" {
		return "", InvalidFieldf(field, "%s name must not be empty", what)
	}
	if utf8.RuneCountInString(name) > 100 {
		return "", InvalidFieldf(field, "%s name must be at most 100 characters", what)
	}
	if strings.ContainsAny(name, "\x00\r\n\t") {
		return "", InvalidFieldf(field, "%s name must not contain control characters", what)
	}
	return name, nil
}
