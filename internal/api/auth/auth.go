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
//   - Login CSRF: the login endpoints accept only application/json bodies
//     from same-origin pages (Origin / Sec-Fetch-Site).
//   - Users with two-factor authentication get a challenge (202) instead of
//     a session; POST /v1/auth/login/2fa (internal/api/mfa) completes it.
//   - A session whose user must change their password or enrol in
//     two-factor authentication (service.WebSession.RequiredActions) can
//     only reach the endpoints that do that, plus /v1/auth/me and logout.
package auth

import (
	"crypto/subtle"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/clientip"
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
	if len(sess.RequiredActions) > 0 && !allowedWhileRestricted(r) {
		return nil, RequiredActionError(sess.RequiredActions[0])
	}
	api.AttachSession(r.Context(), sess)
	return p, nil
}

// Error codes of requests refused until a required action is done.
const (
	CodePasswordChangeRequired = "password_change_required"
	CodeMFAEnrollmentRequired  = "mfa_enrollment_required"
)

// RequiredActionError is the 403 for a session with a pending required
// action.
func RequiredActionError(action string) error {
	if action == service.ActionEnroll2FA {
		return api.Errorf(http.StatusForbidden, CodeMFAEnrollmentRequired,
			"set up two-factor authentication first (POST /v1/auth/2fa/setup); this server requires it")
	}
	return api.Errorf(http.StatusForbidden, CodePasswordChangeRequired,
		"change your password first (POST /v1/auth/password)")
}

// allowedWhileRestricted lists what a session with required actions may
// call: who am I, password change, two-factor enrolment (and logout, which
// is public).
func allowedWhileRestricted(r *http.Request) bool {
	switch p := r.URL.Path; {
	case p == "/v1/auth/me", p == "/v1/auth/password":
		return true
	case p == "/v1/auth/2fa", p == "/v1/auth/2fa/setup", p == "/v1/auth/2fa/confirm":
		return true
	}
	return false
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
	// RequiredActions lists what the user must do before using the session
	// for anything else: "change_password", "enroll_2fa".
	RequiredActions []string `json:"required_actions,omitempty"`
}

// LoginChallenge is the 202 body of a login that needs a second factor.
type LoginChallenge struct {
	// MFARequired is always true; it tells the response apart from a
	// LoginResponse.
	MFARequired bool `json:"mfa_required"`
	// MFAToken identifies this sign-in in POST /v1/auth/login/2fa.
	MFAToken  string    `json:"mfa_token"`
	ExpiresAt time.Time `json:"expires_at"`
	// Methods are the accepted second factors: "totp", "recovery_code".
	Methods []string `json:"methods"`
}

// NewLoginResponse builds the body of a successful login.
func NewLoginResponse(res *service.LoginResult) LoginResponse {
	return LoginResponse{User: res.User, CSRFToken: res.Session.CSRFToken, ExpiresAt: res.Session.ExpiresAt,
		RequiredActions: res.Session.RequiredActions}
}

// MeResponse is the body of GET /v1/auth/me.
type MeResponse struct {
	Principal *domain.Principal `json:"principal"`
	User      *domain.User      `json:"user,omitempty"`
	Agent     *domain.Agent     `json:"agent,omitempty"`
	// CSRFToken is present only for cookie (Web session) authentication.
	CSRFToken string     `json:"csrf_token,omitempty"`
	ExpiresAt *time.Time `json:"session_expires_at,omitempty"`
	// SessionID identifies the current Web session (cookie auth only).
	SessionID string `json:"session_id,omitempty"`
	// ReauthExpiresAt is when the current step-up re-authentication window
	// ends, omitted once expired or for non-session authentication.
	ReauthExpiresAt *time.Time `json:"reauth_expires_at,omitempty"`
	// RequiredActions is set for a session that must change its password or
	// enrol in two-factor authentication first.
	RequiredActions []string `json:"required_actions,omitempty"`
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
		if err := api.RequireJSONSameOrigin(req, a.Config.Server.PublicURL); err != nil {
			return err
		}
		var in LoginRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		ipKey := clientIP(req)
		userKey := strings.ToLower(strings.TrimSpace(in.Username))
		limits := []struct {
			l   *limiter
			key string
		}{{byIP, ipKey}, {byUser, userKey}}
		if SharedDemoAccount(a, userKey) {
			// The public demo password is published, so failures against the
			// shared account only come from abuse; a per-username lockout
			// would let one client lock every visitor out. Keep the per-IP
			// limit only.
			limits = limits[:1]
		}
		for _, chk := range limits {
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
				if len(limits) > 1 {
					byUser.fail(userKey)
				}
			}
			return err
		}
		byUser.reset(userKey)
		w.Header().Set("Cache-Control", "no-store")
		if res.Challenge != nil {
			api.WriteJSON(w, http.StatusAccepted, LoginChallenge{MFARequired: true, MFAToken: res.Challenge.Token,
				ExpiresAt: res.Challenge.ExpiresAt, Methods: []string{"totp", "recovery_code"}})
			return nil
		}
		http.SetCookie(w, sessionCookie(req, a, res.Token, res.Session.HardExpiresAt))
		api.WriteJSON(w, http.StatusOK, NewLoginResponse(res))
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
				resp.SessionID = sess.ID
				resp.ReauthExpiresAt = a.Sessions.ReauthExpiresAt(sess)
				resp.RequiredActions = sess.RequiredActions
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		api.WriteJSON(w, http.StatusOK, resp)
		return nil
	})

	r.Handle("POST /v1/auth/password", func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("changing passwords")
		}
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

	registerSessions(r, a)
	registerOnboarding(r, a, byIP)
}

// SharedDemoAccount reports whether username (lowercased) is the public demo
// account advertised by [demo] while demo mode is on.
func SharedDemoAccount(a *app.App, username string) bool {
	d := a.Config.Demo
	return d.Enabled && d.Username != "" && strings.EqualFold(username, d.Username)
}

// currentSession returns the request's Web session, preferring the one
// already attached by SessionAuthenticator.
func currentSession(req *http.Request, a *app.App) *service.WebSession {
	if sess := api.SessionFrom(req.Context()); sess != nil {
		if p := api.PrincipalFrom(req.Context()); p == nil || sess.UserID == p.UserID {
			return sess
		}
	}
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

func clearSessionCookie(w http.ResponseWriter, req *http.Request, a *app.App) {
	expired := sessionCookie(req, a, "", time.Time{})
	expired.MaxAge = -1
	http.SetCookie(w, expired)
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

// clientIP is the client address: the TCP peer, or the address a proxy
// listed in server.trusted_proxies forwarded (see internal/clientip).
func clientIP(req *http.Request) string { return clientip.FromRequest(req) }
