package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type pipelineViewService interface {
	TargetFromCWD(context.Context) (app.Target, error)
	ViewPipeline(context.Context, app.Target, string) (*app.Pipeline, error)
	PipelineWebURL(context.Context, app.Target, string, string) (string, error)
}

func newPipelineViewCommand(service pipelineViewService) *cobra.Command {
	var repository string
	var openWeb bool
	var workflow string

	command := &cobra.Command{
		Use:   "view <id>",
		Short: "View a pipeline",
		Long: `View a pipeline by its ID.

Without --repo, tg uses the origin remote in the current directory. Pass --web
to open the pipeline in your browser instead of printing it (use --workflow to
select a specific workflow).`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("workflow") && !openWeb {
				return errors.New("--workflow requires --web")
			}
			if openWeb {
				if err := rejectWebOutputConflict(cmd); err != nil {
					return err
				}
			}
			target, err := resolveTargetFlag(cmd.Context(), repository, service)
			if err != nil {
				return err
			}
			if openWeb {
				targetURL, urlErr := service.PipelineWebURL(cmd.Context(), target, args[0], workflow)
				if urlErr != nil {
					return urlErr
				}
				return openInBrowser(cmd, targetURL)
			}
			pipeline, err := service.ViewPipeline(cmd.Context(), target, args[0])
			if err != nil {
				return err
			}
			setTemplateMeta(cmd, templateMeta{repo: target.String()})
			return outputPaged(cmd, pipeline, func(pipeline *app.Pipeline) {
				renderPipelineDetail(cmd.OutOrStdout(), pipeline)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().BoolVarP(&openWeb, "web", "w", false, "Open the pipeline in your browser")
	command.Flags().StringVar(&workflow, "workflow", "", "Workflow ID or name to open with --web")
	return command
}

func renderPipelineDetail(writer io.Writer, pipeline *app.Pipeline) {
	trigger := pipelineTrigger(pipeline.Trigger)
	created := localTimestamp(pipeline.CreatedAt)
	plainFields := []detailField{
		{"ID", pipeline.ID},
		{"Commit", pipeline.Commit},
		{"Trigger", trigger},
		{"Created", created},
	}
	fields := []detailField{
		{"Commit", pipeline.Commit},
		{"Trigger", trigger},
	}
	if pipeline.SourceRepo != "" {
		plainFields = append(plainFields, detailField{"Source Repo", pipeline.SourceRepo})
		fields = append(fields, detailField{"Source Repo", pipeline.SourceRepo})
	}
	renderDetailDocument(writer, detailDocument{
		title:       "Pipeline " + pipeline.ID,
		meta:        []string{pipelineStatusSummary(writer, pipeline.Workflows), created},
		fields:      fields,
		plainFields: plainFields,
	})

	renderPipelineWorkflows(writer, pipeline.Workflows)
}

func renderPipelineWorkflows(writer io.Writer, workflows []app.PipelineWorkflow) {
	rows := make([][]string, 0, len(workflows))
	for _, workflow := range workflows {
		rows = append(rows, []string{
			workflow.Name,
			workflowStatusLabel(workflow.Status),
			localTimestamp(workflow.StartedAt),
			localTimestamp(workflow.FinishedAt),
			workflow.Error,
		})
	}
	if len(rows) == 0 || !detectTerminalCaps(writer).richLayout() {
		_, _ = fmt.Fprintln(writer)
	}
	renderTable(writer, []string{"WORKFLOW", "STATUS", "STARTED", "FINISHED", "ERROR"}, rows, "No workflows found.")
}

func workflowStatusLabel(status string) string {
	switch status {
	case "success":
		return "✓ success"
	case "failed", "timeout":
		return "✗ " + status
	case "running":
		return "● running"
	case "pending":
		return "○ pending"
	case "blocked":
		return "○ awaiting approval"
	case "cancelled":
		return "⊘ cancelled"
	default:
		return status
	}
}
