package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	xterm "github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

func NewPipelineCommand(service *app.Service) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "pipeline",
		Short: "Inspect and manage CI pipelines",
	}
	cmd.AddCommand(
		newPipelineListCommand(service),
		newPipelineViewCommand(service),
		newPipelineStatusCommand(service),
		newPipelineCancelCommand(service),
		newPipelineTriggerCommand(service),
		newPipelineApproveCommand(service),
		newPipelineRetryCommand(service),
		NewPipelineLogsCommand(service),
		newPipelineSpindleCommand(service),
	)
	return cmd
}

func newPipelineApproveCommand(service *app.Service) *cobra.Command {
	var repository string
	command := &cobra.Command{
		Use:   "approve <id>",
		Short: "Approve blocked pipeline workflows",
		Long:  "Allow workflows waiting for approval to run. Review the pipeline's source before approving it. Without --repo, tg uses the origin remote.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightDynamicTemplate(cmd, &backend.PipelineApproveResult{}); err != nil {
				return err
			}
			target, err := termui.ResolveTargetFlag(cmd.Context(), repository, service)
			if err != nil {
				return err
			}
			result, err := service.ApprovePipeline(cmd.Context(), target, args[0])
			if err != nil {
				return err
			}
			return termui.OutputStatus(cmd, result, func(result *backend.PipelineApproveResult) {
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
			if err := termui.PreflightDynamicTemplate(cmd, &backend.PipelineRetryResult{}); err != nil {
				return err
			}
			target, err := termui.ResolveTargetFlag(cmd.Context(), repository, service)
			if err != nil {
				return err
			}
			result, err := service.RetryPipeline(cmd.Context(), target, args[0], workflows, backend.PipelineRetryOptions{Failed: failedOnly})
			if err != nil {
				return err
			}
			return termui.OutputStatus(cmd, result, func(result *backend.PipelineRetryResult) {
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

func renderPipelineRetry(writer io.Writer, result *backend.PipelineRetryResult) {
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
			if err := termui.PreflightDynamicTemplate(cmd, &backend.PipelineCancelResult{}); err != nil {
				return err
			}
			target, err := termui.ResolveTargetFlag(cmd.Context(), repository, service)
			if err != nil {
				return err
			}
			result, err := service.CancelPipeline(cmd.Context(), target, args[0], workflows)
			if err != nil {
				return err
			}
			return termui.OutputStatus(cmd, result, func(result *backend.PipelineCancelResult) {
				renderPipelineCancellation(cmd.OutOrStdout(), result, len(workflows) > 0)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringSliceVarP(&workflows, "workflow", "w", nil, "Workflow to cancel (repeatable)")
	return command
}

func renderPipelineCancellation(writer io.Writer, result *backend.PipelineCancelResult, selectedWorkflows bool) {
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

type pipelineListService interface {
	TargetFromCWD(context.Context) (backend.Target, error)
	ListPipelines(context.Context, backend.Target, ...backend.PipelineListOptions) ([]backend.Pipeline, error)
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
			target, err := termui.ResolveTarget(cmd.Context(), args, service)
			if err != nil {
				return err
			}
			pipelines, err := service.ListPipelines(cmd.Context(), target, backend.PipelineListOptions{
				Commits:     commits,
				Revisions:   revisions,
				UseLocalGit: len(args) == 0,
				Triggers:    triggers,
				Limit:       limit,
			})
			if err != nil {
				return err
			}
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String()})
			return termui.OutputPaged(cmd, pipelines, func(pipelines []backend.Pipeline) {
				RenderPipelineList(cmd.OutOrStdout(), pipelines)
			})
		},
	}
	command.Flags().StringArrayVar(&commits, "commit", nil, "Filter by full commit SHA (repeat for multiple commits)")
	command.Flags().StringArrayVarP(&revisions, "revision", "r", nil, "Filter by revision: hash, branch, tag, HEAD, or jj bookmark/revset (repeat for multiple)")
	command.Flags().StringArrayVar(&triggers, "trigger", nil, "Filter by trigger kind: push, pr, manual, schedule, or NSID (repeat for multiple)")
	command.Flags().IntVar(&limit, "limit", 0, "Maximum number of pipelines to return")
	return command
}

func RenderPipelineList(writer io.Writer, pipelines []backend.Pipeline) {
	renderPipelineTable(writer, pipelines, false)
}

// A PR usually has one shared trigger. Keep it above the table so each
// pipeline can show which workflows to request with pipeline logs -w.
func sharedPullTrigger(pipelines []backend.Pipeline) string {
	trigger := termui.PipelineTrigger(pipelines[0].Trigger)
	for _, run := range pipelines[1:] {
		if termui.PipelineTrigger(run.Trigger) != trigger {
			return ""
		}
	}
	return trigger
}

func failedWorkflows(workflows []backend.PipelineWorkflow) string {
	var failed []string
	for _, job := range workflows {
		if job.Status == "failed" || job.Status == "timeout" {
			failed = append(failed, job.Name)
		}
	}
	return strings.Join(failed, ", ")
}

func renderPipelineTable(out io.Writer, pipelines []backend.Pipeline, checks bool) {
	if len(pipelines) == 0 {
		_, _ = fmt.Fprintln(out, "No pipelines found.")
		return
	}
	theme := termui.ThemeFor(out)
	if !theme.Caps.RichLayout() {
		renderPlainPipelines(out, theme, pipelines)
		return
	}
	width := theme.Caps.Width
	if width <= 0 {
		width = termui.DefaultTerminalWidth
	}
	details := []string{"TRIGGER"}
	if checks {
		details[0] = "FAILED"
		switch shared := sharedPullTrigger(pipelines); shared {
		case "":
			details = append(details, "TRIGGER")
		case "unknown":
		default:
			_, _ = fmt.Fprintln(out, ansi.Wrap(termui.SanitizeTerminalText(shared), width, ""))
		}
	}
	rows := make([][]string, 0, len(pipelines))
	for _, run := range pipelines {
		detail := termui.PipelineTrigger(run.Trigger)
		if checks {
			detail = failedWorkflows(run.Workflows)
		}
		row := []string{
			run.ID,
			termui.ShortCommit(run.Commit),
			termui.PipelineStatusSummaryWithTheme(theme, run.Workflows),
			detail,
		}
		if len(details) > 1 {
			row = append(row, termui.PipelineTrigger(run.Trigger))
		}
		row = append(row, termui.ShortDate(run.CreatedAt))
		rows = append(rows, row)
	}
	renderPipelineRows(out, theme, details, rows, func(row int) string {
		state := backend.PipelineAggregateState(pipelines[row].Workflows)
		// Keep the leading failure count for a finished run. While active,
		// a failure alone would make the pipeline look finished.
		if state == "failed" {
			return ""
		}
		return state
	})
}

// Pipeline lists, checks and commit lookups share the same leading columns.
// Only the detail columns between the status and date vary by command.
func renderPipelineRows(out io.Writer, theme termui.UITheme, details []string, rows [][]string, stateFor func(int) string) {
	header := []string{"ID", "COMMIT", "STATUS"}
	header = append(header, details...)
	header = append(header, "CREATED")
	width := theme.Caps.Width
	// A split pane still needs the complete ID for the next command.
	switch {
	case width > 0 && width < 56:
		header = header[:3]
	case width > 0 && width < 72:
		header = header[:4]
	}
	termui.RenderRuledTable(out, header, rows, theme, termui.RuledTableOptions{
		PreStyled: []bool{false, false, true}, FlexColumns: []int{4, 3, 2},
		CompactCell: func(row, column int) string {
			if column != 2 {
				return ""
			}
			return theme.WorkflowStatus(stateFor(row))
		},
	})
}

func renderPlainPipelines(out io.Writer, theme termui.UITheme, pipelines []backend.Pipeline) {
	rows := make([][]string, 0, len(pipelines))
	for _, run := range pipelines {
		rows = append(rows, []string{
			run.ID,
			termui.ShortCommit(run.Commit),
			termui.PipelineTrigger(run.Trigger),
			termui.PipelineStatusSummaryWithTheme(theme, run.Workflows),
			termui.ShortDate(run.CreatedAt),
		})
	}
	termui.RenderPlainTable(out, []string{"ID", "COMMIT", "TRIGGER", "STATUS", "CREATED"}, rows)
}

func pipelineStatusSummary(writer io.Writer, workflows []backend.PipelineWorkflow) string {
	return termui.PipelineStatusSummaryWithTheme(termui.ThemeFor(writer), workflows)
}

type pipelineLogsService interface {
	TargetFromCWD(context.Context) (backend.Target, error)
	PipelineStatus(context.Context, backend.Target, ...backend.PipelineStatusOptions) (*backend.PipelineStatusResult, error)
	PipelineLogs(context.Context, backend.Target, string, []string, func(backend.PipelineLogEvent) error, ...backend.PipelineLogsOptions) (backend.PipelineLogsResult, error)
}

func NewPipelineLogsCommand(service pipelineLogsService) *cobra.Command {
	var repository string
	var workflows []string
	var exitStatus bool

	command := &cobra.Command{
		Use:   "logs [id]",
		Short: "Stream pipeline logs",
		Long: `Stream logs from a pipeline.

Without an ID, tg uses the latest pipeline. Without --repo, tg uses the origin
remote in the current directory. Use --workflow to select workflows. With
--exit-status, tg checks the final workflow states after streaming completes
and exits with status 1 if any selected workflow did not succeed.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPipelineLogs(cmd, args, service, repository, workflows, exitStatus)
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringSliceVarP(&workflows, "workflow", "w", nil, "Workflow to stream (repeatable)")
	command.Flags().BoolVar(&exitStatus, "exit-status", false, "Exit with status 1 if any selected workflow did not succeed")
	return command
}

func runPipelineLogs(cmd *cobra.Command, args []string, service pipelineLogsService, repository string, workflows []string, exitStatus bool) error {
	target, err := termui.ResolveTargetFlag(cmd.Context(), repository, service)
	if err != nil {
		return err
	}
	pipelineID, err := resolvePipelineLogsID(cmd.Context(), args, target, service)
	if err != nil {
		return err
	}
	mode, err := termui.ResolveOutputMode(cmd)
	if err != nil {
		return err
	}
	handler := newPipelineLogEventHandler(cmd, cmd.OutOrStdout(), cmd.ErrOrStderr(), mode)
	result, err := service.PipelineLogs(cmd.Context(), target, pipelineID, workflows, handler, backend.PipelineLogsOptions{CheckStatus: exitStatus})
	if err != nil {
		return err
	}
	if exitStatus && !result.Succeeded {
		return ErrPipelineFailed
	}
	return nil
}

func resolvePipelineLogsID(ctx context.Context, args []string, target backend.Target, service pipelineLogsService) (string, error) {
	if len(args) > 0 {
		return args[0], nil
	}
	status, err := service.PipelineStatus(ctx, target)
	if err != nil {
		return "", err
	}
	return status.Pipeline.ID, nil
}

func newPipelineLogEventHandler(cmd *cobra.Command, out, errOut io.Writer, mode termui.ResolvedOutputMode) func(backend.PipelineLogEvent) error {
	var stdoutCaps, stderrCaps termui.TerminalCaps
	if mode.Kind == termui.OutputHuman {
		stdoutCaps = termui.DetectJSONTerminalCaps(out)
		stderrCaps = termui.DetectJSONTerminalCaps(errOut)
	}
	return func(event backend.PipelineLogEvent) error {
		switch mode.Kind {
		case termui.OutputJSON:
			return json.NewEncoder(out).Encode(event)
		case termui.OutputMarkdown:
			return RenderPipelineLogEventMarkdown(out, errOut, event)
		case termui.OutputTemplate:
			if mode.Inline {
				return termui.RenderDynamicInlineTemplate(cmd, mode, event, termui.TemplateMeta{})
			}
			return renderPipelineLogEventStreams(out, errOut, event, stdoutCaps, stderrCaps)
		case termui.OutputHuman:
			return renderPipelineLogEventStreams(out, errOut, event, stdoutCaps, stderrCaps)
		}
		return nil
	}
}

func renderPipelineLogEventStreams(stdout, stderr io.Writer, event backend.PipelineLogEvent, stdoutCaps, stderrCaps termui.TerminalCaps) error {
	switch {
	case event.Control != nil:
		if event.Control.Status == "start" {
			return renderStepHeader(stdout, event.Control, stdoutCaps)
		}
	case event.Data != nil:
		if event.Data.Stream == "stdout" {
			return writeLogLines(stdout, event.Data, stdoutCaps)
		}
		return writeLogLines(stderr, event.Data, stderrCaps)
	}
	return nil
}

func RenderPipelineLogEventMarkdown(stdout, stderr io.Writer, event backend.PipelineLogEvent) error {
	switch {
	case event.Control != nil:
		if event.Control.Status == "start" {
			if _, err := fmt.Fprintf(stdout, "\n### %s: %s\n", termui.MarkdownCode(event.Control.Workflow), termui.EscapeMarkdownInline(event.Control.Content)); err != nil {
				return err
			}
			if event.Control.Command != nil {
				if _, err := fmt.Fprintf(stdout, "\n%s", termui.MarkdownCodeBlock("sh", *event.Control.Command)); err != nil {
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
		_, err := io.WriteString(target, termui.MarkdownCodeBlock("", prefixed.String()))
		return err
	}
	return nil
}

func renderStepHeader(w io.Writer, control *backend.PipelineLogControl, caps termui.TerminalCaps) error {
	sep := "──"
	tag := control.Workflow
	if caps.ColorEnabled {
		theme := termui.NewTheme(caps)
		sep = lipgloss.NewStyle().Faint(true).Render(sep)
		tag = lipgloss.NewStyle().Foreground(theme.WorkflowColor(control.Workflow)).Render(tag)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "\n%s %s: %s ", sep, tag, control.Content)
	if control.Command != nil {
		command := "$ " + *control.Command
		if caps.ColorEnabled {
			command = lipgloss.NewStyle().Faint(true).Render(command)
		}
		fmt.Fprintf(&out, "(%s) ", command)
	}
	fmt.Fprintf(&out, "%s\n", sep)
	return termui.WriteStyledWithCaps(w, caps, out.String())
}

func writeLogLines(w io.Writer, data *backend.PipelineLogData, caps termui.TerminalCaps) error {
	content := strings.TrimRight(data.Content, "\n")
	if content == "" {
		return nil
	}
	var theme termui.UITheme
	tag := data.Workflow
	if caps.ColorEnabled {
		theme = termui.NewTheme(caps)
		tag = lipgloss.NewStyle().Foreground(theme.WorkflowColor(data.Workflow)).Render(tag)
	}
	var out strings.Builder
	for line := range strings.SplitSeq(content, "\n") {
		if caps.ColorEnabled && data.Stream == "stderr" {
			line = theme.LogStderr.Render(line)
		}
		fmt.Fprintf(&out, "[%s] %s\n", tag, line)
	}
	return termui.WriteStyledWithCaps(w, caps, out.String())
}

func newPipelineSpindleCommand(service *app.Service) *cobra.Command {
	var host string
	var publicOnly bool
	command := &cobra.Command{
		Use:   "spindle [handle/repo]",
		Short: "Inspect a repository's CI spindle and health",
		Long: `Describe a repository's configured CI spindle and probe its health endpoint.

Pass --host with a spindle hostname, URL, or DID to inspect a spindle directly
without resolving a repository. Without arguments or --host, tg uses the origin
remote in the current directory.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if host != "" && len(args) > 0 {
				return errors.New("cannot specify both --host and a repository argument")
			}
			var target *backend.Target
			if host == "" {
				resolved, err := termui.ResolveTarget(cmd.Context(), args, service)
				if err != nil {
					return err
				}
				target = &resolved
			}
			info, err := service.SpindleInfo(cmd.Context(), target, host, backend.SpindleInfoOptions{PublicOnly: publicOnly})
			if err != nil {
				return err
			}
			return termui.OutputPaged(cmd, info, func(result *backend.SpindleInfoResult) {
				renderSpindleInfo(cmd.OutOrStdout(), result)
			})
		},
	}
	command.Flags().StringVar(&host, "host", "", "Spindle hostname, URL, or DID to inspect directly")
	command.Flags().BoolVar(&publicOnly, "public-only", false, "Restrict probes to public HTTPS endpoints (unless approved in TG_SPINDLE_ALLOW_PRIVATE)")
	_ = command.Flags().MarkHidden("public-only")
	return command
}

func renderSpindleInfo(writer io.Writer, info *backend.SpindleInfoResult) {
	healthValue := "unhealthy"
	state := "unhealthy"
	var meta []string
	if info.Healthy {
		state = "healthy"
		healthValue = fmt.Sprintf("ok (HTTP %d, %dms)", info.HealthStatus, info.HealthLatencyMs)
		meta = append(meta, fmt.Sprintf("HTTP %d", info.HealthStatus), fmt.Sprintf("%dms", info.HealthLatencyMs))
	} else if info.HealthError != "" {
		healthValue = "unhealthy (" + info.HealthError + ")"
		meta = append(meta, termui.SanitizeTerminalText(info.HealthError))
	}
	if info.Version != "" {
		meta = append(meta, "v"+strings.TrimPrefix(termui.SanitizeTerminalText(info.Version), "v"))
	}

	plainFields := []termui.DetailField{
		{Label: "Host", Value: info.Host},
	}
	var fields []termui.DetailField
	if info.DID != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "DID", Value: info.DID})
		fields = append(fields, termui.DetailField{Label: "DID", Value: termui.SanitizeTerminalText(info.DID)})
	}
	if info.Version != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Version", Value: info.Version})
	}
	if len(info.Capabilities) > 0 {
		caps := strings.Join(info.Capabilities, ", ")
		plainFields = append(plainFields, termui.DetailField{Label: "Capabilities", Value: caps})
		fields = append(fields, termui.DetailField{Label: "Capabilities", Value: termui.SanitizeTerminalText(caps)})
	}
	if info.ContactEmail != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Contact", Value: info.ContactEmail})
		fields = append(fields, termui.DetailField{Label: "Contact", Value: termui.SanitizeTerminalText(info.ContactEmail)})
	}
	if info.PrivacyPolicy != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Privacy Policy", Value: info.PrivacyPolicy})
		fields = append(fields, termui.DetailField{Label: "Privacy Policy", Value: termui.SanitizeTerminalText(info.PrivacyPolicy)})
	}
	if info.TermsOfService != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Terms of Service", Value: info.TermsOfService})
		fields = append(fields, termui.DetailField{Label: "Terms of Service", Value: termui.SanitizeTerminalText(info.TermsOfService)})
	}
	plainFields = append(plainFields, termui.DetailField{Label: "Health", Value: healthValue})

	termui.RenderDetailDocument(writer, termui.DetailDocument{
		Title:       termui.SanitizeTerminalText(info.Host),
		State:       state,
		Meta:        meta,
		Fields:      fields,
		PlainFields: plainFields,
	})
}

