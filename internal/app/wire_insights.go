package app

import (
	"context"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
)

// InsightsDeps is owned by the v0.3 backend (statistics, decay, relations;
// REST in internal/api/stats). Fields are promoted onto App.
type InsightsDeps struct {
	// Stats computes /v1/stats/* and records injection hits.
	Stats *service.StatsService
}

// Intervals of the insights background tasks.
const (
	usageFlushInterval = 30 * time.Second
	decayInterval      = 24 * time.Hour
	decayFirstRun      = 2 * time.Minute
)

// initInsights constructs InsightsDeps and registers the provider usage
// flusher (in-memory counters -> provider_usage) and the daily decay job.
// Called by New after initRetrieval.
func (a *App) initInsights(ctx context.Context) error {
	a.InsightsDeps = InsightsDeps{Stats: service.NewStatsService(a.Store, a.Authz, a.Logger, a.Users)}
	if a.Providers != nil {
		usage := a.Providers.Usage()
		// Short-lived processes (CLI reindex, doctor) flush on close.
		a.OnClose(func() error { return flushUsage(context.Background(), a.Store, usage) })
		a.AddBackground("provider-usage", func(ctx context.Context) error {
			t := time.NewTicker(usageFlushInterval)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-t.C:
					if err := flushUsage(ctx, a.Store, usage); err != nil && ctx.Err() == nil {
						a.Logger.Warn("flush provider usage", "err", err)
					}
				}
			}
		})
	}
	a.AddBackground("memory-decay", func(ctx context.Context) error {
		wait := decayFirstRun
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
			wait = decayInterval
			res, err := a.Memories.Demote(ctx, domain.Now())
			if err != nil && ctx.Err() == nil {
				a.Logger.Warn("memory decay", "err", err)
			} else if res != nil && res.Demoted > 0 {
				a.Logger.Info("memory decay: demoted stale memories to manual", "count", res.Demoted, "projects", res.Projects)
			}
		}
	})
	return nil
}

func flushUsage(ctx context.Context, st *store.Store, u *provider.Usage) error {
	entries := u.Drain()
	if len(entries) == 0 {
		return nil
	}
	rows := make([]store.ProviderUsage, len(entries))
	for i, e := range entries {
		rows[i] = store.ProviderUsage{Day: e.Day, Kind: e.Kind, Provider: e.Provider, Model: e.Model, Purpose: e.Purpose,
			Calls: e.Calls, Errors: e.Errors, Items: e.Items, InputTokens: e.InputTokens, OutputTokens: e.OutputTokens,
			DurationMS: e.DurationMS}
	}
	err := st.InTx(ctx, func(q *store.Q) error { return q.AddProviderUsage(ctx, rows) })
	if err != nil {
		u.Restore(entries)
	}
	return err
}
