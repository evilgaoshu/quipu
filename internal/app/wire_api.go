package app

import "context"

// APIDeps is owned by the REST/MCP milestone (internal/api/*, internal/mcpserver).
// Add fields here; they are promoted onto App.
type APIDeps struct{}

// initAPI constructs APIDeps. Called by New.
func (a *App) initAPI(ctx context.Context) error { return nil }
