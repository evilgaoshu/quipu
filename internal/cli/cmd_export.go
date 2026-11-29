package cli

import "github.com/spf13/cobra"

// Placeholder: replace this file when implementing `quipu export` (v0.2).
func init() {
	addCommand(func(*globalFlags) *cobra.Command {
		return notImplemented("export", "Export memories", "v0.2")
	})
}
