package service

import (
	"context"
	"strings"

	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// ProjectService manages projects and bindings.
type ProjectService struct{ base }

// BindingInput describes a binding to add.
type BindingInput struct {
	Type    domain.BindingType `json:"type"`
	Pattern string             `json:"pattern"`
}

// CreateProjectInput describes a new project.
type CreateProjectInput struct {
	Kind        domain.ProjectKind     `json:"kind"` // default personal
	TeamID      string                 `json:"team_id,omitempty"`
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	Settings    domain.ProjectSettings `json:"settings"`
	Bindings    []BindingInput         `json:"bindings"`
}

// Create creates a personal project owned by the principal, or a team project
// if the principal is an owner/admin of the team. Agents cannot create projects.
func (s *ProjectService) Create(ctx context.Context, p *domain.Principal, in CreateProjectInput) (*domain.Project, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	name, err := domain.ValidateName("project", in.Name)
	if err != nil {
		return nil, err
	}
	if err := in.Settings.Validate(); err != nil {
		return nil, err
	}
	now := domain.Now()
	proj := &domain.Project{
		ID:          domain.NewID(),
		Kind:        in.Kind,
		Name:        name,
		Description: strings.TrimSpace(in.Description),
		Settings:    in.Settings,
		CreatedAt:   now,
		UpdatedAt:   now,
		Bindings:    []domain.Binding{},
	}
	switch in.Kind {
	case "", domain.ProjectPersonal:
		proj.Kind = domain.ProjectPersonal
		if p.Type == domain.ActorSystem || p.UserID == "" {
			return nil, domain.Invalidf("personal projects need an owning user")
		}
		proj.OwnerUserID = p.UserID
	case domain.ProjectTeam:
		if in.TeamID == "" {
			return nil, domain.InvalidFieldf("team_id", "team_id is required for team projects")
		}
		if _, err := s.st.GetTeam(ctx, in.TeamID); err != nil {
			return nil, domain.WithField(err, "team_id")
		}
		if p.Type != domain.ActorSystem {
			role, ok, err := s.st.TeamRole(ctx, in.TeamID, p.UserID)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, domain.NotFoundf("team not found")
			}
			if role != domain.RoleOwner && role != domain.RoleAdmin {
				return nil, domain.Forbiddenf("only team owners and admins can create team projects")
			}
		}
		proj.TeamID = in.TeamID
	default:
		return nil, domain.InvalidFieldf("kind", "project kind %q: want personal|team", in.Kind)
	}
	for _, b := range in.Bindings {
		pat, err := domain.NormalizeBinding(b.Type, b.Pattern)
		if err != nil {
			return nil, err
		}
		proj.Bindings = append(proj.Bindings, domain.Binding{ID: domain.NewID(), Type: b.Type, Pattern: pat, CreatedAt: now})
	}
	err = s.st.InTx(ctx, func(q *store.Q) error {
		if err := q.CreateProject(ctx, proj); err != nil {
			return err
		}
		return s.audit(ctx, q, p, "project.create", "project", proj.ID, proj.ID, map[string]any{"name": proj.Name, "kind": proj.Kind})
	})
	if err != nil {
		return nil, err
	}
	return proj, nil
}

// List returns the projects the principal can access, with effective permissions.
func (s *ProjectService) List(ctx context.Context, p *domain.Principal) ([]authz.ProjectAccess, error) {
	if err := requirePrincipal(p); err != nil {
		return nil, err
	}
	return s.az.Accessible(ctx, p, domain.PermNone)
}

// Get returns a project the principal can access, with effective permissions.
func (s *ProjectService) Get(ctx context.Context, p *domain.Principal, id string) (*authz.ProjectAccess, error) {
	if err := requirePrincipal(p); err != nil {
		return nil, err
	}
	proj, err := s.st.GetProject(ctx, id)
	if err != nil {
		return nil, err
	}
	in, err := s.az.Input(ctx, p, proj)
	if err != nil {
		return nil, err
	}
	eff := authz.Effective(in)
	if eff == domain.PermNone && !authz.CanManage(in) {
		return nil, domain.NotFoundf("project not found")
	}
	return &authz.ProjectAccess{Project: proj, Perms: eff, CanManage: authz.CanManage(in)}, nil
}

// Find resolves a project by id or (case-insensitive) name among the
// projects the principal can access.
func (s *ProjectService) Find(ctx context.Context, p *domain.Principal, ref string) (*authz.ProjectAccess, error) {
	if pa, err := s.Get(ctx, p, ref); err == nil {
		return pa, nil
	}
	all, err := s.List(ctx, p)
	if err != nil {
		return nil, err
	}
	var match []authz.ProjectAccess
	for _, pa := range all {
		if strings.EqualFold(pa.Project.Name, ref) {
			match = append(match, pa)
		}
	}
	switch len(match) {
	case 0:
		return nil, domain.NotFoundf("project %q not found", ref)
	case 1:
		return &match[0], nil
	default:
		return nil, domain.Conflictf("project name %q is ambiguous; use the id", ref)
	}
}

