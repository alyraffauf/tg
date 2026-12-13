package cli

import (
	"io"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newStringListCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "list [handle]",
		Short: "List an account's strings",
		Long: `List strings on a Tangled account.

Without a handle, tg lists strings on your account.`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			handle, err := resolveHandleOrSelf(ctx, args, service)
			if err != nil {
				return err
			}
			result, err := service.ListStrings(ctx, handle)
			if err != nil {
				return err
			}
			return outputWithMarkdown(cmd, result, func(w io.Writer, result *app.StringListResult) error {
				err := renderStringListMarkdown(w, result.Items)
				renderRecordWarnings(cmd.ErrOrStderr(), result.Warnings)
				return err
			}, func(result *app.StringListResult) {
				renderStringList(cmd.OutOrStdout(), result.Items)
				renderRecordWarnings(cmd.ErrOrStderr(), result.Warnings)
			})
		},
	}
}

func renderStringList(writer io.Writer, items []app.StringItem) {
	rows := make([][]string, 0, len(items))
	for _, str := range items {
		rows = append(rows, []string{str.Rkey, str.Filename, str.Description, shortDate(str.CreatedAt)})
	}
	renderTable(writer, []string{"RKEY", "FILENAME", "DESCRIPTION", "CREATED"}, rows, "No strings found.")
}
