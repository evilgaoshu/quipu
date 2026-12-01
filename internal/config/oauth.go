package config

import (
	"errors"
	"time"
)

// OAuthConfig configures Quipu's built-in OAuth 2.1 authorization server for
// MCP clients (internal/oauth). The issuer and the protected resource are
// derived from server.public_url (or, when it is empty, from the request's
// Host), so set public_url on any server reached through a proxy or a
// public name.
type OAuthConfig struct {
	// Enabled turns the authorization server on. When off, /mcp only
	// accepts API keys and the OAuth endpoints answer 404.
	Enabled bool `toml:"enabled" env:"QUIPU_OAUTH_ENABLED"`
	// DynamicRegistration allows OAuth Dynamic Client Registration
	// (RFC 7591, POST /oauth/register). Turn it off on public servers if
	// your clients support Client ID Metadata Documents.
	DynamicRegistration bool `toml:"dynamic_registration" env:"QUIPU_OAUTH_DYNAMIC_REGISTRATION"`
	// RegistrationRate is how many dynamic registrations one IP address may
	// make per hour.
	RegistrationRate int `toml:"registration_rate" env:"QUIPU_OAUTH_REGISTRATION_RATE"`
	// ClientMetadataDocuments accepts HTTPS URLs as client_id (OAuth Client
	// ID Metadata Documents): Quipu fetches the client's metadata from the
	// URL. Private, loopback and link-local addresses are never fetched.
	ClientMetadataDocuments bool `toml:"client_metadata_documents" env:"QUIPU_OAUTH_CLIENT_METADATA_DOCUMENTS"`
	// AccessTokenTTL is the lifetime of access tokens.
	AccessTokenTTL Duration `toml:"access_token_ttl" env:"QUIPU_OAUTH_ACCESS_TOKEN_TTL"`
	// RefreshTokenTTL is how long a refresh token stays valid without being
	// used; every refresh rotates it and starts a new period.
	RefreshTokenTTL Duration `toml:"refresh_token_ttl" env:"QUIPU_OAUTH_REFRESH_TOKEN_TTL"`
}

func defaultOAuth() OAuthConfig {
	return OAuthConfig{
		Enabled:                 true,
		DynamicRegistration:     true,
		RegistrationRate:        10,
		ClientMetadataDocuments: true,
		AccessTokenTTL:          Duration(time.Hour),
		RefreshTokenTTL:         Duration(90 * 24 * time.Hour),
	}
}

func (o OAuthConfig) validate() error {
	var errs []error
	if o.AccessTokenTTL.D() < time.Minute || o.AccessTokenTTL.D() > 24*time.Hour {
		errs = append(errs, errors.New("oauth.access_token_ttl must be between 1m and 24h"))
	}
	if o.RefreshTokenTTL.D() < o.AccessTokenTTL.D() {
		errs = append(errs, errors.New("oauth.refresh_token_ttl must be >= oauth.access_token_ttl"))
	}
	if o.RegistrationRate < 0 {
		errs = append(errs, errors.New("oauth.registration_rate must be >= 0"))
	}
	return errors.Join(errs...)
}
