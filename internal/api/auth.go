package api

import (
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
)

// Authenticator extracts a principal from a request. It returns (nil, nil)
// when the request carries no credentials of its kind, so the next
// authenticator can try; it returns an error when credentials are present
// but invalid (the request is then rejected without trying others).
type Authenticator func(r *http.Request, a *app.App) (*domain.Principal, error)

type namedAuthenticator struct {
	name  string
	order int
	fn    Authenticator
}

var (
	authMu         sync.RWMutex
	authenticators = []namedAuthenticator{{name: "bearer", order: 0, fn: BearerAuthenticator}}
)

// RegisterAuthenticator adds an authenticator (e.g. the Web UI's session
// cookie) tried after the built-in Bearer API key authenticator, in
// ascending order. Call from an init function.
func RegisterAuthenticator(name string, order int, fn Authenticator) {
	authMu.Lock()
	defer authMu.Unlock()
	authenticators = append(authenticators, namedAuthenticator{name: name, order: order, fn: fn})
	sort.SliceStable(authenticators, func(i, j int) bool { return authenticators[i].order < authenticators[j].order })
}

// TokenAuthenticator authenticates a bearer token of a registered kind.
type TokenAuthenticator func(r *http.Request, a *app.App, token string) (*domain.Principal, error)

var tokenKinds = map[string]TokenAuthenticator{}

// RegisterBearerPrefix routes bearer tokens starting with prefix (such as
// OAuth access tokens, "qpa_") to fn instead of the API key check. Call
// from an init function.
func RegisterBearerPrefix(prefix string, fn TokenAuthenticator) {
	authMu.Lock()
	defer authMu.Unlock()
	if _, dup := tokenKinds[prefix]; dup {
		panic("api: duplicate bearer prefix " + prefix)
	}
	tokenKinds[prefix] = fn
}

// BearerAuthenticator authenticates "Authorization: Bearer qp_..." API keys
// and the token kinds registered with RegisterBearerPrefix.
func BearerAuthenticator(r *http.Request, a *app.App) (*domain.Principal, error) {
	h := r.Header.Get("Authorization")
	if h == "" {
		return nil, nil
	}
	scheme, token, ok := strings.Cut(h, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" {
		return nil, domain.Unauthenticatedf("Authorization header must be \"Bearer <api key>\"")
	}
	token = strings.TrimSpace(token)
	authMu.RLock()
	var fn TokenAuthenticator
	for prefix, f := range tokenKinds {
		if strings.HasPrefix(token, prefix) {
			fn = f
		}
	}
	authMu.RUnlock()
	if fn != nil {
		return fn(r, a, token)
	}
	return a.Agents.Authenticate(r.Context(), token)
}

// Authenticate runs the registered authenticators. It returns
// domain.ErrUnauthenticated when no credentials were presented.
func Authenticate(r *http.Request, a *app.App) (*domain.Principal, error) {
	authMu.RLock()
	list := authenticators
	authMu.RUnlock()
	for _, au := range list {
		p, err := au.fn(r, a)
		if err != nil {
			return nil, err
		}
		if p != nil {
			return p, nil
		}
	}
	return nil, domain.Unauthenticatedf("authentication required: send \"Authorization: Bearer <api key>\"")
}

// RequireAuth is middleware that authenticates the request and stores the
// principal in the context (see PrincipalFrom), or responds 401.
func RequireAuth(a *app.App) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r = r.WithContext(ensureRequestInfo(r.Context()))
			p, err := Authenticate(r, a)
			if err != nil {
				WriteError(w, r, err)
				return
			}
			next.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), p)))
		})
	}
}

// RequireReauth enforces step-up re-authentication for Web session requests.
// Callers must run authorization checks first so unauthorized callers receive
// 403 forbidden / 404 not_found rather than 403 reauth_required. Non-session
// principals (agents, system) are unaffected.
func RequireReauth(req *http.Request, a *app.App) error {
	p := PrincipalFrom(req.Context())
	if p == nil || !p.IsUser() {
		return nil
	}
	sess := SessionFrom(req.Context())
	if sess == nil || !a.Sessions.NeedsReauth(sess) {
		return nil
	}
	methods := []string{"password"}
	enabled, err := a.MFA.Enabled(req.Context(), p.UserID)
	if err != nil {
		return err
	}
	if enabled {
		methods = []string{"totp", "recovery_code"}
	}
	return &Error{
		Status:  http.StatusForbidden,
		Code:    CodeReauthRequired,
		Message: "re-authentication required for this operation (POST /v1/auth/reauth)",
		Methods: methods,
	}
}
