// Package projects serves /v1/projects: listing, creation, rename,
// archival, settings (policy) and bindings.
package projects

import (
	"net/http"
	"strings"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

func init() { api.RegisterModule("projects", Register) }

// ListResponse is the body of GET /v1/projects.
type ListResponse struct {
	Items []authz.ProjectAccess `json:"items"`
}

// publicPerms hides opt-in permissions added after 1.0 from project
// responses: released 1.x clients reject the whole response when they meet an
// unknown permission name. Grants (/v1/agents/{id}/grants) report them.
func publicPerms(p domain.Perm) domain.Perm { return p.Intersect(domain.PermAll) }

// BindingRequest is a binding in a request body. type is git_remote (alias
// repo) or path; the pattern may also be sent as value.
type BindingRequest struct {
	Type    string `json:"type"`
	Pattern string `json:"pattern,omitempty"`
	Value   string `json:"value,omitempty"`
}

func (b BindingRequest) input() service.BindingInput {
	t := strings.ToLower(strings.TrimSpace(b.Type))
	if t == "repo" {
		t = string(domain.BindingGitRemote)
	}
	pat := b.Pattern
	if pat == "" {
		pat = b.Value
	}
	return service.BindingInput{Type: domain.BindingType(t), Pattern: pat}
}

// CreateRequest is the body of POST /v1/projects.
type CreateRequest struct {
	Name        string           `json:"name"`
	Kind        string           `json:"kind,omitempty"`    // personal (default) | team
	TeamID      string           `json:"team_id,omitempty"` // team projects
	Description string           `json:"description,omitempty"`
	Bindings    []BindingRequest `json:"bindings,omitempty"`
}

// UpdateRequest is the body of PATCH /v1/projects/{id}.
type UpdateRequest struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
}

// BindingsResponse is the body of GET /v1/projects/{id}/bindings.
type BindingsResponse struct {
	Items []domain.Binding `json:"items"`
}

// Register mounts the routes.
func Register(r *api.Router, a *app.App) {
	principal := func(req *http.Request) *domain.Principal { return api.PrincipalFrom(req.Context()) }
	// respond re-reads the project so every project response has the same
	// shape: {"project", "perms", "can_manage"}.
	respond := func(w http.ResponseWriter, req *http.Request, status int, id string) error {
		pa, err := a.Projects.Get(req.Context(), principal(req), id)
		if err != nil {
			return err
		}
		pa.Perms = publicPerms(pa.Perms)
		api.WriteJSON(w, status, pa)
		return nil
	}

	r.Handle("GET /v1/projects", func(w http.ResponseWriter, req *http.Request) error {
		list, err := a.Projects.List(req.Context(), principal(req))
		if err != nil {
			return err
		}
		if list == nil {
			list = []authz.ProjectAccess{}
		}
		for i := range list {
			list[i].Perms = publicPerms(list[i].Perms)
		}
		api.WriteJSON(w, http.StatusOK, ListResponse{Items: list})
		return nil
	})

	r.Handle("POST /v1/projects", func(w http.ResponseWriter, req *http.Request) error {
		var in CreateRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		ci := service.CreateProjectInput{Kind: domain.ProjectKind(in.Kind), TeamID: in.TeamID, Name: in.Name, Description: in.Description}
		for _, b := range in.Bindings {
			ci.Bindings = append(ci.Bindings, b.input())
		}
		proj, err := a.Projects.Create(req.Context(), principal(req), ci)
		if err != nil {
			return err
		}
		return respond(w, req, http.StatusCreated, proj.ID)
	})

	r.Handle("GET /v1/projects/{id}", func(w http.ResponseWriter, req *http.Request) error {
		return respond(w, req, http.StatusOK, req.PathValue("id"))
	})

	r.Handle("PATCH /v1/projects/{id}", func(w http.ResponseWriter, req *http.Request) error {
		var in UpdateRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		if in.Name == nil && in.Description == nil {
			return domain.Invalidf("nothing to update (name, description)")
		}
		proj, err := a.Projects.Update(req.Context(), principal(req), req.PathValue("id"),
			service.UpdateProjectInput{Name: in.Name, Description: in.Description})
		if err != nil {
			return err
		}
		return respond(w, req, http.StatusOK, proj.ID)
	})

	for _, archived := range []bool{true, false} {
		path := "POST /v1/projects/{id}/archive"
		if !archived {
			path = "POST /v1/projects/{id}/unarchive"
		}
		r.Handle(path, func(w http.ResponseWriter, req *http.Request) error {
			proj, err := a.Projects.Archive(req.Context(), principal(req), req.PathValue("id"), archived)
			if err != nil {
				return err
			}
			return respond(w, req, http.StatusOK, proj.ID)
		})
	}

	r.Handle("GET /v1/projects/{id}/settings", func(w http.ResponseWriter, req *http.Request) error {
		v, err := a.Projects.Settings(req.Context(), principal(req), req.PathValue("id"))
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, v)
		return nil
	})

	r.Handle("PUT /v1/projects/{id}/settings", func(w http.ResponseWriter, req *http.Request) error {
		var in service.ProjectSettingsInput
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		v, err := a.Projects.PutSettings(req.Context(), principal(req), req.PathValue("id"), in)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, v)
		return nil
	})

	r.Handle("GET /v1/projects/{id}/bindings", func(w http.ResponseWriter, req *http.Request) error {
		bs, err := a.Projects.Bindings(req.Context(), principal(req), req.PathValue("id"))
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, BindingsResponse{Items: bs})
		return nil
	})

	r.Handle("POST /v1/projects/{id}/bindings", func(w http.ResponseWriter, req *http.Request) error {
		var in BindingRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		b, err := a.Projects.AddBinding(req.Context(), principal(req), req.PathValue("id"), in.input())
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusCreated, b)
		return nil
	})

	r.Handle("DELETE /v1/projects/{id}/bindings/{binding_id}", func(w http.ResponseWriter, req *http.Request) error {
		if err := a.Projects.RemoveBinding(req.Context(), principal(req), req.PathValue("id"), req.PathValue("binding_id")); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
}
