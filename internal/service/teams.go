package service

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Invitation lifetimes.
const (
	DefaultInviteTTL = 7 * 24 * time.Hour
	MaxInviteTTL     = 30 * 24 * time.Hour
	// InvitePrefix marks invitation codes.
	InvitePrefix      = "qi_"
	invitePrefixChars = 11 // "qi_" + 8 characters, stored for display
)

// TeamService manages teams, members (roles owner/admin/member/viewer) and
// invitations (design §2, §3.2).
//
// Team management (members, invitations, rename, archival) is for team
// owners and admins; instance administrators may manage any team (for
// recovery, e.g. when the last owner left the company) but, like everybody
// else, only reach the team's memories through a membership. Only owners can
// grant, change or remove the owner role, and the last owner of a team can
// neither leave nor be demoted.
type TeamService struct {
	base
	users *UserService
}

// NewTeamService builds a TeamService (wired by app.initTeams).
func NewTeamService(st *store.Store, az *authz.Authorizer, log *slog.Logger, users *UserService) *TeamService {
	if log == nil {
		log = slog.Default()
	}
	return &TeamService{base: base{st: st, az: az, log: log}, users: users}
}

// TeamView is a team as seen by the caller.
type TeamView struct {
	domain.Team
	// Role is the caller's role ("" when the caller is an instance admin
	// who is not a member).
	Role        domain.Role `json:"role,omitempty"`
	MemberCount int         `json:"member_count"`
	// CanManage: the caller may manage members, invitations and team projects.
	CanManage bool `json:"can_manage"`
}

// MemberView is a team member.
type MemberView struct {
	TeamID      string      `json:"team_id"`
	UserID      string      `json:"user_id"`
	Username    string      `json:"username"`
	DisplayName string      `json:"display_name"`
	Role        domain.Role `json:"role"`
	Disabled    bool        `json:"disabled,omitempty"`
	CreatedAt   time.Time   `json:"created_at"`
	UpdatedAt   time.Time   `json:"updated_at"`
}

// teamRole is the caller's effective management role on a team: their
// membership role, or owner-equivalent for the system and instance admins.
// visible is false when the team must be reported as not found.
func (s *TeamService) teamRole(ctx context.Context, q *store.Q, p *domain.Principal, teamID string) (role domain.Role, member, visible bool, err error) {
	if p.Type == domain.ActorSystem {
		return domain.RoleOwner, false, true, nil
	}
	r, ok, err := q.TeamMemberRole(ctx, teamID, p.UserID)
	if err != nil {
		return "", false, false, err
	}
	if ok {
		return r, true, true, nil
	}
	if p.IsAdmin {
		return domain.RoleOwner, false, true, nil
	}
	return "", false, false, nil
}

// loadTeam returns the team and the caller's role, or not found.
func (s *TeamService) loadTeam(ctx context.Context, q *store.Q, p *domain.Principal, teamID string) (*domain.Team, domain.Role, bool, error) {
	if err := requireUser(p); err != nil {
		return nil, "", false, err
	}
	t, err := q.GetTeam(ctx, teamID)
	if err != nil {
		return nil, "", false, err
	}
	role, member, visible, err := s.teamRole(ctx, q, p, teamID)
	if err != nil {
		return nil, "", false, err
	}
	if !visible {
		return nil, "", false, domain.NotFoundf("team not found")
	}
	return t, role, member, nil
}

func (s *TeamService) requireManage(ctx context.Context, q *store.Q, p *domain.Principal, teamID string) (*domain.Team, domain.Role, error) {
	t, role, _, err := s.loadTeam(ctx, q, p, teamID)
	if err != nil {
		return nil, "", err
	}
	if !role.CanManageTeam() {
		return nil, "", domain.Forbiddenf("only team owners and admins can do this")
	}
	return t, role, nil
}

// CheckManage reports whether p may manage members and invitations of teamID.
// Agents get 403 forbidden, non-members get 404 not_found, non-managers get
// 403 forbidden. Used by HTTP handlers to run authorization before step-up.
func (s *TeamService) CheckManage(ctx context.Context, p *domain.Principal, teamID string) error {
	_, _, err := s.requireManage(ctx, s.st.Q, p, teamID)
	return err
}

