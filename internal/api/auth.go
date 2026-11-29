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

// BearerAuthenticator authenticates "Authorization: Bearer qp_..." API keys.
func BearerAuthenticator(r *http.Request, a *app.App) (*domain.Principal, error) {
	h := r.Header.Get("Authorization")
	if h == "" {
		return nil, nil
	}
	scheme, token, ok := strings.Cut(h, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" {
		return nil, domain.Unauthenticatedf("Authorization header must be \"Bearer <api key>\"")
	}
	return a.Agents.Authenticate(r.Context(), strings.TrimSpace(token))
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
			p, err := Authenticate(r, a)
			if err != nil {
				WriteError(w, r, err)
				return
			}
			next.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), p)))
		})
	}
}
