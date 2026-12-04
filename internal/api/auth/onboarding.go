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
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

// LocalTicketRequest is the body of POST /v1/auth/local-ticket.
type LocalTicketRequest struct {
	Ticket string `json:"ticket"`
}

// proxyHeaders lists headers that indicate a request traversed an HTTP proxy
// or CDN. Local ticket login refuses any request carrying any of these, even
// when the TCP peer is 127.0.0.1 (e.g. a reverse proxy running on the same
// host).
var proxyHeaders = []string{
	clientip.HeaderXForwardedFor,
	clientip.HeaderForwarded,
	clientip.HeaderXRealIP,
	"X-Forwarded-Host",
	"X-Forwarded-Proto",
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
		if err := requireDirectLoopback(req); err != nil {
			return err
		}
		if err := api.RequireJSONSameOrigin(req, a.Config.Server.PublicURL); err != nil {
			return err
		}
		ipKey := clientIP(req)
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

// requireDirectLoopback enforces that req came directly over a loopback TCP
// connection (127.0.0.1 / ::1) with no proxy forwarding headers present.
func requireDirectLoopback(req *http.Request) error {
	for _, h := range proxyHeaders {
		if len(req.Header.Values(h)) > 0 {
			return api.Errorf(http.StatusForbidden, api.CodeForbidden, "local ticket login is not allowed through a proxy")
		}
	}
	if !isStrictLoopbackIP(clientip.PeerIP(req)) || !isStrictLoopbackIP(clientip.FromRequest(req)) {
		return api.Errorf(http.StatusForbidden, api.CodeForbidden, "local ticket login is only allowed from loopback")
	}
	return nil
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
