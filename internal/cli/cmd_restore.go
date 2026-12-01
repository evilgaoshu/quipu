package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/backup"
	"github.com/evilgaoshu/quipu/internal/provider"
)

func init() { addCommand(newRestoreCmd) }

func newRestoreCmd(g *globalFlags) *cobra.Command {
	var (
		noBackup bool
		asJSON   bool
	)
	cmd := &cobra.Command{
		Use:   "restore <file>",
		Short: "Restore the Quipu database from a backup file",
		Long: `Restore the Quipu database from a backup created by ` + "`quipu backup`" + ` or
scheduled snapshots (.db, .db.gz, .tar, or .tar.gz).

Stop ` + "`quipu serve`" + ` before restoring: this command refuses to overwrite a
database that is open or in use.

Before touching the live database, the backup is staged and checked for SQLite
integrity, Quipu schema tables, migration checksums, and schema compatibility
(backups from a newer Quipu schema version are rejected; upgrade Quipu first).

Unless --no-backup is passed, the current database is copied alongside as
<db>.pre-restore-<UTC> (mode 0600) before replacement. Any pending migrations
for older backup schemas are applied automatically (roll-forward).

When index.backend is "qdrant", ` + "`quipu serve`" + ` reconciles the Qdrant
collection automatically on the next startup (re-embedding missing or changed
memories); you can also run ` + "`quipu reindex`" + ` explicitly.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := g.loadConfig()
			if err != nil {
				return err
			}
			res, err := backup.Restore(cmd.Context(), cfg, backup.RestoreOptions{
				Source: args[0],
				CheckServer: func(ctx context.Context) (bool, string) {
					if serverRunning(ctx, cfg) {
						return true, cfg.ServerURL()
					}
					return false, ""
				},
				NoPreBackup: noBackup,
			})
			if err != nil {
				if errors.Is(err, backup.ErrDatabaseInUse) {
					return fmt.Errorf("%w (stop `quipu serve`, e.g. `systemctl stop quipu` or stop the container, and ensure no other process has %s open)", err, cfg.DBPath())
				}
				return err
			}

			w := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(w)
				enc.SetIndent("", "  ")
				return enc.Encode(res)
			}

			fmt.Fprintf(w, "restored: %s (from %s, format %s)\n", res.Database, res.Source, res.Format)
			if res.PreRestoreBackup != "" {
				fmt.Fprintf(w, "pre-restore backup: %s\n", res.PreRestoreBackup)
			}
			if res.SecretKeyRestored {
				fmt.Fprintln(w, "secret key: restored from backup archive")
				if res.SecretKeyBackup != "" {
					fmt.Fprintf(w, "pre-restore secret key backup: %s\n", res.SecretKeyBackup)
				}
				if res.SecretKeyEnvWarning {
					fmt.Fprintf(w, "warning: %s is set in the environment and takes precedence over the restored %s file\n",
						provider.SecretKeyEnv, provider.SecretKeyFile)
				}
			}
			if len(res.MigrationsApplied) > 0 {
				fmt.Fprintf(w, "migrations: applied %d roll-forward migration(s) (%s -> %s): %s\n",
					len(res.MigrationsApplied), res.SchemaVersionBefore, res.SchemaVersionAfter,
					strings.Join(res.MigrationsApplied, ", "))
			} else {
				fmt.Fprintf(w, "schema: %s (up to date)\n", res.SchemaVersionAfter)
			}
			if res.QdrantBackend {
				fmt.Fprintln(w, "qdrant: the vector index will reconcile automatically on the next `quipu serve` start (missing or changed memories are re-embedded); run `quipu reindex` (or `quipu reindex --force`) to rebuild immediately.")
			}
			fmt.Fprintln(w, "next: start the server (`quipu serve`) and verify with `quipu doctor`.")
			return nil
		},
	}

	f := cmd.Flags()
	f.BoolVar(&noBackup, "no-backup", false, "do not save a pre-restore copy of the current database")
	f.BoolVar(&asJSON, "json", false, "print the restore report as JSON")
	return cmd
}
