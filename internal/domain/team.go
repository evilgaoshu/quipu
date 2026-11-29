package domain

import "time"

// Rank orders roles: owner > admin > member > viewer > none.
func (r Role) Rank() int {
	switch r {
	case RoleOwner:
		return 4
	case RoleAdmin:
		return 3
	case RoleMember:
		return 2
	case RoleViewer:
		return 1
	}
	return 0
}

// CanManageTeam reports whether the role may manage members, invitations
// and team projects (owner and admin).
func (r Role) CanManageTeam() bool { return r == RoleOwner || r == RoleAdmin }

// ParseRole validates a role name.
func ParseRole(s string) (Role, error) {
	r := Role(s)
	if !r.Valid() {
		return "", InvalidFieldf("role", "role %q: want owner|admin|member|viewer", s)
	}
	return r, nil
}

// TeamInvite is a one-time invitation to join a team with a role. The
// invitation code itself is shown only once, when it is created.
type TeamInvite struct {
	ID         string     `json:"id"`
	TeamID     string     `json:"team_id"`
	Prefix     string     `json:"prefix"`
	Role       Role       `json:"role"`
	Note       string     `json:"note,omitempty"`
	CreatedBy  string     `json:"created_by,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	AcceptedBy string     `json:"accepted_by,omitempty"`
	AcceptedAt *time.Time `json:"accepted_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

// InviteState is the derived state of an invitation.
type InviteState string

// Invitation states.
const (
	InvitePending  InviteState = "pending"
	InviteAccepted InviteState = "accepted"
	InviteRevoked  InviteState = "revoked"
	InviteExpired  InviteState = "expired"
)

// State returns the invitation's state at time now.
func (i *TeamInvite) State(now time.Time) InviteState {
	switch {
	case i.AcceptedAt != nil:
		return InviteAccepted
	case i.RevokedAt != nil:
		return InviteRevoked
	case !now.Before(i.ExpiresAt):
		return InviteExpired
	}
	return InvitePending
}
