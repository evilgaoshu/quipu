package app

import (
	"context"

	"github.com/evilgaoshu/quipu/internal/sessions"
)

// SessionSummaryDeps is owned by the session search / summaries work stream
// (internal/sessions). Fields are promoted onto App.
type SessionSummaryDeps struct {
	// SessionSummaries handles session summary search, retrieval, raw
	// transcript search/pagination, and owner summary management.
	SessionSummaries *sessions.Service
}

// initSessions constructs SessionSummaryDeps. Called by New.
func (a *App) initSessions(_ context.Context) error {
	a.SessionSummaryDeps = SessionSummaryDeps{
		SessionSummaries: sessions.New(a.Store, a.Authz, a.Config.Capture, a.Logger),
	}
	return nil
}
