package cli

import (
	"errors"
	"fmt"
	"io"
	"os/user"
	"path/filepath"
	"regexp"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
)

func init() { addCommand(newInitCmd) }

var validUsername = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func newInitCmd(g *globalFlags) *cobra.Command {
	var (
		username      string
		passwordStdin bool
	)
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Create the data directory, config file, database, admin user and default personal project",
		Long: `Initialise Quipu. Safe to run again: existing files, users and projects are kept.

Creates:
  <home>/config.toml   commented configuration (mode 0600)
  <home>/quipu.db      SQLite database with all migrations applied
  an admin user and its personal project "personal" (no bindings: applies everywhere)

The admin's Web login password is asked for interactively when the user has
none yet (leave it empty to skip), or read from the first line of standard
input with --password-stdin. Change it later with ` + "`quipu user passwd`" + `.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			out := cmd.OutOrStdout()
			home, err := config.ResolveHome(g.home, nil)
			if err != nil {
				return err
			}
			if err := config.EnsureHome(home); err != nil {
				return err
			}
			cfgPath := g.configFile
			if cfgPath == "" {
				cfgPath = filepath.Join(home, config.FileName)
			}
			wrote, err := config.WriteTemplate(cfgPath)
			if err != nil {
				return fmt.Errorf("write config: %w", err)
			}
			cfg, err := config.Load(config.Options{Home: home, File: cfgPath})
			if err != nil {
				return err
			}
			a, err := app.New(ctx, cfg, app.NewLogger(cfg.Log, io.Discard))
			if err != nil {
				return err
			}
			defer a.Close()

			if username == "" {
				username = osUsername()
			}
			res, err := a.Users.Bootstrap(ctx, username)
			if err != nil {
				return err
			}
			passwordState := "set"
			if passwordStdin || !res.User.HasPassword {
				_, interactive := terminalFD(cmd)
				switch {
				case passwordStdin || interactive:
					pw, err := readPassword(cmd, passwordStdin, fmt.Sprintf("Web login password for %s (empty to skip): ", res.User.Username), true)
					switch {
					case errors.Is(err, errNoPassword):
						passwordState = "not set (run `quipu user passwd`)"
					case err != nil:
						return err
					default:
						if err := a.Users.SetPassword(ctx, domain.SystemPrincipal(), res.User.ID, pw); err != nil {
							return err
						}
						passwordState = "set"
					}
				default:
					passwordState = "not set (run `quipu user passwd` or init --password-stdin)"
				}
			}
			status := func(created bool) string {
				if created {
					return "created"
				}
				return "exists"
			}
			fmt.Fprintf(out, "Data directory: %s\n", home)
			fmt.Fprintf(out, "Config:         %s (%s)\n", cfgPath, status(wrote))
			fmt.Fprintf(out, "Database:       %s\n", cfg.DBPath())
			fmt.Fprintf(out, "Admin user:     %s (%s)\n", res.User.Username, status(res.CreatedUser))
			fmt.Fprintf(out, "Web password:   %s\n", passwordState)
			fmt.Fprintf(out, "Project:        %s %s (%s)\n", res.Project.Name, res.Project.ID, status(res.CreatedProject))
			fmt.Fprintln(out)
			fmt.Fprintln(out, "Next:")
			fmt.Fprintln(out, "  quipu agent create claude-code --harness claude-code   # prints an API key once")
			fmt.Fprintln(out, "  quipu serve                                           # listens on "+cfg.Server.Listen)
			return nil
		},
	}
	cmd.Flags().StringVar(&username, "username", "", "admin username (default: your OS username, or \"admin\")")
	cmd.Flags().BoolVar(&passwordStdin, "password-stdin", false, "read the admin's Web login password from the first line of standard input")
	return cmd
}

func osUsername() string {
	if u, err := user.Current(); err == nil && validUsername.MatchString(u.Username) {
		return u.Username
	}
	return "admin"
}
