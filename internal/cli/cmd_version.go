package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/buildinfo"
)

func init() { addCommand(newVersionCmd) }

func newVersionCmd(*globalFlags) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print version information",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			info := buildinfo.Get()
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(info)
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "quipu %s\n", info.Version)
			fmt.Fprintf(w, "  commit:   %s\n", orUnknown(info.Commit))
			fmt.Fprintf(w, "  built:    %s\n", orUnknown(info.Date))
			fmt.Fprintf(w, "  go:       %s\n", info.GoVersion)
			_, err := fmt.Fprintf(w, "  platform: %s\n", info.Platform)
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print as JSON")
	return cmd
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