var ErrPipelineFailed = errors.New("pipeline failed")

type pipelineStatusService interface {
	TargetFromCWD(context.Context) (backend.Target, error)
	PipelineStatus(context.Context, backend.Target, ...backend.PipelineStatusOptions) (*backend.PipelineStatusResult, error)
	PipelineStatuses(context.Context, backend.Target, []string) (*backend.PipelineStatusesResult, error)
}

func newPipelineStatusCommand(service pipelineStatusService) *cobra.Command {
	var commits []string
	var branch string
	var exitStatus bool
	command := &cobra.Command{
		Use:   "status [handle/repo]",
		Short: "Show the latest pipeline status on a branch",
		Long: `Show the latest pipeline for the tip commit of a branch, or batch-query
the latest pipeline status for one or more commits with --commit.

Without --branch, tg checks the checked-out Git branch or nearest jj bookmark
on @ or its ancestors above the default branch when the repository is detected
from the current directory, falling back to the repository's default branch
when HEAD is detached, no bookmark is found, or a repository is passed
explicitly. The pipeline is the newest one on the pushed tip commit.
With --exit-status, tg exits with status 1 if the pipeline did not succeed
(or, with --commit, if any requested commit has no succeeding pipeline).`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			branchChanged := cmd.Flags().Changed("branch")
			if err := validatePipelineStatusFlags(branchChanged, branch, commits); err != nil {
				return err
			}
			target, err := termui.ResolveTarget(cmd.Context(), args, service)
			if err != nil {
				return err
			}
			if len(commits) > 0 {
				return runPipelineStatuses(cmd, service, target, commits, exitStatus)
			}
			return runPipelineBranchStatus(cmd, service, target, backend.PipelineStatusOptions{
				Branch:           branch,
				UseCurrentBranch: len(args) == 0 && !branchChanged,
			}, exitStatus)
		},
	}
	command.Flags().StringVarP(&branch, "branch", "b", "", "Branch or bookmark to check (defaults to current branch/bookmark, or repository default branch)")
	command.Flags().StringArrayVar(&commits, "commit", nil, "Check latest pipeline status for a commit SHA (repeat for multiple commits)")
	command.Flags().BoolVar(&exitStatus, "exit-status", false, "Exit with status 1 if the pipeline did not succeed")
	return command
}

