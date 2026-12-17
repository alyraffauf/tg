package cli

import (
	"context"
	"errors"
	"io"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

var errPipelineFailed = errors.New("pipeline failed")

type pipelineStatusService interface {
	TargetFromCWD(context.Context) (app.Target, error)
	PipelineStatus(context.Context, app.Target) (*app.PipelineStatusResult, error)
	PipelineStatuses(context.Context, app.Target, []string) (*app.PipelineStatusesResult, error)
}

func newPipelineStatusCommand(service pipelineStatusService) *cobra.Command {
	var commits []string
	var exitStatus bool
	command := &cobra.Command{
		Use:   "status [handle/repo]",
		Short: "Show the latest pipeline status",
		Long: `Show the pipeline for the latest commit on a repository's default branch,
or batch-query the latest pipeline status for one or more commits with --commit.

Without a repository, tg uses the origin remote in the current directory.
With --exit-status, tg exits with status 1 if the pipeline did not succeed
(or, with --commit, if any requested commit has no succeeding pipeline).`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := resolveTarget(cmd.Context(), args, service)
			if err != nil {
				return err
			}
			if len(commits) > 0 {
				return runPipelineStatuses(cmd, service, target, commits, exitStatus)
			}
			return runPipelineStatus(cmd, service, target, exitStatus)
		},
	}
	command.Flags().StringArrayVar(&commits, "commit", nil, "Check latest pipeline status for a commit SHA (repeat for multiple commits)")
	command.Flags().BoolVar(&exitStatus, "exit-status", false, "Exit with status 1 if the pipeline did not succeed")
	return command
}

func runPipelineStatuses(cmd *cobra.Command, service pipelineStatusService, target app.Target, commits []string, exitStatus bool) error {
	statuses, err := service.PipelineStatuses(cmd.Context(), target, commits)
	if err != nil {
		return err
	}
	if err = output(cmd, statuses, func(result *app.PipelineStatusesResult) {
		renderPipelineStatuses(cmd.OutOrStdout(), result)
	}); err != nil {
		return err
	}
	if exitStatus && !statuses.Succeeded {
		return errPipelineFailed
	}
	return nil
}

func runPipelineStatus(cmd *cobra.Command, service pipelineStatusService, target app.Target, exitStatus bool) error {
	status, err := service.PipelineStatus(cmd.Context(), target)
	if err != nil {
		return err
	}
	if err = output(cmd, status.Pipeline, func(pipeline *app.Pipeline) {
		renderPipelineDetail(cmd.OutOrStdout(), pipeline)
	}); err != nil {
		return err
	}
	if exitStatus && !status.Succeeded {
		return errPipelineFailed
	}
	return nil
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
