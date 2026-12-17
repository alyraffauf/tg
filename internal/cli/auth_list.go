package cli

import (
	"io"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newAuthListCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List logged-in accounts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			results, err := service.AuthAccounts(cmd.Context())
			if err != nil {
				return err
			}
			return outputPaged(cmd, results, func(items []app.AuthAccountResult) {
				renderAuthAccountList(cmd.OutOrStdout(), items)
			})
		},
	}
}

func renderAuthAccountList(writer io.Writer, items []app.AuthAccountResult) {
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		rows = append(rows, []string{formatAuthAccountActive(item), item.Handle, item.DID, item.Method})
	}
	renderTable(writer, []string{"ACTIVE", "HANDLE", "DID", "METHOD"}, rows, "No accounts.")
}

func formatAuthAccountActive(item app.AuthAccountResult) string {
	switch {
	case item.Active && item.Pinned:
		return "✓ (pinned)"
	case item.Active:
		return "✓"
	case item.Pinned:
		return "pinned"
	default:
		return ""
	}
}
