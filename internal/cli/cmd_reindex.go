package cli

import "github.com/spf13/cobra"

// Placeholder: replace this file when implementing `quipu reindex` (v0.1 M2).
func init() {
	addCommand(func(*globalFlags) *cobra.Command {
		return notImplemented("reindex", "Rebuild the vector index from SQLite", "v0.1 M2")
	})
}
