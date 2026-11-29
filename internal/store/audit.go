package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// RequestMeta describes the HTTP request behind a change. The HTTP layer
// attaches it to the request context (WithRequestMeta) and InsertAudit adds
// it to every audit entry written while serving the request.
type RequestMeta struct {
	IP        string
	UserAgent string
	RequestID string
	// ForwardedFor is the client-supplied X-Forwarded-For header, recorded
	// for information only (it is not trusted).
	ForwardedFor string
}

type requestMetaKey struct{}

// WithRequestMeta returns ctx carrying m.
func WithRequestMeta(ctx context.Context, m RequestMeta) context.Context {
	return context.WithValue(ctx, requestMetaKey{}, m)
}

// RequestMetaFrom returns the request metadata of ctx, if any.
func RequestMetaFrom(ctx context.Context) (RequestMeta, bool) {
	m, ok := ctx.Value(requestMetaKey{}).(RequestMeta)
	return m, ok
}

// addRequestMeta merges the request metadata into an audit entry's meta
// without overwriting keys set by the caller.
func addRequestMeta(ctx context.Context, meta map[string]any) map[string]any {
	rm, ok := RequestMetaFrom(ctx)
	if !ok {
		return meta
	}
	if meta == nil {
		meta = map[string]any{}
	} else {
		cp := make(map[string]any, len(meta)+4)
		for k, v := range meta {
			cp[k] = v
		}
		meta = cp
	}
	set := func(k, v string) {
		if _, exists := meta[k]; !exists && v != "" {
			meta[k] = v
		}
	}
	set("ip", rm.IP)
	set("user_agent", domain.TruncateRunes(rm.UserAgent, 256))
	set("request_id", rm.RequestID)
	set("forwarded_for", domain.TruncateRunes(rm.ForwardedFor, 256))
	return meta
}

// AuditRow is a stored audit entry.
type AuditRow struct {
	ID         int64          `json:"id"`
	Actor      domain.Actor   `json:"actor"`
	Action     string         `json:"action"`
	TargetType string         `json:"target_type"`
	TargetID   string         `json:"target_id"`
	ProjectID  string         `json:"project_id,omitempty"`
	Meta       map[string]any `json:"meta"`
	CreatedAt  time.Time      `json:"created_at"`
}

// AuditScope restricts which entries a non-administrator may see: entries
// of the listed projects, entries targeting the listed teams, and entries
// without a project whose actor is one of the listed actors.
type AuditScope struct {
	ProjectIDs []string
	TeamIDs    []string
	Actors     []domain.Actor
}

// AuditFilter selects audit entries. Scope nil means unrestricted (system
// administrators).
type AuditFilter struct {
	Scope      *AuditScope
	ActorType  string
	ActorID    string
	ProjectIDs []string
	Actions    []string // exact, or prefix when ending in "." or "*" (e.g. "memory.")
	TargetType string
	TargetID   string
	Since      *time.Time
	Until      *time.Time
	BeforeID   int64 // keyset cursor: entries with id < BeforeID
	Limit      int
}

// ListAudit returns audit entries matching f, newest first.
func (q *Q) ListAudit(ctx context.Context, f AuditFilter) ([]*AuditRow, error) {
	var (
		where []string
		args  []any
	)
	if s := f.Scope; s != nil {
		var or []string
		if len(s.ProjectIDs) > 0 {
			or = append(or, "project_id IN ("+placeholders(len(s.ProjectIDs))+")")
			args = append(args, anySlice(s.ProjectIDs)...)
		}
		if len(s.TeamIDs) > 0 {
			or = append(or, "(target_type = 'team' AND target_id IN ("+placeholders(len(s.TeamIDs))+"))")
			args = append(args, anySlice(s.TeamIDs)...)
		}
		for _, a := range s.Actors {
			or = append(or, "(project_id IS NULL AND actor_type = ? AND actor_id = ?)")
			args = append(args, string(a.Type), a.ID)
		}
		if len(or) == 0 {
			return nil, nil
		}
		where = append(where, "("+strings.Join(or, " OR ")+")")
	}
	if f.ActorType != "" {
		where = append(where, "actor_type = ?")
		args = append(args, f.ActorType)
	}
	if f.ActorID != "" {
		where = append(where, "actor_id = ?")
		args = append(args, f.ActorID)
	}
	if len(f.ProjectIDs) > 0 {
		where = append(where, "project_id IN ("+placeholders(len(f.ProjectIDs))+")")
		args = append(args, anySlice(f.ProjectIDs)...)
	}
	if len(f.Actions) > 0 {
		var or []string
		for _, a := range f.Actions {
			if strings.HasSuffix(a, "*") || strings.HasSuffix(a, ".") {
				p := strings.TrimSuffix(a, "*")
				or = append(or, "substr(action, 1, ?) = ?")
				args = append(args, len(p), p)
			} else {
				or = append(or, "action = ?")
				args = append(args, a)
			}
		}
		where = append(where, "("+strings.Join(or, " OR ")+")")
	}
	if f.TargetType != "" {
		where = append(where, "target_type = ?")
		args = append(args, f.TargetType)
	}
	if f.TargetID != "" {
		where = append(where, "target_id = ?")
		args = append(args, f.TargetID)
	}
	if f.Since != nil {
		where = append(where, "created_at >= ?")
		args = append(args, ts(*f.Since))
	}
	if f.Until != nil {
		where = append(where, "created_at < ?")
		args = append(args, ts(*f.Until))
	}
	if f.BeforeID > 0 {
		where = append(where, "id < ?")
		args = append(args, f.BeforeID)
	}
	query := `SELECT id, actor_type, actor_id, action, target_type, target_id, COALESCE(project_id, ''), meta, created_at
		FROM audit_log`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY id DESC LIMIT ?"
	args = append(args, clampLimit(f.Limit))
	rows, err := q.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, mapErr(err, "audit entry")
	}
	defer rows.Close()
	var out []*AuditRow
	for rows.Next() {
		var (
			r                   AuditRow
			actorType, meta, at string
		)
		if err := rows.Scan(&r.ID, &actorType, &r.Actor.ID, &r.Action, &r.TargetType, &r.TargetID, &r.ProjectID, &meta, &at); err != nil {
			return nil, err
		}
		r.Actor.Type, r.CreatedAt = domain.ActorType(actorType), parseTS(at)
		r.Meta = map[string]any{}
		_ = json.Unmarshal([]byte(meta), &r.Meta)
		out = append(out, &r)
	}
	return out, rows.Err()
}
