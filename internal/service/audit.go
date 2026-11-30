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
	// TargetName is a display name of the target, when it still exists and
	// the caller may see it: project, team and agent names, usernames,
	// API key names, and for memories the start of the content (only with
	// read permission on the memory's project).
	TargetName string `json:"target_name,omitempty"`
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
	targets, err := s.targetNames(ctx, p, rows)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		page.Items = append(page.Items, AuditEntry{AuditRow: *r, ActorName: names[r.Actor],
			TargetName: targets[r.TargetType+":"+r.TargetID]})
	}
	return page, nil
}

// AuditTargetPreview is the length of memory target names.
const AuditTargetPreview = 80

// targetNames resolves "type:id" -> display name for the entries' targets.
func (s *AuditService) targetNames(ctx context.Context, p *domain.Principal, rows []*store.AuditRow) (map[string]string, error) {
	out := map[string]string{}
	var readable map[string]bool
	for _, r := range rows {
		key := r.TargetType + ":" + r.TargetID
		if r.TargetID == "" {
			continue
		}
		if _, done := out[key]; done {
			continue
		}
		name := ""
		switch r.TargetType {
		case "project":
			if pr, err := s.st.GetProject(ctx, r.TargetID); err == nil {
				name = pr.Name
			}
		case "team":
			if t, err := s.st.GetTeam(ctx, r.TargetID); err == nil {
				name = t.Name
			}
		case "agent":
			if a, err := s.st.GetAgent(ctx, r.TargetID); err == nil {
				name = a.Name
			}
		case "user":
			if u, err := s.st.GetUser(ctx, r.TargetID); err == nil {
				name = u.Username
			}
		case "api_key":
			if k, err := s.st.GetAPIKey(ctx, r.TargetID); err == nil {
				name = k.Name
				if name == "" {
					name = k.Prefix
				}
			}
		case "memory":
			if readable == nil {
				readable = map[string]bool{}
				acc, err := s.az.Accessible(ctx, p, domain.PermRead)
				if err != nil {
					return nil, err
				}
				for _, pa := range acc {
					readable[pa.Project.ID] = true
				}
			}
			if m, err := s.st.GetMemory(ctx, r.TargetID); err == nil && readable[m.ProjectID] {
				name = domain.TruncateRunes(m.Content, AuditTargetPreview)
			}
		}
		out[key] = name
	}
	return out, nil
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