// CheckMemberRemoval reports whether p is allowed to remove userID from teamID
// (members may remove themselves; otherwise team owners/admins or instance
// admins, and only owners may remove owners). Used by HTTP handlers to run
// authorization before step-up.
func (s *TeamService) CheckMemberRemoval(ctx context.Context, p *domain.Principal, teamID, userID string) error {
	_, actor, _, err := s.loadTeam(ctx, s.st.Q, p, teamID)
	if err != nil {
		return err
	}
	m, err := s.st.Q.GetTeamMember(ctx, teamID, userID)
	if err != nil {
		return err
	}
	self := p.Type == domain.ActorUser && p.UserID == userID
	if !self {
		if err := checkRoleChange(actor, m.Role, ""); err != nil {
			return err
		}
	}
	return nil
}

func (s *TeamService) view(ctx context.Context, q *store.Q, p *domain.Principal, t *domain.Team) (*TeamView, error) {
	role, member, _, err := s.teamRole(ctx, q, p, t.ID)
	if err != nil {
		return nil, err
	}
	counts, err := q.CountTeamMembers(ctx, []string{t.ID})
	if err != nil {
		return nil, err
	}
	v := &TeamView{Team: *t, MemberCount: counts[t.ID], CanManage: role.CanManageTeam()}
	if member {
		v.Role = role
	}
	return v, nil
}

// CreateTeamInput describes a new team.
type CreateTeamInput struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// Create creates a team; the calling user becomes its owner. Any user may
// create a team; agents may not.
func (s *TeamService) Create(ctx context.Context, p *domain.Principal, in CreateTeamInput) (*TeamView, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	if p.Type == domain.ActorSystem {
		return nil, domain.Invalidf("teams are created by a user, who becomes the owner")
	}
	name, err := domain.ValidateName("team", in.Name)
	if err != nil {
		return nil, err
	}
	now := domain.Now()
	t := &domain.Team{ID: domain.NewID(), Name: name, Description: strings.TrimSpace(in.Description), CreatedAt: now, UpdatedAt: now}
	var out *TeamView
	err = s.st.InTx(ctx, func(q *store.Q) error {
		if err := q.CreateTeam(ctx, t); err != nil {
			if errors.Is(err, domain.ErrConflict) {
				return domain.Conflictf("a team named %q already exists", name)
			}
			return err
		}
		if err := q.PutTeamMember(ctx, &domain.TeamMember{TeamID: t.ID, UserID: p.UserID, Role: domain.RoleOwner, CreatedAt: now, UpdatedAt: now}); err != nil {
			return err
		}
		if err := s.audit(ctx, q, p, "team.create", "team", t.ID, "", map[string]any{"name": name}); err != nil {
			return err
		}
		out = &TeamView{Team: *t, Role: domain.RoleOwner, MemberCount: 1, CanManage: true}
		return nil
	})
	return out, err
}

// List returns the caller's teams (archived included). With all=true an
// instance administrator gets every team.
func (s *TeamService) List(ctx context.Context, p *domain.Principal, all bool) ([]*TeamView, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	var (
		roles = map[string]domain.Role{}
		teams []*domain.Team
		err   error
	)
	if p.Type != domain.ActorSystem {
		if roles, err = s.st.UserTeamRolesAll(ctx, p.UserID); err != nil {
			return nil, err
		}
	}
	if all && (p.IsAdmin || p.Type == domain.ActorSystem) {
		teams, err = s.st.ListTeams(ctx, nil, true)
	} else {
		ids := make([]string, 0, len(roles))
		for id := range roles {
			ids = append(ids, id)
		}
		teams, err = s.st.ListTeams(ctx, ids, true)
	}
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(teams))
	for i, t := range teams {
		ids[i] = t.ID
	}
	counts, err := s.st.CountTeamMembers(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]*TeamView, 0, len(teams))
	for _, t := range teams {
		role := roles[t.ID]
		v := &TeamView{Team: *t, Role: role, MemberCount: counts[t.ID], CanManage: role.CanManageTeam()}
		if p.IsAdmin || p.Type == domain.ActorSystem {
			v.CanManage = true
		}
		out = append(out, v)
	}
	return out, nil
}

