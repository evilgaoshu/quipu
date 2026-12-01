package api

import (
	"mime"
	"net/http"
	"net/url"
	"strings"
)

// SameOrigin rejects cross-site browser requests to endpoints that a
// third-party page could otherwise trigger with the user's browser (login
// CSRF, form posts). Sec-Fetch-Site, when sent, must not be cross-site or
// same-site, and Origin, when sent, must be this server: the request's Host
// or the host of publicURL (server.public_url, for reverse proxies that
// rewrite Host). Requests without either header (non-browser clients) pass.
func SameOrigin(r *http.Request, publicURL string) bool {
	if s := r.Header.Get("Sec-Fetch-Site"); s == "cross-site" || s == "same-site" {
		return false
	}
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	if o == "null" {
		return false
	}
	u, err := url.Parse(o)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	if pu, err := url.Parse(publicURL); err == nil && pu.Host != "" &&
		strings.EqualFold(u.Host, pu.Host) && strings.EqualFold(u.Scheme, pu.Scheme) {
		return true
	}
	return false
}

// RequireJSONSameOrigin guards public JSON endpoints that start a session
// (login): the body must be declared as application/json (415 otherwise; a
// cross-site form or no-cors fetch cannot send that type without a CORS
// preflight, which this server never grants) and the request must pass
// SameOrigin (403 csrf_failed).
func RequireJSONSameOrigin(r *http.Request, publicURL string) error {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		return Errorf(http.StatusUnsupportedMediaType, CodeInvalidJSON, "Content-Type must be application/json")
	}
	if !SameOrigin(r, publicURL) {
		return Errorf(http.StatusForbidden, CodeCSRF, "cross-site request refused (Origin / Sec-Fetch-Site)")
	}
	return nil
}
