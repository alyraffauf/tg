package cli

import (
	"errors"
	"io"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

var errPipelineFailed = errors.New("pipeline failed")

func newPipelineStatusCommand(service *app.Service) *cobra.Command {
	var commits []string
	command := &cobra.Command{
		Use:   "status [handle/repo]",
		Short: "Show the latest pipeline status",
		Long: `Show the pipeline for the latest commit on a repository's default branch,
or batch-query the latest pipeline status for one or more commits with --commit.

Without a repository, tg uses the origin remote in the current directory.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := resolveTarget(cmd.Context(), args, service)
			if err != nil {
				return err
			}
			if len(commits) > 0 {
				var statuses *app.PipelineStatusesResult
				statuses, err = service.PipelineStatuses(cmd.Context(), target, commits)
				if err != nil {
					return err
				}
				if err = output(cmd, statuses, func(result *app.PipelineStatusesResult) {
					renderPipelineStatuses(cmd.OutOrStdout(), result)
				}); err != nil {
					return err
				}
				if statuses.HasFailures {
					return errPipelineFailed
				}
				return nil
			}
			status, err := service.PipelineStatus(cmd.Context(), target)
			if err != nil {
				return err
			}
			if err := output(cmd, status.Pipeline, func(pipeline *app.Pipeline) {
				renderPipelineDetail(cmd.OutOrStdout(), pipeline)
			}); err != nil {
				return err
			}
			if status.HasFailures {
				return errPipelineFailed
			}
			return nil
		},
	}
	command.Flags().StringArrayVar(&commits, "commit", nil, "Check latest pipeline status for a commit SHA (repeat for multiple commits)")
	return command
}

func renderPipelineStatuses(writer io.Writer, result *app.PipelineStatusesResult) {
	header := []string{"COMMIT", "PIPELINE", "STATE", "STATUS", "CREATED"}
	if result == nil || len(result.Items) == 0 {
		renderTable(writer, header, nil, "No pipelines found for the requested commits.")
		return
	}
	caps := detectTerminalCaps(writer)
	theme := newTheme(caps)
	rows := make([][]string, 0, len(result.Items))
	for _, item := range result.Items {
		pipelineID := ""
		summary := ""
		created := ""
		if item.Pipeline != nil {
			pipelineID = item.Pipeline.ID
			summary = pipelineStatusSummaryWithTheme(theme, item.Pipeline.Workflows)
			created = shortDate(item.Pipeline.CreatedAt)
		}
		rows = append(rows, []string{
			shortCommit(item.Commit),
			pipelineID,
			item.State,
			summary,
			created,
		})
	}
	if caps.interactive {
		renderRuledTable(writer, header, rows, theme, ruledTableOptions{
			preStyled: []bool{false, false, false, true},
		})
		return
	}
	renderPlainTable(writer, header, rows)
}
