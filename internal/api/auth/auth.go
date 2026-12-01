// Package auth serves Web UI authentication under /v1/auth: password login
// with session cookies, logout, password change and "who am I", and
// registers the session-cookie authenticator (with CSRF protection) that
// every other /v1 route accepts besides Bearer API keys.
//
//   - Cookie quipu_session: random token (only its SHA-256 is stored),
//     HttpOnly, SameSite=Lax, Path=/, Secure over HTTPS or when
//     auth.cookie_secure is set. Sessions expire after auth.session_idle
//     without requests (sliding) and at the latest auth.session_max_age
//     after login.
//   - CSRF: cookie-authenticated requests other than GET/HEAD/OPTIONS must
//     send X-CSRF-Token equal to the session's csrf_token (returned by login
//     and GET /v1/auth/me). Bearer-authenticated requests need no token.
//   - Login failures are rate limited per client IP and per username.
package auth

import (
	"crypto/subtle"
	"errors"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

// CookieName is the session cookie.
const CookieName = "quipu_session"

// CSRFHeader carries the CSRF token on cookie-authenticated writes.
const CSRFHeader = "X-CSRF-Token"

// Login rate limits: failed attempts allowed in a burst, and how fast the
// allowance recovers.
var (
	ipBurst, ipEvery     = 20, 6 * time.Second  // ~10 failures/minute per IP
	userBurst, userEvery = 10, 30 * time.Second // ~2 failures/minute per username
)

func init() {
	api.RegisterModule("auth", Register)
	api.RegisterAuthenticator("session", 10, SessionAuthenticator)
}

// SessionAuthenticator authenticates /v1 requests carrying the session
// cookie and enforces the CSRF token on unsafe methods. Other paths (/mcp)
// accept API keys only.
func SessionAuthenticator(r *http.Request, a *app.App) (*domain.Principal, error) {
	if !strings.HasPrefix(r.URL.Path, "/v1/") {
		return nil, nil
	}
	c, err := r.Cookie(CookieName)
	if err != nil || c.Value == "" {
		return nil, nil
	}
	p, sess, err := a.Sessions.Authenticate(r.Context(), c.Value)
	if err != nil {
		return nil, err
	}
	if !safeMethod(r.Method) {
		got := r.Header.Get(CSRFHeader)
		if got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(sess.CSRFToken)) != 1 {
			return nil, api.Errorf(http.StatusForbidden, api.CodeCSRF,
				"missing or invalid %s header (get the token from POST /v1/auth/login or GET /v1/auth/me)", CSRFHeader)
		}
	}
	return p, nil
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// LoginRequest is the body of POST /v1/auth/login.
type LoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// LoginResponse is the body of a successful login.
type LoginResponse struct {
	User      *domain.User `json:"user"`
	CSRFToken string       `json:"csrf_token"`
	ExpiresAt time.Time    `json:"expires_at"`
}

// MeResponse is the body of GET /v1/auth/me.
type MeResponse struct {
	Principal *domain.Principal `json:"principal"`
	User      *domain.User      `json:"user,omitempty"`
	Agent     *domain.Agent     `json:"agent,omitempty"`
	// CSRFToken is present only for cookie (Web session) authentication.
	CSRFToken string     `json:"csrf_token,omitempty"`
	ExpiresAt *time.Time `json:"session_expires_at,omitempty"`
}

// PasswordRequest is the body of POST /v1/auth/password.
type PasswordRequest struct {
	OldPassword string `json:"old_password"`
	NewPassword string `json:"new_password"`
}

// Register mounts the routes.
func Register(r *api.Router, a *app.App) {
	byIP := newLimiter(ipBurst, ipEvery)
	byUser := newLimiter(userBurst, userEvery)

	r.Handle("POST /v1/auth/login", func(w http.ResponseWriter, req *http.Request) error {
		var in LoginRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		ipKey := clientIP(req)
		userKey := strings.ToLower(strings.TrimSpace(in.Username))
		for _, chk := range []struct {
			l   *limiter
			key string
		}{{byIP, ipKey}, {byUser, userKey}} {
			if ok, wait := chk.l.allow(chk.key); !ok {
				w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
				return api.Errorf(http.StatusTooManyRequests, api.CodeRateLimited, "too many failed logins; retry in %s", wait.Round(time.Second))
			}
		}
		res, err := a.Sessions.Login(req.Context(), in.Username, in.Password,
			service.LoginMeta{IP: ipKey, UserAgent: req.UserAgent()})
		if err != nil {
			if errors.Is(err, domain.ErrUnauthenticated) {
				byIP.fail(ipKey)
				byUser.fail(userKey)
			}
			return err
		}
		byUser.reset(userKey)
		http.SetCookie(w, sessionCookie(req, a, res.Token, res.Session.HardExpiresAt))
		w.Header().Set("Cache-Control", "no-store")
		api.WriteJSON(w, http.StatusOK, LoginResponse{User: res.User, CSRFToken: res.Session.CSRFToken, ExpiresAt: res.Session.ExpiresAt})
		return nil
	}, api.Public())

	// Logout is public so that a stale cookie can always be cleared; a live
	// session still needs its CSRF token.
	r.Handle("POST /v1/auth/logout", func(w http.ResponseWriter, req *http.Request) error {
		if c, err := req.Cookie(CookieName); err == nil && c.Value != "" {
			if _, err := SessionAuthenticator(req, a); err != nil && !errors.Is(err, domain.ErrUnauthenticated) {
				return err
			}
			if err := a.Sessions.Logout(req.Context(), c.Value); err != nil {
				return err
			}
		}
		expired := sessionCookie(req, a, "", time.Time{})
		expired.MaxAge = -1
		http.SetCookie(w, expired)
		w.WriteHeader(http.StatusNoContent)
		return nil
	}, api.Public())

	r.Handle("GET /v1/auth/me", func(w http.ResponseWriter, req *http.Request) error {
		p := api.PrincipalFrom(req.Context())
		resp := MeResponse{Principal: p}
		switch {
		case p.IsAgent():
			ag, err := a.Agents.Get(req.Context(), p, p.AgentID)
			if err != nil {
				return err
			}
			resp.Agent = ag
		case p.IsUser():
			u, err := a.Users.Get(req.Context(), p.UserID)
			if err != nil {
				return err
			}
			resp.User = u
			if sess := currentSession(req, a); sess != nil {
				resp.CSRFToken, resp.ExpiresAt = sess.CSRFToken, &sess.ExpiresAt
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		api.WriteJSON(w, http.StatusOK, resp)
		return nil
	})

	r.Handle("POST /v1/auth/password", func(w http.ResponseWriter, req *http.Request) error {
		var in PasswordRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		keep := ""
		if sess := currentSession(req, a); sess != nil {
			keep = sess.ID
		}
		if err := a.Sessions.ChangePassword(req.Context(), api.PrincipalFrom(req.Context()), in.OldPassword, in.NewPassword, keep); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
}

// currentSession returns the request's Web session, if it has a valid cookie.
func currentSession(req *http.Request, a *app.App) *service.WebSession {
	c, err := req.Cookie(CookieName)
	if err != nil || c.Value == "" {
		return nil
	}
	p, sess, err := a.Sessions.Authenticate(req.Context(), c.Value)
	if err != nil || p.UserID != api.PrincipalFrom(req.Context()).UserID {
		return nil
	}
	return sess
}

// SetSessionCookie sets the session cookie after a sign-in made outside
// this package (the OAuth sign-in page).
func SetSessionCookie(w http.ResponseWriter, req *http.Request, a *app.App, token string, expires time.Time) {
	http.SetCookie(w, sessionCookie(req, a, token, expires))
}

// SecureRequest reports whether cookies set for req must be Secure.
func SecureRequest(req *http.Request, a *app.App) bool { return secureRequest(req, a) }

func sessionCookie(req *http.Request, a *app.App, value string, expires time.Time) *http.Cookie {
	c := &http.Cookie{
		Name:     CookieName,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secureRequest(req, a),
	}
	if !expires.IsZero() {
		c.Expires = expires.UTC()
		c.MaxAge = int(time.Until(expires).Seconds())
	}
	return c
}

func secureRequest(req *http.Request, a *app.App) bool {
	return a.Config.Auth.CookieSecure || req.TLS != nil ||
		strings.EqualFold(req.Header.Get("X-Forwarded-Proto"), "https") ||
		strings.HasPrefix(strings.ToLower(a.Config.Server.PublicURL), "https://")
}

// clientIP is the TCP peer address. Forwarding headers are not trusted:
// behind a reverse proxy all clients share the proxy's bucket, which only
// makes the limit stricter.
func clientIP(req *http.Request) string {
	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		return req.RemoteAddr
	}
	return host
}
