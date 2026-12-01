package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Error is an OAuth error response (RFC 6749 §5.2, RFC 7591 §3.2.2).
type Error struct {
	Status      int    `json:"-"`
	Code        string `json:"error"`
	Description string `json:"error_description,omitempty"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Description }

func oerr(status int, code, format string, args ...any) *Error {
	return &Error{Status: status, Code: code, Description: fmt.Sprintf(format, args...)}
}

// ---- redirect URIs ----

// IsLoopbackHost reports whether host is 127.0.0.1, [::1] or localhost.
func IsLoopbackHost(host string) bool {
	h := strings.ToLower(strings.Trim(host, "[]"))
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

// ValidateRedirectURI checks a redirect URI at registration: https, or http
// on a loopback address (RFC 8252 §7.3); absolute, without fragment or user
// info.
func ValidateRedirectURI(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Host == "" || u.Opaque != "" {
		return errors.New("must be an absolute URL")
	}
	if u.Fragment != "" || strings.Contains(raw, "#") || u.User != nil {
		return errors.New("must not contain a fragment or user info")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if IsLoopbackHost(u.Hostname()) {
			return nil
		}
		return errors.New("http is only allowed for loopback addresses (127.0.0.1, [::1], localhost); use https")
	}
	return fmt.Errorf("scheme %q is not allowed: use https or an http loopback address", u.Scheme)
}

// MatchRedirectURI reports whether the requested redirect URI is one of the
// registered ones: an exact string match, except that for http loopback
// URIs the port may differ (RFC 8252 §7.3: native apps pick a free port).
func MatchRedirectURI(registered []string, requested string) bool {
	if slices.Contains(registered, requested) {
		return true
	}
	ru, err := url.Parse(requested)
	if err != nil || ru.Scheme != "http" || !IsLoopbackHost(ru.Hostname()) || ru.User != nil || ru.Fragment != "" {
		return false
	}
	for _, reg := range registered {
		gu, err := url.Parse(reg)
		if err != nil || gu.Scheme != "http" || !IsLoopbackHost(gu.Hostname()) {
			continue
		}
		if strings.EqualFold(gu.Hostname(), ru.Hostname()) && gu.EscapedPath() == ru.EscapedPath() && gu.RawQuery == ru.RawQuery {
			return true
		}
	}
	return false
}

// ---- dynamic client registration (RFC 7591) ----

// RegistrationRequest is the client metadata of POST /oauth/register.
type RegistrationRequest struct {
	RedirectURIs            []string `json:"redirect_uris"`
	ClientName              string   `json:"client_name,omitempty"`
	ClientURI               string   `json:"client_uri,omitempty"`
	GrantTypes              []string `json:"grant_types,omitempty"`
	ResponseTypes           []string `json:"response_types,omitempty"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method,omitempty"`
	Scope                   string   `json:"scope,omitempty"`
	SoftwareID              string   `json:"software_id,omitempty"`
	SoftwareVersion         string   `json:"software_version,omitempty"`
	ApplicationType         string   `json:"application_type,omitempty"`
}