// Get returns a team visible to the caller (members and instance admins).
func (s *TeamService) Get(ctx context.Context, p *domain.Principal, id string) (*TeamView, error) {
	t, _, _, err := s.loadTeam(ctx, s.st.Q, p, id)
	if err != nil {
		return nil, err
	}
	return s.view(ctx, s.st.Q, p, t)
}

// UpdateTeamInput holds optional changes.
type UpdateTeamInput struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
}

// Update renames a team or changes its description. Owners and admins.
func (s *TeamService) Update(ctx context.Context, p *domain.Principal, id string, in UpdateTeamInput) (*TeamView, error) {
	if in.Name == nil && in.Description == nil {
		return nil, domain.Invalidf("nothing to update (name, description)")
	}
	var out *TeamView
	err := s.st.InTx(ctx, func(q *store.Q) error {
		t, _, err := s.requireManage(ctx, q, p, id)
		if err != nil {
			return err
		}
		meta := map[string]any{}
		if in.Name != nil {
			name, err := domain.ValidateName("team", *in.Name)
			if err != nil {
				return err
			}
			if name != t.Name {
				meta["name"] = []string{t.Name, name}
			}
			t.Name = name
		}
		if in.Description != nil {
			t.Description = strings.TrimSpace(*in.Description)
			meta["description_changed"] = true
		}
		t.UpdatedAt = domain.Now()
		if err := q.UpdateTeam(ctx, t); err != nil {
			if errors.Is(err, domain.ErrConflict) {
				return domain.Conflictf("a team named %q already exists", t.Name)
			}
			return err
		}
		if err := s.audit(ctx, q, p, "team.update", "team", t.ID, "", meta); err != nil {
			return err
		}
		out, err = s.view(ctx, q, p, t)
		return err
	})
	return out, err
}

// Archive archives (or unarchives) a team. While archived nobody, members
// included, has any permission on its projects. Owners only.
func (s *TeamService) Archive(ctx context.Context, p *domain.Principal, id string, archived bool) (*TeamView, error) {
	var out *TeamView
	err := s.st.InTx(ctx, func(q *store.Q) error {
		t, role, _, err := s.loadTeam(ctx, q, p, id)
		if err != nil {
			return err
		}
		if role != domain.RoleOwner {
			return domain.Forbiddenf("only team owners can archive a team")
		}
		now := domain.Now()
		action := "team.unarchive"
		if archived {
			action = "team.archive"
			if t.ArchivedAt == nil {
				t.ArchivedAt = &now
			}
		} else {
			t.ArchivedAt = nil
		}
		t.UpdatedAt = now
		if err := q.UpdateTeam(ctx, t); err != nil {
			return err
		}
		if err := s.audit(ctx, q, p, action, "team", t.ID, "", nil); err != nil {
			return err
		}
		out, err = s.view(ctx, q, p, t)
		return err
	})
	return out, err
}

// Delete deletes a team without projects (members and invitations go with
// it). Teams with projects must be archived instead. Owners only.
func (s *TeamService) Delete(ctx context.Context, p *domain.Principal, id string) error {
	return s.st.InTx(ctx, func(q *store.Q) error {
		t, role, _, err := s.loadTeam(ctx, q, p, id)
		if err != nil {
			return err
		}
		if role != domain.RoleOwner {
			return domain.Forbiddenf("only team owners can delete a team")
		}
		n, err := q.CountTeamProjects(ctx, id)
		if err != nil {
			return err
		}
		if n > 0 {
			return domain.Conflictf("team %q still has %d project(s); archive the team instead", t.Name, n)
		}
		if err := q.DeleteTeam(ctx, id); err != nil {
			return err
		}
		return s.audit(ctx, q, p, "team.delete", "team", id, "", map[string]any{"name": t.Name})
	})
}

// Members lists a team's members. Any member (and instance admins) may.
func (s *TeamService) Members(ctx context.Context, p *domain.Principal, teamID string) ([]MemberView, error) {
	if _, _, _, err := s.loadTeam(ctx, s.st.Q, p, teamID); err != nil {
		return nil, err
	}
	rows, err := s.st.ListTeamMembers(ctx, teamID)
	if err != nil {
		return nil, err
	}
	out := make([]MemberView, 0, len(rows))
	for _, r := range rows {
		out = append(out, memberView(r))
	}
	return out, nil
}

