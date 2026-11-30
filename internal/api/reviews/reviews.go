// Package reviews serves the review queue under /v1/reviews: listing and
// deciding (approve, optionally with edited content, or reject). Only users
// who can manage a project review its items.
package reviews

import (
	"net/http"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

func init() { api.RegisterModule("reviews", Register) }

// RejectRequest is the body of POST /v1/reviews/{id}/reject.
type RejectRequest struct {
	Note string `json:"note,omitempty"`
}

// Register mounts the routes.
func Register(r *api.Router, a *app.App) {
	principal := func(req *http.Request) *domain.Principal { return api.PrincipalFrom(req.Context()) }

	r.Handle("GET /v1/reviews", func(w http.ResponseWriter, req *http.Request) error {
		q := req.URL.Query()
		limit, err := api.QueryInt(req, "limit", 0)
		if err != nil {
			return err
		}
		page, err := a.Reviews.List(req.Context(), principal(req), service.ListReviewsInput{
			Status: q.Get("status"), ProjectID: q.Get("project_id"), MemoryID: q.Get("memory_id"), SessionID: q.Get("session_id"),
			Limit: limit, Cursor: q.Get("cursor"),
		})
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, page)
		return nil
	})

	// Pending reviews the user can decide: {"pending": N, "by_project": {...}}.
	r.Handle("GET /v1/reviews/count", func(w http.ResponseWriter, req *http.Request) error {
		c, err := a.Reviews.Count(req.Context(), principal(req), req.URL.Query().Get("project_id"))
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, c)
		return nil
	})

	r.Handle("GET /v1/reviews/{id}", func(w http.ResponseWriter, req *http.Request) error {
		v, err := a.Reviews.Get(req.Context(), principal(req), req.PathValue("id"))
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, v)
		return nil
	})

	r.Handle("POST /v1/reviews/{id}/approve", func(w http.ResponseWriter, req *http.Request) error {
		var in service.ApproveInput
		if err := api.DecodeOptionalJSON(w, req, &in); err != nil {
			return err
		}
		d, err := a.Reviews.Approve(req.Context(), principal(req), req.PathValue("id"), in)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, d)
		return nil
	})

	r.Handle("POST /v1/reviews/{id}/reject", func(w http.ResponseWriter, req *http.Request) error {
		var in RejectRequest
		if err := api.DecodeOptionalJSON(w, req, &in); err != nil {
			return err
		}
		d, err := a.Reviews.Reject(req.Context(), principal(req), req.PathValue("id"), in.Note)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, d)
		return nil
	})
}