// RegistrationResponse is the body of a successful registration.
type RegistrationResponse struct {
	ClientID                string   `json:"client_id"`
	ClientSecret            string   `json:"client_secret,omitempty"`
	ClientIDIssuedAt        int64    `json:"client_id_issued_at"`
	ClientSecretExpiresAt   *int64   `json:"client_secret_expires_at,omitempty"`
	RedirectURIs            []string `json:"redirect_uris"`
	ClientName              string   `json:"client_name,omitempty"`
	ClientURI               string   `json:"client_uri,omitempty"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	Scope                   string   `json:"scope,omitempty"`
	SoftwareID              string   `json:"software_id,omitempty"`
	SoftwareVersion         string   `json:"software_version,omitempty"`
}

// AuthMethods are the supported token endpoint authentication methods.
var AuthMethods = []string{"none", "client_secret_basic", "client_secret_post"}

func cleanText(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if utf8.RuneCountInString(s) > max {
		s = domain.TruncateRunes(s, max)
	}
	return s
}

// validateClientMetadata checks the fields shared by registrations and
// metadata documents and fills in defaults.
func validateClientMetadata(in *RegistrationRequest) *Error {
	if len(in.RedirectURIs) == 0 {
		return oerr(400, "invalid_redirect_uri", "redirect_uris is required")
	}
	if len(in.RedirectURIs) > 10 {
		return oerr(400, "invalid_redirect_uri", "at most 10 redirect_uris")
	}
	for _, r := range in.RedirectURIs {
		if len(r) > 2000 {
			return oerr(400, "invalid_redirect_uri", "redirect URI too long")
		}
		if err := ValidateRedirectURI(r); err != nil {
			return oerr(400, "invalid_redirect_uri", "redirect URI %q: %v", r, err)
		}
	}
	if in.TokenEndpointAuthMethod == "" {
		in.TokenEndpointAuthMethod = "none"
	}
	if !slices.Contains(AuthMethods, in.TokenEndpointAuthMethod) {
		return oerr(400, "invalid_client_metadata", "token_endpoint_auth_method %q is not supported (use none, client_secret_basic or client_secret_post)", in.TokenEndpointAuthMethod)
	}
	for _, g := range in.GrantTypes {
		if g != "authorization_code" && g != "refresh_token" {
			return oerr(400, "invalid_client_metadata", "grant type %q is not supported (authorization_code, refresh_token)", g)
		}
	}
	for _, rt := range in.ResponseTypes {
		if rt != "code" {
			return oerr(400, "invalid_client_metadata", "response type %q is not supported (code)", rt)
		}
	}
	if in.ClientURI != "" {
		if u, err := url.Parse(in.ClientURI); err != nil || (u.Scheme != "https" && u.Scheme != "http") {
			in.ClientURI = ""
		}
	}
	in.ClientName = cleanText(in.ClientName, maxClientNames)
	return nil
}

// Register performs dynamic client registration.
func (s *Service) Register(ctx context.Context, r *http.Request, in RegistrationRequest) (*RegistrationResponse, *Error) {
	if s.cfg.Demo.Enabled {
		return nil, oerr(403, "access_denied", "dynamic client registration is disabled in demo mode")
	}
	if !s.cfg.OAuth.DynamicRegistration {
		return nil, oerr(403, "access_denied", "dynamic client registration is disabled on this server (oauth.dynamic_registration)")
	}
	ip := clientIP(r)
	if ok, wait := s.regLimiter.Allow(ip); !ok {
		return nil, oerr(429, "too_many_requests", "too many client registrations; retry in %s", wait.Round(time.Second))
	}
	if e := validateClientMetadata(&in); e != nil {
		return nil, e
	}
	s.regLimiter.Take(ip)
	now := s.now()
	c := &Client{
		ID:   "qpcl_" + strings.ToLower(domain.NewID()),
		Kind: KindDynamic, Name: in.ClientName, ClientURI: in.ClientURI,
		RedirectURIs:            in.RedirectURIs,
		GrantTypes:              []string{"authorization_code", "refresh_token"},
		TokenEndpointAuthMethod: in.TokenEndpointAuthMethod,
		SoftwareID:              cleanText(in.SoftwareID, 200),
		SoftwareVersion:         cleanText(in.SoftwareVersion, 100),
		CreatedAt:               now, UpdatedAt: now, createdIP: ip,
	}
	var secret string
	if c.TokenEndpointAuthMethod != "none" {
		var err error
		if secret, err = randomToken(SecretPrefix); err != nil {
			return nil, oerr(500, "server_error", "cannot generate a secret")
		}
		c.secretHash = hashToken(secret)
	}
	err := s.st.InTx(ctx, func(q *store.Q) error {
		if err := putClient(ctx, q, c); err != nil {
			return err
		}
		return audit(ctx, q, domain.Actor{Type: domain.ActorSystem}, "oauth.client_register", "oauth_client", c.ID,
			map[string]any{"client_name": c.Name, "redirect_uris": c.RedirectURIs, "auth_method": c.TokenEndpointAuthMethod,
				"software_id": c.SoftwareID})
	})
	if err != nil {
		s.log.Error("register client", "err", err)
		return nil, oerr(500, "server_error", "cannot store the client")
	}
	resp := &RegistrationResponse{
		ClientID: c.ID, ClientSecret: secret, ClientIDIssuedAt: now.Unix(), RedirectURIs: c.RedirectURIs,
		ClientName: c.Name, ClientURI: c.ClientURI, GrantTypes: c.GrantTypes, ResponseTypes: []string{"code"},
		TokenEndpointAuthMethod: c.TokenEndpointAuthMethod, Scope: strings.Join(PermScopes, " "),
		SoftwareID: c.SoftwareID, SoftwareVersion: c.SoftwareVersion,
	}
	if secret != "" {
		zero := int64(0)
		resp.ClientSecretExpiresAt = &zero
	}
	return resp, nil
}

// ---- client lookup ----

// LookupClient finds a client by id: a registered or built-in client, or
// (for an https URL) its Client ID Metadata Document.
func (s *Service) LookupClient(ctx context.Context, id string) (*Client, *Error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, oerr(400, "invalid_request", "client_id is required")
	}
	if len(id) > 2000 {
		return nil, oerr(400, "invalid_client", "client_id too long")
	}
	if strings.HasPrefix(id, "https://") {
		if !s.cfg.OAuth.ClientMetadataDocuments {
			return nil, oerr(400, "invalid_client", "client metadata documents are disabled on this server")
		}
		return s.metadataClient(ctx, id)
	}
	c, err := getClient(ctx, s.st.Q, id)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, oerr(400, "invalid_client", "unknown client_id (register the client first)")
	}
	if err != nil {
		s.log.Error("lookup client", "err", err)
		return nil, oerr(500, "server_error", "cannot load the client")
	}
	if c.Kind == KindMetadataDocument {
		return s.metadataClient(ctx, id)
	}
	return c, nil
}

// authenticateClient authenticates the client of a token or revocation
// request (client_secret_basic, client_secret_post or none).
func (s *Service) authenticateClient(ctx context.Context, r *http.Request, form url.Values) (*Client, *Error) {
	id, secret := form.Get("client_id"), form.Get("client_secret")
	basicUser, basicPass, basic := r.BasicAuth()
	if basic {
		u, err1 := url.QueryUnescape(basicUser)
		p, err2 := url.QueryUnescape(basicPass)
		if err1 != nil || err2 != nil || (id != "" && id != u) {
			return nil, oerr(401, "invalid_client", "malformed client credentials")
		}
		id, secret = u, p
	}
	if id == "" {
		return nil, oerr(401, "invalid_client", "client authentication failed: client_id is required")
	}
	c, e := s.LookupClient(ctx, id)
	if e != nil {
		if e.Status >= 500 {
			return nil, e
		}
		return nil, oerr(401, "invalid_client", "client authentication failed: %s", e.Description)
	}
	switch c.TokenEndpointAuthMethod {
	case "none":
		return c, nil
	case "client_secret_basic", "client_secret_post":
		if secret == "" || c.secretHash == "" || !equalConst(hashToken(secret), c.secretHash) {
			return nil, oerr(401, "invalid_client", "client authentication failed")
		}
		return c, nil
	}
	return nil, oerr(401, "invalid_client", "unsupported client authentication method")
}

// ---- Client ID Metadata Documents ----

type cimdEntry struct {
	client  *Client
	err     *Error
	fetched time.Time
}

const (
	cimdTTL      = 10 * time.Minute
	cimdErrTTL   = time.Minute
	cimdMaxBytes = 64 << 10
)

// metadataClient fetches (or takes from the cache) the metadata document
// at the client_id URL and records the client.
func (s *Service) metadataClient(ctx context.Context, id string) (*Client, *Error) {
	s.cimdMu.Lock()
	if e, ok := s.cimdCache[id]; ok {
		ttl := cimdTTL
		if e.err != nil {
			ttl = cimdErrTTL
		}
		if time.Since(e.fetched) < ttl {
			s.cimdMu.Unlock()
			return e.client, e.err
		}
	}
	s.cimdMu.Unlock()
	c, e := s.fetchMetadataDocument(ctx, id)
	if e == nil {
		now := s.now()
		c.CreatedAt, c.UpdatedAt = now, now
		if err := putClient(ctx, s.st.Q, c); err != nil {
			s.log.Error("store metadata document client", "err", err)
			return nil, oerr(500, "server_error", "cannot store the client")
		}
	}
	s.cimdMu.Lock()
	if len(s.cimdCache) > 1000 {
		s.cimdCache = map[string]cimdEntry{}
	}
	s.cimdCache[id] = cimdEntry{client: c, err: e, fetched: time.Now()}
	s.cimdMu.Unlock()
	return c, e
}

func (s *Service) fetchMetadataDocument(ctx context.Context, id string) (*Client, *Error) {
	u, err := url.Parse(id)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" ||
		u.Path == "" || u.Path == "/" || strings.Contains(u.Path, "/./") || strings.Contains(u.Path, "/../") {
		return nil, oerr(400, "invalid_client", "a URL client_id must be an https URL with a path")
	}
	hc := s.HTTPClient
	if hc == nil {
		hc = safeHTTPClient()
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, id, nil)
	if err != nil {
		return nil, oerr(400, "invalid_client", "invalid client_id URL")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		s.log.Warn("fetch client metadata document", "client_id", id, "err", err)
		return nil, oerr(400, "invalid_client", "cannot fetch the client metadata document")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, oerr(400, "invalid_client", "client metadata document: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, cimdMaxBytes+1))
	if err != nil || len(body) > cimdMaxBytes {
		return nil, oerr(400, "invalid_client", "client metadata document is unreadable or too large")
	}
	var doc struct {
		RegistrationRequest
		ClientID string `json:"client_id"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, oerr(400, "invalid_client", "client metadata document is not valid JSON")
	}
	if doc.ClientID != id {
		return nil, oerr(400, "invalid_client", "client metadata document: client_id does not match its URL")
	}
	if doc.ClientName == "" {
		return nil, oerr(400, "invalid_client", "client metadata document: client_name is required")
	}
	md := doc.RegistrationRequest
	if e := validateClientMetadata(&md); e != nil {
		return nil, oerr(400, "invalid_client", "client metadata document: %s", e.Description)
	}
	if md.TokenEndpointAuthMethod != "none" {
		return nil, oerr(400, "invalid_client", "client metadata document: only token_endpoint_auth_method \"none\" is supported")
	}
	return &Client{
		ID: id, Kind: KindMetadataDocument, Name: md.ClientName, ClientURI: md.ClientURI,
		RedirectURIs: md.RedirectURIs, GrantTypes: []string{"authorization_code", "refresh_token"},
		TokenEndpointAuthMethod: "none", SoftwareID: cleanText(md.SoftwareID, 200), SoftwareVersion: cleanText(md.SoftwareVersion, 100),
	}, nil
}

// safeHTTPClient refuses to connect to loopback, private, link-local and
// other non-public addresses (SSRF protection) and does not follow
// redirects.
func safeHTTPClient() *http.Client {
	d := &net.Dialer{
		Timeout: 5 * time.Second,
		Control: func(network, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip, err := netip.ParseAddr(host)
			if err != nil {
				return err
			}
			if !publicAddr(ip) {
				return fmt.Errorf("refusing to connect to non-public address %s", ip)
			}
			return nil
		},
	}
	tr := &http.Transport{DialContext: d.DialContext, TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 5 * time.Second}
	return &http.Client{
		Transport:     tr,
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func publicAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	// Carrier-grade NAT and other shared/reserved IPv4 ranges.
	for _, p := range []string{"100.64.0.0/10", "0.0.0.0/8", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4"} {
		if netip.MustParsePrefix(p).Contains(ip) {
			return false
		}
	}
	return true
}
