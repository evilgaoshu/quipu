package cli

import "github.com/spf13/cobra"

// Placeholder: replace this file when implementing `quipu install` (v0.1 M4).
func init() {
	addCommand(func(*globalFlags) *cobra.Command {
		return notImplemented("install <harness>", "Install the integration for a harness (claude-code, codex, gemini-cli, ...)", "v0.1 M4")
	})
}
