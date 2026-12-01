package app

import (
	"context"
	"time"

	"github.com/evilgaoshu/quipu/internal/oauth"
)

// OAuthDeps is owned by the MCP OAuth work stream (internal/oauth, REST in
// internal/api/oauth). Fields are promoted onto App.
type OAuthDeps struct {
	// OAuth is the built-in authorization server for MCP clients.
	OAuth *oauth.Service
}

const oauthSweepInterval = time.Hour

// initOAuth constructs OAuthDeps and registers the sweeper of expired
// codes and tokens. Called by New.
func (a *App) initOAuth(ctx context.Context) error {
	a.OAuthDeps = OAuthDeps{OAuth: oauth.New(a.Store, a.Services, a.Config, a.Logger)}
	if !a.Config.OAuth.Enabled {
		return nil
	}
	a.AddBackground("oauth-sweeper", func(ctx context.Context) error {
		t := time.NewTicker(oauthSweepInterval)
		defer t.Stop()
		for {
			if n, err := a.OAuth.Purge(ctx); err != nil && ctx.Err() == nil {
				a.Logger.Warn("purge expired oauth tokens", "err", err)
			} else if n > 0 {
				a.Logger.Debug("purged expired oauth codes, tokens and clients", "count", n)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
			}
		}
	})
	return nil
}
