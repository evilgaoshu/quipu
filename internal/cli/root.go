// Package cli implements the quipu command line.
//
// Each subcommand lives in its own cmd_<name>.go file and registers its
// constructor from init with addCommand, so work streams replacing a
// placeholder (hook, install, import, export, reindex) only touch their own
// file.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/buildinfo"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

// globalFlags are shared by every command.
type globalFlags struct {
	home       string
	configFile string
}

var (
	cmdMu        sync.Mutex
	constructors []func(*globalFlags) *cobra.Command
)

// addCommand registers a subcommand constructor. Call from init.
func addCommand(fn func(*globalFlags) *cobra.Command) {
	cmdMu.Lock()
	defer cmdMu.Unlock()
	constructors = append(constructors, fn)
}

// NewRoot builds the root command with every registered subcommand.
func NewRoot() *cobra.Command {
	g := &globalFlags{}
	root := &cobra.Command{
		Use:           "quipu",
		Short:         "Transparent, auditable memory for coding agents",
		Long:          "Quipu is a memory server for coding agents: versioned, permissioned memories with hooks and MCP.",
		Version:       buildinfo.Get().Version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetVersionTemplate("{{.Version}}\n")
	root.PersistentFlags().StringVar(&g.home, "home", "", "data directory (default $QUIPU_HOME or ~/.quipu)")
	root.PersistentFlags().StringVar(&g.configFile, "config", "", "config file (default <home>/config.toml)")
	cmdMu.Lock()
	cs := append([]func(*globalFlags) *cobra.Command(nil), constructors...)
	cmdMu.Unlock()
	for _, c := range cs {
		root.AddCommand(c(g))
	}
	return root
}

// Execute runs the CLI and returns the process exit code.
func Execute(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	root := NewRoot()
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if err := root.ExecuteContext(ctx); err != nil {
		var ee *exitError
		if errors.As(err, &ee) {
			if ee.msg != "" {
				fmt.Fprintln(stderr, ee.msg)
			}
			return ee.code
		}
		fmt.Fprintln(stderr, "quipu:", err)
		return 1
	}
	return 0
}

// exitError carries a specific exit code.
type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return e.msg }

func (g *globalFlags) loadConfig() (*config.Config, error) {
	return config.Load(config.Options{Home: g.home, File: g.configFile})
}

// openApp loads config and opens the application (running migrations).
func (g *globalFlags) openApp(ctx context.Context, logOut io.Writer) (*app.App, error) {
	cfg, err := g.loadConfig()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(cfg.DBPath()); errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("no database at %s; run `quipu init` first", cfg.DBPath())
	}
	logger := app.NewLogger(cfg.Log, logOut)
	return app.New(ctx, cfg, logger)
}

// defaultUser returns the principal the local CLI acts as: the given user
// (id or username) or the first admin.
func defaultUser(ctx context.Context, a *app.App, ref string) (*domain.Principal, error) {
	if ref != "" {
		u, err := a.Users.Get(ctx, ref)
		if err != nil {
			return nil, err
		}
		return service.PrincipalFor(u), nil
	}
	u, err := a.Users.DefaultUser(ctx)
	if err != nil {
		return nil, err
	}
	return service.PrincipalFor(u), nil
}

// notImplemented builds a placeholder command for a later milestone.
func notImplemented(use, short, milestone string) *cobra.Command {
	return &cobra.Command{
		Use:                use,
		Short:              short + " (not implemented yet)",
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return &exitError{code: 2, msg: fmt.Sprintf("quipu %s: not implemented (planned for %s)", cmd.Name(), milestone)}
		},
	}
}
