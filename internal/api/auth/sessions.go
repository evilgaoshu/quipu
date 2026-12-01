package auth

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

// SessionsResponse is the body of GET /v1/auth/sessions and
// GET /v1/users/{id}/sessions.
type SessionsResponse struct {
	Items []*service.WebSession `json:"items"`
}

// RevokeSessionsResponse is the body of DELETE /v1/auth/sessions and
// DELETE /v1/users/{id}/sessions.
type RevokeSessionsResponse struct {
	Revoked int64 `json:"revoked"`
}

// ReauthRequest is the body of POST /v1/auth/reauth. Send code when two-factor
// authentication is enabled for the user, or password otherwise.
type ReauthRequest struct {
	Password string `json:"password,omitempty"`
	Code     string `json:"code,omitempty"`
}

func registerSessions(r *api.Router, a *app.App) {
	reauthByIP := newLimiter(ipBurst, ipEvery)

	r.Handle("POST /v1/auth/reauth", func(w http.ResponseWriter, req *http.Request) error {
		p := api.PrincipalFrom(req.Context())
		if !p.IsUser() {
			return domain.Forbiddenf("only a signed-in Web user can re-authenticate")
		}
		sess := currentSession(req, a)
		if sess == nil {
			return domain.Forbiddenf("only a signed-in Web user can re-authenticate")
		}
		if err := api.RequireJSONSameOrigin(req, a.Config.Server.PublicURL); err != nil {
			return err
		}
		var in ReauthRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		ipKey := clientIP(req)
		if ok, wait := reauthByIP.allow(ipKey); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
			return api.Errorf(http.StatusTooManyRequests, api.CodeRateLimited,
				"too many failed re-authentication attempts; retry in %s", wait.Round(time.Second))
		}
		res, err := a.Sessions.Reauth(req.Context(), p, sess, in.Password, in.Code, ipKey)
		if err != nil {
			if errors.Is(err, domain.ErrInvalid) && (in.Password != "" || strings.TrimSpace(in.Code) != "") {
				reauthByIP.fail(ipKey)
			}
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		api.WriteJSON(w, http.StatusOK, res)
		return nil
	})

	r.Handle("GET /v1/auth/sessions", func(w http.ResponseWriter, req *http.Request) error {
		p := api.PrincipalFrom(req.Context())
		if !p.IsUser() {
			return domain.Forbiddenf("only a signed-in user can list their sessions")
		}
		curID := ""
		if sess := currentSession(req, a); sess != nil {
			curID = sess.ID
		}
		items, err := a.Sessions.ListOwn(req.Context(), p, curID)
		if err != nil {
			return err
		}
		if a.Config.Demo.Enabled && !p.IsAdmin {
			// The demo account is shared: other sessions belong to other
			// visitors, so do not reveal their address or browser.
			for _, it := range items {
				it.IP, it.UserAgent = "", ""
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		api.WriteJSON(w, http.StatusOK, SessionsResponse{Items: items})
		return nil
	})

	r.Handle("DELETE /v1/auth/sessions", func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			// The demo account is shared: revoking "other" sessions would
			// sign out every other visitor.
			return api.DemoRestricted("revoking other sessions")
		}
		p := api.PrincipalFrom(req.Context())
		sess := currentSession(req, a)
		if !p.IsUser() || sess == nil {
			return domain.Forbiddenf("only a signed-in Web user can revoke other sessions")
		}
		n, err := a.Sessions.RevokeOtherOwn(req.Context(), p, sess.ID)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, RevokeSessionsResponse{Revoked: n})
		return nil
	})

	r.Handle("DELETE /v1/auth/sessions/{id}", func(w http.ResponseWriter, req *http.Request) error {
		p := api.PrincipalFrom(req.Context())
		if !p.IsUser() {
			return domain.Forbiddenf("only a signed-in user can revoke their sessions")
		}
		curID := ""
		if sess := currentSession(req, a); sess != nil {
			curID = sess.ID
		}
		if a.Config.Demo.Enabled && req.PathValue("id") != curID {
			// Only signing out the current session is allowed on the shared
			// demo account.
			return api.DemoRestricted("revoking other sessions")
		}
		revokedCurrent, err := a.Sessions.RevokeOwn(req.Context(), p, req.PathValue("id"), curID)
		if err != nil {
			return err
		}
		if revokedCurrent {
			clearSessionCookie(w, req, a)
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})

	r.Handle("GET /v1/users/{id}/sessions", func(w http.ResponseWriter, req *http.Request) error {
		p := api.PrincipalFrom(req.Context())
		if !p.IsUser() || !p.IsAdmin {
			return domain.Forbiddenf("only an administrator can list another user's sessions")
		}
		if err := api.RequireReauth(req, a); err != nil {
			return err
		}
		curID := ""
		if sess := currentSession(req, a); sess != nil {
			curID = sess.ID
		}
		items, err := a.Sessions.ListForUser(req.Context(), p, req.PathValue("id"), curID)
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		api.WriteJSON(w, http.StatusOK, SessionsResponse{Items: items})
		return nil
	})

	r.Handle("DELETE /v1/users/{id}/sessions", func(w http.ResponseWriter, req *http.Request) error {
		p := api.PrincipalFrom(req.Context())
		if !p.IsUser() || !p.IsAdmin {
			return domain.Forbiddenf("only an administrator can revoke another user's sessions")
		}
		if err := api.RequireReauth(req, a); err != nil {
			return err
		}
		curID := ""
		if sess := currentSession(req, a); sess != nil {
			curID = sess.ID
		}
		n, err := a.Sessions.RevokeAllForUser(req.Context(), p, req.PathValue("id"), curID)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, RevokeSessionsResponse{Revoked: n})
		return nil
	})

	r.Handle("DELETE /v1/users/{id}/sessions/{session_id}", func(w http.ResponseWriter, req *http.Request) error {
		p := api.PrincipalFrom(req.Context())
		if !p.IsUser() || !p.IsAdmin {
			return domain.Forbiddenf("only an administrator can revoke another user's sessions")
		}
		if err := api.RequireReauth(req, a); err != nil {
			return err
		}
		curID := ""
		if sess := currentSession(req, a); sess != nil {
			curID = sess.ID
		}
		revokedCurrent, err := a.Sessions.RevokeForUser(req.Context(), p, req.PathValue("id"), req.PathValue("session_id"), curID)
		if err != nil {
			return err
		}
		if revokedCurrent {
			clearSessionCookie(w, req, a)
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
}
