// Package stats serves the statistics panel (issue #21) and dogfood usage reports:
//
//	GET /v1/stats/overview    memory counts, stale, reviews, trends, writers
//	GET /v1/stats/injections  injections, hits, tokens, budget use, top memories
//	GET /v1/stats/usage       extraction runs and provider calls
//	GET /v1/stats/report      usage & capture-health report (Experimental)
//
// Query parameters: project_id (comma-separated or repeated; default every
// readable project), days (1–365, default 30; 7 for report), since (report),
// top (injections/report, 1–50).
package stats

import (
	"net/http"
	"strings"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

func init() { api.RegisterModule("stats", Register) }

func query(req *http.Request) (service.StatsQuery, error) {
	q := service.StatsQuery{ProjectIDs: api.QueryList(req, "project_id")}
	var err error
	if q.Days, err = api.QueryInt(req, "days", 0); err != nil {
		return q, err
	}
	if q.Top, err = api.QueryInt(req, "top", 0); err != nil {
		return q, err
	}
	return q, nil
}

func reportQuery(req *http.Request) (service.ReportQuery, error) {
	q := service.ReportQuery{ProjectIDs: api.QueryList(req, "project_id")}
	var err error
	if q.Days, err = api.QueryInt(req, "days", 0); err != nil {
		return q, err
	}
	if q.Top, err = api.QueryInt(req, "top", 0); err != nil {
		return q, err
	}
	if sinceRaw := strings.TrimSpace(req.URL.Query().Get("since")); sinceRaw != "" {
		t, err := service.ParseSince(sinceRaw, domain.Now())
		if err != nil {
			return q, err
		}
		q.Since = t
	}
	return q, nil
}

// Register mounts the routes.
func Register(r *api.Router, a *app.App) {
	handle := func(path string, fn func(req *http.Request, q service.StatsQuery) (any, error)) {
		r.Handle("GET "+path, func(w http.ResponseWriter, req *http.Request) error {
			q, err := query(req)
			if err != nil {
				return err
			}
			out, err := fn(req, q)
			if err != nil {
				return err
			}
			api.WriteJSON(w, http.StatusOK, out)
			return nil
		})
	}
	handle("/v1/stats/overview", func(req *http.Request, q service.StatsQuery) (any, error) {
		return a.Stats.Overview(req.Context(), api.PrincipalFrom(req.Context()), q)
	})
	handle("/v1/stats/injections", func(req *http.Request, q service.StatsQuery) (any, error) {
		return a.Stats.Injections(req.Context(), api.PrincipalFrom(req.Context()), q)
	})
	handle("/v1/stats/usage", func(req *http.Request, q service.StatsQuery) (any, error) {
		return a.Stats.Usage(req.Context(), api.PrincipalFrom(req.Context()), q)
	})
	r.Handle("GET /v1/stats/report", func(w http.ResponseWriter, req *http.Request) error {
		q, err := reportQuery(req)
		if err != nil {
			return err
		}
		out, err := a.Stats.Report(req.Context(), api.PrincipalFrom(req.Context()), q)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, out)
		return nil
	})
}
