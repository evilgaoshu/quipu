// Package server assembles the HTTP handler (REST modules, MCP, Web UI) and
// runs `quipu serve`.
//
// REST modules and out-of-package MCP tools are linked in by one-line files
// named module_<feature>.go containing a blank import, so that adding a
// feature never edits a shared file.
package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/clientip"
	"github.com/evilgaoshu/quipu/internal/mcpserver"
	"github.com/evilgaoshu/quipu/internal/webui"
)

// Handler builds the complete HTTP handler:
//
//	GET  /healthz   health check (public)
//	     /v1/...    REST modules (Bearer API key unless marked public)
//	     /mcp       MCP Streamable HTTP (Bearer API key)
//	GET  /...       Web UI
func Handler(a *app.App) http.Handler {
	mux := http.NewServeMux()
	api.Mount(mux, a)
	mcpserver.Mount(mux, a)
	webui.Mount(mux)
	cfg := a.Config.Server
	ips, err := clientip.New(cfg.TrustedProxies, cfg.ClientIPHeader)
	if err != nil {
		// config.Validate rejects bad values; never trust headers on error.
		a.Logger.Error("server.trusted_proxies ignored", "err", err)
		ips, _ = clientip.New(nil, "")
	}
	return api.Chain(mux,
		api.BodyReadTimeout(cfg.ReadTimeout.D()), // routes may replace it (api.ReadTimeout)
		ips.Middleware,
		api.RequestLogger(a.Logger), api.Recoverer, api.SecurityHeaders)
}

// Run serves until ctx is cancelled, then shuts down gracefully. ready, if
// non-nil, is called with the bound address once listening.
func Run(ctx context.Context, a *app.App, ready func(addr string)) error {
	cfg := a.Config.Server
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("listen %s: %w", cfg.Listen, err)
	}
	srv := &http.Server{
		Handler:           Handler(a),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	bgCtx, cancelBG := context.WithCancel(ctx)
	defer cancelBG()
	waitBG := a.StartBackground(bgCtx)

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	a.Logger.Info("quipu listening", "addr", ln.Addr().String(), "db", a.Store.Path())
	if ready != nil {
		ready(ln.Addr().String())
	}

	select {
	case err := <-errCh:
		cancelBG()
		waitBG()
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}

	a.Logger.Info("shutting down")
	timeout := cfg.ShutdownTimeout.D()
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	err = srv.Shutdown(shutdownCtx)
	cancelBG()
	waitBG()
	if err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}
