package app

import "context"

// HooksDeps is owned by the hooks / injection / extraction milestone (internal/hook, internal/inject, internal/extract, internal/secrets).
// Add fields here; they are promoted onto App.
type HooksDeps struct{}

// initHooks constructs HooksDeps. Called by New.
func (a *App) initHooks(ctx context.Context) error { return nil }
