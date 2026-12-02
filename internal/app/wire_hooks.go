package app

import (
	"context"

	"github.com/evilgaoshu/quipu/internal/capture"
	"github.com/evilgaoshu/quipu/internal/extract"
	"github.com/evilgaoshu/quipu/internal/inject"
	"github.com/evilgaoshu/quipu/internal/provider"
)

// HooksDeps is owned by the hooks / injection / extraction milestone
// (internal/capture, internal/inject, internal/extract, internal/secrets;
// REST in internal/api/hooks, client in internal/hook).
type HooksDeps struct {
	// Capture records harness sessions and their redacted fragments.
	Capture *capture.Service
	// Inject selects and renders memories for session start and prompts.
	Inject *inject.Engine
	// Extract runs extract_session jobs.
	Extract *extract.Extractor
}

// initHooks constructs HooksDeps, registers the extract_session job and the
// capture sweeper (idle sessions, retention). Called by New after
// initRetrieval.
func (a *App) initHooks(ctx context.Context) error {
	a.Memories.ConfigureRetention(a.Config.Capture)
	if a.Search != nil {
		a.Search.SetMemoryDecorator(a.Memories.DecorateProvenance)
	}
	cs := capture.New(a.Store, a.Authz, a.Projects, a.Jobs, a.Config.Capture, a.Logger)
	cs.SetHasLLM(func() bool { return a.LLM() != nil })
	inj := inject.New(a.Store, a.Authz, a.Search, a.Config.Inject, a.Logger)
	x := extract.New(a.Store, a.Memories, cs, a.Search, func() provider.LLM { return a.LLM() }, a.Config.Capture, a.Logger)
	x.Register(a.Jobs)
	a.HooksDeps = HooksDeps{Capture: cs, Inject: inj, Extract: x}
	a.AddBackground("capture-sweeper", cs.Run)
	return nil
}
