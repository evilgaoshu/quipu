// Package oauth is Quipu's built-in OAuth 2.1 authorization server for MCP
// clients (MCP Authorization, protocol revision 2026-07-28):
//
//   - Protected Resource Metadata (RFC 9728) for the MCP endpoint and
//     Authorization Server Metadata (RFC 8414);
//   - client registration: Dynamic Client Registration (RFC 7591), Client
//     ID Metadata Documents (HTTPS URLs as client_id) and the built-in
//     public client "quipu-cli" used by `quipu login`;
//   - the authorization code grant with mandatory PKCE (S256 only), an
//     `iss` parameter in authorization responses (RFC 9207) and Resource
//     Indicators (RFC 8707): every token is bound to this server's /mcp;
//   - opaque access tokens (only their SHA-256 is stored, 1 h by default)
//     and rotating refresh tokens with reuse detection: presenting a
//     rotated refresh token (or a redeemed authorization code) again
//     revokes every token of that chain;
//   - token revocation (RFC 7009).
//
// A token maps to an agent of the consenting user. Its permissions are the
// agent's grants ∩ the user's role (internal/authz, as for API keys) ∩ the
// scope the user approved. OAuth never bypasses authorization.
//
// This package holds the protocol logic, its tables (0070_oauth.sql) and the
// server-rendered login and consent pages; HTTP routing lives in
// internal/api/oauth.
package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/evilgaoshu/quipu/internal/clientip"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Token prefixes. They let the Bearer authenticator tell OAuth tokens from
// API keys (qp_) and let the secret scanner recognise them.
const (
	AccessTokenPrefix  = "qpa_"
	RefreshTokenPrefix = "qpr_"
	CodePrefix         = "qpc_"
	SecretPrefix       = "qps_"
)

// BuiltinCLIClient is the client id of `quipu login`.
const BuiltinCLIClient = "quipu-cli"

// Scopes. The permission scopes cap the agent's grants; agent_key lets
// `quipu login` turn its token into a long-lived API key for the hook client
// (only the built-in client may request it).
const (
	ScopeAgentKey = "agent_key"
)

// PermScopes are the scopes that correspond to permission bits, in order.
var PermScopes = []string{"read", "inject", "write", "update", "delete", "sessions"}

// DefaultScope is granted when a client asks for no scope, and is what the
// consent page pre-selects: read and inject, never write.
const DefaultScope = domain.PermRead | domain.PermInject

// Lifetimes that are not configurable.
const (
	CodeTTL        = 2 * time.Minute
	touchInterval  = time.Minute
	maxClientNames = 200
)

// MCPPath is the protected resource's path.
const MCPPath = "/mcp"

// Service is the authorization server.
type Service struct {
	st  *store.Store
	svc *service.Services
	cfg *config.Config
	log *slog.Logger

	// Now is the clock (tests).
	Now func() time.Time
	// HTTPClient fetches Client ID Metadata Documents; nil uses a client
	// that refuses private, loopback and link-local addresses.
	HTTPClient *http.Client

	regLimiter *Limiter
	tokLimiter *Limiter

	cimdMu    sync.Mutex
	cimdCache map[string]cimdEntry
}

// New returns the authorization server.
func New(st *store.Store, svc *service.Services, cfg *config.Config, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	rate := cfg.OAuth.RegistrationRate
	every := time.Hour
	if rate > 0 {
		every = time.Hour / time.Duration(rate)
	}
	return &Service{
		st: st, svc: svc, cfg: cfg, log: log.With("component", "oauth"),
		Now:        domain.Now,
		regLimiter: NewLimiter(rate, every),
		tokLimiter: NewLimiter(30, 2*time.Second), // failed token requests per IP
		cimdCache:  map[string]cimdEntry{},
	}
}

// Enabled reports whether the authorization server is on.
func (s *Service) Enabled() bool { return s != nil && s.cfg.OAuth.Enabled }

// Config returns the OAuth configuration.
func (s *Service) Config() config.OAuthConfig { return s.cfg.OAuth }

func (s *Service) now() time.Time { return s.Now().UTC().Truncate(time.Millisecond) }

// ---- issuer and resource ----

