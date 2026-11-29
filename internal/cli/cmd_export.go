package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/importexport"
)

func init() { addCommand(newExportCmd) }

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

func newExportCmd(g *globalFlags) *cobra.Command {
	var (
		format, out, userRef string
		projects, statuses   []string
	)
	cmd := &cobra.Command{
		Use:   "export",
		Short: "Export memories (quipu-jsonl or markdown)",
		Long: `Export memories from the local database, acting as a user (default: the admin
user). Agent keys and provider secrets are never exported.

  quipu export > backup.jsonl                          every readable project, lossless
  quipu export --project backend --format markdown     one project as Markdown on stdout
  quipu export --format markdown --out notes/          one .md file per project

quipu-jsonl includes every status and the full version history by default;
Markdown includes active memories only (change with --status).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return withApp(g, cmd, func(ctx context.Context, a *app.App) error {
				p, err := defaultUser(ctx, a, userRef)
				if err != nil {
					return err
				}
				opts := importexport.ExportOptions{Format: format}
				for _, ref := range projects {
					pa, err := a.Projects.Find(ctx, p, ref)
					if err != nil {
						return err
					}
					opts.ProjectIDs = append(opts.ProjectIDs, pa.Project.ID)
				}
				for _, s := range statuses {
					if s == "all" {
						opts.Statuses = nil
						break
					}
					opts.Statuses = append(opts.Statuses, domain.MemoryStatus(s))
				}
				md := format == importexport.FormatMarkdown || format == "md"
				// Markdown into a directory: one file per project.
				if md && out != "" {
					if err := os.MkdirAll(out, 0o700); err != nil {
						return err
					}
					n := 0
					err := a.ImportExport.Export(ctx, p, opts, nil, func(name string) (io.WriteCloser, error) {
						n++
						fmt.Fprintln(cmd.ErrOrStderr(), "wrote", filepath.Join(out, name))
						return os.OpenFile(filepath.Join(out, name), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
					})
					if err == nil && n == 0 {
						fmt.Fprintln(cmd.ErrOrStderr(), "no projects to export")
					}
					return err
				}
				var w io.Writer = cmd.OutOrStdout()
				if out != "" {
					f, err := os.OpenFile(out, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
					if err != nil {
						return err
					}
					defer f.Close()
					w = f
				}
				bw := bufio.NewWriter(w)
				files := 0
				err = a.ImportExport.Export(ctx, p, opts, bw, func(name string) (io.WriteCloser, error) {
					files++
					if files > 1 {
						return nil, errors.New("several projects selected: use --out <directory> for Markdown, or --project")
					}
					return nopCloser{bw}, nil
				})
				if err != nil {
					return err
				}
				return bw.Flush()
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&format, "format", importexport.FormatJSONL, "quipu-jsonl | markdown")
	f.StringSliceVar(&projects, "project", nil, "project id or name (repeatable; default: every readable project)")
	f.StringSliceVar(&statuses, "status", nil, "statuses to include: active,pending,archived,deleted or all")
	f.StringVarP(&out, "out", "o", "", "output file (quipu-jsonl) or directory (markdown); default stdout")
	f.StringVar(&userRef, "user", "", "act as this user (default: the admin user)")
	return cmd
}
