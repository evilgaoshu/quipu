// Package search serves hybrid retrieval and vector index endpoints:
//
//	POST /v1/search          hybrid search (agents and users, read permission)
//	GET  /v1/index/status    index state (users only)
//	POST /v1/index/rebuild   queue a background rebuild (administrators only)
package search

import (
	"net/http"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/search"
)

func init() { api.RegisterModule("search", Register) }

// SearchRequest is the body of POST /v1/search.
type SearchRequest struct {
	Query      string   `json:"query"`
	ProjectIDs []string `json:"project_ids,omitempty"`
	Kinds      []string `json:"kinds,omitempty"`
	Limit      int      `json:"limit,omitempty"`
}

// RebuildRequest is the optional body of POST /v1/index/rebuild.
type RebuildRequest struct {
	// Force re-embeds every memory; by default only missing or stale
	// vectors are computed.
	Force bool `json:"force,omitempty"`
}

// RebuildResponse is the body of a 202 from POST /v1/index/rebuild.
type RebuildResponse struct {
	JobID  int64 `json:"job_id"`
	Queued bool  `json:"queued"`
}

// Register mounts the routes.
func Register(r *api.Router, a *app.App) {
	r.Handle("POST /v1/search", func(w http.ResponseWriter, req *http.Request) error {
		var in SearchRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		kinds := make([]domain.MemoryKind, 0, len(in.Kinds))
		for _, k := range in.Kinds {
			kinds = append(kinds, domain.MemoryKind(k))
		}
		res, err := a.Search.Search(req.Context(), api.PrincipalFrom(req.Context()), search.Request{
			Query: in.Query, ProjectIDs: in.ProjectIDs, Kinds: kinds, Limit: in.Limit,
		})
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, res)
		return nil
	})

	r.Handle("GET /v1/index/status", func(w http.ResponseWriter, req *http.Request) error {
		if err := RequireUser(api.PrincipalFrom(req.Context())); err != nil {
			return err
		}
		st, err := a.Search.IndexStatus(req.Context())
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, st)
		return nil
	})

	r.Handle("POST /v1/index/rebuild", func(w http.ResponseWriter, req *http.Request) error {
		if err := RequireAdmin(api.PrincipalFrom(req.Context())); err != nil {
			return err
		}
		var in RebuildRequest
		if req.ContentLength != 0 {
			if err := api.DecodeJSON(w, req, &in); err != nil {
				return err
			}
		}
		id, err := a.Search.Rebuild(req.Context(), in.Force)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusAccepted, RebuildResponse{JobID: id, Queued: true})
		return nil
	})
}

// RequireUser rejects agent principals.
func RequireUser(p *domain.Principal) error {
	if p == nil || p.Type == "" {
		return domain.Unauthenticatedf("authentication required")
	}
	if !p.IsUser() {
		return domain.Forbiddenf("this endpoint requires a signed-in user, not an agent API key")
	}
	return nil
}

// RequireAdmin rejects agents and non-administrators.
func RequireAdmin(p *domain.Principal) error {
	if err := RequireUser(p); err != nil {
		return err
	}
	if !p.IsAdmin {
		return domain.Forbiddenf("this endpoint requires an administrator")
	}
	return nil
}
