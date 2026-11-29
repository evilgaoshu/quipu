package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/importexport"
	"github.com/evilgaoshu/quipu/internal/service"
)

func init() { addCommand(newImportCmd) }

func newImportCmd(g *globalFlags) *cobra.Command {
	var (
		format, project, projectBy, userRef string
		dryRun, asJSON, verbose             bool
	)
	cmd := &cobra.Command{
		Use:   "import <file|->",
		Short: "Import memories (quipu-jsonl, mem0, markdown)",
		Long: `Import memories into the local database, acting as a user (default: the
admin user; --user to choose). The format is detected from the file unless
--format is given:

  quipu-jsonl  lossless Quipu export (projects, memories, history)
  mem0         Mem0 / OpenMemory export (JSON, JSONL or the OpenMemory zip);
               imported as kind=note, mode=manual, trust=agent
  markdown     one memory per list item or paragraph; "##" headings set the kind

Memories whose content already exists in the target project are skipped
(duplicates), as are memories that look like they contain secrets. Use
--dry-run to see the report without changing anything.

Without --project, quipu-jsonl and Markdown files go to the projects they
name (created as personal projects if needed), and Mem0 memories are
grouped by --project-by (app, agent or user) into projects named mem0-<value>.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var in io.Reader
			name := args[0]
			if name == "-" {
				in, name = cmd.InOrStdin(), ""
			} else {
				f, err := os.Open(name)
				if err != nil {
					return err
				}
				defer f.Close()
				in, name = f, filepath.Base(name)
			}
			return withApp(g, cmd, func(ctx context.Context, a *app.App) error {
				p, err := defaultUser(ctx, a, userRef)
				if err != nil {
					return err
				}
				projectID := ""
				if project != "" {
					pa, err := a.Projects.Find(ctx, p, project)
					if err != nil {
						return err
					}
					projectID = pa.Project.ID
				}
				rep, err := a.ImportExport.Import(ctx, p, in, importexport.ImportOptions{
					Format: format, ProjectID: projectID, DryRun: dryRun, ProjectBy: projectBy, Name: name,
				})
				if err != nil {
					return err
				}
				out := cmd.OutOrStdout()
				if asJSON {
					enc := json.NewEncoder(out)
					enc.SetIndent("", "  ")
					return enc.Encode(rep)
				}
				printImportReport(out, rep, verbose)
				if rep.Errors > 0 {
					return &exitError{code: 1}
				}
				return nil
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&format, "format", "", "quipu-jsonl | mem0 | markdown (default: detect)")
	f.StringVar(&project, "project", "", "target project id or name (all memories go there)")
	f.StringVar(&projectBy, "project-by", "", "mem0 without --project: group by app (default), agent or user")
	f.StringVar(&userRef, "user", "", "act as this user (default: the admin user)")
	f.BoolVar(&dryRun, "dry-run", false, "report what would happen without importing")
	f.BoolVar(&asJSON, "json", false, "print the report as JSON")
	f.BoolVarP(&verbose, "verbose", "v", false, "list every record, not only problems")
	return cmd
}

func printImportReport(w io.Writer, rep *service.ImportReport, verbose bool) {
	mode := "Imported"
	if rep.DryRun {
		mode = "Dry run (nothing written)"
	}
	fmt.Fprintf(w, "%s: %s, %d records: %d created, %d updated, %d unchanged, %d duplicates, %d skipped, %d errors\n",
		mode, rep.Format, rep.Total, rep.Created, rep.Updated, rep.Unchanged, rep.Duplicates, rep.Skipped, rep.Errors)
	for _, p := range rep.ProjectsCreated {
		fmt.Fprintf(w, "  new project %s (%s, %s)\n", p.Name, p.ID, p.Kind)
	}
	for _, it := range rep.Items {
		if !verbose && (it.Status == service.ImportCreated || it.Status == service.ImportUnchanged || it.Status == service.ImportUpdated) {
			continue
		}
		ref := it.MemoryID
		if it.ExternalID != "" && ref == "" {
			ref = it.ExternalID
		}
		fmt.Fprintf(w, "  record %d: %s %s %s\n", it.Line, it.Status, ref, it.Reason)
	}
	if rep.ItemsTruncated {
		fmt.Fprintln(w, "  (more records not listed)")
	}
}