func validatePipelineStatusFlags(branchChanged bool, branch string, commits []string) error {
	if branchChanged && len(commits) > 0 {
		return errors.New("cannot combine --branch with --commit")
	}
	if branchChanged && strings.TrimSpace(branch) == "" {
		return errors.New("branch name cannot be empty")
	}
	return nil
}

func runPipelineStatuses(cmd *cobra.Command, service pipelineStatusService, target backend.Target, commits []string, exitStatus bool) error {
	statuses, err := service.PipelineStatuses(cmd.Context(), target, commits)
	if err != nil {
		return err
	}
	if err = termui.OutputPaged(cmd, statuses, func(result *backend.PipelineStatusesResult) {
		renderPipelineStatuses(cmd.OutOrStdout(), result)
	}); err != nil {
		return err
	}
	if exitStatus && !statuses.Succeeded {
		return ErrPipelineFailed
	}
	return nil
}

func runPipelineBranchStatus(cmd *cobra.Command, service pipelineStatusService, target backend.Target, opts backend.PipelineStatusOptions, exitStatus bool) error {
	status, err := service.PipelineStatus(cmd.Context(), target, opts)
	if err != nil {
		return err
	}
	if err = termui.OutputPaged(cmd, status.Pipeline, func(pipeline *backend.Pipeline) {
		renderPipelineDetail(cmd.OutOrStdout(), pipeline)
	}); err != nil {
		return err
	}
	if exitStatus && !status.Succeeded {
		return ErrPipelineFailed
	}
	return nil
}

