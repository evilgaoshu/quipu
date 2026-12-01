package cli

import (
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/backup"
	"github.com/evilgaoshu/quipu/internal/provider"
)

func init() { addCommand(newBackupCmd) }

func newBackupCmd(g *globalFlags) *cobra.Command {
	var (
		out              string
		gzipOut          bool
		includeSecretKey bool
		overwrite        bool
		asJSON           bool
	)
	cmd := &cobra.Command{
		Use:   "backup",
		Short: "Create an online-safe backup of the Quipu database",
		Long: `Create a consistent SQLite snapshot of the Quipu database.

The snapshot uses SQLite VACUUM INTO and is safe to run while ` + "`quipu serve`" + `
is running and serving traffic. Output files are written atomically with
permissions 0600.

By default, the backup is written as a timestamped file into [backup].dir
(<home>/backups). Pass --out <dir> to choose another directory or --out <file>
for an exact file path, and --gzip to compress the snapshot.

Security: <home>/secret.key (which encrypts stored provider API keys and 2FA
secrets) is NOT included by default so the encryption key stays separate from
the database backup. Back up <home>/secret.key (or QUIPU_SECRET_KEY) separately
so encrypted credentials can be decrypted after a restore.

Pass --include-secret-key only if you explicitly want a self-contained tar
archive (quipu.db + secret.key). Anyone who obtains that archive can decrypt
stored provider API keys and 2FA secrets, so store it encrypted and restrict
access.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := g.loadConfig()
			if err != nil {
				return err
			}
			res, err := backup.Backup(cmd.Context(), cfg, backup.BackupOptions{
				Out:              out,
				Compress:         gzipOut,
				IncludeSecretKey: includeSecretKey,
				Overwrite:        overwrite,
				RecordStatus:     true,
				Source:           "manual",
			})
			if err != nil {
				return err
			}

			w := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(w)
				enc.SetIndent("", "  ")
				return enc.Encode(res)
			}

			fmt.Fprintf(w, "backup: %s (%s, %s, schema %s)\n",
				res.Path, res.Format, formatBytes(res.SizeBytes), res.SchemaVersion)

			keyPath := filepath.Join(cfg.Home, provider.SecretKeyFile)
			if res.IncludesSecretKey {
				fmt.Fprintln(w, "WARNING: this backup archive includes secret.key alongside the database. "+
					"Anyone with this file can decrypt stored provider API keys and 2FA secrets. "+
					"Store it encrypted and keep permissions restricted (0600).")
				if res.SecretKeyEnvSet {
					fmt.Fprintf(w, "note: %s is set in the environment; ensure the bundled %s matches the key protecting your database.\n",
						provider.SecretKeyEnv, provider.SecretKeyFile)
				}
			} else if res.SecretKeyEnvSet {
				fmt.Fprintf(w, "reminder: secret.key is NOT included in this backup. Back up %s (and %s if present) separately so encrypted provider API keys and 2FA secrets can be restored.\n",
					provider.SecretKeyEnv, keyPath)
			} else {
				fmt.Fprintf(w, "reminder: secret.key is NOT included in this backup. Back up %s separately so encrypted provider API keys and 2FA secrets can be restored.\n",
					keyPath)
			}
			return nil
		},
	}

	f := cmd.Flags()
	f.StringVarP(&out, "out", "o", "", "output file or directory (default: timestamped file in [backup].dir)")
	f.BoolVar(&gzipOut, "gzip", false, "compress the backup with gzip")
	f.BoolVar(&includeSecretKey, "include-secret-key", false, "bundle secret.key with the database in a tar archive (default: off; increases compromise risk)")
	f.BoolVar(&overwrite, "overwrite", false, "overwrite the destination file if it already exists")
	f.BoolVar(&asJSON, "json", false, "print the backup report as JSON")
	return cmd
}

func formatBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
