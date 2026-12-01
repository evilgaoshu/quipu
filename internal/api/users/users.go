// Package users serves user management and name resolution:
//
//	GET   /v1/users[?ids=a,b][&q=text]   administrators: every user; others: themselves and their team mates
//	POST  /v1/users             administrators: create a user (with a personal project)
//	GET   /v1/users/{id}
//	PATCH /v1/users/{id}        administrators; users may change their own display_name / email
//	POST  /v1/users/{id}/password  administrators: set a user's password (signs out their sessions;
//	                            by default the user must change it at their next sign-in)
package users

import (
	"net/http"
	"strings"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

func init() { api.RegisterModule("users", Register) }

// ListResponse is the body of GET /v1/users.
type ListResponse struct {
	Items []*domain.User `json:"items"`
}

// PasswordRequest is the body of POST /v1/users/{id}/password.
type PasswordRequest struct {
	Password string `json:"password"`
	// MustChangePassword makes the user change the password at their next
	// sign-in (default true; ignored for your own account).
	MustChangePassword *bool `json:"must_change_password,omitempty"`
}

// Register mounts the routes.
func Register(r *api.Router, a *app.App) {
	principal := func(req *http.Request) *domain.Principal { return api.PrincipalFrom(req.Context()) }

	r.Handle("GET /v1/users", func(w http.ResponseWriter, req *http.Request) error {
		in := service.ListUsersInput{IDs: api.QueryList(req, "ids"), IncludeDisabled: req.URL.Query().Get("include_disabled") != "false",
			Query: req.URL.Query().Get("q")}
		list, err := a.Users.List(req.Context(), principal(req), in)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, ListResponse{Items: list})
		return nil
	})

	r.Handle("POST /v1/users", func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("creating users")
		}
		p := principal(req)
		if !p.IsUser() || !p.IsAdmin {
			return domain.Forbiddenf("only an administrator can create users")
		}
		if err := api.RequireReauth(req, a); err != nil {
			return err
		}
		var in service.AdminCreateUserInput
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		u, err := a.Users.CreateWithProject(req.Context(), p, in)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusCreated, u)
		return nil
	})

	r.Handle("GET /v1/users/{id}", func(w http.ResponseWriter, req *http.Request) error {
		u, err := a.Users.GetVisible(req.Context(), principal(req), req.PathValue("id"))
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, u)
		return nil
	})

	r.Handle("PATCH /v1/users/{id}", func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("editing user profiles")
		}
		p := principal(req)
		if !p.IsUser() {
			return domain.Forbiddenf("this operation requires a user, not an agent")
		}
		id := req.PathValue("id")
		self := p.UserID == id
		if !p.IsAdmin && !self {
			return domain.NotFoundf("user not found")
		}
		var in service.UpdateUserInput
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		if !p.IsAdmin && (in.IsAdmin != nil || in.Disabled != nil) {
			return domain.Forbiddenf("only an administrator can change admin rights or disable users")
		}
		if err := api.RequireReauth(req, a); err != nil {
			return err
		}
		u, err := a.Users.Update(req.Context(), p, id, in)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, u)
		return nil
	})

	r.Handle("POST /v1/users/{id}/password", func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("setting user passwords")
		}
		p := principal(req)
		if !p.IsUser() || !p.IsAdmin {
			return domain.Forbiddenf("only an administrator can set another user's password; use POST /v1/auth/password for your own")
		}
		if err := api.RequireReauth(req, a); err != nil {
			return err
		}
		var in PasswordRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		if strings.TrimSpace(req.PathValue("id")) == "" {
			return domain.NotFoundf("user not found")
		}
		if _, err := a.Users.GetVisible(req.Context(), p, req.PathValue("id")); err != nil {
			return err
		}
		must := in.MustChangePassword == nil || *in.MustChangePassword
		if err := a.Users.SetPasswordWith(req.Context(), p, req.PathValue("id"), in.Password, must); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
}
