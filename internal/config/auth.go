package config

import (
	"errors"
	"time"
)

// AuthConfig configures Web UI login sessions.
type AuthConfig struct {
	// SessionIdle is the sliding idle timeout: a session expires after this
	// long without requests.
	SessionIdle Duration `toml:"session_idle" env:"QUIPU_SESSION_IDLE"`
	// SessionMaxAge is the absolute session lifetime (re-login required).
	SessionMaxAge Duration `toml:"session_max_age" env:"QUIPU_SESSION_MAX_AGE"`
	// CookieSecure forces the Secure attribute on the session cookie. It is
	// set automatically for HTTPS requests (TLS, X-Forwarded-Proto: https, or
	// an https server.public_url).
	CookieSecure bool `toml:"cookie_secure" env:"QUIPU_COOKIE_SECURE"`
	// ReauthWindow is how long a Web login or step-up re-authentication
	// unlocks sensitive operations (provider settings, user/role management,
	// export, creating agent API keys, OAuth authorization management, team
	// invitations). Does not apply to agents.
	ReauthWindow Duration `toml:"reauth_window" env:"QUIPU_REAUTH_WINDOW"`
}

func defaultAuth() AuthConfig {
	return AuthConfig{
		SessionIdle:   Duration(7 * 24 * time.Hour),
		SessionMaxAge: Duration(30 * 24 * time.Hour),
		ReauthWindow:  Duration(10 * time.Minute),
	}
}

func (a AuthConfig) validate() error {
	if a.SessionIdle.D() < time.Minute {
		return errors.New("auth.session_idle must be at least 1m")
	}
	if a.SessionMaxAge.D() < a.SessionIdle.D() {
		return errors.New("auth.session_max_age must be >= auth.session_idle")
	}
	if a.ReauthWindow.D() < time.Second {
		return errors.New("auth.reauth_window must be at least 1s")
	}
	return nil
}
