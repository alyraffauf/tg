package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newPipelineApproveCommand(service *app.Service) *cobra.Command {
	var repository string
	command := &cobra.Command{
		Use:   "approve <id>",
		Short: "Approve blocked pipeline workflows",
		Long:  "Allow workflows waiting for approval to run. Review the pipeline's source before approving it. Without --repo, tg uses the origin remote.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightDynamicTemplate(cmd, &app.PipelineApproveResult{}); err != nil {
				return err
			}
			target, err := resolveTargetFlag(cmd.Context(), repository, service)
			if err != nil {
				return err
			}
			result, err := service.ApprovePipeline(cmd.Context(), target, args[0])
			if err != nil {
				return err
			}
			return outputStatus(cmd, result, func(result *app.PipelineApproveResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Approved pipeline %s.\n", result.Pipeline)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	return command
}

func newPipelineRetryCommand(service *app.Service) *cobra.Command {
	var repository string
	var workflows []string
	var failedOnly bool
	command := &cobra.Command{
		Use:   "retry <id>",
		Short: "Rerun a pipeline's stored workflows",
		Long:  "Create a new run from a pipeline's stored specification. Use --workflow to select workflows or --failed to rerun only workflows that failed, timed out, or were cancelled. Blocked pipelines need approval first. Without --repo, tg uses the origin remote.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightDynamicTemplate(cmd, &app.PipelineRetryResult{}); err != nil {
				return err
			}
			target, err := resolveTargetFlag(cmd.Context(), repository, service)
			if err != nil {
				return err
			}
			result, err := service.RetryPipeline(cmd.Context(), target, args[0], workflows, app.PipelineRetryOptions{Failed: failedOnly})
			if err != nil {
				return err
			}
			return outputStatus(cmd, result, func(result *app.PipelineRetryResult) {
				renderPipelineRetry(cmd.OutOrStdout(), result)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringSliceVarP(&workflows, "workflow", "w", nil, "Workflow to rerun (repeatable)")
	command.Flags().BoolVar(&failedOnly, "failed", false, "Only rerun workflows that failed, timed out, or were cancelled")
	command.MarkFlagsMutuallyExclusive("workflow", "failed")
	return command
}

func renderPipelineRetry(writer io.Writer, result *app.PipelineRetryResult) {
	if len(result.Workflows) == 0 {
		_, _ = fmt.Fprintf(writer, "Created pipeline %s from %s.\n", result.Pipeline, result.OriginalPipeline)
		return
	}
	label := "workflows"
	if len(result.Workflows) == 1 {
		label = "workflow"
	}
	_, _ = fmt.Fprintf(writer, "Created pipeline %s from %s for %s %s.\n", result.Pipeline, result.OriginalPipeline, label, strings.Join(result.Workflows, ", "))
}