// Issuer is the authorization server's issuer identifier: server.public_url
// when set, otherwise the request's scheme and Host.
func (s *Service) Issuer(r *http.Request) string {
	if pu := strings.TrimSpace(s.cfg.Server.PublicURL); pu != "" {
		if c, err := CanonicalURL(pu); err == nil {
			return c
		}
		return strings.TrimRight(pu, "/")
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	c, err := CanonicalURL(scheme + "://" + r.Host)
	if err != nil {
		return scheme + "://" + strings.ToLower(r.Host)
	}
	return c
}

// Resource is the canonical URI of the MCP endpoint (the audience of every
// access token).
func (s *Service) Resource(r *http.Request) string { return s.Issuer(r) + MCPPath }

// ResourceMetadataURL is the RFC 9728 metadata URL of the MCP endpoint: the
// well-known path inserted between the host and the resource's path.
func (s *Service) ResourceMetadataURL(r *http.Request) string {
	u, err := url.Parse(s.Resource(r))
	if err != nil {
		return s.Issuer(r) + "/.well-known/oauth-protected-resource" + MCPPath
	}
	return u.Scheme + "://" + u.Host + "/.well-known/oauth-protected-resource" + u.Path
}

// Challenge is the WWW-Authenticate value of a 401 from /mcp. errCode is
// "" when no token was sent, otherwise "invalid_token".
func (s *Service) Challenge(r *http.Request, errCode, desc string) string {
	var b strings.Builder
	b.WriteString(`Bearer resource_metadata="` + s.ResourceMetadataURL(r) + `"`)
	b.WriteString(`, scope="` + strings.Join(DefaultScope.Strings(), " ") + `"`)
	if errCode != "" {
		b.WriteString(`, error="` + errCode + `"`)
		if desc != "" {
			b.WriteString(`, error_description="` + strings.NewReplacer(`"`, `'`, `\`, `/`).Replace(desc) + `"`)
		}
	}
	return b.String()
}

// CanonicalURL normalises an absolute http(s) URL as a resource or issuer
// identifier: lowercase scheme and host, no default port, no trailing
// slash, no query, fragment or user info.
func CanonicalURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", errors.New("must be an http or https URL")
	}
	if u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.Opaque != "" {
		return "", errors.New("must be an absolute URL without user info, query or fragment")
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	return scheme + "://" + host + strings.TrimRight(u.EscapedPath(), "/"), nil
}

// ---- scopes ----

// ParseScope reads a space-separated scope. Unknown scopes are ignored (the
// server may issue fewer scopes than requested); "offline_access" is
// accepted silently since refresh tokens are always issued.
func ParseScope(scope string) (perms domain.Perm, agentKey bool) {
	for _, s := range strings.Fields(scope) {
		if s == ScopeAgentKey {
			agentKey = true
			continue
		}
		for _, name := range PermScopes { // scope tokens are case-sensitive
			if s == name {
				if bit, err := domain.ParsePerm(name); err == nil {
					perms |= bit
				}
			}
		}
	}
	return perms, agentKey
}

// FormatScope builds a scope string.
func FormatScope(perms domain.Perm, agentKey bool) string {
	parts := perms.Strings()
	if agentKey {
		parts = append(parts, ScopeAgentKey)
	}
	return strings.Join(parts, " ")
}

// ---- tokens ----

const base62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// randomToken returns prefix + 43 base62 characters (256 bits).
func randomToken(prefix string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	n := new(big.Int).SetBytes(b)
	var out []byte
	base := big.NewInt(62)
	mod := new(big.Int)
	for n.Sign() > 0 {
		n.DivMod(n, base, mod)
		out = append(out, base62[mod.Int64()])
	}
	for len(out) < 43 {
		out = append(out, '0')
	}
	return prefix + string(out), nil
}

// hashToken is the hex SHA-256 of a high-entropy token.
func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

// s256 is the PKCE S256 transform.
func s256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// validVerifier checks RFC 7636's code_verifier syntax.
func validVerifier(v string) bool {
	if len(v) < 43 || len(v) > 128 {
		return false
	}
	for _, c := range v {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_' || c == '~') {
			return false
		}
	}
	return true
}

// validChallenge checks an S256 code_challenge (base64url of 32 bytes).
func validChallenge(c string) bool {
	if len(c) != 43 {
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(c)
	return err == nil
}

func equalConst(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// clientIP is the client address: the TCP peer, or the address a proxy
// listed in server.trusted_proxies forwarded (see internal/clientip).
func clientIP(r *http.Request) string { return clientip.FromRequest(r) }

// audit appends an audit entry.
func audit(ctx context.Context, q *store.Q, actor domain.Actor, action, targetType, targetID string, meta map[string]any) error {
	return q.InsertAudit(ctx, &store.AuditEntry{Actor: actor, Action: action, TargetType: targetType, TargetID: targetID, Meta: meta})
}
