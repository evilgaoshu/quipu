// Package projects serves the read side of /v1/projects. It is the reference
// module for the REST milestone, which extends it (create, update, settings,
// bindings) and adds sibling packages for memories, agents, reviews, ...
package projects

import (
	"net/http"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/authz"
)

func init() { api.RegisterModule("projects", Register) }

// ListResponse is the body of GET /v1/projects.
type ListResponse struct {
	Projects []authz.ProjectAccess `json:"projects"`
}

// Register mounts the routes.
func Register(r *api.Router, a *app.App) {
	r.Handle("GET /v1/projects", func(w http.ResponseWriter, req *http.Request) error {
		list, err := a.Projects.List(req.Context(), api.PrincipalFrom(req.Context()))
		if err != nil {
			return err
		}
		if list == nil {
			list = []authz.ProjectAccess{}
		}
		api.WriteJSON(w, http.StatusOK, ListResponse{Projects: list})
		return nil
	})

	r.Handle("GET /v1/projects/{id}", func(w http.ResponseWriter, req *http.Request) error {
		pa, err := a.Projects.Get(req.Context(), api.PrincipalFrom(req.Context()), req.PathValue("id"))
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, pa)
		return nil
	})
}