func renderPipelineStatuses(writer io.Writer, result *backend.PipelineStatusesResult) {
	header := []string{"COMMIT", "PIPELINE", "STATUS", "WORKFLOWS", "CREATED"}
	if result == nil || len(result.Items) == 0 {
		termui.RenderTable(writer, header, nil, "No pipelines found for the requested commits.")
		return
	}
	caps := termui.DetectTerminalCaps(writer)
	theme := termui.NewTheme(caps)
	rows := make([][]string, 0, len(result.Items))
	for _, item := range result.Items {
		pipelineID := ""
		summary := ""
		created := ""
		if item.Pipeline != nil {
			pipelineID = item.Pipeline.ID
			summary = termui.PipelineStatusSummaryWithTheme(theme, item.Pipeline.Workflows)
			created = termui.ShortDate(item.Pipeline.CreatedAt)
		}
		if caps.RichLayout() {
			if summary == "" || summary == "unknown" {
				summary = theme.WorkflowStatus(item.State)
			}
			rows = append(rows, []string{pipelineID, termui.ShortCommit(item.Commit), summary, created})
		} else {
			rows = append(rows, []string{termui.ShortCommit(item.Commit), pipelineID, item.State, summary, created})
		}
	}
	if caps.RichLayout() {
		renderPipelineRows(writer, theme, nil, rows, func(row int) string {
			return result.Items[row].State
		})
		return
	}
	termui.RenderPlainTable(writer, header, rows)
}

