package app

import "context"

// WebDeps is owned by the Web UI milestone (login sessions, CSRF, provider settings).
// Add fields here; they are promoted onto App.
type WebDeps struct{}

// initWeb constructs WebDeps. Called by New.
func (a *App) initWeb(ctx context.Context) error { return nil }
