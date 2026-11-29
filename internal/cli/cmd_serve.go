package cli

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/server"
)

func init() { addCommand(newServeCmd) }

func newServeCmd(g *globalFlags) *cobra.Command {
	var (
		listen string
		doInit bool
	)
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the Quipu server (REST /v1, MCP /mcp, Web UI /)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := g.loadConfig()
			if err != nil {
				return err
			}
			if listen != "" {
				cfg.Server.Listen = listen
			}
			logger := app.NewLogger(cfg.Log, cmd.ErrOrStderr())
			for _, w := range cfg.Warnings {
				logger.Warn(w)
			}
			if doInit || os.Getenv("QUIPU_INIT") == "1" || os.Getenv("QUIPU_INIT") == "true" {
				if err := initForServe(cmd.Context(), g, logger); err != nil {
					return fmt.Errorf("init: %w", err)
				}
			}
			if _, err := os.Stat(cfg.DBPath()); errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("no database at %s; run `quipu init` first", cfg.DBPath())
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			a, err := app.New(ctx, cfg, logger)
			if err != nil {
				return err
			}
			defer a.Close()
			if !cfg.Embedding.Enabled() {
				logger.Info("no embedding provider configured; search uses keyword (FTS5) matching only")
			}
			return server.Run(ctx, a, nil)
		},
	}
	cmd.Flags().StringVar(&listen, "listen", "", "listen address (overrides server.listen / QUIPU_LISTEN)")
	cmd.Flags().BoolVar(&doInit, "init", false, "initialise the data directory first if needed, like `quipu init` (also QUIPU_INIT=1); "+
		"the admin password comes from QUIPU_ADMIN_PASSWORD_FILE or QUIPU_ADMIN_PASSWORD")
	return cmd
}
