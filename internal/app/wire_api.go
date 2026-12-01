package app

import (
	"context"
	"time"
)

// APIDeps is owned by the REST/MCP milestone (internal/api/*, internal/mcpserver).
// Add fields here; they are promoted onto App.
type APIDeps struct{}

// sessionSweepInterval is how often expired Web sessions are deleted.
const sessionSweepInterval = time.Hour

// initAPI configures Web login sessions from a.Config.Auth and registers the
// expired-session sweeper. Called by New.
func (a *App) initAPI(ctx context.Context) error {
	a.Sessions.Configure(a.Config.Auth.SessionIdle.D(), a.Config.Auth.SessionMaxAge.D())
	a.Sessions.ConfigureReauth(a.Config.Auth.ReauthWindow.D())
	a.AddBackground("web-session-sweeper", func(ctx context.Context) error {
		t := time.NewTicker(sessionSweepInterval)
		defer t.Stop()
		for {
			if n, err := a.Sessions.PurgeExpired(ctx); err != nil && ctx.Err() == nil {
				a.Logger.Warn("purge expired web sessions", "err", err)
			} else if n > 0 {
				a.Logger.Debug("purged expired web sessions", "count", n)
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
