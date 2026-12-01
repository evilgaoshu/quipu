package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/jobs"
)

func init() { addCommand(newReindexCmd) }

func newReindexCmd(g *globalFlags) *cobra.Command {
	var force, prune, jsonOut bool
	cmd := &cobra.Command{
		Use:   "reindex",
		Short: "Rebuild the vector index from SQLite",
		Long: `Rebuild the vector index for the configured embedding model.

By default only memories whose vector is missing or stale are embedded;
--force re-embeds everything. When the model changed, the new index is
filled first and then activated atomically; the previous model's vectors
are kept (so switching back is cheap) until --prune deletes them.

The index is reconciled with its backend first. After switching
index.backend, vectors are moved instead of re-embedded: to Qdrant from the
database, or back from Qdrant while index.qdrant_url is still set. With
Qdrant, missing collections, points and payload indexes are restored too.

If a server is running it does the work (so its in-memory index stays
current) and this command waits for it; otherwise the rebuild runs here.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			out := cmd.OutOrStdout()
			a, err := g.openApp(ctx, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			defer a.Close()
			report := map[string]any{}
			switch {
			case serverRunning(ctx, a.Config):
				fmt.Fprintf(out, "Server running at %s: queueing the rebuild there.\n", a.Config.ServerURL())
				if err := reindexViaServer(ctx, a, force, out); err != nil {
					return err
				}
				report["ran"] = "server"
			case a.Embedder() == nil:
				fmt.Fprintln(out, "No embedding provider configured: search is keyword-only and needs no vector index.")
				report["ran"] = "none"
			default:
				fmt.Fprintf(out, "Rebuilding the index for %s ...\n", a.Embedder().Model())
				last := time.Now()
				rep, err := a.Search.ReindexNow(ctx, force, func(done, total int) {
					if time.Since(last) > 2*time.Second && !jsonOut {
						fmt.Fprintf(out, "  %d / %d memories scanned\n", done, total)
						last = time.Now()
					}
				})
				if err != nil {
					return err
				}
				report["ran"] = "local"
				report["reindex"] = rep
				if !jsonOut {
					fmt.Fprintf(out, "Scanned %d memories: %d embedded, %d vectors removed, %d failed (%s).\n",
						rep.Scanned, rep.Embedded, rep.Removed, rep.Failed, rep.Took)
					if rep.Activated {
						fmt.Fprintf(out, "Activated %s for search.\n", rep.Space.Model)
					}
				}
			}
			if prune {
				spaces, vectors, err := a.Search.Prune(ctx)
				if err != nil {
					return err
				}
				report["pruned_spaces"], report["pruned_vectors"] = spaces, vectors
				if !jsonOut {
					fmt.Fprintf(out, "Pruned %d retired embedding space(s) with %d vector(s).\n", spaces, vectors)
				}
			}
			if jsonOut {
				st, err := a.Search.IndexStatus(ctx)
				if err == nil {
					report["status"] = st
				}
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(report)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "re-embed every memory, not only missing or stale ones")
	cmd.Flags().BoolVar(&prune, "prune", false, "delete the vectors of retired embedding models afterwards")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print a JSON report")
	return cmd
}

func serverRunning(ctx context.Context, cfg *config.Config) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.ServerURL()+"/healthz", nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// reindexViaServer queues a reindex job in the shared database for the
// running server's worker and waits for it.
func reindexViaServer(ctx context.Context, a *app.App, force bool, out io.Writer) error {
	id, err := a.Search.EnqueueRebuild(ctx, force)
	if err != nil {
		return err
	}
	if id == 0 {
		return fmt.Errorf("could not queue the reindex job")
	}
	fmt.Fprintf(out, "Queued job %d; waiting (Ctrl-C stops waiting, the server keeps going) ...\n", id)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
		info, err := a.Jobs.Get(ctx, id)
		if err != nil {
			return err
		}
		switch info.Status {
		case jobs.StatusDone:
			st, err := a.Search.IndexStatus(ctx)
			if err == nil {
				fmt.Fprintf(out, "Done: %d / %d active memories indexed for %s/%s@%d.\n", st.Indexed, st.Total, st.Provider, st.Model, st.Dim)
			}
			return nil
		case jobs.StatusFailed, jobs.StatusCancelled:
			return fmt.Errorf("reindex job %d %s: %s", id, info.Status, info.LastError)
		}
	}
}
