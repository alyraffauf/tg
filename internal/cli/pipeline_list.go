package cli

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type pipelineListService interface {
	TargetFromCWD(context.Context) (app.Target, error)
	ListPipelines(context.Context, app.Target, ...app.PipelineListOptions) ([]app.Pipeline, error)
}

func newPipelineListCommand(service pipelineListService) *cobra.Command {
	var commits []string
	var revisions []string
	var triggers []string
	var limit int
	command := &cobra.Command{
		Use:   "list [handle/repo]",
		Short: "List pipelines",
		Long: `List pipelines for a repository.

Use --revision (-r) to filter by a commit SHA, branch, tag, Git revision
(such as HEAD or HEAD~1), or jj bookmark/revset (such as @ or @-). Inside a
Git or jj checkout without an explicit repository, revisions resolve locally
with fallback to remote refs. With an explicit repository, full commit SHAs and
remote branch or tag refs are resolved directly (pass refs/heads/<name> or
refs/tags/<name> if ambiguous).

Without a repository, tg detects the remote from the current Git or jj checkout.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("limit") && limit <= 0 {
				return errors.New("pipeline limit must be positive")
			}
			target, err := resolveTarget(cmd.Context(), args, service)
			if err != nil {
				return err
			}
			pipelines, err := service.ListPipelines(cmd.Context(), target, app.PipelineListOptions{
				Commits:     commits,
				Revisions:   revisions,
				UseLocalGit: len(args) == 0,
				Triggers:    triggers,
				Limit:       limit,
			})
			if err != nil {
				return err
			}
			setTemplateMeta(cmd, templateMeta{repo: target.String()})
			return outputPaged(cmd, pipelines, func(pipelines []app.Pipeline) {
				renderPipelineList(cmd.OutOrStdout(), pipelines)
			})
		},
	}
	command.Flags().StringArrayVar(&commits, "commit", nil, "Filter by full commit SHA (repeat for multiple commits)")
	command.Flags().StringArrayVarP(&revisions, "revision", "r", nil, "Filter by revision: hash, branch, tag, HEAD, or jj bookmark/revset (repeat for multiple)")
	command.Flags().StringArrayVar(&triggers, "trigger", nil, "Filter by trigger kind: push, pr, manual, schedule, or NSID (repeat for multiple)")
	command.Flags().IntVar(&limit, "limit", 0, "Maximum number of pipelines to return")
	return command
}

func renderPipelineList(writer io.Writer, pipelines []app.Pipeline) {
	if len(pipelines) == 0 {
		renderTable(writer, []string{"ID", "COMMIT", "TRIGGER", "STATUS", "CREATED"}, nil, "No pipelines found.")
		return
	}
	caps := detectTerminalCaps(writer)
	theme := newTheme(caps)
	rows := make([][]string, 0, len(pipelines))
	for _, pipeline := range pipelines {
		rows = append(rows, []string{
			pipeline.ID,
			shortCommit(pipeline.Commit),
			pipelineTrigger(pipeline.Trigger),
			pipelineStatusSummaryWithTheme(theme, pipeline.Workflows),
			shortDate(pipeline.CreatedAt),
		})
	}
	header := []string{"ID", "COMMIT", "TRIGGER", "STATUS", "CREATED"}
	if caps.richLayout() {
		renderRuledTable(writer, header, rows, theme, ruledTableOptions{
			preStyled: []bool{false, false, false, true},
		})
		return
	}
	renderPlainTable(writer, header, rows)
}

func shortCommit(commit string) string {
	if len(commit) <= 7 {
		return commit
	}
	return commit[:7]
}

//nolint:forbidigo // app.Pipeline.Trigger is an untyped JSON trigger payload
func pipelineTrigger(trigger map[string]any) string {
	triggerType, _ := trigger["$type"].(string)
	ref, _ := trigger["ref"].(string)
	switch triggerType {
	case "org.tangled.event.push":
		if ref == "" {
			return "push"
		}
		return "push " + ref
	case "org.tangled.event.pullRequest":
		sourceBranch, _ := trigger["sourceBranch"].(string)
		targetBranch, _ := trigger["targetBranch"].(string)
		if sourceBranch != "" && targetBranch != "" {
			return "pull request " + sourceBranch + " → " + targetBranch
		}
		return "pull request"
	case "org.tangled.ci.trigger.manual":
		if ref == "" {
			return "manual"
		}
		return "manual " + ref
	case "org.tangled.ci.trigger.schedule":
		if ref == "" {
			return "schedule"
		}
		return "schedule " + ref
	default:
		return "unknown"
	}
}

func pipelineStatusSummary(writer io.Writer, workflows []app.PipelineWorkflow) string {
	return pipelineStatusSummaryWithTheme(themeFor(writer), workflows)
}

func pipelineStatusSummaryWithTheme(theme uiTheme, workflows []app.PipelineWorkflow) string {
	counts := make(map[string]int)
	for _, workflow := range workflows {
		counts[workflow.Status]++
	}
	statuses := []struct {
		name   string
		symbol string
		label  string
	}{
		{"failed", "✗", "failed"},
		{"timeout", "✗", "timed out"},
		{"running", "●", "running"},
		{"pending", "○", "pending"},
		{"blocked", "○", "awaiting approval"},
		{"cancelled", "⊘", "cancelled"},
		{"success", "✓", "passed"},
	}

	parts := make([]string, 0, len(statuses))
	for _, status := range statuses {
		if count := counts[status.name]; count > 0 {
			part := status.symbol + " " + strconv.Itoa(count) + " " + status.label
			if style, ok := theme.workflowStatusStyle(status.name); ok {
				part = style.Render(part)
			}
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		return "unknown"
	}
	sep := " · "
	if theme.caps.colorEnabled {
		sep = theme.subtle.Render(sep)
	}
	return strings.Join(parts, sep)
}
