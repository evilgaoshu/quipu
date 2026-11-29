package app

import "context"

// TeamDeps is owned by the teams milestone (teams, members, invites, audit views).
// Add fields here; they are promoted onto App.
type TeamDeps struct{}

// initTeams constructs TeamDeps. Called by New.
func (a *App) initTeams(ctx context.Context) error { return nil }