func memberView(r store.MemberRow) MemberView {
	return MemberView{TeamID: r.TeamID, UserID: r.UserID, Username: r.User.Username, DisplayName: r.User.DisplayName,
		Role: r.Role, Disabled: r.User.DisabledAt != nil, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

func (s *TeamService) member(ctx context.Context, q *store.Q, teamID, userID string) (MemberView, error) {
	rows, err := q.ListTeamMembers(ctx, teamID)
	if err != nil {
		return MemberView{}, err
	}
	for _, r := range rows {
		if r.UserID == userID {
			return memberView(r), nil
		}
	}
	return MemberView{}, domain.NotFoundf("team member not found")
}

// checkRoleChange enforces who may give or take which role.
func checkRoleChange(actor domain.Role, from, to domain.Role) error {
	if !actor.CanManageTeam() {
		return domain.Forbiddenf("only team owners and admins can manage members")
	}
	if (from == domain.RoleOwner || to == domain.RoleOwner) && actor != domain.RoleOwner {
		return domain.Forbiddenf("only team owners can grant, change or remove the owner role")
	}
	return nil
}

// AddMember adds an existing user (id or username) with a role.
func (s *TeamService) AddMember(ctx context.Context, p *domain.Principal, teamID, userRef string, role domain.Role) (*MemberView, error) {
	if !role.Valid() {
		return nil, domain.InvalidFieldf("role", "role %q: want owner|admin|member|viewer", role)
	}
	var out MemberView
	err := s.st.InTx(ctx, func(q *store.Q) error {
		_, actor, err := s.requireManage(ctx, q, p, teamID)
		if err != nil {
			return err
		}
		if err := checkRoleChange(actor, "", role); err != nil {
			return err
		}
		u, err := findUser(ctx, q, userRef)
		if err != nil {
			return domain.WithField(err, "user")
		}
		if u.DisabledAt != nil {
			return domain.InvalidFieldf("user", "user %s is disabled", u.Username)
		}
		if _, ok, err := q.TeamMemberRole(ctx, teamID, u.ID); err != nil {
			return err
		} else if ok {
			return domain.Conflictf("%s is already a member; change the role instead", u.Username)
		}
		now := domain.Now()
		if err := q.PutTeamMember(ctx, &domain.TeamMember{TeamID: teamID, UserID: u.ID, Role: role, CreatedAt: now, UpdatedAt: now}); err != nil {
			return err
		}
		if err := s.audit(ctx, q, p, "team.member.add", "team", teamID, "", map[string]any{"user_id": u.ID, "username": u.Username, "role": role}); err != nil {
			return err
		}
		out, err = s.member(ctx, q, teamID, u.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func findUser(ctx context.Context, q *store.Q, ref string) (*domain.User, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, domain.Invalidf("user is required")
	}
	u, err := q.GetUser(ctx, ref)
	if err == nil {
		return u, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}
	u, err = q.GetUserByUsername(ctx, ref)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, domain.NotFoundf("user %q not found", ref)
	}
	return u, err
}

// SetRole changes a member's role.
func (s *TeamService) SetRole(ctx context.Context, p *domain.Principal, teamID, userID string, role domain.Role) (*MemberView, error) {
	if !role.Valid() {
		return nil, domain.InvalidFieldf("role", "role %q: want owner|admin|member|viewer", role)
	}
	var out MemberView
	err := s.st.InTx(ctx, func(q *store.Q) error {
		_, actor, err := s.requireManage(ctx, q, p, teamID)
		if err != nil {
			return err
		}
		m, err := q.GetTeamMember(ctx, teamID, userID)
		if err != nil {
			return err
		}
		if err := checkRoleChange(actor, m.Role, role); err != nil {
			return err
		}
		if m.Role == role {
			out, err = s.member(ctx, q, teamID, userID)
			return err
		}
		if m.Role == domain.RoleOwner {
			if err := s.requireAnotherOwner(ctx, q, teamID); err != nil {
				return err
			}
		}
		prev := m.Role
		m.Role, m.UpdatedAt = role, domain.Now()
		if err := q.PutTeamMember(ctx, m); err != nil {
			return err
		}
		if err := s.audit(ctx, q, p, "team.member.role", "team", teamID, "", map[string]any{"user_id": userID, "role": []domain.Role{prev, role}}); err != nil {
			return err
		}
		out, err = s.member(ctx, q, teamID, userID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *TeamService) requireAnotherOwner(ctx context.Context, q *store.Q, teamID string) error {
	n, err := q.CountTeamRole(ctx, teamID, domain.RoleOwner)
	if err != nil {
		return err
	}
	if n <= 1 {
		return domain.Conflictf("a team must keep at least one owner; make someone else owner first")
	}
	return nil
}

// RemoveMember removes a member. Members may remove themselves (leave);
// otherwise owners/admins (owners for owners). The removed user's agents
// lose access to the team's projects immediately, and their grants on those
// projects are deleted so that re-joining does not silently restore them.
func (s *TeamService) RemoveMember(ctx context.Context, p *domain.Principal, teamID, userID string) error {
	return s.st.InTx(ctx, func(q *store.Q) error {
		_, actor, _, err := s.loadTeam(ctx, q, p, teamID)
		if err != nil {
			return err
		}
		m, err := q.GetTeamMember(ctx, teamID, userID)
		if err != nil {
			return err
		}
		self := p.Type == domain.ActorUser && p.UserID == userID
		if !self {
			if err := checkRoleChange(actor, m.Role, ""); err != nil {
				return err
			}
		}
		if m.Role == domain.RoleOwner {
			if err := s.requireAnotherOwner(ctx, q, teamID); err != nil {
				return err
			}
		}
		if err := q.RemoveTeamMember(ctx, teamID, userID); err != nil {
			return err
		}
		n, err := q.DeleteAgentGrantsInTeam(ctx, teamID, userID)
		if err != nil {
			return err
		}
		action := "team.member.remove"
		if self {
			action = "team.member.leave"
		}
		return s.audit(ctx, q, p, action, "team", teamID, "", map[string]any{"user_id": userID, "role": m.Role, "grants_removed": n})
	})
}

// ---- invitations ----

// InviteView is an invitation with its derived state.
type InviteView struct {
	domain.TeamInvite
	State domain.InviteState `json:"state"`
}

// CreatedInvite is returned once when an invitation is created; Code is the
// plaintext invitation code.
type CreatedInvite struct {
	InviteView
	Code string `json:"code"`
}

// CreateInviteInput describes an invitation.
type CreateInviteInput struct {
	Role domain.Role `json:"role,omitempty"` // default member
	// ExpiresIn is the lifetime (default 7 days, at most 30 days).
	ExpiresIn time.Duration `json:"-"`
	Note      string        `json:"note,omitempty"`
}

// CreateInvite issues a one-time invitation code. Owners and admins; only
// owners can invite owners.
func (s *TeamService) CreateInvite(ctx context.Context, p *domain.Principal, teamID string, in CreateInviteInput) (*CreatedInvite, error) {
	if in.Role == "" {
		in.Role = domain.RoleMember
	}
	if !in.Role.Valid() {
		return nil, domain.InvalidFieldf("role", "role %q: want owner|admin|member|viewer", in.Role)
	}
	ttl := in.ExpiresIn
	if ttl == 0 {
		ttl = DefaultInviteTTL
	}
	if ttl < time.Minute || ttl > MaxInviteTTL {
		return nil, domain.InvalidFieldf("expires_in_hours", "invitations must expire within 1 minute to %d days", int(MaxInviteTTL.Hours()/24))
	}
	code, err := randomToken(InvitePrefix)
	if err != nil {
		return nil, err
	}
	now := domain.Now()
	inv := &domain.TeamInvite{ID: domain.NewID(), TeamID: teamID, Prefix: code[:invitePrefixChars], Role: in.Role,
		Note: domain.TruncateRunes(strings.TrimSpace(in.Note), 200), CreatedAt: now, ExpiresAt: now.Add(ttl)}
	if p.Type == domain.ActorUser {
		inv.CreatedBy = p.UserID
	}
	err = s.st.InTx(ctx, func(q *store.Q) error {
		t, actor, err := s.requireManage(ctx, q, p, teamID)
		if err != nil {
			return err
		}
		if t.ArchivedAt != nil {
			return domain.Conflictf("team is archived")
		}
		if err := checkRoleChange(actor, "", in.Role); err != nil {
			return err
		}
		if err := q.CreateInvite(ctx, inv, hashToken(code)); err != nil {
			return err
		}
		return s.audit(ctx, q, p, "team.invite.create", "team", teamID, "", map[string]any{"invite_id": inv.ID,
			"prefix": inv.Prefix, "role": inv.Role, "expires_at": inv.ExpiresAt})
	})
	if err != nil {
		return nil, err
	}
	return &CreatedInvite{InviteView: InviteView{TeamInvite: *inv, State: domain.InvitePending}, Code: code}, nil
}

// Invites lists a team's invitations. Owners and admins.
func (s *TeamService) Invites(ctx context.Context, p *domain.Principal, teamID string) ([]InviteView, error) {
	if _, _, err := s.requireManage(ctx, s.st.Q, p, teamID); err != nil {
		return nil, err
	}
	list, err := s.st.ListInvites(ctx, teamID)
	if err != nil {
		return nil, err
	}
	now := domain.Now()
	out := make([]InviteView, 0, len(list))
	for _, i := range list {
		out = append(out, InviteView{TeamInvite: *i, State: i.State(now)})
	}
	return out, nil
}

// RevokeInvite revokes a pending invitation. Owners and admins.
func (s *TeamService) RevokeInvite(ctx context.Context, p *domain.Principal, teamID, inviteID string) error {
	return s.st.InTx(ctx, func(q *store.Q) error {
		if _, _, err := s.requireManage(ctx, q, p, teamID); err != nil {
			return err
		}
		if err := q.RevokeInvite(ctx, teamID, inviteID, domain.Now()); err != nil {
			return err
		}
		return s.audit(ctx, q, p, "team.invite.revoke", "team", teamID, "", map[string]any{"invite_id": inviteID})
	})
}

// InvitePreview is what anyone holding a valid code may learn about it.
type InvitePreview struct {
	TeamID    string      `json:"team_id"`
	TeamName  string      `json:"team_name"`
	Role      domain.Role `json:"role"`
	ExpiresAt time.Time   `json:"expires_at"`
	InvitedBy string      `json:"invited_by,omitempty"` // username
}

var errBadInvite = domain.NotFoundf("invitation not found, expired or already used")

func (s *TeamService) pendingInvite(ctx context.Context, q *store.Q, code string) (*domain.TeamInvite, *domain.Team, error) {
	code = strings.TrimSpace(code)
	if !strings.HasPrefix(code, InvitePrefix) || len(code) > 128 {
		return nil, nil, errBadInvite
	}
	inv, err := q.GetInviteByHash(ctx, hashToken(code))
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil, errBadInvite
	}
	if err != nil {
		return nil, nil, err
	}
	if inv.State(domain.Now()) != domain.InvitePending {
		return nil, nil, errBadInvite
	}
	t, err := q.GetTeam(ctx, inv.TeamID)
	if err != nil {
		return nil, nil, err
	}
	if t.ArchivedAt != nil {
		return nil, nil, errBadInvite
	}
	return inv, t, nil
}

// PreviewInvite describes a pending invitation (public: the code is the
// credential).
func (s *TeamService) PreviewInvite(ctx context.Context, code string) (*InvitePreview, error) {
	inv, t, err := s.pendingInvite(ctx, s.st.Q, code)
	if err != nil {
		return nil, err
	}
	pv := &InvitePreview{TeamID: t.ID, TeamName: t.Name, Role: inv.Role, ExpiresAt: inv.ExpiresAt}
	if inv.CreatedBy != "" {
		if u, err := s.st.GetUser(ctx, inv.CreatedBy); err == nil {
			pv.InvitedBy = u.Username
		}
	}
	return pv, nil
}

// AcceptInvite adds the calling user to the invitation's team and consumes
// the invitation.
func (s *TeamService) AcceptInvite(ctx context.Context, p *domain.Principal, code string) (*TeamView, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	if p.Type != domain.ActorUser {
		return nil, domain.Forbiddenf("only a signed-in user can accept an invitation")
	}
	var out *TeamView
	err := s.st.InTx(ctx, func(q *store.Q) error {
		var err error
		out, err = s.accept(ctx, q, p, code)
		return err
	})
	return out, err
}

func (s *TeamService) accept(ctx context.Context, q *store.Q, p *domain.Principal, code string) (*TeamView, error) {
	inv, t, err := s.pendingInvite(ctx, q, code)
	if err != nil {
		return nil, err
	}
	if _, ok, err := q.TeamMemberRole(ctx, t.ID, p.UserID); err != nil {
		return nil, err
	} else if ok {
		return nil, domain.Conflictf("you are already a member of %s", t.Name)
	}
	now := domain.Now()
	if err := q.AcceptInvite(ctx, inv.ID, p.UserID, now); err != nil {
		return nil, err
	}
	if err := q.PutTeamMember(ctx, &domain.TeamMember{TeamID: t.ID, UserID: p.UserID, Role: inv.Role, CreatedAt: now, UpdatedAt: now}); err != nil {
		return nil, err
	}
	if err := s.audit(ctx, q, p, "team.invite.accept", "team", t.ID, "", map[string]any{"invite_id": inv.ID, "user_id": p.UserID, "role": inv.Role}); err != nil {
		return nil, err
	}
	return &TeamView{Team: *t, Role: inv.Role, CanManage: inv.Role.CanManageTeam()}, nil
}

// SignupInput registers a new user with an invitation.
type SignupInput struct {
	Code        string `json:"code"`
	Username    string `json:"username"`
	Password    string `json:"password"`
	DisplayName string `json:"display_name,omitempty"`
	Email       string `json:"email,omitempty"`
}

// SignupWithInvite creates a (non-admin) user with a password and a default
// personal project, and adds them to the invitation's team, in one
// transaction. The user then logs in normally.
func (s *TeamService) SignupWithInvite(ctx context.Context, in SignupInput) (*domain.User, *TeamView, error) {
	if err := ValidatePasswordFor(in.Username, in.Password); err != nil {
		return nil, nil, err
	}
	// This endpoint is public: check the code before spending a password
	// hash on the request (checked again in the transaction below).
	if _, _, err := s.pendingInvite(ctx, s.st.Q, in.Code); err != nil {
		return nil, nil, err
	}
	hash, err := HashPassword(in.Password)
	if err != nil {
		return nil, nil, err
	}
	var (
		u  *domain.User
		tv *TeamView
	)
	err = s.st.InTx(ctx, func(q *store.Q) error {
		if _, _, err := s.pendingInvite(ctx, q, in.Code); err != nil {
			return err
		}
		var err error
		u, err = s.users.create(ctx, q, CreateUserInput{Username: in.Username, DisplayName: in.DisplayName, Email: in.Email})
		if err != nil {
			if errors.Is(err, domain.ErrConflict) {
				return domain.InvalidFieldf("username", "username %q is taken", strings.TrimSpace(in.Username))
			}
			return err
		}
		if err := q.SetPasswordHash(ctx, u.ID, hash); err != nil {
			return err
		}
		u.HasPassword = true
		if err := createDefaultProject(ctx, q, u); err != nil {
			return err
		}
		up := PrincipalFor(u)
		if err := s.audit(ctx, q, up, "user.signup", "user", u.ID, "", map[string]any{"username": u.Username}); err != nil {
			return err
		}
		tv, err = s.accept(ctx, q, up, in.Code)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	return u, tv, nil
}

// createDefaultProject creates the user's "personal" project.
func createDefaultProject(ctx context.Context, q *store.Q, u *domain.User) error {
	now := domain.Now()
	return q.CreateProject(ctx, &domain.Project{
		ID:          domain.NewID(),
		Kind:        domain.ProjectPersonal,
		OwnerUserID: u.ID,
		Name:        DefaultProjectName,
		Description: "Personal memories that apply everywhere (no bindings).",
		CreatedAt:   now,
		UpdatedAt:   now,
		Bindings:    []domain.Binding{},
	})
}
