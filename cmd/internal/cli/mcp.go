package cli

import (
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/termui"
	"github.com/alyraffauf/tg/cmd/internal/tgmcp"
)

func newMCPCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "mcp",
		Short: "Serve Tangled tools over MCP on standard input and output",
		Long:  "Start the tgmcp server on stdio using your tg configuration and credentials.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return tgmcp.Run(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout(), termui.FlagSettingsFromFlagSet(cmd.Flags()))
		},
	}
}
