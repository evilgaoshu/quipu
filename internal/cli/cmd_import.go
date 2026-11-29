package cli

import "github.com/spf13/cobra"

// Placeholder: replace this file when implementing `quipu import` (v0.2).
func init() {
	addCommand(func(*globalFlags) *cobra.Command {
		return notImplemented("import <file>", "Import memories (quipu-jsonl, mem0, markdown)", "v0.2")
	})
}
