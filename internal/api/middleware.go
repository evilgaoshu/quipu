package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/evilgaoshu/quipu/internal/clientip"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
)

type ctxKey int

const (
	keyPrincipal ctxKey = iota
	keyRequestInfo
)

// requestInfo is a mutable per-request record shared between the logging
// middleware (outermost) and inner layers (auth) that learn more about the
// request.
type requestInfo struct {
	id        string
	logger    *slog.Logger
	principal *domain.Principal
	session   *service.WebSession
}

// ensureRequestInfo returns a context guaranteed to carry a mutable
// *requestInfo slot so authenticators can attach session state even outside
// RequestLogger.
func ensureRequestInfo(ctx context.Context) context.Context {
	if _, ok := ctx.Value(keyRequestInfo).(*requestInfo); ok {
		return ctx
	}
	return context.WithValue(ctx, keyRequestInfo, &requestInfo{})
}

// AttachSession records the authenticated Web session on the request's
// mutable requestInfo slot.
func AttachSession(ctx context.Context, sess *service.WebSession) {
	if ri, ok := ctx.Value(keyRequestInfo).(*requestInfo); ok {
		ri.session = sess
	}
}

// SessionFrom returns the authenticated Web session attached to ctx, or nil.
func SessionFrom(ctx context.Context) *service.WebSession {
	if ri, ok := ctx.Value(keyRequestInfo).(*requestInfo); ok {
		return ri.session
	}
	return nil
}

// WithPrincipal returns ctx carrying the authenticated principal.
func WithPrincipal(ctx context.Context, p *domain.Principal) context.Context {
	if ri, ok := ctx.Value(keyRequestInfo).(*requestInfo); ok {
		ri.principal = p
	}
	return context.WithValue(ctx, keyPrincipal, p)
}

// PrincipalFrom returns the authenticated principal, or nil.
func PrincipalFrom(ctx context.Context) *domain.Principal {
	p, _ := ctx.Value(keyPrincipal).(*domain.Principal)
	return p
}

// RequestID returns the request id, or "".
func RequestID(ctx context.Context) string {
	if ri, ok := ctx.Value(keyRequestInfo).(*requestInfo); ok {
		return ri.id
	}
	return ""
}

// LoggerFrom returns a logger annotated with the request id.
func LoggerFrom(ctx context.Context) *slog.Logger {
	if ri, ok := ctx.Value(keyRequestInfo).(*requestInfo); ok && ri.logger != nil {
		return ri.logger
	}
	return slog.Default()
}

// Middleware wraps a handler.
type Middleware func(http.Handler) http.Handler

// Chain applies middlewares so that the first one is outermost.
func Chain(h http.Handler, mws ...Middleware) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

// statusWriter records the status code and size. It supports Flush and
// Unwrap so streaming (SSE for MCP) keeps working.
type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// RequestLogger assigns a request id (honouring a sane incoming X-Request-ID),
// and logs one line per request with status, duration and principal.
func RequestLogger(logger *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			id := r.Header.Get("X-Request-ID")
			if !validRequestID(id) {
				id = newRequestID()
			}
			w.Header().Set("X-Request-ID", id)
			ri := &requestInfo{id: id, logger: logger.With("request_id", id)}
			sw := &statusWriter{ResponseWriter: w}
			ctx := context.WithValue(r.Context(), keyRequestInfo, ri)
			// Audit entries written while serving the request record where it came from.
			ctx = store.WithRequestMeta(ctx, store.RequestMeta{IP: remoteIP(r), UserAgent: r.UserAgent(),
				RequestID: id, ForwardedFor: r.Header.Get("X-Forwarded-For")})
			next.ServeHTTP(sw, r.WithContext(ctx))
			attrs := []any{
				"method", r.Method,
				"path", r.URL.Path,
				"status", sw.status,
				"bytes", sw.bytes,
				"duration_ms", float64(time.Since(start).Microseconds()) / 1000,
			}
			if p := ri.principal; p != nil {
				attrs = append(attrs, "actor", string(p.Type), "user_id", p.UserID)
				if p.AgentID != "" {
					attrs = append(attrs, "agent_id", p.AgentID)
				}
			}
			level := slog.LevelInfo
			if sw.status >= 500 {
				level = slog.LevelError
			} else if r.URL.Path == "/healthz" {
				level = slog.LevelDebug
			}
			ri.logger.Log(r.Context(), level, "http request", attrs...)
		})
	}
}

// remoteIP is the client address: the TCP peer, or the address a proxy
// listed in server.trusted_proxies forwarded (see internal/clientip).
func remoteIP(r *http.Request) string { return clientip.FromRequest(r) }

func validRequestID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if !(c == '-' || c == '_' || c == '.' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}

func newRequestID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Recoverer turns panics into a 500 JSON error and logs the stack.
func Recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw, ok := w.(*statusWriter)
		if !ok {
			sw = &statusWriter{ResponseWriter: w}
		}
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			if rec == http.ErrAbortHandler {
				panic(rec)
			}
			LoggerFrom(r.Context()).Error("panic serving request", "panic", fmt.Sprint(rec), "stack", string(debug.Stack()))
			if sw.status == 0 {
				WriteJSON(sw, http.StatusInternalServerError, ErrorBody{Error: &Error{Code: CodeInternal, Message: "internal server error"}})
			}
		}()
		next.ServeHTTP(sw, r)
	})
}

// BaselineCSP is the Content-Security-Policy of every response that does not
// set its own: nothing may load, and nothing may frame it. HTML pages (the
// Web UI, the OAuth pages) replace it with a policy of their own.
const BaselineCSP = "default-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// SecurityHeaders sets conservative headers on every response.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", BaselineCSP)
		// No Cross-Origin-Opener-Policy: OAuth clients that open the
		// authorization page in a popup need window.opener to survive.
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
		next.ServeHTTP(w, r)
	})
}
