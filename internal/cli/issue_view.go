package cli

import (
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newIssueViewCommand(service *app.Service) *cobra.Command {
	var repository string

	command := &cobra.Command{
		Use:   "view <record-key>",
		Short: "View an issue",
		Long: `View an issue by its record key, the last part of its at:// URI.

Without --repo, tg uses the origin remote in the current directory.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			target, err := resolveTargetFlag(ctx, repository, service)
			if err != nil {
				return err
			}
			view, err := service.ViewIssue(ctx, target, args[0])
			if err != nil {
				return err
			}
			return output(cmd, view, func(view *app.ViewResult) {
				out := cmd.OutOrStdout()
				plainFields := []detailField{
					{"Title", view.Title},
					{"Status", view.State},
					{"Author", view.Author.Handle},
					{"Created", localTimestamp(view.CreatedAt)},
				}
				if labels := labelNames(view.Labels); labels != "" {
					plainFields = append(plainFields, detailField{"Labels", labels})
				}
				renderDetailDocument(out, detailDocument{
					title:       view.Title,
					identifier:  "#" + view.Rkey,
					state:       view.State,
					meta:        []string{view.Author.Handle, localTimestamp(view.CreatedAt)},
					labels:      view.Labels,
					body:        view.Body,
					plainFields: plainFields,
				})
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	return command
}
