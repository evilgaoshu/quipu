// Package api is the HTTP layer: the REST API under /v1, shared middleware
// (request logging, panic recovery, authentication), the JSON error format,
// and the module registry.
//
// # Adding routes
//
// Each feature lives in its own package under internal/api/<feature> and
// registers itself from init:
//
//	package memories
//
//	func init() { api.RegisterModule("memories", Register) }
//
//	func Register(r *api.Router, a *app.App) {
//		r.Handle("GET /v1/memories/{id}", func(w http.ResponseWriter, req *http.Request) error {
//			m, err := a.Memories.Get(req.Context(), api.PrincipalFrom(req.Context()), req.PathValue("id"))
//			if err != nil {
//				return err // domain errors map to 4xx automatically
//			}
//			api.WriteJSON(w, http.StatusOK, m)
//			return nil
//		})
//	}
//
// and is linked into the binary by a one-line file in internal/server:
//
//	// internal/server/module_memories.go
//	package server
//
//	import _ "github.com/evilgaoshu/quipu/internal/api/memories"
//
// Routes are authenticated by default; pass api.Public() for open routes.
// Patterns use Go 1.22 ServeMux syntax ("METHOD /path/{param}"); conflicting
// patterns panic at startup, so collisions between modules surface in tests.
package api

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/buildinfo"
)

// HandlerFunc is an HTTP handler that may return an error, which is written
// as a JSON error response (see WriteError).
type HandlerFunc func(w http.ResponseWriter, r *http.Request) error

// Router registers routes on the shared mux with Quipu's conventions.
type Router struct {
	mux  *http.ServeMux
	app  *app.App
	auth Middleware
}

// NewRouter wraps mux. Most code should use Mount instead.
func NewRouter(mux *http.ServeMux, a *app.App) *Router {
	return &Router{mux: mux, app: a, auth: RequireAuth(a)}
}

// App returns the application dependencies.
func (r *Router) App() *app.App { return r.app }

type routeOptions struct {
	public bool
}

// RouteOption configures a route.
type RouteOption func(*routeOptions)

// Public marks a route as not requiring authentication.
func Public() RouteOption { return func(o *routeOptions) { o.public = true } }

// Handle registers an error-returning handler.
func (r *Router) Handle(pattern string, h HandlerFunc, opts ...RouteOption) {
	r.HandleHTTP(pattern, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if err := h(w, req); err != nil {
			WriteError(w, req, err)
		}
	}), opts...)
}

// HandleHTTP registers a plain http.Handler (for streaming or third-party
// handlers).
func (r *Router) HandleHTTP(pattern string, h http.Handler, opts ...RouteOption) {
	var o routeOptions
	for _, opt := range opts {
		opt(&o)
	}
	if !o.public {
		h = r.auth(h)
	}
	r.mux.Handle(pattern, h)
}

// Module is a feature's route registration function.
type Module func(r *Router, a *app.App)

var (
	modulesMu sync.Mutex
	modules   = map[string]Module{}
)

// RegisterModule registers a feature module under a unique name. Call it
// from the feature package's init function.
func RegisterModule(name string, m Module) {
	modulesMu.Lock()
	defer modulesMu.Unlock()
	if _, dup := modules[name]; dup {
		panic("api: duplicate module " + name)
	}
	modules[name] = m
}

// Modules returns the registered module names, sorted.
func Modules() []string {
	modulesMu.Lock()
	defer modulesMu.Unlock()
	names := make([]string, 0, len(modules))
	for n := range modules {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Mount registers /healthz, every module (in name order) and the /v1/
// fallback on mux.
func Mount(mux *http.ServeMux, a *app.App) {
	r := NewRouter(mux, a)
	r.Handle("GET /healthz", healthz(a), Public())
	modulesMu.Lock()
	names := make([]string, 0, len(modules))
	for n := range modules {
		names = append(names, n)
	}
	sort.Strings(names)
	ms := make([]Module, len(names))
	for i, n := range names {
		ms[i] = modules[n]
	}
	modulesMu.Unlock()
	for _, m := range ms {
		m(r, a)
	}
	mux.Handle("/v1/", fallback(mux))
}

// HealthResponse is the body of GET /healthz.
type HealthResponse struct {
	Status  string `json:"status"`
	Version string `json:"version"`
	DB      string `json:"db"`
}

func healthz(a *app.App) HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		resp := HealthResponse{Status: "ok", Version: buildinfo.Get().Version, DB: "ok"}
		status := http.StatusOK
		if err := a.Store.DB().PingContext(ctx); err != nil {
			resp.Status, resp.DB, status = "degraded", "unavailable", http.StatusServiceUnavailable
			LoggerFrom(r.Context()).Error("healthz: database ping failed", "err", err)
		}
		WriteJSON(w, status, resp)
		return nil
	}
}

// fallback answers unmatched /v1/ requests with JSON: 405 (with Allow) when
// the path exists for other methods, 404 otherwise.
func fallback(mux *http.ServeMux) http.Handler {
	methods := []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var allow []string
		for _, m := range methods {
			if m == r.Method {
				continue
			}
			probe := r.Clone(r.Context())
			probe.Method = m
			if _, pattern := mux.Handler(probe); pattern != "" && pattern != "/v1/" && pattern != "/" {
				allow = append(allow, m)
			}
		}
		if len(allow) > 0 {
			w.Header().Set("Allow", strings.Join(allow, ", "))
			WriteError(w, r, Errorf(http.StatusMethodNotAllowed, CodeMethodNotAllowed, "method %s not allowed on %s", r.Method, r.URL.Path))
			return
		}
		WriteError(w, r, Errorf(http.StatusNotFound, CodeNotFound, "no route for %s %s", r.Method, r.URL.Path))
	})
}
