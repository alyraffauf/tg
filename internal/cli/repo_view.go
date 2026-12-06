package cli

import (
	"fmt"
	"io"

	"github.com/alyraffauf/tg/internal/app"
	"github.com/spf13/cobra"
)

func newRepoViewCommand(service *app.Service) *cobra.Command {
	command := &cobra.Command{
		Use:   "view <handle/repo>",
		Short: "View a repository",
		Long:  `View a repository and its latest pipeline status, when available.`,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			target, err := app.ParseTarget(args[0])
			if err != nil {
				return err
			}
			item, err := service.ViewRepo(ctx, target)
			if err != nil {
				return err
			}
			if status, err := service.PipelineStatus(ctx, target); err == nil {
				item.Pipeline = status.Pipeline
			} else {
				renderWarning(cmd.ErrOrStderr(), fmt.Sprintf("pipeline status unavailable: %v", err))
			}
			return outputWithMarkdown(cmd, item, func(w io.Writer, item *app.RepoItem) error {
				readme, err := service.RepoReadme(ctx, target)
				if err != nil {
					renderWarning(cmd.ErrOrStderr(), fmt.Sprintf("readme unavailable: %v", err))
				}
				return renderRepoViewMarkdown(w, item, readme)
			}, func(item *app.RepoItem) {
				out := cmd.OutOrStdout()
				plainFields := []detailField{
					{"Name", item.Name},
					{"Description", item.Description},
					{"URI", item.URI},
					{"Knot", item.Knot},
					{"Created", localTimestamp(item.CreatedAt)},
				}
				fields := []detailField{
					{"Knot", item.Knot},
					{"URI", item.URI},
					{"Created", localTimestamp(item.CreatedAt)},
				}
				if item.Private {
					plainFields = append(plainFields, detailField{"Visibility", "private"})
					fields = append(fields, detailField{"Visibility", "private"})
				}
				if labels := labelNames(item.Labels); labels != "" {
					plainFields = append(plainFields, detailField{"Labels", labels})
				}
				if item.RepoDid != "" {
					plainFields = append(plainFields, detailField{"Repo DID", item.RepoDid})
					fields = append(fields, detailField{"Repo DID", item.RepoDid})
				}
				if item.Pipeline != nil {
					summary := pipelineStatusSummary(out, item.Pipeline.Workflows)
					plainFields = append(plainFields, detailField{"Pipeline", summary})
					fields = append(fields, detailField{"Pipeline", summary})
				}
				readme, err := service.RepoReadme(ctx, target)
				if err != nil {
					renderWarning(cmd.ErrOrStderr(), fmt.Sprintf("readme unavailable: %v", err))
				}
				renderDetailDocument(out, detailDocument{
					title:       item.Name,
					identifier:  item.Author,
					subtitle:    item.Description,
					fields:      fields,
					labels:      item.Labels,
					body:        readme,
					plainFields: plainFields,
				})
			})
		},
	}
	return command
}
