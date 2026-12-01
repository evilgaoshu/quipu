// Package audit serves GET /v1/audit: the audit log, filtered by actor,
// project, action, target and time, newest first, with keyset pagination.
// Visibility is decided by service.AuditService (users only).
package audit

import (
	"net/http"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

func init() { api.RegisterModule("audit", Register) }

func queryTime(req *http.Request, name string) (*time.Time, error) {
	v := strings.TrimSpace(req.URL.Query().Get(name))
	if v == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		if d, derr := time.Parse("2006-01-02", v); derr == nil {
			t = d
		} else {
			return nil, domain.InvalidFieldf(name, "%s must be an RFC 3339 time or a date (YYYY-MM-DD)", name)
		}
	}
	t = t.UTC()
	return &t, nil
}

// Register mounts the route.
func Register(r *api.Router, a *app.App) {
	r.Handle("GET /v1/audit", func(w http.ResponseWriter, req *http.Request) error {
		q := req.URL.Query()
		limit, err := api.QueryInt(req, "limit", 0)
		if err != nil {
			return err
		}
		since, err := queryTime(req, "since")
		if err != nil {
			return err
		}
		until, err := queryTime(req, "until")
		if err != nil {
			return err
		}
		in := service.AuditQuery{
			ActorType: q.Get("actor_type"), ActorID: q.Get("actor_id"), ProjectID: q.Get("project_id"),
			Actions: api.QueryList(req, "action"), TargetType: q.Get("target_type"), TargetID: q.Get("target_id"),
			Since: since, Until: until, Limit: limit, Cursor: q.Get("cursor"),
		}
		p := api.PrincipalFrom(req.Context())
		page, err := a.Audit.List(req.Context(), p, in)
		if err != nil {
			return err
		}
		if a.Config.Demo.Enabled && !p.IsAdmin {
			redactVisitorMeta(page)
		}
		api.WriteJSON(w, http.StatusOK, page)
		return nil
	})
}

// visitorMetaKeys are audit meta fields that identify a client. In demo mode
// every visitor shares one account, so they would expose other visitors.
var visitorMetaKeys = []string{"ip", "user_agent", "forwarded_for"}

// redactVisitorMeta removes client identifying fields from audit entries.
func redactVisitorMeta(page *service.AuditPage) {
	for i := range page.Items {
		m := page.Items[i].Meta
		if len(m) == 0 {
			continue
		}
		cp := make(map[string]any, len(m))
		for k, v := range m {
			cp[k] = v
		}
		for _, k := range visitorMetaKeys {
			delete(cp, k)
		}
		page.Items[i].Meta = cp
	}
}
