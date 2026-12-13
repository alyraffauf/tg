package cli

import (
	"io"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newSSHKeyListCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "list [handle]",
		Short: "List an account's SSH keys",
		Long: `List SSH keys on a Tangled account.

Without a handle, tg lists keys on your account.`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			handle, err := resolveHandleOrSelf(ctx, args, service)
			if err != nil {
				return err
			}
			result, err := service.ListSSHKeys(ctx, handle)
			if err != nil {
				return err
			}
			return outputWithMarkdown(cmd, result, func(w io.Writer, result *app.SSHKeyListResult) error {
				err := renderSSHKeyListMarkdown(w, result.Items)
				renderRecordWarnings(cmd.ErrOrStderr(), result.Warnings)
				return err
			}, func(result *app.SSHKeyListResult) {
				renderSSHKeyList(cmd.OutOrStdout(), result.Items)
				renderRecordWarnings(cmd.ErrOrStderr(), result.Warnings)
			})
		},
	}
}

func renderSSHKeyList(writer io.Writer, items []app.SSHKeyItem) {
	rows := make([][]string, 0, len(items))
	for _, key := range items {
		rows = append(rows, []string{key.Name, key.Key, shortDate(key.CreatedAt)})
	}
	renderTable(writer, []string{"NAME", "KEY", "ADDED"}, rows, "No SSH keys found.")
}
