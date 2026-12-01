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
//
// # Interface contract
//
// Every /v1 route is part of the public API frozen for 1.x (see
// docs/compatibility.md) and must be described in docs/openapi.yaml: the
// contract test in internal/contract enumerates Router.Routes() and fails
// when the code and the specification disagree. Retire a route with
// api.Deprecated, never by removing it within a major version.
package api

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/buildinfo"
)

// HandlerFunc is an HTTP handler that may return an error, which is written
// as a JSON error response (see WriteError).
type HandlerFunc func(w http.ResponseWriter, r *http.Request) error

// APIVersion is the major version of the REST API, sent on every /v1
// response as the Quipu-Api-Version header and reported by /healthz. It only
// changes together with a new URL prefix (/v2) in a new major release.
const APIVersion = "1"

// APIVersionHeader is the response header carrying APIVersion.
const APIVersionHeader = "Quipu-Api-Version"

// Router registers routes on the shared mux with Quipu's conventions.
type Router struct {
	mux    *http.ServeMux
	app    *app.App
	auth   Middleware
	mu     sync.Mutex
	routes []Route
}

// Route describes a registered route (see Router.Routes).
type Route struct {
	// Method is the HTTP method ("" when the pattern has none).
	Method string
	// Path is the pattern's path, e.g. "/v1/memories/{id}".
	Path string
	// Public routes do not require authentication.
	Public bool
	// Deprecated routes answer with Deprecation (and Sunset) headers.
	Deprecated bool
	// Internal routes serve the server-rendered Web pages (sign-in form,
	// stylesheet) and are not part of the documented interface.
	Internal bool
}

// Routes returns the routes registered so far, sorted by path then method.
// The contract test compares them with docs/openapi.yaml.
func (r *Router) Routes() []Route {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := append([]Route(nil), r.routes...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Method < out[j].Method
	})
	return out
}

// splitPattern splits "METHOD [host]/path" into method and path.
func splitPattern(pattern string) (method, path string) {
	pattern = strings.TrimSpace(pattern)
	if i := strings.IndexAny(pattern, " \t"); i >= 0 {
		method, path = pattern[:i], strings.TrimSpace(pattern[i+1:])
	} else {
		path = pattern
	}
	if j := strings.Index(path, "/"); j > 0 {
		path = path[j:] // drop a host
	}
	return method, path
}

// versioned sets the API version header on /v1 responses.
func versioned(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set(APIVersionHeader, APIVersion)
		h.ServeHTTP(w, req)
	})
}

// NewRouter wraps mux. Most code should use Mount instead.
func NewRouter(mux *http.ServeMux, a *app.App) *Router {
	return &Router{mux: mux, app: a, auth: RequireAuth(a)}
}

// App returns the application dependencies.
func (r *Router) App() *app.App { return r.app }

type routeOptions struct {
	public      bool
	internal    bool
	deprecated  *Deprecation
	readTimeout *time.Duration
}

// RouteOption configures a route.
type RouteOption func(*routeOptions)

// Public marks a route as not requiring authentication.
func Public() RouteOption { return func(o *routeOptions) { o.public = true } }

// Internal marks a route as a Web page or asset outside the documented
// interface (docs/compatibility.md: the Web UI is not public); the contract
// test skips it.
func Internal() RouteOption { return func(o *routeOptions) { o.internal = true } }

// Deprecation describes a deprecated route (docs/compatibility.md).
type Deprecation struct {
	// Since is when the route was deprecated, sent as the Deprecation header
	// (RFC 9745, "@<unix seconds>").
	Since time.Time
	// Sunset, if set, is the earliest time the route may go away, sent as
	// the Sunset header (RFC 8594). Removal only happens in a new major
	// version.
	Sunset time.Time
	// Link points to the replacement or migration notes, sent as
	// Link: <...>; rel="deprecation".
	Link string
}

// Deprecated marks a route as deprecated: its responses carry Deprecation,
// Sunset and Link headers, and the first call per process logs a warning.
func Deprecated(d Deprecation) RouteOption { return func(o *routeOptions) { o.deprecated = &d } }

// deprecated adds the deprecation headers and logs the first call.
func deprecated(d Deprecation, method, path string, h http.Handler) http.Handler {
	var once sync.Once
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		hd := w.Header()
		hd.Set("Deprecation", "@"+strconv.FormatInt(d.Since.Unix(), 10))
		if !d.Sunset.IsZero() {
			hd.Set("Sunset", d.Sunset.UTC().Format(http.TimeFormat))
		}
		if d.Link != "" {
			hd.Add("Link", "<"+d.Link+`>; rel="deprecation"`)
		}
		once.Do(func() {
			LoggerFrom(req.Context()).Warn("deprecated API route called; see docs/compatibility.md",
				"method", method, "path", path, "sunset", d.Sunset, "see", d.Link)
		})
		h.ServeHTTP(w, req)
	})
}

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
	method, path := splitPattern(pattern)
	if !o.public {
		h = r.auth(h)
	}
	if o.deprecated != nil {
		h = deprecated(*o.deprecated, method, path, h)
	}
	if strings.HasPrefix(path, "/v1/") {
		h = versioned(h)
	}
	if o.readTimeout != nil {
		// Outermost: the route's limit replaces the server-wide one
		// before anything reads the body.
		h = withReadTimeout(*o.readTimeout, h)
	}
	r.mux.Handle(pattern, h)
	r.mu.Lock()
	r.routes = append(r.routes, Route{Method: method, Path: path, Public: o.public, Deprecated: o.deprecated != nil, Internal: o.internal})
	r.mu.Unlock()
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
// fallback on mux. The returned Router lists the registered routes.
func Mount(mux *http.ServeMux, a *app.App) *Router {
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
	mux.Handle("/v1/", versioned(fallback(mux)))
	return r
}

// HealthResponse is the body of GET /healthz.
type HealthResponse struct {
	Status  string `json:"status"`
	Version string `json:"version"`
	// APIVersion is the REST API major version (APIVersion).
	APIVersion string `json:"api_version"`
	DB         string `json:"db"`
}

func healthz(a *app.App) HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		resp := HealthResponse{Status: "ok", Version: buildinfo.Get().Version, APIVersion: APIVersion, DB: "ok"}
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
