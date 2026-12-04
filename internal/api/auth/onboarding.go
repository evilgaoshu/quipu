package auth

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/clientip"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
)

// LocalTicketRequest is the body of POST /v1/auth/local-ticket.
type LocalTicketRequest struct {
	Ticket string `json:"ticket"`
}

// proxyHeaders lists headers that indicate a request traversed an HTTP proxy
// or CDN. This is defense in depth on top of deployment config checks
// (loopback-only server.listen, no remote server.public_url, TCP peer not in
// server.trusted_proxies) and a loopback Host/Origin check.
var proxyHeaders = []string{
	clientip.HeaderXForwardedFor,
	clientip.HeaderForwarded,
	clientip.HeaderXRealIP,
	"X-Forwarded-Host",
	"X-Forwarded-Proto",
	"X-Forwarded-Port",
	"X-Forwarded-Server",
	"X-Original-Forwarded-For",
	"Via",
	"CF-Connecting-IP",
	"True-Client-IP",
}

func registerOnboarding(r *api.Router, a *app.App, byIP *limiter) {
	demoByIP := newLimiter(ipBurst, ipEvery)

	r.Handle("POST /v1/auth/demo", func(w http.ResponseWriter, req *http.Request) error {
		if !a.Config.Demo.Enabled {
			return api.Errorf(http.StatusNotFound, api.CodeNotFound, "demo mode is not enabled")
		}
		if err := api.RequireJSONSameOrigin(req, a.Config.Server.PublicURL); err != nil {
			return err
		}
		if err := decodeOptionalEmptyJSON(w, req); err != nil {
			return err
		}
		ipKey := clientIP(req)
		for _, lim := range []*limiter{byIP, demoByIP} {
			if ok, wait := lim.allow(ipKey); !ok {
				w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
				return api.Errorf(http.StatusTooManyRequests, api.CodeRateLimited, "too many demo logins; retry in %s", wait.Round(time.Second))
			}
		}
		demoByIP.fail(ipKey)
		res, err := a.Sessions.LoginDemo(req.Context(), a.Config.Demo.Username,
			service.LoginMeta{IP: ipKey, UserAgent: req.UserAgent()})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		http.SetCookie(w, sessionCookie(req, a, res.Token, res.Session.HardExpiresAt))
		api.WriteJSON(w, http.StatusOK, NewLoginResponse(res))
		return nil
	}, api.Public())

	r.Handle("POST /v1/auth/local-ticket", func(w http.ResponseWriter, req *http.Request) error {
		ipKey := clientIP(req)
		if reason, err := requireDirectLoopback(req, a); err != nil {
			if ok, _ := byIP.allow(ipKey); ok {
				_ = a.Store.InsertAudit(req.Context(), &store.AuditEntry{
					Actor:      domain.Actor{Type: domain.ActorUser},
					Action:     "auth.local_ticket_failed",
					TargetType: "user",
					Meta: map[string]any{
						"ip":      ipKey,
						"peer_ip": clientip.PeerIP(req),
						"host":    domain.TruncateRunes(req.Host, 128),
						"reason":  reason,
					},
				})
			}
			return err
		}
		// Never accept server.public_url as a valid Origin for local tickets:
		// Origin (when present) must match the loopback request Host itself.
		if err := api.RequireJSONSameOrigin(req, ""); err != nil {
			return err
		}
		if ok, wait := byIP.allow(ipKey); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
			return api.Errorf(http.StatusTooManyRequests, api.CodeRateLimited, "too many failed logins; retry in %s", wait.Round(time.Second))
		}
		var in LocalTicketRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		res, err := a.Sessions.LoginWithLocalTicket(req.Context(), in.Ticket,
			service.LoginMeta{IP: ipKey, UserAgent: req.UserAgent()})
		if err != nil {
			if errors.Is(err, domain.ErrUnauthenticated) {
				byIP.fail(ipKey)
			}
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		http.SetCookie(w, sessionCookie(req, a, res.Token, res.Session.HardExpiresAt))
		api.WriteJSON(w, http.StatusOK, NewLoginResponse(res))
		return nil
	}, api.Public())
}

// requireDirectLoopback enforces that this instance is running in loopback-only
// local mode (not exposed remotely or behind a reverse proxy) and that req
// arrived directly over loopback with a loopback Host header and no proxy
// forwarding headers. It does not rely on X-Forwarded-For to decide whether a
// request is local.
func requireDirectLoopback(req *http.Request, a *app.App) (string, error) {
	if !a.Config.Server.ListenIsLoopback() {
		return "non_loopback_listen", api.Errorf(http.StatusForbidden, api.CodeForbidden,
			"local ticket login is disabled when the server listens on a non-loopback address")
	}
	if config.IsRemotePublicURL(a.Config.Server.PublicURL) {
		return "remote_public_url", api.Errorf(http.StatusForbidden, api.CodeForbidden,
			"local ticket login is disabled when server.public_url is configured for remote access")
	}
	peer := clientip.PeerIP(req)
	if a.Config.Server.TrustedProxyContains(peer) {
		return "trusted_proxy", api.Errorf(http.StatusForbidden, api.CodeForbidden,
			"local ticket login is not allowed from a configured reverse proxy")
	}
	if !isStrictLoopbackIP(peer) || !isStrictLoopbackIP(clientip.FromRequest(req)) {
		return "non_loopback_peer", api.Errorf(http.StatusForbidden, api.CodeForbidden,
			"local ticket login is only allowed from loopback")
	}
	if !config.IsLoopbackHostHeader(req.Host) {
		return "non_loopback_host", api.Errorf(http.StatusForbidden, api.CodeForbidden,
			"local ticket login requires a loopback Host header")
	}
	for _, h := range proxyHeaders {
		if len(req.Header.Values(h)) > 0 {
			return "proxy_header", api.Errorf(http.StatusForbidden, api.CodeForbidden,
				"local ticket login is not allowed through a proxy")
		}
	}
	return "", nil
}

func isStrictLoopbackIP(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil || addr.Zone() != "" {
		return false
	}
	addr = addr.Unmap()
	return addr.IsLoopback()
}

// decodeOptionalEmptyJSON accepts either an empty body or an empty JSON object
// {} (rejecting unknown fields or malformed JSON).
func decodeOptionalEmptyJSON(w http.ResponseWriter, req *http.Request) error {
	if req.Body == nil {
		return nil
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, req.Body, api.MaxBodyBytes))
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return api.Errorf(http.StatusRequestEntityTooLarge, api.CodePayloadTooLarge, "request body exceeds %d bytes", api.MaxBodyBytes)
		}
		return api.Errorf(http.StatusBadRequest, api.CodeInvalidJSON, "invalid JSON: %v", err)
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil
	}
	var empty struct{}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&empty); err != nil {
		return api.Errorf(http.StatusBadRequest, api.CodeInvalidJSON, "invalid JSON: %v", err)
	}
	if dec.More() {
		return api.Errorf(http.StatusBadRequest, api.CodeInvalidJSON, "unexpected data after JSON body")
	}
	return nil
}
