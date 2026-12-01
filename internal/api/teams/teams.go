// Package teams serves teams, members and invitations:
//
//	/v1/teams                               list, create
//	/v1/teams/{id}                          get, rename, delete; archive / unarchive
//	/v1/teams/{id}/members[/{user_id}]      list, add, change role, remove (or leave)
//	/v1/teams/{id}/invites[/{invite_id}]    list, create (code shown once), revoke
//	/v1/invites/{code}                      public preview of an invitation
//	/v1/invites/accept                      join with an invitation (signed-in user)
//	/v1/invites/signup                      public: register a new user with an invitation
//
// Everything except the public invitation routes is for users only.
package teams

import (
	"net/http"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

func init() { api.RegisterModule("teams", Register) }

// ListResponse is the body of GET /v1/teams.
type ListResponse struct {
	Items []*service.TeamView `json:"items"`
}

// MembersResponse is the body of GET /v1/teams/{id}/members.
type MembersResponse struct {
	Items []service.MemberView `json:"items"`
}

// InvitesResponse is the body of GET /v1/teams/{id}/invites.
type InvitesResponse struct {
	Items []service.InviteView `json:"items"`
}

// AddMemberRequest is the body of POST /v1/teams/{id}/members.
type AddMemberRequest struct {
	// User is a user id or username.
	User string      `json:"user"`
	Role domain.Role `json:"role"`
}

// RoleRequest is the body of PATCH /v1/teams/{id}/members/{user_id}.
type RoleRequest struct {
	Role domain.Role `json:"role"`
}

// InviteRequest is the body of POST /v1/teams/{id}/invites.
type InviteRequest struct {
	Role domain.Role `json:"role,omitempty"`
	// ExpiresInHours is the lifetime (default 168 = 7 days, at most 720).
	ExpiresInHours int    `json:"expires_in_hours,omitempty"`
	Note           string `json:"note,omitempty"`
}

// CreatedInviteResponse adds the shareable link to a new invitation.
type CreatedInviteResponse struct {
	*service.CreatedInvite
	// URL opens the invitation in the Web UI.
	URL string `json:"url"`
}

// AcceptRequest is the body of POST /v1/invites/accept.
type AcceptRequest struct {
	Code string `json:"code"`
}

// SignupResponse is the body of POST /v1/invites/signup.
type SignupResponse struct {
	User *domain.User      `json:"user"`
	Team *service.TeamView `json:"team"`
}

func baseURL(req *http.Request, a *app.App) string {
	if u := strings.TrimRight(a.Config.Server.PublicURL, "/"); u != "" {
		return u
	}
	scheme := "http"
	if req.TLS != nil || strings.EqualFold(req.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + req.Host
}

// Register mounts the routes.
func Register(r *api.Router, a *app.App) {
	principal := func(req *http.Request) *domain.Principal { return api.PrincipalFrom(req.Context()) }

	r.Handle("GET /v1/teams", func(w http.ResponseWriter, req *http.Request) error {
		list, err := a.Teams.List(req.Context(), principal(req), req.URL.Query().Get("all") == "true")
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, ListResponse{Items: list})
		return nil
	})

	r.Handle("POST /v1/teams", func(w http.ResponseWriter, req *http.Request) error {
		var in service.CreateTeamInput
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		t, err := a.Teams.Create(req.Context(), principal(req), in)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusCreated, t)
		return nil
	})

	r.Handle("GET /v1/teams/{id}", func(w http.ResponseWriter, req *http.Request) error {
		t, err := a.Teams.Get(req.Context(), principal(req), req.PathValue("id"))
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, t)
		return nil
	})

	r.Handle("PATCH /v1/teams/{id}", func(w http.ResponseWriter, req *http.Request) error {
		var in service.UpdateTeamInput
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		t, err := a.Teams.Update(req.Context(), principal(req), req.PathValue("id"), in)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, t)
		return nil
	})

	r.Handle("DELETE /v1/teams/{id}", func(w http.ResponseWriter, req *http.Request) error {
		if err := a.Teams.Delete(req.Context(), principal(req), req.PathValue("id")); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})

	for _, archived := range []bool{true, false} {
		path := "POST /v1/teams/{id}/archive"
		if !archived {
			path = "POST /v1/teams/{id}/unarchive"
		}
		r.Handle(path, func(w http.ResponseWriter, req *http.Request) error {
			t, err := a.Teams.Archive(req.Context(), principal(req), req.PathValue("id"), archived)
			if err != nil {
				return err
			}
			api.WriteJSON(w, http.StatusOK, t)
			return nil
		})
	}

	r.Handle("GET /v1/teams/{id}/members", func(w http.ResponseWriter, req *http.Request) error {
		list, err := a.Teams.Members(req.Context(), principal(req), req.PathValue("id"))
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, MembersResponse{Items: list})
		return nil
	})

	r.Handle("POST /v1/teams/{id}/members", func(w http.ResponseWriter, req *http.Request) error {
		p := principal(req)
		if err := a.Teams.CheckManage(req.Context(), p, req.PathValue("id")); err != nil {
			return err
		}
		if err := api.RequireReauth(req, a); err != nil {
			return err
		}
		var in AddMemberRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		if in.Role == "" {
			in.Role = domain.RoleMember
		}
		m, err := a.Teams.AddMember(req.Context(), p, req.PathValue("id"), in.User, in.Role)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusCreated, m)
		return nil
	})

	r.Handle("PATCH /v1/teams/{id}/members/{user_id}", func(w http.ResponseWriter, req *http.Request) error {
		p := principal(req)
		if err := a.Teams.CheckManage(req.Context(), p, req.PathValue("id")); err != nil {
			return err
		}
		if err := api.RequireReauth(req, a); err != nil {
			return err
		}
		var in RoleRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		m, err := a.Teams.SetRole(req.Context(), p, req.PathValue("id"), req.PathValue("user_id"), in.Role)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, m)
		return nil
	})

	r.Handle("DELETE /v1/teams/{id}/members/{user_id}", func(w http.ResponseWriter, req *http.Request) error {
		p := principal(req)
		if err := a.Teams.CheckMemberRemoval(req.Context(), p, req.PathValue("id"), req.PathValue("user_id")); err != nil {
			return err
		}
		if err := api.RequireReauth(req, a); err != nil {
			return err
		}
		if err := a.Teams.RemoveMember(req.Context(), p, req.PathValue("id"), req.PathValue("user_id")); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})

	r.Handle("GET /v1/teams/{id}/invites", func(w http.ResponseWriter, req *http.Request) error {
		list, err := a.Teams.Invites(req.Context(), principal(req), req.PathValue("id"))
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, InvitesResponse{Items: list})
		return nil
	})

	r.Handle("POST /v1/teams/{id}/invites", func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("creating invitations")
		}
		p := principal(req)
		if err := a.Teams.CheckManage(req.Context(), p, req.PathValue("id")); err != nil {
			return err
		}
		if err := api.RequireReauth(req, a); err != nil {
			return err
		}
		var in InviteRequest
		if err := api.DecodeOptionalJSON(w, req, &in); err != nil {
			return err
		}
		if in.ExpiresInHours < 0 {
			return domain.InvalidFieldf("expires_in_hours", "expires_in_hours must be positive")
		}
		inv, err := a.Teams.CreateInvite(req.Context(), p, req.PathValue("id"), service.CreateInviteInput{
			Role: in.Role, ExpiresIn: time.Duration(in.ExpiresInHours) * time.Hour, Note: in.Note,
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		api.WriteJSON(w, http.StatusCreated, CreatedInviteResponse{CreatedInvite: inv, URL: baseURL(req, a) + "/invite/" + inv.Code})
		return nil
	})

	r.Handle("DELETE /v1/teams/{id}/invites/{invite_id}", func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("managing invitations")
		}
		p := principal(req)
		if err := a.Teams.CheckManage(req.Context(), p, req.PathValue("id")); err != nil {
			return err
		}
		if err := api.RequireReauth(req, a); err != nil {
			return err
		}
		if err := a.Teams.RevokeInvite(req.Context(), p, req.PathValue("id"), req.PathValue("invite_id")); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})

	// Public: the code is the credential. Registered before the accept and
	// signup routes; ServeMux prefers the more specific literal paths.
	r.Handle("GET /v1/invites/{code}", func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("invitations")
		}
		pv, err := a.Teams.PreviewInvite(req.Context(), req.PathValue("code"))
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		api.WriteJSON(w, http.StatusOK, pv)
		return nil
	}, api.Public())

	r.Handle("POST /v1/invites/accept", func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("accepting invitations")
		}
		var in AcceptRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		t, err := a.Teams.AcceptInvite(req.Context(), principal(req), in.Code)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, t)
		return nil
	})

	r.Handle("POST /v1/invites/signup", func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("invite registration")
		}
		var in service.SignupInput
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		u, t, err := a.Teams.SignupWithInvite(req.Context(), in)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusCreated, SignupResponse{User: u, Team: t})
		return nil
	}, api.Public())
}
