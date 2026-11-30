// Package relations serves memory relations (issue #25):
//
//	GET    /v1/memories/{id}/relations  {"items":[RelationView]}
//	POST   /v1/memories/{id}/relations  {"to_id","type","note?"} -> 201 RelationView
//	DELETE /v1/memories/{id}/relations  {"to_id"|"from_id","type"} (or query parameters) -> 204
package relations

import (
	"net/http"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

func init() { api.RegisterModule("relations", Register) }

// ListResponse is the body of GET /v1/memories/{id}/relations.
type ListResponse struct {
	Items []*service.RelationView `json:"items"`
}

// Register mounts the routes.
func Register(r *api.Router, a *app.App) {
	r.Handle("GET /v1/memories/{id}/relations", func(w http.ResponseWriter, req *http.Request) error {
		items, err := a.Memories.Relations(req.Context(), api.PrincipalFrom(req.Context()), req.PathValue("id"))
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, ListResponse{Items: items})
		return nil
	})
	r.Handle("POST /v1/memories/{id}/relations", func(w http.ResponseWriter, req *http.Request) error {
		var in service.AddRelationInput
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		v, err := a.Memories.AddRelation(req.Context(), api.PrincipalFrom(req.Context()), req.PathValue("id"), in)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusCreated, v)
		return nil
	})
	r.Handle("DELETE /v1/memories/{id}/relations", func(w http.ResponseWriter, req *http.Request) error {
		var in service.RemoveRelationInput
		if err := api.DecodeOptionalJSON(w, req, &in); err != nil {
			return err
		}
		qv := req.URL.Query()
		if in.ToID == "" && in.FromID == "" {
			in.ToID, in.FromID = qv.Get("to_id"), qv.Get("from_id")
		}
		if in.Type == "" {
			in.Type = domain.RelationType(qv.Get("type"))
		}
		if err := a.Memories.RemoveRelation(req.Context(), api.PrincipalFrom(req.Context()), req.PathValue("id"), in); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
}
