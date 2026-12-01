package service

import (
	"context"
	"errors"
	"strings"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

func requireAdmin(p *domain.Principal) error {
	if err := requireUser(p); err != nil {
		return err
	}
	if p.Type != domain.ActorSystem && !p.IsAdmin {
		return domain.Forbiddenf("only an administrator can do this")
	}
	return nil
}

// AdminCreateUserInput describes a user created by an administrator.
type AdminCreateUserInput struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name,omitempty"`
	Email       string `json:"email,omitempty"`
	IsAdmin     bool   `json:"is_admin,omitempty"`
	// Password, when set, enables Web login right away.
	Password string `json:"password,omitempty"`
	// MustChangePassword makes the user change Password at their first
	// sign-in. Default true when a password is given.
	MustChangePassword *bool `json:"must_change_password,omitempty"`
}

// CreateWithProject creates a user together with their default personal
// project, optionally with a password. Administrators (and the system) only.
func (s *UserService) CreateWithProject(ctx context.Context, p *domain.Principal, in AdminCreateUserInput) (*domain.User, error) {
	if err := requireAdmin(p); err != nil {
		return nil, err
	}
	hash := ""
	if in.Password != "" {
		if err := ValidatePasswordFor(in.Username, in.Password); err != nil {
			return nil, err
		}
		h, err := HashPassword(in.Password)
		if err != nil {
			return nil, err
		}
		hash = h
	}
	var u *domain.User
	err := s.st.InTx(ctx, func(q *store.Q) error {
		var err error
		u, err = s.create(ctx, q, CreateUserInput{Username: in.Username, DisplayName: in.DisplayName, Email: in.Email, IsAdmin: in.IsAdmin})
		if err != nil {
			if errors.Is(err, domain.ErrConflict) {
				return domain.InvalidFieldf("username", "username %q is taken", strings.TrimSpace(in.Username))
			}
			return err
		}
		if hash != "" {
			if err := q.SetPasswordHash(ctx, u.ID, hash); err != nil {
				return err
			}
			u.HasPassword = true
			u.MustChangePassword = in.MustChangePassword == nil || *in.MustChangePassword
			if err := q.SetMustChangePassword(ctx, u.ID, u.MustChangePassword); err != nil {
				return err
			}
		}
		if err := createDefaultProject(ctx, q, u); err != nil {
			return err
		}
		return s.audit(ctx, q, p, "user.create", "user", u.ID, "", map[string]any{"username": u.Username,
			"is_admin": u.IsAdmin, "password_set": hash != "", "must_change_password": u.MustChangePassword})
	})
	if err != nil {
		return nil, err
	}
	return u, nil
}

// ListUsersInput filters List.
type ListUsersInput struct {
	// IDs restricts the result to these users (for resolving names).
	IDs []string
	// IncludeDisabled lists disabled users too (default true for admins).
	IncludeDisabled bool
	// Query keeps users whose username or display name contains it (case
	// insensitive; e-mail too for administrators). Used by pickers.
	Query string
}

// List returns users. Administrators see every user with all fields; other
// users see themselves and the members of their teams, without e-mail
// addresses, password and two-factor state. Agents cannot list users.
func (s *UserService) List(ctx context.Context, p *domain.Principal, in ListUsersInput) ([]*domain.User, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	var (
		users []*domain.User
		err   error
	)
	if len(in.IDs) > 0 {
		users, err = s.st.GetUsers(ctx, in.IDs)
	} else {
		users, err = s.st.ListUsers(ctx)
	}
	if err != nil {
		return nil, err
	}
	admin := p.Type == domain.ActorSystem || p.IsAdmin
	var visible map[string]bool
	if !admin {
		if visible, err = s.st.TeamsSharedWith(ctx, p.UserID); err != nil {
			return nil, err
		}
	}
	out := make([]*domain.User, 0, len(users))
	for _, u := range users {
		if !admin {
			if !visible[u.ID] {
				continue
			}
			if u.ID != p.UserID {
				cp := *u
				cp.Email, cp.HasPassword, cp.MustChangePassword, cp.TOTPEnabled = "", false, false, false
				u = &cp
			}
		}
		if u.DisabledAt != nil && !in.IncludeDisabled && len(in.IDs) == 0 && !admin {
			continue
		}
		if q := strings.ToLower(strings.TrimSpace(in.Query)); q != "" &&
			!strings.Contains(strings.ToLower(u.Username), q) && !strings.Contains(strings.ToLower(u.DisplayName), q) &&
			!(admin && strings.Contains(strings.ToLower(u.Email), q)) {
			continue
		}
		out = append(out, u)
	}
	return out, nil
}

// GetVisible returns one user visible to the caller (see List).
func (s *UserService) GetVisible(ctx context.Context, p *domain.Principal, id string) (*domain.User, error) {
	list, err := s.List(ctx, p, ListUsersInput{IDs: []string{id}, IncludeDisabled: true})
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, domain.NotFoundf("user not found")
	}
	return list[0], nil
}