// UpdateProjectInput holds optional changes (nil = unchanged).
type UpdateProjectInput struct {
	Name        *string                 `json:"name,omitempty"`
	Description *string                 `json:"description,omitempty"`
	Settings    *domain.ProjectSettings `json:"settings,omitempty"`
}

// Update changes name, description or settings. Requires manage rights.
func (s *ProjectService) Update(ctx context.Context, p *domain.Principal, id string, in UpdateProjectInput) (*domain.Project, error) {
	return s.mutate(ctx, p, id, "project.update", func(proj *domain.Project) error {
		if in.Name != nil {
			name, err := domain.ValidateName("project", *in.Name)
			if err != nil {
				return err
			}
			proj.Name = name
		}
		if in.Description != nil {
			proj.Description = strings.TrimSpace(*in.Description)
		}
		if in.Settings != nil {
			if err := in.Settings.Validate(); err != nil {
				return err
			}
			proj.Settings = *in.Settings
		}
		return nil
	})
}

// Archive archives (archived=true) or unarchives a project.
func (s *ProjectService) Archive(ctx context.Context, p *domain.Principal, id string, archived bool) (*domain.Project, error) {
	action := "project.archive"
	if !archived {
		action = "project.unarchive"
	}
	return s.mutate(ctx, p, id, action, func(proj *domain.Project) error {
		if archived && proj.ArchivedAt == nil {
			now := domain.Now()
			proj.ArchivedAt = &now
		} else if !archived {
			proj.ArchivedAt = nil
		}
		return nil
	})
}

func (s *ProjectService) mutate(ctx context.Context, p *domain.Principal, id, action string, fn func(*domain.Project) error) (*domain.Project, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	var out *domain.Project
	err := s.st.InTx(ctx, func(q *store.Q) error {
		proj, err := q.GetProject(ctx, id)
		if err != nil {
			return err
		}
		if err := s.az.RequireManage(ctx, p, proj); err != nil {
			return err
		}
		before := *proj
		if err := fn(proj); err != nil {
			return err
		}
		proj.UpdatedAt = domain.Now()
		if err := q.UpdateProject(ctx, proj); err != nil {
			return err
		}
		out = proj
		meta := map[string]any{}
		if before.Name != proj.Name {
			meta["name"] = []string{before.Name, proj.Name}
		}
		if before.Description != proj.Description {
			meta["description_changed"] = true
		}
		if before.Archived() != proj.Archived() {
			meta["archived"] = []bool{before.Archived(), proj.Archived()}
		}
		if d := settingsDiff(SettingsView(before.Settings.Policy(before.Kind)), SettingsView(proj.Settings.Policy(proj.Kind))); len(d) > 0 {
			meta["settings"] = d
		}
		return s.audit(ctx, q, p, action, "project", proj.ID, proj.ID, meta)
	})
	return out, err
}

// AddBinding binds a project to a git remote or path. Requires manage rights.
func (s *ProjectService) AddBinding(ctx context.Context, p *domain.Principal, projectID string, in BindingInput) (*domain.Binding, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	pat, err := domain.NormalizeBinding(in.Type, in.Pattern)
	if err != nil {
		return nil, err
	}
	b := &domain.Binding{ID: domain.NewID(), ProjectID: projectID, Type: in.Type, Pattern: pat, CreatedAt: domain.Now()}
	err = s.st.InTx(ctx, func(q *store.Q) error {
		proj, err := q.GetProject(ctx, projectID)
		if err != nil {
			return err
		}
		if err := s.az.RequireManage(ctx, p, proj); err != nil {
			return err
		}
		if err := q.AddBinding(ctx, b); err != nil {
			return err
		}
		return s.audit(ctx, q, p, "project.bind", "project", projectID, projectID, map[string]any{"type": b.Type, "pattern": b.Pattern})
	})
	if err != nil {
		return nil, err
	}
	return b, nil
}

// RemoveBinding removes a binding. Requires manage rights.
func (s *ProjectService) RemoveBinding(ctx context.Context, p *domain.Principal, projectID, bindingID string) error {
	if err := requireUser(p); err != nil {
		return err
	}
	return s.st.InTx(ctx, func(q *store.Q) error {
		proj, err := q.GetProject(ctx, projectID)
		if err != nil {
			return err
		}
		if err := s.az.RequireManage(ctx, p, proj); err != nil {
			return err
		}
		if err := q.RemoveBinding(ctx, projectID, bindingID); err != nil {
			return err
		}
		return s.audit(ctx, q, p, "project.unbind", "project", projectID, projectID, map[string]any{"binding_id": bindingID})
	})
}
