package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"io"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type pipelineLogsService interface {
	TargetFromCWD(context.Context) (app.Target, error)
	PipelineStatus(context.Context, app.Target, ...app.PipelineStatusOptions) (*app.PipelineStatusResult, error)
	PipelineLogs(context.Context, app.Target, string, []string, func(app.PipelineLogEvent) error) error
}

var workflowColors = []color.Color{
	lipgloss.Cyan, lipgloss.Magenta, lipgloss.Green,
	lipgloss.Yellow, lipgloss.Blue, lipgloss.Red,
}

func newPipelineLogsCommand(service pipelineLogsService) *cobra.Command {
	var repository string
	var workflows []string

	command := &cobra.Command{
		Use:   "logs [id]",
		Short: "Stream pipeline logs",
		Long: `Stream logs from a pipeline.

Without an ID, tg uses the latest pipeline. Without --repo, tg uses the origin
remote in the current directory. Use --workflow to select workflows.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := resolveTargetFlag(cmd.Context(), repository, service)
			if err != nil {
				return err
			}
			var pipelineID string
			if len(args) > 0 {
				pipelineID = args[0]
			} else {
				status, statusErr := service.PipelineStatus(cmd.Context(), target)
				if statusErr != nil {
					return statusErr
				}
				pipelineID = status.Pipeline.ID
			}
			jsonOutput, _ := cmd.Flags().GetBool("json")
			markdownOutput, _ := cmd.Flags().GetBool("markdown")
			if jsonOutput && markdownOutput {
				return errConflictingOutputFormats
			}
			out := cmd.OutOrStdout()
			errOut := cmd.ErrOrStderr()
			var stdoutColor, stderrColor bool
			if !jsonOutput && !markdownOutput {
				stdoutColor = detectJSONTerminalCaps(out).colorEnabled
				stderrColor = detectJSONTerminalCaps(errOut).colorEnabled
			}
			return service.PipelineLogs(cmd.Context(), target, pipelineID, workflows, func(event app.PipelineLogEvent) error {
				if jsonOutput {
					return json.NewEncoder(out).Encode(event)
				}
				if markdownOutput {
					return renderPipelineLogEventMarkdown(out, errOut, event)
				}
				return renderPipelineLogEventStreams(out, errOut, event, stdoutColor, stderrColor)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringSliceVarP(&workflows, "workflow", "w", nil, "Workflow to stream (repeatable)")
	return command
}

func renderPipelineLogEventStreams(stdout, stderr io.Writer, event app.PipelineLogEvent, stdoutColor, stderrColor bool) error {
	switch {
	case event.Control != nil:
		if event.Control.Status == "start" {
			return renderStepHeader(stdout, event.Control, stdoutColor)
		}
	case event.Data != nil:
		if event.Data.Stream == "stdout" {
			return writeLogLines(stdout, event.Data, stdoutColor)
		}
		return writeLogLines(stderr, event.Data, stderrColor)
	}
	return nil
}

func renderPipelineLogEventMarkdown(stdout, stderr io.Writer, event app.PipelineLogEvent) error {
	switch {
	case event.Control != nil:
		if event.Control.Status == "start" {
			if _, err := fmt.Fprintf(stdout, "\n### %s: %s\n", markdownCode(event.Control.Workflow), escapeMarkdownInline(event.Control.Content)); err != nil {
				return err
			}
			if event.Control.Command != nil {
				if _, err := fmt.Fprintf(stdout, "\n%s", markdownCodeBlock("sh", *event.Control.Command)); err != nil {
					return err
				}
			}
		}
	case event.Data != nil:
		target := stderr
		if event.Data.Stream == "stdout" {
			target = stdout
		}
		content := strings.TrimRight(ansi.Strip(event.Data.Content), "\n")
		if content == "" {
			return nil
		}
		lines := strings.Split(content, "\n")
		var prefixed strings.Builder
		for _, line := range lines {
			fmt.Fprintf(&prefixed, "[%s] %s\n", event.Data.Workflow, line)
		}
		_, err := io.WriteString(target, markdownCodeBlock("", prefixed.String()))
		return err
	}
	return nil
}

func renderStepHeader(w io.Writer, control *app.PipelineLogControl, terminal bool) error {
	sep := "──"
	tag := control.Workflow
	if terminal {
		sep = lipgloss.NewStyle().Faint(true).Render(sep)
		tag = lipgloss.NewStyle().Foreground(workflowColor(control.Workflow)).Render(tag)
	}
	if _, err := fmt.Fprintf(w, "\n%s %s: %s ", sep, tag, control.Content); err != nil {
		return err
	}
	if control.Command != nil {
		command := "$ " + *control.Command
		if terminal {
			command = lipgloss.NewStyle().Faint(true).Render(command)
		}
		if _, err := fmt.Fprintf(w, "(%s) ", command); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(w, "%s\n", sep)
	return err
}

func writeLogLines(w io.Writer, data *app.PipelineLogData, terminal bool) error {
	content := strings.TrimRight(data.Content, "\n")
	if content == "" {
		return nil
	}
	tag := data.Workflow
	if terminal {
		tag = lipgloss.NewStyle().Foreground(workflowColor(data.Workflow)).Render(tag)
	}
	for line := range strings.SplitSeq(content, "\n") {
		if terminal && data.Stream == "stderr" {
			line = lipgloss.NewStyle().Foreground(lipgloss.Yellow).Render(line)
		}
		if _, err := fmt.Fprintf(w, "[%s] %s\n", tag, line); err != nil {
			return err
		}
	}
	return nil
}

func workflowColor(workflow string) color.Color {
	var hash int
	for _, r := range workflow {
		hash += int(r)
	}
	return workflowColors[hash%len(workflowColors)]
}
