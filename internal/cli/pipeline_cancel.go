package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newPipelineCancelCommand(service *app.Service) *cobra.Command {
	var repository string
	var workflows []string

	command := &cobra.Command{
		Use:   "cancel <id>",
		Short: "Cancel pipeline workflows",
		Long: `Cancel all blocked, pending and running workflows in a pipeline.

Use --workflow to select workflows. Without --repo, tg uses the origin remote
in the current directory.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightDynamicTemplate(cmd, &app.PipelineCancelResult{}); err != nil {
				return err
			}
			target, err := resolveTargetFlag(cmd.Context(), repository, service)
			if err != nil {
				return err
			}
			result, err := service.CancelPipeline(cmd.Context(), target, args[0], workflows)
			if err != nil {
				return err
			}
			return outputStatus(cmd, result, func(result *app.PipelineCancelResult) {
				renderPipelineCancellation(cmd.OutOrStdout(), result, len(workflows) > 0)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringSliceVarP(&workflows, "workflow", "w", nil, "Workflow to cancel (repeatable)")
	return command
}

func renderPipelineCancellation(writer io.Writer, result *app.PipelineCancelResult, selectedWorkflows bool) {
	if !result.CancellationRequested {
		if selectedWorkflows {
			_, _ = fmt.Fprintln(writer, "None of the selected workflows are blocked, pending or running.")
			return
		}
		_, _ = fmt.Fprintf(writer, "Pipeline %s has no blocked, pending or running workflows.\n", result.Pipeline)
		return
	}
	if !selectedWorkflows {
		_, _ = fmt.Fprintf(writer, "Cancellation requested for pipeline %s.\n", result.Pipeline)
		return
	}
	_, _ = fmt.Fprintf(writer, "Cancellation requested for workflows %s in pipeline %s.\n", strings.Join(result.Workflows, ", "), result.Pipeline)
}
