package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/buildinfo"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/server"
	"github.com/evilgaoshu/quipu/internal/webui"
)

func init() { addCommand(newServeCmd) }

func newServeCmd(g *globalFlags) *cobra.Command {
	var (
		listen string
		doInit bool
		quiet  bool
	)
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the Quipu server (REST /v1, MCP /mcp, Web UI /)",
		Long: `Run the Quipu server: the Web UI at /, the REST API at /v1 and the MCP
endpoint (Streamable HTTP) at /mcp, all on one address (default
127.0.0.1:7737, loopback only). Logs go to standard error; the startup
summary with the addresses and next steps goes to standard output
(--quiet to omit it).

To keep it running in the background, see ` + "`quipu service install`" + `.`,
		Args: cobra.NoArgs,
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
			warnPasswordlessNonLoopback(ctx, a, logger)
			var ready func(string)
			if !quiet {
				out := cmd.OutOrStdout()
				ready = func(addr string) { printServeBanner(ctx, out, a, addr) }
			}
			return server.Run(ctx, a, ready)
		},
	}
	cmd.Flags().StringVar(&listen, "listen", "", "listen address (overrides server.listen / QUIPU_LISTEN)")
	cmd.Flags().BoolVar(&doInit, "init", false, "initialise the data directory first if needed, like `quipu init` (also QUIPU_INIT=1); "+
		"the admin password comes from QUIPU_ADMIN_PASSWORD_FILE or QUIPU_ADMIN_PASSWORD")
	cmd.Flags().BoolVarP(&quiet, "quiet", "q", false, "do not print the startup summary")
	return cmd
}

// baseURLFor is the URL a local browser or harness uses for a bound address:
// server.public_url when set, else the address with wildcard hosts replaced
// by loopback.
func baseURLFor(a *app.App, addr string) string {
	if u := strings.TrimRight(a.Config.Server.PublicURL, "/"); u != "" {
		return u
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://" + addr
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// printServeBanner prints where everything is and what to do next.
func printServeBanner(ctx context.Context, w io.Writer, a *app.App, addr string) {
	base := baseURLFor(a, addr)
	fmt.Fprintf(w, "\nQuipu %s is running.\n\n", buildinfo.Get().Version)
	if webui.Built(webui.FS()) {
		fmt.Fprintf(w, "  Web UI  %s/\n", base)
	} else {
		fmt.Fprintf(w, "  Web UI  %s/  (this build has no embedded UI; release binaries do)\n", base)
	}
	fmt.Fprintf(w, "  MCP     %s/mcp  (Streamable HTTP, Authorization: Bearer <agent API key>)\n", base)
	fmt.Fprintf(w, "  REST    %s/v1\n", base)
	fmt.Fprintf(w, "  Data    %s\n", a.Config.Home)
	hasLLM := a.Providers.Current(provider.KindLLM).Enabled()
	clientExtract := a.Config.Capture.Extractor == config.ExtractorClient ||
		(a.Config.Capture.Extractor == config.ExtractorAuto && !hasLLM)
	if clientExtract {
		fmt.Fprintf(w, "  Extract client (%s; local harness CLI, Experimental)\n", a.Config.Capture.Extractor)
	}
	listenLoopback := config.IsLoopbackListen(addr)
	if !listenLoopback {
		fmt.Fprintf(w, "\n  Listening on %s: reachable from other machines. Put it behind TLS.\n", addr)
	}

	var steps []string
	db := a.Store.DB()
	var withPassword, adminsWithoutPassword, agents int
	_ = db.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE password_hash IS NOT NULL AND password_hash != '' AND disabled_at IS NULL`).Scan(&withPassword)
	_ = db.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE is_admin = 1 AND disabled_at IS NULL AND (password_hash IS NULL OR password_hash = '')`).Scan(&adminsWithoutPassword)
	_ = db.QueryRowContext(ctx, `SELECT count(*) FROM agents WHERE disabled_at IS NULL`).Scan(&agents)
	remoteExposed := !listenLoopback || config.IsRemotePublicURL(a.Config.Server.PublicURL)
	if remoteExposed && adminsWithoutPassword > 0 {
		fmt.Fprintln(w, "\n  Notice: an admin user has no Web login password; remote Web sign-in is disabled until you run `quipu user passwd` (2FA recommended).")
	}
	if withPassword == 0 {
		if !remoteExposed {
			steps = append(steps, "Open the local Web UI with `quipu open` (or set a password with `quipu user passwd`)")
		} else {
			steps = append(steps, "Set a Web login password (and enable 2FA): quipu user passwd")
		}
	} else {
		steps = append(steps, "Open the Web UI and sign in: "+base+"/")
	}
	if agents == 0 {
		steps = append(steps, "Connect Claude Code (in another terminal): quipu install claude-code --create-agent")
	} else {
		steps = append(steps, "Connect another harness: quipu install <claude-code|codex|gemini-cli|antigravity|cursor>")
	}
	if !hasLLM && !a.Providers.Current(provider.KindEmbedding).Enabled() {
		if clientExtract {
			steps = append(steps, "Optional: add an embedding provider in the Web UI settings for semantic search (extraction uses your local harness CLI)")
		} else {
			steps = append(steps, "Optional: add a model provider in the Web UI settings for extraction and semantic search")
		}
	}
	steps = append(steps, "Check everything: quipu doctor")
	fmt.Fprintln(w, "\nNext steps:")
	for _, s := range steps {
		fmt.Fprintf(w, "  - %s\n", s)
	}
	fmt.Fprintln(w, "\nPress Ctrl+C to stop.")
}

// warnPasswordlessNonLoopback logs a clear startup notice (not an error) when
// serving on a non-loopback address or with a remote public_url while an
// active administrator account has no Web login password.
func warnPasswordlessNonLoopback(ctx context.Context, a *app.App, logger *slog.Logger) {
	if a.Config.Server.ListenIsLoopback() && !config.IsRemotePublicURL(a.Config.Server.PublicURL) {
		return
	}
	var count int
	if err := a.Store.DB().QueryRowContext(ctx,
		`SELECT count(*) FROM users WHERE is_admin = 1 AND disabled_at IS NULL AND (password_hash IS NULL OR password_hash = '')`).Scan(&count); err != nil || count == 0 {
		return
	}
	logger.Warn("admin user has no Web login password while serving outside loopback; remote Web sign-in is disabled until you run `quipu user passwd` (2FA recommended)",
		"listen", a.Config.Server.Listen, "public_url", a.Config.Server.PublicURL, "admins_without_password", count)
}
