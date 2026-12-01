package service

import (
	"context"
	"strings"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// UserService manages users. Web login (passwords, sessions) is added by the
// Web milestone.
type UserService struct{ base }

// DefaultProjectName is the personal project created by Bootstrap.
const DefaultProjectName = "personal"

// CreateUserInput describes a new user.
type CreateUserInput struct {
	Username    string
	DisplayName string
	Email       string
	IsAdmin     bool
}

// Create creates a user. Only the system principal or an instance admin may.
func (s *UserService) Create(ctx context.Context, p *domain.Principal, in CreateUserInput) (*domain.User, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	if p.Type != domain.ActorSystem && !p.IsAdmin {
		return nil, domain.Forbiddenf("only an administrator can create users")
	}
	return s.create(ctx, s.st.Q, in)
}

func (s *UserService) create(ctx context.Context, q *store.Q, in CreateUserInput) (*domain.User, error) {
	name, err := domain.ValidateName("user", in.Username)
	if err != nil {
		return nil, err
	}
	if strings.ContainsAny(name, " /\\@:") {
		return nil, domain.InvalidFieldf("username", "username must not contain spaces or any of / \\ @ :")
	}
	now := domain.Now()
	u := &domain.User{
		ID:          domain.NewID(),
		Username:    name,
		DisplayName: strings.TrimSpace(in.DisplayName),
		Email:       strings.TrimSpace(in.Email),
		IsAdmin:     in.IsAdmin,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if u.DisplayName == "" {
		u.DisplayName = u.Username
	}
	if err := q.CreateUser(ctx, u, ""); err != nil {
		return nil, err
	}
	return u, nil
}

// BootstrapResult reports what Bootstrap did.
type BootstrapResult struct {
	User           *domain.User
	Project        *domain.Project
	CreatedUser    bool
	CreatedProject bool
}

// Bootstrap makes sure an admin user and its default personal project exist.
// If any user exists already, the first admin is reused and username ignored.
// It is idempotent and used by `quipu init`.
func (s *UserService) Bootstrap(ctx context.Context, username string) (*BootstrapResult, error) {
	res := &BootstrapResult{}
	err := s.st.InTx(ctx, func(q *store.Q) error {
		users, err := q.ListUsers(ctx)
		if err != nil {
			return err
		}
		for _, u := range users {
			if u.IsAdmin && u.DisabledAt == nil {
				res.User = u
				break
			}
		}
		if res.User == nil {
			if username == "" {
				username = "admin"
			}
			u, err := s.create(ctx, q, CreateUserInput{Username: username, IsAdmin: true})
			if err != nil {
				return err
			}
			res.User, res.CreatedUser = u, true
			if err := q.InsertAudit(ctx, &store.AuditEntry{Actor: domain.Actor{Type: domain.ActorSystem},
				Action: "user.create", TargetType: "user", TargetID: u.ID}); err != nil {
				return err
			}
		}
		ps, err := q.ListProjects(ctx, store.ProjectFilter{OwnerUserID: res.User.ID})
		if err != nil {
			return err
		}
		if len(ps) > 0 {
			res.Project = ps[0]
			for _, p := range ps {
				if strings.EqualFold(p.Name, DefaultProjectName) {
					res.Project = p
				}
			}
			return nil
		}
		now := domain.Now()
		proj := &domain.Project{
			ID:          domain.NewID(),
			Kind:        domain.ProjectPersonal,
			OwnerUserID: res.User.ID,
			Name:        DefaultProjectName,
			Description: "Personal memories that apply everywhere (no bindings).",
			CreatedAt:   now,
			UpdatedAt:   now,
			Bindings:    []domain.Binding{},
		}
		if err := q.CreateProject(ctx, proj); err != nil {
			return err
		}
		res.Project, res.CreatedProject = proj, true
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// Get returns a user by id or username.
func (s *UserService) Get(ctx context.Context, ref string) (*domain.User, error) {
	u, err := s.st.GetUser(ctx, ref)
	if err == nil {
		return u, nil
	}
	return s.st.GetUserByUsername(ctx, ref)
}

// DefaultUser returns the first enabled admin, for single-user CLI commands.
func (s *UserService) DefaultUser(ctx context.Context) (*domain.User, error) {
	users, err := s.st.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	for _, u := range users {
		if u.IsAdmin && u.DisabledAt == nil {
			return u, nil
		}
	}
	return nil, domain.NotFoundf("no admin user; run `quipu init` first")
}

// SetPassword sets a user's Web login password without checking the old one.
// Allowed for the system principal (local CLI), instance admins, and the user
// themself. All of the user's Web sessions are signed out.
func (s *UserService) SetPassword(ctx context.Context, p *domain.Principal, userID, password string) error {
	return s.SetPasswordWith(ctx, p, userID, password, false)
}

// SetPasswordWith is SetPassword that also sets whether the user must change
// the password at their next sign-in (an initial or temporary password
// chosen by someone else). Users never mark their own password.
func (s *UserService) SetPasswordWith(ctx context.Context, p *domain.Principal, userID, password string, mustChange bool) error {
	if err := requireUser(p); err != nil {
		return err
	}
	if p.Type != domain.ActorSystem && !p.IsAdmin && p.UserID != userID {
		return domain.Forbiddenf("only an administrator can set another user's password")
	}
	if p.Type == domain.ActorUser && p.UserID == userID {
		mustChange = false
	}
	return s.setPassword(ctx, p, userID, password, "", mustChange)
}

func (s *UserService) setPassword(ctx context.Context, p *domain.Principal, userID, password, keepSessionID string, mustChange bool) error {
	u, err := s.st.GetUser(ctx, userID)
	if err != nil {
		return err
	}
	if err := ValidatePasswordFor(u.Username, password); err != nil {
		return err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	return s.st.InTx(ctx, func(q *store.Q) error {
		if err := q.SetPasswordHash(ctx, userID, hash); err != nil {
			return err
		}
		if err := q.SetMustChangePassword(ctx, userID, mustChange); err != nil {
			return err
		}
		n, err := q.DeleteUserWebSessions(ctx, userID, keepSessionID)
		if err != nil {
			return err
		}
		meta := map[string]any{"sessions_revoked": n}
		if mustChange {
			meta["must_change_password"] = true
		}
		return s.audit(ctx, q, p, "user.password", "user", userID, "", meta)
	})
}

// PrincipalFor returns a user principal (for the local CLI acting as a user).
func PrincipalFor(u *domain.User) *domain.Principal {
	return &domain.Principal{Type: domain.ActorUser, UserID: u.ID, Username: u.Username, IsAdmin: u.IsAdmin}
}
