package cli

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/extractworker"
	"github.com/evilgaoshu/quipu/internal/harness"
)

func init() {
	addCommand(func(g *globalFlags) *cobra.Command {
		var (
			harnessName string
			model       string
			sessionID   string
			bin         string
			once        bool
			maxChunks   int
			timeout     time.Duration
			asJSON      bool
		)
		cmd := &cobra.Command{
			Use:   "extract-worker",
			Short: "Run client-side memory extraction with the local harness CLI (Experimental)",
			Long: `Experimental (may change in 1.x).

Claims pending session extraction chunks from the Quipu server, runs the local
harness CLI in an isolated headless mode (claude -p or codex exec) with
QUIPU_HOOK_DISABLE=1 and user hooks/MCP disabled, and submits the raw output
back to the server for parsing, secret scanning, deduplication, poisoning
checks, review policy and persistence.

Normally launched detached by "quipu hook" when [capture] extractor is "client"
or "auto" (without a server LLM), and can also be run manually to drain pending
session chunks.`,
			Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				var h harness.Name
				if harnessName != "" {
					parsed, err := harness.Parse(harnessName)
					if err != nil {
						return err
					}
					h = parsed
				}
				summary, err := extractworker.Run(cmd.Context(), extractworker.Options{
					Home:      g.home,
					Harness:   h,
					Model:     model,
					SessionID: sessionID,
					Bin:       bin,
					Once:      once,
					MaxChunks: maxChunks,
					Timeout:   timeout,
				})
				if asJSON && summary != nil {
					enc := json.NewEncoder(cmd.OutOrStdout())
					enc.SetIndent("", "  ")
					_ = enc.Encode(summary)
				} else if summary != nil && summary.Claimed > 0 {
					fmt.Fprintf(cmd.OutOrStdout(), "processed %d chunk(s): %d ok, %d failed\n",
						summary.Claimed, summary.OK, summary.Failed)
				}
				return err
			},
		}
		cmd.Flags().StringVar(&harnessName, "harness", "", "local harness CLI to run (claude-code | codex)")
		cmd.Flags().StringVar(&model, "model", "", "model passed to the local harness CLI (default haiku for claude-code)")
		cmd.Flags().StringVar(&sessionID, "session", "", "prefer claiming work for this session id")
		cmd.Flags().StringVar(&bin, "bin", "", "override harness executable path")
		cmd.Flags().BoolVar(&once, "once", false, "claim and process at most one chunk")
		cmd.Flags().IntVar(&maxChunks, "max-chunks", extractworker.DefaultMaxChunks, "maximum chunks to process in one run")
		cmd.Flags().DurationVar(&timeout, "timeout", extractworker.DefaultChunkTimeout, "per-chunk headless execution timeout")
		cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON summary")
		return cmd
	})
}
