package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/store"
)

func init() { addCommand(newMigrateCmd) }

// migrateReport is the --json output of `quipu migrate`.
type migrateReport struct {
	Database      string   `json:"database"`
	SchemaVersion string   `json:"schema_version"`
	Pending       []string `json:"pending"`
	Applied       []string `json:"applied"`
	Unknown       []string `json:"unknown,omitempty"`
	Backup        string   `json:"backup,omitempty"`
	DryRun        bool     `json:"dry_run"`
}

func newMigrateCmd(g *globalFlags) *cobra.Command {
	var dryRun, noBackup, asJSON bool
	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "Apply pending database migrations (or list them with --dry-run)",
		Long: `Apply pending database migrations.

quipu serve and every other command migrate the database automatically when
they open it; this command lets you look first (--dry-run) or upgrade
explicitly, e.g. before restarting a service.

Before applying anything to a database that already holds data, the current
file is copied to <db>.bak-<schema version>-<UTC time> next to it (the newest
3 copies are kept). Migrations only move forward: downgrading to an older
quipu binary is not supported; restore a backup instead.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			cfg, err := g.loadConfig()
			if err != nil {
				return err
			}
			path := cfg.DBPath()
			if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("no database at %s; run `quipu init` first", path)
			}
			st, err := store.Open(ctx, path, store.Options{SkipMigrate: true, BusyTimeout: cfg.Database.BusyTimeout.D()})
			if err != nil {
				return err
			}
			rep := migrateReport{Database: path, DryRun: dryRun, Pending: []string{}, Applied: []string{}}
			if rep.SchemaVersion, err = st.SchemaVersion(ctx); err != nil {
				st.Close()
				return err
			}
			pending, err := st.PendingMigrations(ctx)
			if err != nil {
				st.Close()
				return err
			}
			for _, m := range pending {
				rep.Pending = append(rep.Pending, m.File)
			}
			if _, rep.Unknown, err = st.MigrationStatus(ctx); err != nil {
				st.Close()
				return err
			}
			st.Close()

			if !dryRun && len(pending) > 0 {
				st, err := store.Open(ctx, path, store.Options{SkipBackup: noBackup, BusyTimeout: cfg.Database.BusyTimeout.D()})
				if err != nil {
					return err
				}
				or := st.OpenReport()
				rep.Applied, rep.Backup = append(rep.Applied, or.Applied...), or.Backup
				if rep.SchemaVersion, err = st.SchemaVersion(ctx); err != nil {
					st.Close()
					return err
				}
				st.Close()
			}

			w := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(w)
				enc.SetIndent("", "  ")
				return enc.Encode(rep)
			}
			fmt.Fprintf(w, "database: %s\n", path)
			if len(rep.Unknown) > 0 {
				fmt.Fprintf(w, "warning: the database has migrations this binary does not know (%v): it was used by a newer quipu; downgrading is not supported\n", rep.Unknown)
			}
			switch {
			case len(pending) == 0:
				fmt.Fprintf(w, "schema %s is up to date\n", rep.SchemaVersion)
			case dryRun:
				fmt.Fprintf(w, "%d pending migration(s) would be applied:\n", len(pending))
				for _, f := range rep.Pending {
					fmt.Fprintf(w, "  %s\n", f)
				}
			default:
				if rep.Backup != "" {
					fmt.Fprintf(w, "backup: %s\n", rep.Backup)
				}
				fmt.Fprintf(w, "applied %d migration(s), schema is now %s:\n", len(rep.Applied), rep.SchemaVersion)
				for _, f := range rep.Applied {
					fmt.Fprintf(w, "  %s\n", f)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "list pending migrations without applying them")
	cmd.Flags().BoolVar(&noBackup, "no-backup", false, "do not copy the database before migrating")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print as JSON")
	return cmd
}
