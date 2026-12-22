// Package authz computes effective permissions (design §3.2):
//
//	effective(agent, project) = Grant(agent, project) ∩ RoleCeiling(agent.owner, project)
//	effective(user, project)  = RoleCeiling(user, project)
//
// where the role ceiling is "all" for the owner of a personal project, nothing
// for anyone else's personal project, and the team role's ceiling for a team
// project. Archived projects are read-only. Disabled users and agents have no
// permissions.
//
// Effective is a pure function and is the single source of truth; Authorizer
// loads its inputs from the store.
package authz

import (
	"context"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// RoleCeiling returns the maximum permissions of a team role.
// PermSessions is allowed for every role because it only exposes the calling
// user's own agents' session summaries within the project.
func RoleCeiling(r domain.Role) domain.Perm {
	switch r {
	case domain.RoleOwner, domain.RoleAdmin:
		return domain.PermValid
	case domain.RoleMember:
		return domain.PermRead | domain.PermInject | domain.PermWrite | domain.PermUpdate | domain.PermSessions
	case domain.RoleViewer:
		return domain.PermRead | domain.PermInject | domain.PermSessions
	default:
		return domain.PermNone
	}
}

// Input is everything Effective needs.
type Input struct {
	// Principal is the actor type: agent, user or system.
	Principal domain.ActorType

	ProjectKind     domain.ProjectKind
	ProjectArchived bool

	// IsOwner: the (agent's owning) user owns this personal project.
	IsOwner bool
	// TeamRole: the (agent's owning) user's role in the project's team; "" if
	// not a member.
	TeamRole domain.Role

	UserDisabled  bool
	AgentDisabled bool

	// Grant is the agent's grant on the project (agent principals only);
	// HasGrant is false when no grant row exists.
	Grant    domain.Perm
	HasGrant bool
}

// Ceiling returns the role ceiling for the input's user on the project.
func Ceiling(in Input) domain.Perm {
	switch in.ProjectKind {
	case domain.ProjectPersonal:
		if in.IsOwner {
			return domain.PermValid
		}
		return domain.PermNone
	case domain.ProjectTeam:
		return RoleCeiling(in.TeamRole)
	default:
		return domain.PermNone
	}
}

// Effective computes the effective permissions.
func Effective(in Input) domain.Perm {
	var eff domain.Perm
	switch in.Principal {
	case domain.ActorSystem:
		eff = domain.PermValid
	case domain.ActorUser:
		if in.UserDisabled {
			return domain.PermNone
		}
		eff = Ceiling(in)
	case domain.ActorAgent:
		if in.UserDisabled || in.AgentDisabled || !in.HasGrant {
			return domain.PermNone
		}
		eff = in.Grant.Intersect(Ceiling(in))
	default:
		return domain.PermNone
	}
	if in.ProjectArchived {
		eff = eff.Intersect(domain.PermRead)
	}
	return eff
}

// CanManage reports whether the principal may change project settings,
// bindings, membership and grants on the project. Only users can manage:
// the owner of a personal project, or a team owner/admin. Archived projects
// can still be managed (e.g. unarchived).
func CanManage(in Input) bool {
	if in.Principal == domain.ActorSystem {
		return true
	}
	if in.Principal != domain.ActorUser || in.UserDisabled {
		return false
	}
	switch in.ProjectKind {
	case domain.ProjectPersonal:
		return in.IsOwner
	case domain.ProjectTeam:
		return in.TeamRole == domain.RoleOwner || in.TeamRole == domain.RoleAdmin
	}
	return false
}

// CanBeGranted reports whether an agent owned by a user with the given
// relation may hold a grant on the project at all. Personal projects can only
// be granted to the owner's agents; team projects to agents of members.
func CanBeGranted(in Input) bool { return Ceiling(in) != domain.PermNone }

// Authorizer evaluates permissions against the store.
type Authorizer struct {
	st *store.Store
}

// New returns an Authorizer.
func New(st *store.Store) *Authorizer { return &Authorizer{st: st} }

// ProjectAccess pairs a project with the principal's effective permissions.
type ProjectAccess struct {
	Project *domain.Project `json:"project"`
	Perms   domain.Perm     `json:"perms"`
	// CanManage: the principal may change settings, bindings and archival.
	CanManage bool `json:"can_manage"`
}

// Input builds the authz input for a principal and project.
func (a *Authorizer) Input(ctx context.Context, p *domain.Principal, proj *domain.Project) (Input, error) {
	in := Input{
		Principal:       p.Type,
		ProjectKind:     proj.Kind,
		ProjectArchived: proj.Archived(),
	}
	if p.Type == domain.ActorSystem {
		return in, nil
	}
	switch proj.Kind {
	case domain.ProjectPersonal:
		in.IsOwner = proj.OwnerUserID == p.UserID
	case domain.ProjectTeam:
		role, ok, err := a.st.TeamRole(ctx, proj.TeamID, p.UserID)
		if err != nil {
			return in, err
		}
		if ok {
			in.TeamRole = role
		}
	}
	if p.Type == domain.ActorAgent {
		g, ok, err := a.st.GetGrant(ctx, p.AgentID, proj.ID)
		if err != nil {
			return in, err
		}
		if ok {
			// An OAuth token never grants more than the scope the user
			// approved for it.
			in.Grant, in.HasGrant = g.Perms.Intersect(p.PermCap()), true
		}
	}
	return in, nil
}

// Effective returns the principal's effective permissions on the project.
func (a *Authorizer) Effective(ctx context.Context, p *domain.Principal, proj *domain.Project) (domain.Perm, error) {
	in, err := a.Input(ctx, p, proj)
	if err != nil {
		return domain.PermNone, err
	}
	return Effective(in), nil
}

// Require checks that the principal holds perm on the project. Projects the
// principal cannot see at all are reported as not found, so their existence
// is not leaked.
func (a *Authorizer) Require(ctx context.Context, p *domain.Principal, proj *domain.Project, perm domain.Perm) error {
	eff, err := a.Effective(ctx, p, proj)
	if err != nil {
		return err
	}
	if eff == domain.PermNone {
		return domain.NotFoundf("project not found")
	}
	if !eff.Has(perm) {
		return domain.Forbiddenf("missing %s permission on project %q", perm, proj.Name)
	}
	return nil
}

// RequireManage checks that the principal may manage the project.
func (a *Authorizer) RequireManage(ctx context.Context, p *domain.Principal, proj *domain.Project) error {
	in, err := a.Input(ctx, p, proj)
	if err != nil {
		return err
	}
	if CanManage(in) {
		return nil
	}
	if Effective(in) == domain.PermNone && Ceiling(in) == domain.PermNone {
		return domain.NotFoundf("project not found")
	}
	return domain.Forbiddenf("not allowed to manage project %q", proj.Name)
}

// Accessible lists the projects on which the principal has at least one
// permission, filtered to those that include need (PermNone = any).
func (a *Authorizer) Accessible(ctx context.Context, p *domain.Principal, need domain.Perm) ([]ProjectAccess, error) {
	var (
		projects []*domain.Project
		roles    = map[string]domain.Role{}
		err      error
	)
	if p.Type == domain.ActorSystem {
		projects, err = a.st.ListProjects(ctx, store.ProjectFilter{IncludeArchived: true})
		if err != nil {
			return nil, err
		}
	} else {
		if roles, err = a.st.UserTeamRoles(ctx, p.UserID); err != nil {
			return nil, err
		}
		teamIDs := make([]string, 0, len(roles))
		for id := range roles {
			teamIDs = append(teamIDs, id)
		}
		projects, err = a.st.ListProjects(ctx, store.ProjectFilter{OwnerUserID: p.UserID, TeamIDs: teamIDs, IncludeArchived: true})
		if err != nil {
			return nil, err
		}
	}
	var grants map[string]domain.Perm
	if p.Type == domain.ActorAgent {
		gs, err := a.st.ListGrants(ctx, p.AgentID, "")
		if err != nil {
			return nil, err
		}
		grants = make(map[string]domain.Perm, len(gs))
		for _, g := range gs {
			grants[g.ProjectID] = g.Perms.Intersect(p.PermCap())
		}
	}
	var out []ProjectAccess
	for _, proj := range projects {
		in := Input{
			Principal:       p.Type,
			ProjectKind:     proj.Kind,
			ProjectArchived: proj.Archived(),
			IsOwner:         proj.Kind == domain.ProjectPersonal && proj.OwnerUserID == p.UserID,
		}
		if proj.Kind == domain.ProjectTeam {
			in.TeamRole = roles[proj.TeamID]
		}
		if grants != nil {
			in.Grant, in.HasGrant = grants[proj.ID]
		}
		eff := Effective(in)
		if eff == domain.PermNone || !eff.Has(need) {
			continue
		}
		out = append(out, ProjectAccess{Project: proj, Perms: eff, CanManage: CanManage(in)})
	}
	return out, nil
}
