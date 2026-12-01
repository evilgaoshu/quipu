package app

import (
	"context"
	"net/url"
	"os"

	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/service"
)

// WebDeps is owned by the Web UI milestone (login sessions, CSRF, provider settings).
// Add fields here; they are promoted onto App.
type WebDeps struct{}

// initWeb constructs WebDeps and configures two-factor authentication:
// TOTP secrets are sealed with the same instance master key as provider API
// keys (secret.key / QUIPU_SECRET_KEY), and authenticator apps show the
// issuer "Quipu (<public host>)". Called by New.
func (a *App) initWeb(ctx context.Context) error {
	issuer := "Quipu"
	if u, err := url.Parse(a.Config.Server.PublicURL); err == nil && u.Hostname() != "" {
		issuer += " (" + u.Hostname() + ")"
	}
	home := a.Config.Home
	a.MFA.Configure(issuer, func() (service.Sealer, error) {
		return provider.LoadSecretBox(home, os.Getenv, true)
	})
	return nil
}