// UpdateUserInput holds optional changes.
type UpdateUserInput struct {
	DisplayName *string `json:"display_name,omitempty"`
	Email       *string `json:"email,omitempty"`
	IsAdmin     *bool   `json:"is_admin,omitempty"`
	// Disabled disables (true) or re-enables (false) the user. Disabling
	// signs out every Web session and stops all of the user's agents.
	Disabled *bool `json:"disabled,omitempty"`
}

// Update changes a user. Users may change their own display name and
// e-mail; everything else (and other users) needs an administrator.
// Administrators cannot disable or demote themselves, and the last enabled
// administrator cannot be disabled or demoted.
func (s *UserService) Update(ctx context.Context, p *domain.Principal, id string, in UpdateUserInput) (*domain.User, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	admin := p.Type == domain.ActorSystem || p.IsAdmin
	self := p.Type == domain.ActorUser && p.UserID == id
	if !admin && (!self || in.IsAdmin != nil || in.Disabled != nil) {
		if !self {
			return nil, domain.NotFoundf("user not found")
		}
		return nil, domain.Forbiddenf("only an administrator can change admin rights or disable users")
	}
	var out *domain.User
	err := s.st.InTx(ctx, func(q *store.Q) error {
		u, err := q.GetUser(ctx, id)
		if err != nil {
			return err
		}
		meta := map[string]any{}
		if in.DisplayName != nil {
			name := strings.TrimSpace(*in.DisplayName)
			if name == "" {
				name = u.Username
			}
			if len([]rune(name)) > 100 {
				return domain.InvalidFieldf("display_name", "display_name must be at most 100 characters")
			}
			u.DisplayName, meta["display_name"] = name, true
		}
		if in.Email != nil {
			e := strings.TrimSpace(*in.Email)
			if len(e) > 254 || strings.ContainsAny(e, " \r\n\t") {
				return domain.InvalidFieldf("email", "invalid e-mail address")
			}
			u.Email, meta["email"] = e, true
		}
		wasActiveAdmin := u.IsAdmin && u.DisabledAt == nil
		if in.IsAdmin != nil && *in.IsAdmin != u.IsAdmin {
			if self && !*in.IsAdmin {
				return domain.Conflictf("you cannot remove your own administrator rights")
			}
			meta["is_admin"] = []bool{u.IsAdmin, *in.IsAdmin}
			u.IsAdmin = *in.IsAdmin
		}
		action := "user.update"
		if in.Disabled != nil && *in.Disabled != (u.DisabledAt != nil) {
			if *in.Disabled {
				if self {
					return domain.Conflictf("you cannot disable yourself")
				}
				now := domain.Now()
				u.DisabledAt, action = &now, "user.disable"
			} else {
				u.DisabledAt, action = nil, "user.enable"
			}
		}
		if wasActiveAdmin && !(u.IsAdmin && u.DisabledAt == nil) {
			n, err := q.CountActiveAdmins(ctx)
			if err != nil {
				return err
			}
			if n <= 1 {
				return domain.Conflictf("%s is the last enabled administrator", u.Username)
			}
		}
		u.UpdatedAt = domain.Now()
		if err := q.UpdateUser(ctx, u); err != nil {
			return err
		}
		if u.DisabledAt != nil {
			n, err := q.DeleteUserWebSessions(ctx, u.ID, "")
			if err != nil {
				return err
			}
			if action == "user.disable" {
				meta["sessions_revoked"] = n
			}
		}
		out = u
		return s.audit(ctx, q, p, action, "user", u.ID, "", meta)
	})
	return out, err
}

// ActorNames resolves actors (users and agents) to display names: a user's
// username, or an agent's name. Unknown ids are left out. Names are
// attached to data the caller can already read (versions, reviews, audit).
func (s *UserService) ActorNames(ctx context.Context, actors []domain.Actor) (map[domain.Actor]string, error) {
	var userIDs, agentIDs []string
	seen := map[domain.Actor]bool{}
	for _, a := range actors {
		if a.ID == "" || seen[a] {
			continue
		}
		seen[a] = true
		switch a.Type {
		case domain.ActorUser:
			userIDs = append(userIDs, a.ID)
		case domain.ActorAgent:
			agentIDs = append(agentIDs, a.ID)
		}
	}
	out := map[domain.Actor]string{}
	users, err := s.st.GetUsers(ctx, userIDs)
	if err != nil {
		return nil, err
	}
	for _, u := range users {
		out[domain.Actor{Type: domain.ActorUser, ID: u.ID}] = u.Username
	}
	agents, err := s.st.AgentNames(ctx, agentIDs)
	if err != nil {
		return nil, err
	}
	for id, v := range agents {
		out[domain.Actor{Type: domain.ActorAgent, ID: id}] = v[0]
	}
	return out, nil
}
