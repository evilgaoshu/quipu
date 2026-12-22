// Package app wires Quipu's dependencies into a single *App that the HTTP
// server, MCP tools, CLI commands and background workers share.
//
// Extension points (so parallel work streams do not edit the same lines):
//
//   - Each work stream owns one wire_<area>.go file containing a struct of
//     its dependencies (embedded in App, so fields are promoted: a.Embedder,
//     a.Index, ...) and an init<Area> method called by New. Add fields and
//     construction code there, not in this file.
//   - Long-running goroutines (job worker, retention sweeper, ...) are
//     registered from init<Area> with a.AddBackground; `quipu serve` starts
//     them and cancels them on shutdown.
//   - Cleanup is registered with a.OnClose.
package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"

	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
)

// App holds the shared dependencies.
type App struct {
	Config *config.Config
	Logger *slog.Logger
	Store  *store.Store
	Authz  *authz.Authorizer
	// Services: a.Users, a.Projects, a.Memories, a.Agents, a.Grants.
	*service.Services

	// Per-area dependencies; see wire_*.go.
	RetrievalDeps
	APIDeps
	HooksDeps
	TeamDeps
	WebDeps
	InsightsDeps
	OAuthDeps
	BackupDeps
	SessionSummaryDeps

	mu         sync.Mutex
	background []backgroundTask
	closers    []func() error
}

type backgroundTask struct {
	name string
	run  func(ctx context.Context) error
}

// New opens the store (running migrations) and wires all services.
func New(ctx context.Context, cfg *config.Config, logger *slog.Logger) (*App, error) {
	if logger == nil {
		logger = slog.Default()
	}
	st, err := store.Open(ctx, cfg.DBPath(), store.Options{BusyTimeout: cfg.Database.BusyTimeout.D()})
	if err != nil {
		return nil, err
	}
	if rep := st.OpenReport(); len(rep.Applied) > 0 && rep.Backup != "" {
		logger.Info("database upgraded", "migrations", rep.Applied, "backup", rep.Backup)
	}
	a := &App{Config: cfg, Logger: logger, Store: st}
	a.OnClose(st.Close)
	a.Authz = authz.New(st)
	a.Services = service.New(st, a.Authz, logger)

	inits := []struct {
		name string
		fn   func(context.Context) error
	}{
		{"retrieval", a.initRetrieval},
		{"api", a.initAPI},
		{"hooks", a.initHooks},
		{"teams", a.initTeams},
		{"web", a.initWeb},
		{"insights", a.initInsights},
		{"oauth", a.initOAuth},
		{"backup", a.initBackup},
		{"sessions", a.initSessions},
	}
	for _, in := range inits {
		if err := in.fn(ctx); err != nil {
			_ = a.Close()
			return nil, fmt.Errorf("app: init %s: %w", in.name, err)
		}
	}
	return a, nil
}

// AddBackground registers a goroutine to run while the server is up. run
// must return when ctx is cancelled.
func (a *App) AddBackground(name string, run func(ctx context.Context) error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.background = append(a.background, backgroundTask{name: name, run: run})
}

// StartBackground starts all registered background tasks and returns a
// function that waits for them to exit (after ctx is cancelled).
func (a *App) StartBackground(ctx context.Context) (wait func()) {
	a.mu.Lock()
	tasks := append([]backgroundTask(nil), a.background...)
	a.mu.Unlock()
	var wg sync.WaitGroup
	for _, t := range tasks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.Logger.Debug("background task started", "task", t.name)
			if err := t.run(ctx); err != nil && !errors.Is(err, context.Canceled) {
				a.Logger.Error("background task failed", "task", t.name, "err", err)
			}
		}()
	}
	return wg.Wait
}

// OnClose registers cleanup run by Close in reverse order.
func (a *App) OnClose(fn func() error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closers = append(a.closers, fn)
}

// Close releases resources.
func (a *App) Close() error {
	a.mu.Lock()
	closers := a.closers
	a.closers = nil
	a.mu.Unlock()
	var errs []error
	for i := len(closers) - 1; i >= 0; i-- {
		if err := closers[i](); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// NewLogger builds the process logger from config.
func NewLogger(cfg config.LogConfig, w io.Writer) *slog.Logger {
	var level slog.Level
	switch cfg.Level {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}
	opts := &slog.HandlerOptions{Level: level}
	if cfg.Format == "json" {
		return slog.New(slog.NewJSONHandler(w, opts))
	}
	return slog.New(slog.NewTextHandler(w, opts))
}
