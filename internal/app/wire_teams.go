package app

import (
	"context"

	"github.com/evilgaoshu/quipu/internal/importexport"
	"github.com/evilgaoshu/quipu/internal/service"
)

// TeamDeps is owned by the teams milestone (teams, members, invites, audit
// views, import/export). Fields are promoted onto App.
type TeamDeps struct {
	// Teams manages teams, members and invitations.
	Teams *service.TeamService
	// Audit reads the audit log with per-caller visibility.
	Audit *service.AuditService
	// ImportExport runs imports and exports (quipu-jsonl, mem0, markdown).
	// Its Scanner is a no-op until the secret scanner (internal/secrets)
	// is wired in: set a.ImportExport.Scanner during app initialisation.
	ImportExport *importexport.Service
}

// initTeams constructs TeamDeps. Called by New.
func (a *App) initTeams(ctx context.Context) error {
	a.TeamDeps = TeamDeps{
		Teams:        service.NewTeamService(a.Store, a.Authz, a.Logger, a.Users),
		Audit:        service.NewAuditService(a.Store, a.Authz, a.Logger, a.Users),
		ImportExport: importexport.New(a.Memories, nil),
	}
	return nil
}
