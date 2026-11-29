package service

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// AuditService reads the audit log (design §10, GET /v1/audit).
//
// Visibility:
//   - instance administrators see everything (including global entries:
//     user management, provider settings, failed logins);
//   - other users see entries of their personal projects, of team projects
//     where they are owner/admin, of teams they manage, and entries without
//     a project made by themselves or by their own agents;
//   - agents cannot read the audit log.
type AuditService struct {
	base
	users *UserService
}

// NewAuditService builds an AuditService (wired by app.initTeams).
func NewAuditService(st *store.Store, az *authz.Authorizer, log *slog.Logger, users *UserService) *AuditService {
	if log == nil {
		log = slog.Default()
	}
	return &AuditService{base: base{st: st, az: az, log: log}, users: users}
}

// AuditQuery filters List.
type AuditQuery struct {
	ActorType  string
	ActorID    string
	ProjectID  string
	Actions    []string // exact names, or prefixes ending in "." or "*"
	TargetType string
	TargetID   string
	Since      *time.Time
	Until      *time.Time
	Limit      int
	Cursor     string
}

// AuditEntry is an audit log entry with resolved names.
type AuditEntry struct {
	store.AuditRow
	// ActorName is the username or agent name, when known.
	ActorName string `json:"actor_name,omitempty"`
}

// AuditPage is one page of audit entries, newest first.
type AuditPage struct {
	Items      []AuditEntry `json:"items"`
	NextCursor string       `json:"next_cursor,omitempty"`
}

// List returns audit entries visible to the caller.
func (s *AuditService) List(ctx context.Context, p *domain.Principal, in AuditQuery) (*AuditPage, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	switch in.ActorType {
	case "", string(domain.ActorUser), string(domain.ActorAgent), string(domain.ActorSystem):
	default:
		return nil, domain.InvalidFieldf("actor_type", "actor_type %q: want user|agent|system", in.ActorType)
	}
	limit := clampPage(in.Limit)
	f := store.AuditFilter{ActorType: in.ActorType, ActorID: in.ActorID, TargetType: in.TargetType, TargetID: in.TargetID,
		Since: in.Since, Until: in.Until, Limit: limit + 1}
	for _, a := range in.Actions {
		if a = strings.TrimSpace(a); a != "" {
			f.Actions = append(f.Actions, a)
		}
	}
	if in.Cursor != "" {
		n, err := strconv.ParseInt(in.Cursor, 10, 64)
		if err != nil || n <= 0 {
			return nil, domain.InvalidFieldf("cursor", "invalid cursor")
		}
		f.BeforeID = n
	}
	if p.Type != domain.ActorSystem && !p.IsAdmin {
		scope, err := s.scope(ctx, p)
		if err != nil {
			return nil, err
		}
		f.Scope = scope
		if in.ProjectID != "" {
			ok := false
			for _, id := range scope.ProjectIDs {
				ok = ok || id == in.ProjectID
			}
			if !ok {
				return nil, domain.NotFoundf("project not found")
			}
		}
	}
	if in.ProjectID != "" {
		f.ProjectIDs = []string{in.ProjectID}
	}
	rows, err := s.st.ListAudit(ctx, f)
	if err != nil {
		return nil, err
	}
	page := &AuditPage{Items: []AuditEntry{}}
	if len(rows) > limit {
		rows = rows[:limit]
		page.NextCursor = strconv.FormatInt(rows[limit-1].ID, 10)
	}
	actors := make([]domain.Actor, 0, len(rows))
	for _, r := range rows {
		actors = append(actors, r.Actor)
	}
	names, err := s.users.ActorNames(ctx, actors)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		page.Items = append(page.Items, AuditEntry{AuditRow: *r, ActorName: names[r.Actor]})
	}
	return page, nil
}

// scope computes what a non-administrator may see.
func (s *AuditService) scope(ctx context.Context, p *domain.Principal) (*store.AuditScope, error) {
	sc := &store.AuditScope{Actors: []domain.Actor{{Type: domain.ActorUser, ID: p.UserID}}}
	all, err := s.az.Accessible(ctx, p, domain.PermNone)
	if err != nil {
		return nil, err
	}
	for _, pa := range all {
		if pa.CanManage {
			sc.ProjectIDs = append(sc.ProjectIDs, pa.Project.ID)
		}
	}
	// Personal projects the user owns are visible even when archived (and
	// Accessible already includes archived ones); team projects of archived
	// teams are not.
	roles, err := s.st.UserTeamRolesAll(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	for id, r := range roles {
		if r.CanManageTeam() {
			sc.TeamIDs = append(sc.TeamIDs, id)
		}
	}
	agents, err := s.st.ListAgents(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	for _, a := range agents {
		sc.Actors = append(sc.Actors, domain.Actor{Type: domain.ActorAgent, ID: a.ID})
	}
	return sc, nil
}
