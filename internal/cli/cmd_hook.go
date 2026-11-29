package cli

import "github.com/spf13/cobra"

// Placeholder: replace this file when implementing `quipu hook` (v0.1 M4).
// The hook client must stay fast: do not open the database here, call the
// server (config.Client) with a short timeout and fail open.
func init() {
	addCommand(func(*globalFlags) *cobra.Command {
		return notImplemented("hook <event>", "Harness hook entry point: read event JSON on stdin and call the server", "v0.1 M4")
	})
}
