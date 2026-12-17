package cli

import (
	"io"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newPRListCommand(service *app.Service) *cobra.Command {
	var flags listFlags
	command := &cobra.Command{
		Use:   "list [handle/repo]",
		Short: "List pull requests",
		Long: `List pull requests for a repository.

Without a repository, tg uses the origin remote in the current directory.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options, err := flags.options(cmd)
			if err != nil {
				return err
			}
			columns, err := flags.parsedColumns(cmd)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			target, err := resolveTarget(ctx, args, service)
			if err != nil {
				return err
			}
			result, err := service.ListPulls(ctx, target, options)
			if err != nil {
				return err
			}
			setTemplateMeta(cmd, templateMeta{repo: target.String(), isPull: true})
			return outputWithMarkdownPaged(cmd, result, func(w io.Writer, result *app.ItemListResult) error {
				err := renderItemListMarkdown(w, result.Items, columns, "No pull requests found.")
				renderCommandRecordWarnings(cmd, result.Warnings)
				return err
			}, func(result *app.ItemListResult) {
				out := cmd.OutOrStdout()
				avatars := loadAvatarsForWriter(ctx, service, out, itemAuthorDIDs(result.Items))
				avatars.transmit(out)
				renderListWithColumnsAndAvatars(out, result.Items, columns, avatars, "No pull requests found.")
				if !isQuiet(cmd) {
					renderListSummaryFooter(out, result, true)
				}
				renderCommandRecordWarnings(cmd, result.Warnings)
			})
		},
	}
	flags.add(command, service, "open, closed, or merged")
	return command
}
