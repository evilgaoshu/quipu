package cli

import (
	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/hook"
)

// `quipu hook <harness> <event>` is run by harnesses as a command hook. It
// never opens the database: it calls the server with a short timeout and
// fails open (exit 0, no output) on any error, logging to ~/.quipu/hook.log.
func init() {
	addCommand(func(g *globalFlags) *cobra.Command {
		return &cobra.Command{
			Use:   "hook <harness> <event>",
			Short: "Harness hook entry point: read the event JSON on stdin, call the server, print the injection",
			Long: `Run by a harness as a command hook (see "quipu install"). Reads the hook
input JSON on stdin, adds the local git remote and branch and, for turn-end /
pre-compact / session-end events, the redacted new part of the transcript, then
calls POST /v1/hooks/<harness> and prints the context to inject (if any).

Harnesses: claude-code, codex, gemini-cli, antigravity. Events: the harness's
own names (SessionStart, UserPromptSubmit, Stop, PreCompact, SessionEnd; Gemini
CLI: BeforeAgent, AfterAgent, PreCompress; Antigravity: SessionStart, Stop) or
session-start, prompt, turn-end, pre-compact, session-end.

Server and key: QUIPU_URL and QUIPU_API_KEY, else <home>/client.toml
(server_url, api_key). Timeouts: 2s for injection events, 5s for reports
(QUIPU_HOOK_TIMEOUT overrides both). Always exits 0; errors are written to
<home>/hook.log (QUIPU_HOOK_LOG=debug also logs timings).`,
			Args:               cobra.RangeArgs(1, 2),
			DisableFlagParsing: false,
			RunE: func(cmd *cobra.Command, args []string) error {
				h, err := harness.Parse(args[0])
				if err != nil {
					// Fail open even on a misconfigured hook command.
					return nil
				}
				event := ""
				if len(args) > 1 {
					event = args[1]
				}
				hook.Run(cmd.Context(), hook.Options{
					Harness: h, Event: event, Stdin: cmd.InOrStdin(), Stdout: cmd.OutOrStdout(), Home: g.home,
				})
				return nil
			},
		}
	})
}