func newPipelineTriggerCommand(service *app.Service) *cobra.Command {
	var repository string
	var ref string
	var workflows []string
	var rawInputs []string

	command := &cobra.Command{
		Use:   "trigger <revision>",
		Short: "Trigger pipelines for a Git or jj revision",
		Long: `Trigger pipelines for a commit, branch, or jj bookmark/revset.

A full commit SHA works outside a checkout. tg resolves other revisions
(including HEAD, branches, tags, jj bookmarks, @, @-, and change IDs) in the
current Git or jj checkout. Use --ref to pass an explicit branch or tag ref
(such as main or refs/tags/v1) and -i/--input KEY=VALUE to pass repeatable
workflow inputs exposed as TANGLED_INPUT_<KEY>. Without --repo, tg detects the
remote from the current checkout.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightDynamicTemplate(cmd, &backend.PipelineTriggerResult{}); err != nil {
				return err
			}
			if cmd.Flags().Changed("ref") && strings.TrimSpace(ref) == "" {
				return errors.New("ref cannot be empty")
			}
			inputs, err := backend.ParsePipelineTriggerInputs(rawInputs)
			if err != nil {
				return err
			}
			target, err := termui.ResolveTargetFlag(cmd.Context(), repository, service)
			if err != nil {
				return err
			}
			result, err := service.TriggerPipeline(cmd.Context(), target, args[0], workflows, backend.PipelineTriggerOptions{
				Ref:    ref,
				Inputs: inputs,
			})
			if err != nil {
				return err
			}
			return termui.OutputStatus(cmd, result, func(result *backend.PipelineTriggerResult) {
				renderPipelineTrigger(cmd.OutOrStdout(), result)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVar(&ref, "ref", "", "Ref the commit came from, such as main or refs/tags/v1")
	command.Flags().StringSliceVarP(&workflows, "workflow", "w", nil, "Workflow to trigger (repeatable)")
	command.Flags().StringArrayVarP(&rawInputs, "input", "i", nil, "Workflow input as KEY=VALUE, exposed as TANGLED_INPUT_<KEY> (repeatable)")
	return command
}

func renderPipelineTrigger(writer io.Writer, result *backend.PipelineTriggerResult) {
	if len(result.Pipelines) == 0 {
		_, _ = fmt.Fprintln(writer, "No pipelines were scheduled.")
	}
	for _, pipeline := range result.Pipelines {
		_, _ = fmt.Fprintf(writer, "Triggered pipeline %s.\n", pipeline)
	}
	if result.Message != "" {
		_, _ = fmt.Fprintln(writer, result.Message)
	}
}

type pipelineViewService interface {
	TargetFromCWD(context.Context) (backend.Target, error)
	ViewPipeline(context.Context, backend.Target, string) (*backend.Pipeline, error)
	PipelineWebURL(context.Context, backend.Target, string, string) (string, error)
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
			target, err := termui.ResolveTargetFlag(cmd.Context(), repository, service)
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
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String()})
			return termui.OutputPaged(cmd, pipeline, func(pipeline *backend.Pipeline) {
				renderPipelineDetail(cmd.OutOrStdout(), pipeline)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().BoolVarP(&openWeb, "web", "w", false, "Open the pipeline in your browser")
	command.Flags().StringVar(&workflow, "workflow", "", "Workflow ID or name to open with --web")
	return command
}

func renderPipelineDetail(writer io.Writer, pipeline *backend.Pipeline) {
	trigger := termui.PipelineTrigger(pipeline.Trigger)
	created := termui.LocalTimestamp(pipeline.CreatedAt)
	plainFields := []termui.DetailField{
		{Label: "ID", Value: pipeline.ID},
		{Label: "Commit", Value: pipeline.Commit},
		{Label: "Trigger", Value: trigger},
		{Label: "Created", Value: created},
	}
	fields := []termui.DetailField{
		{Label: "Commit", Value: pipeline.Commit},
		{Label: "Trigger", Value: trigger},
	}
	if pipeline.SourceRepo != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Source Repo", Value: pipeline.SourceRepo})
		fields = append(fields, termui.DetailField{Label: "Source Repo", Value: pipeline.SourceRepo})
	}
	termui.RenderDetailDocument(writer, termui.DetailDocument{
		Title:       "Pipeline " + pipeline.ID,
		Meta:        []string{pipelineStatusSummary(writer, pipeline.Workflows), created},
		Fields:      fields,
		PlainFields: plainFields,
	})

	renderPipelineWorkflows(writer, pipeline.Workflows)
}

func renderPipelineWorkflows(writer io.Writer, workflows []backend.PipelineWorkflow) {
	caps := termui.DetectTerminalCaps(writer)
	if caps.Width <= 0 {
		caps.Width = termui.DefaultTerminalWidth
	}
	header := []string{"WORKFLOW", "STATUS", "STARTED", "FINISHED"}
	if !caps.RichLayout() {
		header = append(header, "ERROR")
	}
	rows := make([][]string, 0, len(workflows))
	for _, workflow := range workflows {
		row := []string{
			workflow.Name,
			termui.WorkflowStatusLabel(workflow.Status),
			termui.LocalTimestamp(workflow.StartedAt),
			termui.LocalTimestamp(workflow.FinishedAt),
		}
		if !caps.RichLayout() {
			row = append(row, workflow.Error)
		} else if workflow.Error != "" {
			message := termui.SanitizeTerminalText(workflow.Name + ": " + workflow.Error)
			_, _ = fmt.Fprintln(writer, "\n"+ansi.Wrap(message, caps.Width, ""))
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 || !caps.RichLayout() {
		_, _ = fmt.Fprintln(writer)
	}
	termui.RenderTable(writer, header, rows, "No workflows found.")
}

func NewSecretCommand(service *app.Service) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "secret",
		Short: "Manage CI pipeline secrets",
		Long: `Manage write-only CI pipeline secrets stored on a repository's spindle.

Secrets are exposed to workflow steps as environment variables named after each
key. Listing, adding, and deleting secrets require owner or collaborator
authentication; secret values can never be read back. Secrets are immutable:
delete and re-add a secret to rotate its value.`,
	}
	cmd.AddCommand(
		newSecretListCommand(service),
		newSecretAddCommand(service),
		newSecretDeleteCommand(service),
	)
	return cmd
}

var readPasswordInput = readHiddenPassword

func readHiddenPassword(input io.Reader) ([]byte, error) {
	file, ok := input.(*os.File)
	if !ok {
		return nil, errors.New("hidden prompt requires a terminal")
	}
	fd := file.Fd()
	oldState, stateErr := xterm.GetState(fd)
	if stateErr == nil {
		defer func() { _ = xterm.Restore(fd, oldState) }()
	}
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
	defer signal.Stop(sigCh)

	type passwordResult struct {
		raw []byte
		err error
	}
	resCh := make(chan passwordResult, 1)
	go func() {
		raw, err := xterm.ReadPassword(fd)
		resCh <- passwordResult{raw: raw, err: err}
	}()

	select {
	case <-sigCh:
		if stateErr == nil {
			_ = xterm.Restore(fd, oldState)
		}
		return nil, errors.New("interrupted")
	case res := <-resCh:
		return res.raw, res.err
	}
}

type secretAddService interface {
	termui.CwdTargetResolver
	AddSecret(context.Context, backend.Target, string, string) (*backend.SecretAddResult, error)
}

func newSecretAddCommand(service secretAddService) *cobra.Command {
	var repository string
	var valueFlag string
	command := &cobra.Command{
		Use:   "add <key>",
		Short: "Add a CI secret",
		Long: `Add a write-only CI secret to a repository's spindle.

The value comes from --value or standard input. On a terminal, tg prompts for
the value without echoing it. When piping stdin, a single trailing newline
(\n or \r\n) is stripped so "echo token | tg secret add DEPLOY_TOKEN" stores
"token" without a trailing newline.

Secrets are immutable: delete and add the secret again to rotate its value.
Without --repo, tg uses the origin remote in the current directory.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightDynamicTemplate(cmd, &backend.SecretAddResult{}); err != nil {
				return err
			}
			key := args[0]
			if err := backend.ValidateSecretKey(key); err != nil {
				return err
			}
			target, err := termui.ResolveTargetFlag(cmd.Context(), repository, service)
			if err != nil {
				return err
			}
			value, err := readSecretValue(cmd, key, valueFlag)
			if err != nil {
				return err
			}
			result, err := service.AddSecret(cmd.Context(), target, key, value)
			if err != nil {
				return err
			}
			return termui.OutputStatus(cmd, result, func(result *backend.SecretAddResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Added secret %s.\n", result.Key)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repo DID")
	command.Flags().StringVar(&valueFlag, "value", "", "Secret value (other local processes may see command arguments; prefer stdin or the hidden prompt)")
	return command
}

func readSecretValue(cmd *cobra.Command, key, valueFlag string) (string, error) {
	if cmd.Flags().Changed("value") {
		if err := backend.ValidateSecretValue(valueFlag); err != nil {
			return "", err
		}
		return valueFlag, nil
	}
	input := cmd.InOrStdin()
	if termui.IsTerminalInput(input) {
		return readPromptSecretValue(input, cmd.ErrOrStderr(), key)
	}
	return readPipedSecretValue(input)
}

func readPromptSecretValue(input io.Reader, errOut io.Writer, key string) (string, error) {
	_, _ = fmt.Fprintf(errOut, "Secret value for %s: ", termui.SanitizeTerminalText(key))
	raw, err := readPasswordInput(input)
	_, _ = fmt.Fprintln(errOut)
	defer clear(raw)
	if err != nil {
		return "", fmt.Errorf("read secret value: %w", err)
	}
	raw = bytes.TrimSuffix(raw, []byte("\r"))
	return validateSecretBytes(raw)
}

func readPipedSecretValue(input io.Reader) (string, error) {
	// Read up to MaxSecretValueBytes + 3 so a max-length value followed by \r\n
	// fits completely while any oversized payload is detected without unbounded reads.
	raw, err := io.ReadAll(io.LimitReader(input, backend.MaxSecretValueBytes+3))
	defer clear(raw)
	if err != nil {
		return "", fmt.Errorf("read secret value from stdin: %w", err)
	}
	if trimmed, ok := bytes.CutSuffix(raw, []byte("\r\n")); ok {
		raw = trimmed
	} else {
		raw = bytes.TrimSuffix(raw, []byte("\n"))
	}
	return validateSecretBytes(raw)
}

func validateSecretBytes(raw []byte) (string, error) {
	if len(raw) == 0 {
		return "", errors.New("secret value cannot be empty")
	}
	if len(raw) > backend.MaxSecretValueBytes {
		return "", fmt.Errorf("secret value exceeds maximum length of %d bytes", backend.MaxSecretValueBytes)
	}
	if !utf8.Valid(raw) {
		return "", errors.New("secret value must be valid UTF-8")
	}
	value := string(raw)
	if err := backend.ValidateSecretValue(value); err != nil {
		return "", err
	}
	return value, nil
}

type secretDeleteService interface {
	termui.CwdTargetResolver
	DeleteSecret(context.Context, backend.Target, string) (*backend.SecretDeleteResult, error)
}

func newSecretDeleteCommand(service secretDeleteService) *cobra.Command {
	var repository string
	command := &cobra.Command{
		Use:     "delete <key>",
		Aliases: []string{"rm"},
		Short:   "Delete a CI secret",
		Long: `Delete a CI secret from a repository's spindle.

Without --repo, tg uses the origin remote in the current directory.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightDynamicTemplate(cmd, &backend.SecretDeleteResult{}); err != nil {
				return err
			}
			target, err := termui.ResolveTargetFlag(cmd.Context(), repository, service)
			if err != nil {
				return err
			}
			result, err := service.DeleteSecret(cmd.Context(), target, args[0])
			if err != nil {
				return err
			}
			return termui.OutputStatus(cmd, result, func(result *backend.SecretDeleteResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted secret %s.\n", result.Key)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repo DID")
	return command
}

type secretListService interface {
	termui.CwdTargetResolver
	ListSecrets(context.Context, backend.Target) (*backend.SecretListResult, error)
}

func newSecretListCommand(service secretListService) *cobra.Command {
	var repository string
	command := &cobra.Command{
		Use:     "list [handle/repo | repo-did]",
		Aliases: []string{"ls"},
		Short:   "List CI secret keys",
		Long: `List CI secret keys and metadata for a repository. Secret values are never returned.

Requires authentication as the repository owner or a collaborator. Without a
repository argument or --repo, tg uses the origin remote in the current directory.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if repository != "" && len(args) > 0 {
				return errors.New("cannot specify both --repo and a repository argument")
			}
			var target backend.Target
			var err error
			if len(args) == 1 {
				target, err = backend.ParseTarget(args[0])
			} else {
				target, err = termui.ResolveTargetFlag(cmd.Context(), repository, service)
			}
			if err != nil {
				return err
			}
			result, err := service.ListSecrets(cmd.Context(), target)
			if err != nil {
				return err
			}
			return termui.Output(cmd, result, func(result *backend.SecretListResult) {
				renderSecretList(cmd.OutOrStdout(), result.Items)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repo DID")
	return command
}

func renderSecretList(writer io.Writer, items []backend.SecretItem) {
	header := []string{"KEY", "ADDED BY", "CREATED"}
	if len(items) == 0 {
		termui.RenderTable(writer, header, nil, "No secrets found.")
		return
	}
	caps := termui.DetectTerminalCaps(writer)
	if !caps.Interactive {
		rows := make([][]string, 0, len(items))
		for _, item := range items {
			rows = append(rows, []string{
				item.Key,
				termui.SecretCreator(item.CreatedBy),
				termui.ShortDate(item.CreatedAt),
			})
		}
		termui.RenderPlainTable(writer, header, rows)
		return
	}

	theme := termui.NewTheme(caps)
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		rows = append(rows, []string{
			termui.SanitizeTerminalText(item.Key),
			termui.SanitizeTerminalText(termui.AuthorDisplay(item.CreatedBy)),
			termui.ShortDate(item.CreatedAt),
		})
	}
	out := termui.FormatRuledTable(header, rows, theme, termui.RuledTableOptions{})
	out += theme.RenderSummaryFooter(pluralCount(len(items), "secret", "secrets"))
	_ = termui.WriteStyledWithCaps(writer, caps, out)
}
