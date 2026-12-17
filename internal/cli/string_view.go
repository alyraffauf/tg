package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newStringViewCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "view <record-key> [handle]",
		Short: "View a string",
		Long: `View a string by its record key, the last part of its at:// URI.

Without a handle, tg uses your account.`,
		Args:              cobra.RangeArgs(1, 2),
		ValidArgsFunction: completeHandleArgAt(service, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			rkey := args[0]

			handle, err := resolveHandleOrSelf(ctx, args[1:], service)
			if err != nil {
				return err
			}
			result, err := service.ViewString(ctx, handle, rkey)
			if err != nil {
				return err
			}
			return outputPaged(cmd, result, func(view *app.StringViewResult) {
				out := cmd.OutOrStdout()
				plainFields := []detailField{
					{"Filename", view.Filename},
					{"Author", view.Author.Handle},
					{"Created", localTimestamp(view.CreatedAt)},
				}
				if view.Description != "" {
					plainFields = append(plainFields, detailField{"Description", view.Description})
				}
				renderDetailDocument(out, detailDocument{
					title:       view.Filename,
					identifier:  view.Rkey,
					subtitle:    view.Description,
					meta:        []string{view.Author.Handle, localTimestamp(view.CreatedAt)},
					plainFields: plainFields,
				})
				_, _ = fmt.Fprintf(out, "\n%s\n", view.Contents)
			})
		},
	}
}
