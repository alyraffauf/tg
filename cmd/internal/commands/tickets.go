// Package commands implements the Cobra subcommands for Tangled.
package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

type issueAssignService interface {
	termui.CwdTargetResolver
	AssignIssue(context.Context, app.AssignTicketInput) (*backend.AssignResult, error)
}

type pullAssignService interface {
	termui.CwdTargetResolver
	AssignPull(context.Context, app.AssignTicketInput) (*backend.AssignResult, error)
}

func newIssueAssignCommand(service issueAssignService) *cobra.Command {
	return newTicketAssignCommand(
		"issue",
		"Issue",
		backend.TicketKindIssue,
		service,
		func(ctx context.Context, input app.AssignTicketInput) (*backend.AssignResult, error) {
			return service.AssignIssue(ctx, input)
		},
	)
}

func newPRAssignCommand(service pullAssignService) *cobra.Command {
	return newTicketAssignCommand(
		"pull request",
		"Pull request",
		backend.TicketKindPull,
		service,
		func(ctx context.Context, input app.AssignTicketInput) (*backend.AssignResult, error) {
			return service.AssignPull(ctx, input)
		},
	)
}

func newTicketAssignCommand(
	kindLower string,
	kindTitle string,
	kind backend.TicketKind,
	resolver termui.CwdTargetResolver,
	assign func(context.Context, app.AssignTicketInput) (*backend.AssignResult, error),
) *cobra.Command {
	var repository, expectedCID string
	var remove []string
	var clearAssignees bool

	searcher, _ := resolver.(termui.HandleSearcher)

	command := &cobra.Command{
		Use:   "assign <record-key|url|at-uri> [user]...",
		Short: "Assign or unassign accounts on a " + kindLower,
		Long: fmt.Sprintf(`Assign or unassign accounts on a %s.

Accepts a record key, Tangled web URL, or at:// URI. Each user argument can be
a handle, a DID, or "me" for the active account. Use --remove (-r) to unassign
accounts, or --clear to unassign everyone before assigning any listed accounts.
Only the repository owner and collaborators can change assignees.`, kindLower),
		Args: cobra.MinimumNArgs(1),
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			if len(args) == 0 {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			return termui.CompleteAssignees(cmd, searcher, toComplete)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightWriteTemplate(cmd, termui.SlotChanged); err != nil {
				return err
			}
			add := args[1:]
			if !clearAssignees && len(add) == 0 && len(remove) == 0 {
				return errors.New("provide at least one account to assign, --remove, or --clear")
			}
			if clearAssignees && len(remove) > 0 {
				return errors.New("cannot combine --clear with --remove")
			}
			ctx := cmd.Context()
			target, rkey, err := termui.ResolveTicketFlag(ctx, repository, args[0], kind, resolver)
			if err != nil {
				return err
			}
			result, err := assign(ctx, app.AssignTicketInput{
				Target:      target,
				Rkey:        rkey,
				ExpectedCID: expectedCID,
				Assignees: app.AssigneeEditInput{
					Add:    add,
					Remove: remove,
					Clear:  clearAssignees,
				},
			})
			if err != nil {
				return err
			}
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{
				Repo:        target.String(),
				IsPull:      kind == backend.TicketKindPull,
				WriteKind:   kindLower,
				WriteAction: "edited",
			})
			return termui.OutputStatus(cmd, result, func(result *backend.AssignResult) {
				if len(result.Assignees) == 0 {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s %s assignees: none\n", kindTitle, result.Rkey)
					return
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s %s assignees: %s\n", kindTitle, result.Rkey, termui.AssigneeNames(result.Assignees))
			})
		},
	}
	command.Flags().StringArrayVarP(&remove, "remove", "r", nil, "Unassign account by handle, DID, or me (repeatable)")
	command.Flags().BoolVar(&clearAssignees, "clear", false, "Unassign everyone before assigning any listed accounts")
	command.MarkFlagsMutuallyExclusive("clear", "remove")
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject changes unless this record CID is current")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	_ = command.RegisterFlagCompletionFunc("remove", termui.CompleteAssigneeFlagWith(searcher))
	return command
}

func NewIssueCommand(service *app.Service) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "issue",
		Short: "Work with issues",
	}
	cmd.AddCommand(
		NewIssueListCommand(service),
		newIssueViewCommand(service),
		NewIssueCreateCommand(service),
		NewIssueCommentCommand(service),
		newIssueAssignCommand(service),
		newIssueCloseCommand(service),
		newIssueCompleteCommand(service),
		newIssueReopenCommand(service),
		NewIssueEditCommand(service),
		NewIssueLabelCommand(service),
		NewIssueDeleteCommand(service),
	)
	return cmd
}

type issueCommentService interface {
	CommentIssue(context.Context, backend.Target, string, string, ...app.CommentOptions) (*backend.CreatedRecordResult, error)
	TargetFromCWD(context.Context) (backend.Target, error)
}

func NewIssueCommentCommand(service issueCommentService) *cobra.Command {
	var bodyText, bodyFile, repository, replyTo string
	var attachments []string

	command := &cobra.Command{
		Use:   "comment <record-key|url|at-uri>",
		Short: "Add a comment to an issue",
		Long: `Add a comment to an issue identified by record key, Tangled web URL, or at:// URI.
Without --body, --body-file, or --attach, tg opens your configured editor
(editor config, TG_EDITOR, VISUAL, or EDITOR). Set --non-interactive or
TG_INTERACTIVE=never to disable opening an editor.

Attach local images (maximum 1,000,000 bytes each) or MP4 videos (maximum
5,000,000 bytes each) with repeatable --attach/-a flags. Attached files may be
referenced with ![alt](file) in the Markdown body; unreferenced attachments are
appended to the end of the body. Local Markdown images are also uploaded
automatically.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runIssueComment(cmd, service, args[0], bodyText, bodyFile, repository, replyTo, attachments)
		},
	}
	command.Flags().StringVarP(&bodyText, "body", "b", "", "Comment body")
	command.Flags().StringVarP(&bodyFile, "body-file", "F", "", "Read comment body from file")
	command.MarkFlagsMutuallyExclusive("body", "body-file")
	command.Flags().StringArrayVarP(&attachments, "attach", "a", nil, "Attach an image or MP4 video file (repeatable)")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVar(&replyTo, "reply-to", "", "Reply to a parent comment by record key or at:// URI")
	return command
}

func runIssueComment(cmd *cobra.Command, service issueCommentService, rkey, bodyText, bodyFile, repository, replyTo string, attachments []string) error {
	if err := termui.PreflightWriteTemplate(cmd, termui.SlotCreated); err != nil {
		return err
	}
	ctx := cmd.Context()
	body, openEditor, err := resolveCommentInput(cmd, bodyText, bodyFile, attachments)
	if err != nil {
		return err
	}
	target, resolvedRkey, err := termui.ResolveTicketFlag(ctx, repository, rkey, backend.TicketKindIssue, service)
	if err != nil {
		return err
	}
	draft, canceled, err := loadCommentDraft(cmd, openEditor, body)
	if canceled || err != nil {
		return err
	}
	result, err := service.CommentIssue(ctx, target, resolvedRkey, draft.Body, app.CommentOptions{
		ReplyTo:     replyTo,
		ImageDir:    termui.BodyImageDir(bodyFile),
		Attachments: attachments,
	})
	if err != nil {
		return commentSubmissionError(err, draft)
	}
	if draft.Path != "" {
		removeCommentDraft(draft.Path, termui.CommandWarningWriter(cmd))
	}
	termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), WriteKind: "comment", WriteAction: "created"})
	return termui.OutputStatus(cmd, result, func(result *backend.CreatedRecordResult) {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Added comment %s\n", result.URI)
	})
}

func resolveCommentInput(cmd *cobra.Command, bodyText, bodyFile string, attachments []string) (string, bool, error) {
	body, err := termui.CommandBody(bodyText, bodyFile)
	if err != nil {
		return "", false, err
	}
	openEditor := !cmd.Flags().Changed("body") && !cmd.Flags().Changed("body-file") && len(attachments) == 0
	if !openEditor && body == "" && len(attachments) == 0 {
		return "", false, errors.New("provide --body, --body-file, or --attach")
	}
	return body, openEditor, nil
}

func loadCommentDraft(cmd *cobra.Command, openEditor bool, body string) (commentDraft, bool, error) {
	if !openEditor {
		return commentDraft{Body: body}, false, nil
	}
	if err := termui.RequireInteractiveEditor(cmd, "provide --body, --body-file, or --attach"); err != nil {
		return commentDraft{}, false, err
	}
	draft, err := editCommentFromCommand(cmd)
	if errors.Is(err, errCommentCreationCanceled) {
		termui.PrintCommandNotice(cmd, "Comment creation canceled.")
		return commentDraft{}, true, nil
	}
	if err != nil {
		return commentDraft{}, false, err
	}
	return draft, false, nil
}

type issueCreateService interface {
	CreateIssueWithInput(context.Context, app.CreateIssueInput) (*backend.CreatedRecordResult, error)
	TargetFromCWD(context.Context) (backend.Target, error)
}

func NewIssueCreateCommand(service issueCreateService) *cobra.Command {
	var bodyText, bodyFile, repository string
	var attachments, labels, assignees []string

	searcher, _ := service.(termui.HandleSearcher)

	command := &cobra.Command{
		Use:   "create [title]",
		Short: "Create an issue",
		Long: `Create an issue.

Without a title or body flag, tg opens your configured editor (editor config,
TG_EDITOR, VISUAL, or EDITOR). Write the title on the first line, leave the
second line blank, and write the body below it. Set --non-interactive or
TG_INTERACTIVE=never to disable opening an editor.

Pass --label (repeatable) to apply repository labels by exact name, key, or
definition AT-URI.

Use --assign with a handle, DID, or "me" (repeatable) to assign accounts at
creation time. Only the repository owner and collaborators can set assignees.

Attach local images (maximum 1,000,000 bytes each) or MP4 videos (maximum
5,000,000 bytes each) with repeatable --attach/-a flags. Attached files may be
referenced with ![alt](file) in the Markdown body; unreferenced attachments are
appended to the end of the body.

Local Markdown images are also uploaded automatically (maximum 1,000,000 bytes
each). Image paths are relative to the body file, or the current directory when
using --body or the editor. Remote image URLs are left unchanged.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightWriteTemplate(cmd, termui.SlotCreated); err != nil {
				return err
			}
			if len(args) == 0 {
				return createIssueFromEditor(cmd, service, repository, attachments, labels, assignees)
			}
			return createIssueFromFlags(cmd, service, repository, args[0], bodyText, bodyFile, attachments, labels, assignees)
		},
	}
	command.Flags().StringVarP(&bodyText, "body", "b", "", "Issue body")
	command.Flags().StringVarP(&bodyFile, "body-file", "F", "", "Read issue body from file")
	command.MarkFlagsMutuallyExclusive("body", "body-file")
	command.Flags().StringArrayVarP(&attachments, "attach", "a", nil, "Attach an image or MP4 video file (repeatable)")
	command.Flags().StringArrayVar(&labels, "label", nil, "Label name or key to apply (repeatable)")
	command.Flags().StringArrayVar(&assignees, "assign", nil, "Assign account by handle, DID, or me (repeatable)")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	_ = command.RegisterFlagCompletionFunc("assign", termui.CompleteAssigneeFlagWith(searcher))
	return command
}

func createIssueFromEditor(cmd *cobra.Command, service issueCreateService, repository string, attachments, labels, assignees []string) error {
	if cmd.Flags().Changed("body") || cmd.Flags().Changed("body-file") {
		return errors.New("title is required when --body or --body-file is used")
	}
	if err := termui.RequireInteractiveEditor(cmd, "provide a title argument (and optionally --body or --body-file)"); err != nil {
		return err
	}
	ctx := cmd.Context()
	target, err := termui.ResolveTargetFlag(ctx, repository, service)
	if err != nil {
		return err
	}
	ui := termui.UISettingsFromCommand(cmd)
	draft, err := editIssueDraftWithEditor(ctx, ui.Editor, cmd.InOrStdin(), editorOutputWriter(cmd), cmd.ErrOrStderr())
	if errors.Is(err, ErrTitledDraftCanceled) {
		if !termui.IsQuiet(cmd) {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Issue creation canceled.")
		}
		return nil
	}
	if err != nil {
		return err
	}
	result, err := service.CreateIssueWithInput(ctx, app.CreateIssueInput{
		Target:      target,
		Title:       draft.Title,
		Body:        draft.Body,
		Attachments: attachments,
		Labels:      labels,
		Assignees:   assignees,
	})
	if err != nil {
		return fmt.Errorf("%w; draft saved to %s", err, draft.Path)
	}
	removeTitledDraft(draft.Path, "issue", termui.CommandWarningWriter(cmd))
	termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), WriteKind: "issue", WriteAction: "created", WriteName: draft.Title})
	return outputCreatedIssue(cmd, result)
}

func createIssueFromFlags(cmd *cobra.Command, service issueCreateService, repository, title, bodyText, bodyFile string, attachments, labels, assignees []string) error {
	body, err := termui.CommandBody(bodyText, bodyFile)
	if err != nil {
		return err
	}
	ctx := cmd.Context()
	target, err := termui.ResolveTargetFlag(ctx, repository, service)
	if err != nil {
		return err
	}
	result, err := service.CreateIssueWithInput(ctx, app.CreateIssueInput{
		Target:      target,
		Title:       title,
		Body:        body,
		ImageDir:    termui.BodyImageDir(bodyFile),
		Attachments: attachments,
		Labels:      labels,
		Assignees:   assignees,
	})
	if err != nil {
		return err
	}
	termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), WriteKind: "issue", WriteAction: "created", WriteName: title})
	return outputCreatedIssue(cmd, result)
}

func outputCreatedIssue(cmd *cobra.Command, result *backend.CreatedRecordResult) error {
	return termui.OutputStatus(cmd, result, func(result *backend.CreatedRecordResult) {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Created issue %s\n", result.URI)
	})
}

type issueDeleteService interface {
	termui.CwdTargetResolver
	DeleteIssue(context.Context, backend.Target, string, ...string) (*backend.TicketDeleteResult, error)
}

func NewIssueDeleteCommand(service issueDeleteService) *cobra.Command {
	var confirm bool
	var repository, expectedCID string

	command := &cobra.Command{
		Use:     "delete <record-key|url|at-uri>",
		Aliases: []string{"rm"},
		Short:   "Permanently delete an issue",
		Long: `Permanently delete an issue from a repository.

Accepts a record key, Tangled web URL, or at:// URI. Deletion cannot be undone;
prefer "tg issue close" or "tg issue complete" unless permanent removal is
intended. Pass --yes to confirm deletion. Only repository owners and
collaborators can delete issues. Pull requests are rejected by this command.
Pass --expected-cid to abort if the issue changed since it was last read.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightWriteTemplate(cmd, termui.SlotDeleted); err != nil {
				return err
			}
			if !confirm {
				return errors.New(`pass --yes to confirm permanent issue deletion (use "tg issue close" to close without deleting)`)
			}
			if cmd.Flags().Changed("expected-cid") && strings.TrimSpace(expectedCID) == "" {
				return errors.New("--expected-cid must not be empty")
			}
			ctx := cmd.Context()
			target, rkey, err := termui.ResolveTicketFlag(ctx, repository, args[0], backend.TicketKindIssue, service)
			if err != nil {
				return err
			}
			result, err := service.DeleteIssue(ctx, target, rkey, expectedCID)
			if err != nil {
				return fmt.Errorf("delete issue: %w", err)
			}
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), WriteKind: "issue", WriteAction: "deleted"})
			return termui.OutputStatus(cmd, result, func(result *backend.TicketDeleteResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted issue %s\n", result.Rkey)
			})
		},
	}
	command.Flags().BoolVar(&confirm, "yes", false, "Confirm permanent issue deletion")
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject deletion unless this record CID is current")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	return command
}

const (
	TitledDraftSentinel = "<!-- tg: everything below this line is ignored -->"
	titledDraftTemplate = "\n\n" + TitledDraftSentinel + "\n" +
		"<!-- Enter a title above, followed by a blank line and an optional body. -->\n"
	IssueDraftTemplate = "\n\n" + TitledDraftSentinel + "\n" +
		"<!-- Enter a title above, followed by a blank line and an optional body. -->\n"
)

var ErrTitledDraftCanceled = errors.New("title and body creation canceled")

type titledDraft struct {
	Title string
	Body  string
	Path  string
}

func editTitledDraft(ctx context.Context, kind, pattern, template string, input io.Reader, output, errorOutput io.Writer) (titledDraft, error) {
	spec, _, err := termui.ResolveEditorSetting(termui.ConfigRawValue{}, termui.FlagSettings{})
	if err != nil {
		return titledDraft{}, fmt.Errorf("open %s editor: %w", kind, err)
	}
	return editTitledDraftWithSentinel(ctx, spec, kind, pattern, template, TitledDraftSentinel, input, output, errorOutput)
}

func editTitledDraftWithEditor(ctx context.Context, spec termui.ProgramSpec, kind, pattern, template string, input io.Reader, output, errorOutput io.Writer) (titledDraft, error) {
	return editTitledDraftWithSentinel(ctx, spec, kind, pattern, template, TitledDraftSentinel, input, output, errorOutput)
}

func editTitledDraftWithSentinel(ctx context.Context, spec termui.ProgramSpec, kind, pattern, template, sentinel string, input io.Reader, output, errorOutput io.Writer) (titledDraft, error) {
	edited, err := editDraftWithEditor(ctx, spec, kind, pattern, template, input, output, errorOutput)
	if err != nil {
		return titledDraft{}, err
	}
	title, body, err := parseTitledDraftWithSentinel(edited.Contents, sentinel)
	if errors.Is(err, ErrTitledDraftCanceled) {
		removeDraft(edited.Path, kind, errorOutput)
		return titledDraft{}, err
	}
	if err != nil {
		return titledDraft{}, fmt.Errorf("parse %s draft: %w; draft saved to %s", kind, err, edited.Path)
	}
	return titledDraft{Title: title, Body: body, Path: edited.Path}, nil
}

func EditIssueDraft(ctx context.Context, input io.Reader, output, errorOutput io.Writer) (titledDraft, error) {
	return editTitledDraft(ctx, "issue", "tg-issue-*.md", IssueDraftTemplate, input, output, errorOutput)
}

func editIssueDraftWithEditor(ctx context.Context, spec termui.ProgramSpec, input io.Reader, output, errorOutput io.Writer) (titledDraft, error) {
	return editTitledDraftWithEditor(ctx, spec, "issue", "tg-issue-*.md", IssueDraftTemplate, input, output, errorOutput)
}

func existingTitledDraftTemplate(title, body string) (template, sentinel string) {
	sentinel = uniqueTitledDraftSentinel(title, body)
	var out strings.Builder
	out.WriteString(strings.TrimSpace(title))
	out.WriteString("\n\n")
	if body != "" {
		out.WriteString(body)
		if !strings.HasSuffix(body, "\n") {
			out.WriteByte('\n')
		}
		out.WriteByte('\n')
	}
	out.WriteString(sentinel)
	out.WriteString("\n<!-- Edit the title above, leave the second line blank, and edit the body below. -->\n")
	return out.String(), sentinel
}

func uniqueTitledDraftSentinel(title, body string) string {
	combined := strings.ReplaceAll(title+"\n"+body, "\r\n", "\n")
	candidate := TitledDraftSentinel
	for n := 2; containsLine(combined, candidate); n++ {
		candidate = fmt.Sprintf("<!-- tg: everything below this line is ignored (%d) -->", n)
	}
	return candidate
}

func containsLine(text, target string) bool {
	for line := range strings.SplitSeq(text, "\n") {
		if line == target {
			return true
		}
	}
	return false
}

func parseTitledDraft(document string) (string, string, error) {
	return parseTitledDraftWithSentinel(document, TitledDraftSentinel)
}

func parseTitledDraftWithSentinel(document, sentinel string) (string, string, error) {
	document = strings.ReplaceAll(document, "\r\n", "\n")
	lines := strings.Split(document, "\n")
	for index, line := range lines {
		if line == sentinel {
			lines = lines[:index]
			break
		}
	}
	document = strings.Join(lines, "\n")
	if strings.TrimSpace(document) == "" {
		return "", "", ErrTitledDraftCanceled
	}

	titleLine, remainder, found := strings.Cut(document, "\n")
	if !found {
		return "", "", errors.New("title must be followed by an empty line")
	}
	blankLine, body, found := strings.Cut(remainder, "\n")
	if !found {
		blankLine = remainder
		body = ""
	}
	if blankLine != "" {
		return "", "", errors.New("second line must be empty")
	}
	title := strings.TrimSpace(titleLine)
	if title == "" {
		return "", "", errors.New("title must not be empty")
	}
	return title, strings.Trim(body, "\n"), nil
}

func removeTitledDraft(path, kind string, errorOutput io.Writer) {
	removeDraft(path, kind, errorOutput)
}

type ListFlags struct {
	labels  []string
	author  string
	state   string
	Limit   int64
	order   string
	query   string
	since   string
	until   string
	sort    string
	columns string
}

func (flags *ListFlags) add(command *cobra.Command, service *app.Service, states string) {
	command.Flags().StringArrayVar(&flags.labels, "label", nil, "Filter by label name or key (repeat to require all labels)")
	command.Flags().StringVar(&flags.author, "author", "", "Filter by author handle or DID")
	command.Flags().StringVar(&flags.state, "state", "", "Filter by state: "+states)
	command.Flags().Int64Var(&flags.Limit, "limit", 0, "Maximum number of results")
	command.Flags().StringVar(&flags.order, "order", "", "Sort order: asc or desc")
	command.Flags().StringVarP(&flags.query, "query", "q", "", "Search query (free text and Bobbin qualifiers)")
	command.Flags().StringVar(&flags.since, "since", "", "Only items created at or after this RFC 3339 timestamp or YYYY-MM-DD date")
	command.Flags().StringVar(&flags.until, "until", "", "Only items created at or before this RFC 3339 timestamp or YYYY-MM-DD date")
	command.Flags().StringVar(&flags.sort, "sort", "", "Sort mode: created or relevance")
	command.Flags().StringVar(&flags.columns, "columns", "", "Comma-separated table columns for human and Markdown output (branch is for PRs): "+termui.ValidListColumnNames())
	_ = command.RegisterFlagCompletionFunc("author", termui.CompleteHandleFlag(service))
	_ = command.RegisterFlagCompletionFunc("columns", func(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		return termui.CompleteListColumns(toComplete), cobra.ShellCompDirectiveNoSpace | cobra.ShellCompDirectiveNoFileComp
	})
}

func (flags *ListFlags) parsedColumns(command *cobra.Command) ([]termui.ListColumn, error) {
	if !command.Flags().Changed("columns") {
		return nil, nil
	}
	if strings.TrimSpace(flags.columns) == "" {
		return nil, fmt.Errorf("columns cannot be empty (valid: %s)", termui.ValidListColumnNames())
	}
	return termui.ParseListColumns(flags.columns)
}

func (flags *ListFlags) Options(command *cobra.Command) (app.ListOptions, error) {
	if command.Flags().Changed("limit") && flags.Limit <= 0 {
		return app.ListOptions{}, errors.New("list limit must be positive")
	}
	return app.ListOptions{
		Labels: flags.labels,
		Author: strings.TrimPrefix(flags.author, "@"),
		State:  flags.state,
		Limit:  flags.Limit,
		Order:  flags.order,
		Query:  flags.query,
		Since:  flags.since,
		Until:  flags.until,
		Sort:   flags.sort,
	}, nil
}

func outputTicketList(cmd *cobra.Command, service termui.AvatarFetcher, result *backend.ItemListResult, columns []termui.ListColumn, kind backend.TicketKind) error {
	empty := "No issues found."
	if kind == backend.TicketKindPull {
		empty = "No pull requests found."
	}
	return termui.OutputWithMarkdownPaged(cmd, result, func(w io.Writer, result *backend.ItemListResult) error {
		err := termui.RenderItemListMarkdown(w, result.Items, columns, empty)
		termui.RenderCommandRecordWarnings(cmd, result.Warnings)
		return err
	}, func(result *backend.ItemListResult) {
		out := cmd.OutOrStdout()
		termui.RenderWithAvatars(cmd.Context(), out, service, termui.ListAuthorDIDs(out, result.Items, columns), func(avatars *termui.AvatarSet) {
			termui.RenderListWithColumnsAndAvatars(out, result.Items, columns, avatars, kind, empty)
			if !termui.IsQuiet(cmd) {
				termui.RenderListSummaryFooter(out, result, kind == backend.TicketKindPull)
			}
		})
		termui.RenderCommandRecordWarnings(cmd, result.Warnings)
	})
}

func NewIssueListCommand(service *app.Service) *cobra.Command {
	var flags ListFlags
	command := &cobra.Command{
		Use:   "list [handle/repo]",
		Short: "List issues",
		Long: `List issues for a repository.

Without a repository, tg uses the origin remote in the current directory.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options, err := flags.Options(cmd)
			if err != nil {
				return err
			}
			columns, err := flags.parsedColumns(cmd)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			target, err := termui.ResolveTarget(ctx, args, service)
			if err != nil {
				return err
			}
			result, err := service.ListIssues(ctx, target, options)
			if err != nil {
				return err
			}
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String()})
			return outputTicketList(cmd, service, result, columns, backend.TicketKindIssue)
		},
	}
	flags.add(command, service, "open, closed or completed")
	return command
}

func newIssueCloseCommand(service *app.Service) *cobra.Command {
	return newIssueStateCommand(service, "close", "closed")
}

func newIssueCompleteCommand(service *app.Service) *cobra.Command {
	return newIssueStateCommand(service, "complete", "completed")
}

func newIssueReopenCommand(service *app.Service) *cobra.Command {
	return newIssueStateCommand(service, "reopen", "open")
}

type issueEditService interface {
	termui.CwdTargetResolver
	ViewIssue(context.Context, backend.Target, string, ...app.ViewOptions) (*backend.ViewResult, error)
	EditIssue(context.Context, app.EditTicketInput) (*backend.UpdatedRecordResult, error)
}

func NewIssueEditCommand(service issueEditService) *cobra.Command {
	var titleText, bodyText, repository, expectedCID string
	var attachments []string
	var labels backend.LabelEditInput

	command := &cobra.Command{
		Use:   "edit <record-key|url|at-uri>",
		Short: "Edit an issue",
		Long: `Edit an issue's title, body, attachments, or labels. Accepts a record key,
Tangled web URL, or at:// URI. Labels match repository definitions by exact
name, key, or definition AT-URI.

Use --clear-labels to remove all labels, or combine it with --add-label to
replace them.

When none of --title, --body, --attach, --add-label, or --remove-label are
supplied, tg opens your configured editor on the current title and body. Set
--non-interactive or TG_INTERACTIVE=never to disable opening an editor.

Attach local images (maximum 1,000,000 bytes each) or MP4 videos (maximum
5,000,000 bytes each) with repeatable --attach/-a flags. Attached files may be
referenced with ![alt](file) in the Markdown body; unreferenced attachments are
appended to the end of the body. Local Markdown images in --body are also
uploaded automatically.

Non-clear label edits also drop references to deleted definitions and report a
warning.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightWriteTemplate(cmd, termui.SlotChanged); err != nil {
				return err
			}
			var title, body *string
			if cmd.Flags().Changed("title") {
				title = &titleText
			}
			if cmd.Flags().Changed("body") {
				body = &bodyText
			}
			if labels.ClearLabels && len(labels.RemoveLabels) > 0 {
				return errors.New("cannot combine --clear-labels with --remove-label")
			}
			if title == nil && body == nil && len(attachments) == 0 && !labels.ClearLabels && len(labels.AddLabels) == 0 && len(labels.RemoveLabels) == 0 {
				return editTicketInEditor(cmd, "issue", backend.TicketKindIssue, "tg-issue-*.md", repository, args[0], expectedCID, service, service.ViewIssue, service.EditIssue)
			}
			target, rkey, err := termui.ResolveTicketFlag(cmd.Context(), repository, args[0], backend.TicketKindIssue, service)
			if err != nil {
				return err
			}
			result, err := service.EditIssue(cmd.Context(), app.EditTicketInput{
				Target:      target,
				Rkey:        rkey,
				Title:       title,
				Body:        body,
				Attachments: attachments,
				Labels:      labels,
				ExpectedCID: expectedCID,
			})
			if err != nil {
				return err
			}
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), WriteKind: "issue", WriteAction: "edited"})
			return termui.Output(cmd, result, func(*backend.UpdatedRecordResult) {})
		},
	}
	command.Flags().StringArrayVarP(&attachments, "attach", "a", nil, "Attach an image or MP4 video file (repeatable)")
	command.Flags().StringArrayVar(&labels.AddLabels, "add-label", nil, "Label name or key to add (repeatable)")
	command.Flags().StringArrayVar(&labels.RemoveLabels, "remove-label", nil, "Label name or key to remove (repeatable)")
	command.Flags().BoolVar(&labels.ClearLabels, "clear-labels", false, "Remove all existing labels before applying --add-label")
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject changes unless this record CID is current")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVarP(&titleText, "title", "t", "", "New title")
	command.Flags().StringVarP(&bodyText, "body", "b", "", "New body")
	return command
}

func editTicketInEditor(
	cmd *cobra.Command,
	kind string,
	ticketKind backend.TicketKind,
	pattern, repository, ref, expectedCID string,
	resolver termui.CwdTargetResolver,
	viewFn func(context.Context, backend.Target, string, ...app.ViewOptions) (*backend.ViewResult, error),
	editFn func(context.Context, app.EditTicketInput) (*backend.UpdatedRecordResult, error),
) error {
	if err := termui.RequireInteractiveEditor(cmd, "provide --title, --body, --attach, --add-label, --remove-label or --clear-labels"); err != nil {
		return err
	}
	ctx := cmd.Context()
	target, rkey, err := termui.ResolveTicketFlag(ctx, repository, ref, ticketKind, resolver)
	if err != nil {
		return err
	}
	current, err := viewFn(ctx, target, rkey)
	if err != nil {
		return err
	}
	ui := termui.UISettingsFromCommand(cmd)
	template, sentinel := existingTitledDraftTemplate(current.Title, current.Body)
	draft, err := editTitledDraftWithSentinel(ctx, ui.Editor, kind, pattern, template, sentinel, cmd.InOrStdin(), editorOutputWriter(cmd), cmd.ErrOrStderr())
	if errors.Is(err, ErrTitledDraftCanceled) {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Edit canceled.")
		return nil
	}
	if err != nil {
		return err
	}
	currentTitle := strings.TrimSpace(current.Title)
	currentBody := strings.Trim(strings.ReplaceAll(current.Body, "\r\n", "\n"), "\n")
	var newTitle, newBody *string
	if draft.Title != currentTitle {
		newTitle = &draft.Title
	}
	if draft.Body != currentBody {
		newBody = &draft.Body
	}
	if newTitle == nil && newBody == nil {
		removeTitledDraft(draft.Path, kind, cmd.ErrOrStderr())
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "No changes.")
		return nil
	}
	swapCID := expectedCID
	if swapCID == "" {
		swapCID = current.CID
	}
	result, err := editFn(ctx, app.EditTicketInput{
		Target:      target,
		Rkey:        rkey,
		Title:       newTitle,
		Body:        newBody,
		ExpectedCID: swapCID,
	})
	if err != nil {
		return fmt.Errorf("%w; draft saved to %s", err, draft.Path)
	}
	removeTitledDraft(draft.Path, kind, cmd.ErrOrStderr())
	termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), IsPull: ticketKind == backend.TicketKindPull, WriteKind: kind, WriteAction: "edited"})
	return termui.Output(cmd, result, func(*backend.UpdatedRecordResult) {})
}

func newIssueStateCommand(service *app.Service, use, state string) *cobra.Command {
	var repository, expectedCID string

	command := &cobra.Command{
		Use:   use + " <record-key|url|at-uri>",
		Short: use + " an issue",
		Long:  use + " an issue identified by record key, Tangled web URL, or at:// URI.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightWriteTemplate(cmd, termui.SlotChanged); err != nil {
				return err
			}
			ctx := cmd.Context()
			target, rkey, err := termui.ResolveTicketFlag(ctx, repository, args[0], backend.TicketKindIssue, service)
			if err != nil {
				return err
			}
			result, err := service.SetIssueState(ctx, target, rkey, state, expectedCID)
			if err != nil {
				return fmt.Errorf("%s issue: %w", use, err)
			}
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), WriteKind: "issue", WriteAction: termui.TicketStateAction(use, state)})
			return termui.OutputStatus(cmd, result, func(result *backend.StateResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Issue %s %s\n", result.Rkey, result.State)
			})
		},
	}
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject changes unless this record CID is current")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	return command
}

type issueViewService interface {
	TargetFromCWD(context.Context) (backend.Target, error)
	ViewIssue(context.Context, backend.Target, string, ...app.ViewOptions) (*backend.ViewResult, error)
	IssueWebURL(context.Context, backend.Target, string) (string, error)
}

func newIssueViewCommand(service issueViewService) *cobra.Command {
	var repository string
	var showComments bool
	var openWeb bool

	command := &cobra.Command{
		Use:   "view <record-key|url|at-uri>",
		Short: "View an issue",
		Long: `View an issue by its record key, Tangled web URL, or at:// URI.

When a URL or at:// URI is given, tg resolves the repository from it and
rejects conflicting --repo values. Without --repo or a repository-qualified
reference, tg uses the origin remote in the current directory. Pass --web to
open the issue in your browser instead of printing it. To open an individual
comment in your browser, use "tg browse --comment <record-key | at://...>".`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if openWeb {
				if err := rejectWebOutputConflict(cmd); err != nil {
					return err
				}
			}
			ctx := cmd.Context()
			target, rkey, err := termui.ResolveTicketFlag(ctx, repository, args[0], backend.TicketKindIssue, service)
			if err != nil {
				return err
			}
			if openWeb {
				targetURL, urlErr := service.IssueWebURL(ctx, target, rkey)
				if urlErr != nil {
					return urlErr
				}
				return openInBrowser(cmd, targetURL)
			}
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), ShowComments: showComments})
			fetchComments := showComments ||
				termui.TemplateUsesField(cmd, termui.SlotTicketView, "Ticket", "comments") ||
				termui.TemplateUsesField(cmd, termui.SlotTicketView, "Ticket", "comment_count")
			view, err := service.ViewIssue(ctx, target, rkey, app.ViewOptions{Comments: fetchComments})
			if err != nil {
				return err
			}
			return termui.OutputPaged(cmd, view, func(view *backend.ViewResult) {
				out := cmd.OutOrStdout()
				fetcher, _ := service.(termui.AvatarFetcher)
				termui.RenderWithAvatars(ctx, out, fetcher, ticketViewAvatarDIDs(view, showComments), func(avatars *termui.AvatarSet) {
					renderIssueView(out, view, avatars, showComments)
				})
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().BoolVarP(&showComments, "comments", "c", false, "Show comments on the issue")
	command.Flags().BoolVarP(&openWeb, "web", "w", false, "Open the issue in your browser")
	return command
}

func renderIssueView(out io.Writer, view *backend.ViewResult, avatars *termui.AvatarSet, showComments bool) {
	theme := termui.ThemeFor(out)
	plainFields := []termui.DetailField{
		{Label: "Title", Value: view.Title},
		{Label: "State", Value: view.State},
		{Label: "Author", Value: view.Author.Handle},
		{Label: "Created", Value: termui.LocalTimestamp(view.CreatedAt)},
	}
	var fields []termui.DetailField
	if assignees := termui.AssigneeNames(view.Assignees); assignees != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Assignees", Value: assignees})
		fields = append(fields, termui.DetailField{Label: "Assignees", Value: assignees})
	}
	if labels := termui.LabelNames(view.Labels); labels != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Labels", Value: labels})
	}
	author := termui.SanitizeTerminalText(termui.AuthorDisplay(view.Author))
	authorMeta := avatars.Prefix(view.Author.DID, theme.Title.Render(author))
	termui.RenderDetailDocument(out, termui.DetailDocument{
		Title:       termui.SanitizeTerminalText(view.Title),
		Identifier:  "#" + termui.SanitizeTerminalText(view.Rkey),
		State:       view.State,
		Meta:        []string{authorMeta, termui.LocalTimestamp(view.CreatedAt)},
		Fields:      fields,
		Labels:      view.Labels,
		Body:        view.Body,
		PlainFields: plainFields,
	})
	if showComments {
		renderTicketCommentsWithAvatars(out, view.Comments, avatars)
	}
}

func ticketViewAvatarDIDs(view *backend.ViewResult, includeComments bool) []string {
	dids := make([]string, 0, 1+len(view.Comments))
	if view.Author.DID != "" {
		dids = append(dids, view.Author.DID)
	}
	if includeComments {
		for _, comment := range view.Comments {
			if comment.Author.DID != "" {
				dids = append(dids, comment.Author.DID)
			}
		}
	}
	return dids
}

func renderTicketComments(writer io.Writer, comments []backend.Comment) {
	renderTicketCommentsWithAvatars(writer, comments, nil)
}

func renderTicketCommentsWithAvatars(writer io.Writer, comments []backend.Comment, avatars *termui.AvatarSet) {
	caps := termui.DetectTerminalCaps(writer)
	if len(comments) == 0 {
		_, _ = fmt.Fprintln(writer, "\nNo comments.")
		return
	}
	theme := termui.NewTheme(caps)
	width := caps.Width
	if width <= 0 {
		width = termui.DefaultTerminalWidth
	}
	if caps.RichLayout() {
		_ = termui.WriteStyledWithCaps(writer, caps, "\n"+theme.Heading.Render(fmt.Sprintf("Comments (%d)", len(comments)))+"\n")
	} else {
		_, _ = fmt.Fprintf(writer, "\nComments (%d):\n", len(comments))
	}
	for _, comment := range comments {
		author := comment.Author.Handle
		if caps.RichLayout() {
			author = termui.SanitizeTerminalText(termui.AuthorDisplay(comment.Author))
		}
		header := termui.TerminalCommentText(fmt.Sprintf("%s · %s · %s", author, termui.LocalTimestamp(comment.CreatedAt), comment.Rkey))
		if comment.ReplyTo != "" {
			header += " (reply to " + termui.TerminalCommentText(termui.ShortRecordKey(comment.ReplyTo)) + ")"
		}
		if comment.Commit != nil && comment.Commit.OID != "" {
			header += " (pinned to " + termui.TerminalCommentText(termui.ShortCommit(comment.Commit.OID)) + ")"
		}
		if caps.RichLayout() {
			styledHeader := avatars.Prefix(comment.Author.DID, theme.Title.Render(header))
			_ = termui.WriteStyledWithCaps(writer, caps, "\n"+theme.RenderRule(width)+"\n"+styledHeader+"\n\n")
		} else {
			_, _ = fmt.Fprintf(writer, "\n--- %s ---\n", header)
		}
		termui.RenderMarkdownWithCaps(writer, termui.TerminalCommentText(comment.Body), caps)
	}
}

func NewIssueLabelCommand(service issueEditService) *cobra.Command {
	return newTicketLabelCommand("an issue", "issue", backend.TicketKindIssue, service, func(ctx context.Context, input app.EditTicketInput) (*backend.UpdatedRecordResult, error) {
		return service.EditIssue(ctx, input)
	})
}

func NewPRLabelCommand(service pullEditService) *cobra.Command {
	return newTicketLabelCommand("a pull request", "pull request", backend.TicketKindPull, service, func(ctx context.Context, input app.EditTicketInput) (*backend.UpdatedRecordResult, error) {
		return service.EditPull(ctx, input)
	})
}

func newTicketLabelCommand(
	articleNoun, noun string,
	kind backend.TicketKind,
	resolver termui.CwdTargetResolver,
	apply func(context.Context, app.EditTicketInput) (*backend.UpdatedRecordResult, error),
) *cobra.Command {
	var repository, expectedCID string
	var labels backend.LabelEditInput

	command := &cobra.Command{
		Use:   "label <record-key|url|at-uri> [label...]",
		Short: "Add, remove, or replace labels on " + articleNoun,
		Long: fmt.Sprintf(`Add, remove, or replace labels on %s.

Accepts a record key, Tangled web URL, or at:// URI. Positional labels are
added. Pass -r/--remove (repeatable) to remove labels, or --clear to remove all
existing labels before adding any given labels. Labels match repository
definitions by exact name, key, or definition AT-URI.

Non-clear edits also drop references to deleted definitions and report a
warning.`, articleNoun),
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightWriteTemplate(cmd, termui.SlotChanged); err != nil {
				return err
			}
			labels.AddLabels = args[1:]
			if labels.ClearLabels && len(labels.RemoveLabels) > 0 {
				return errors.New("cannot combine --clear with --remove")
			}
			if !labels.ClearLabels && len(labels.AddLabels) == 0 && len(labels.RemoveLabels) == 0 {
				return errors.New("provide label names or keys to add, --remove, or --clear")
			}
			target, rkey, err := termui.ResolveTicketFlag(cmd.Context(), repository, args[0], kind, resolver)
			if err != nil {
				return err
			}
			result, err := apply(cmd.Context(), app.EditTicketInput{
				Target:      target,
				Rkey:        rkey,
				Labels:      labels,
				ExpectedCID: expectedCID,
			})
			if err != nil {
				return err
			}
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{
				Repo:        target.String(),
				IsPull:      kind == backend.TicketKindPull,
				WriteKind:   noun,
				WriteAction: "edited",
			})
			return termui.OutputStatus(cmd, result, func(result *backend.UpdatedRecordResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Updated %s %s labels\n", noun, result.Rkey)
			})
		},
	}
	command.Flags().StringArrayVarP(&labels.RemoveLabels, "remove", "r", nil, "Label name or key to remove (repeatable)")
	command.Flags().BoolVar(&labels.ClearLabels, "clear", false, "Remove all existing labels before adding any given labels")
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject changes unless this record CID is current")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	return command
}

func NewLabelCommand(service *app.Service) *cobra.Command {
	cmd := labelCommand()
	cmd.AddCommand(
		newLabelListCommand(service),
		NewLabelCreateCommand(service),
		NewLabelEditCommand(service),
		NewLabelDeleteCommand(service),
	)
	return cmd
}

func labelCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "label",
		Short: "Manage repository labels",
		Long: `List, create, edit, and delete repository label definitions.

A label definition has a display name, an immutable record key, and an optional
hex background color. To apply or remove labels on issues or pull requests, use
tg issue edit or tg pr edit.`,
	}
}

type labelCreateService interface {
	termui.CwdTargetResolver
	CreateLabel(context.Context, app.CreateLabelInput) (*backend.LabelMutationResult, error)
}

func NewLabelCreateCommand(service labelCreateService) *cobra.Command {
	var repository, key, color string

	command := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a repository label",
		Long: `Create a label definition on a repository.

By default, the immutable record key is derived from the name in lowercase with
dashes replacing runs of spaces and punctuation (for example, "Needs Review"
gets key "needs-review"). Pass --key to choose a custom key. Deleted keys
cannot be reclaimed.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightDynamicTemplate(cmd, &backend.LabelMutationResult{}); err != nil {
				return err
			}
			target, err := termui.ResolveTargetFlag(cmd.Context(), repository, service)
			if err != nil {
				return err
			}
			result, err := service.CreateLabel(cmd.Context(), app.CreateLabelInput{
				Target: target,
				Name:   args[0],
				Key:    key,
				Color:  color,
			})
			if err != nil {
				return err
			}
			return termui.OutputStatus(cmd, result, func(res *backend.LabelMutationResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Created label %s (%s)\n", termui.SanitizeTerminalText(res.Name), termui.SanitizeTerminalText(res.Key))
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repository DID")
	command.Flags().StringVarP(&color, "color", "c", "", "Background hex color (such as a855f7 or #a855f7)")
	command.Flags().StringVar(&key, "key", "", "Immutable record key stored by tickets (default: derived from name)")
	return command
}

type labelDeleteService interface {
	termui.CwdTargetResolver
	DeleteLabel(context.Context, app.DeleteLabelInput) (*backend.LabelDeleteResult, error)
}

func NewLabelDeleteCommand(service labelDeleteService) *cobra.Command {
	var repository, expectedCID string

	command := &cobra.Command{
		Use:     "delete <label>",
		Aliases: []string{"rm"},
		Short:   "Delete a repository label",
		Long: `Delete a repository label definition.

Select the label by its display name, record key, or AT-URI. Tickets that carry
this label keep its key reference, but the deleted label is no longer viewable
or editable. Deleted label keys are permanently retired and cannot be reused.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightDynamicTemplate(cmd, &backend.LabelDeleteResult{}); err != nil {
				return err
			}
			target, err := termui.ResolveTargetFlag(cmd.Context(), repository, service)
			if err != nil {
				return err
			}
			result, err := service.DeleteLabel(cmd.Context(), app.DeleteLabelInput{
				Target:      target,
				Selector:    args[0],
				ExpectedCID: expectedCID,
			})
			if err != nil {
				return err
			}
			return termui.OutputStatus(cmd, result, func(res *backend.LabelDeleteResult) {
				name := termui.SanitizeTerminalText(res.Name)
				key := termui.SanitizeTerminalText(res.Key)
				if name != "" && name != key {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted label %s (%s)\n", name, key)
					return
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted label %s\n", key)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repository DID")
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject deletion unless this record CID is current")
	return command
}

type labelEditService interface {
	termui.CwdTargetResolver
	EditLabel(context.Context, app.EditLabelInput) (*backend.LabelMutationResult, error)
}

func NewLabelEditCommand(service labelEditService) *cobra.Command {
	var repository, nameText, colorText, expectedCID string
	var clearColor bool

	command := &cobra.Command{
		Use:   "edit <label>",
		Short: "Edit a repository label",
		Long: `Change the display name or background color of a repository label definition.

Select the label by its display name, record key, or AT-URI. Label keys are
immutable.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightDynamicTemplate(cmd, &backend.LabelMutationResult{}); err != nil {
				return err
			}
			var name, color *string
			if cmd.Flags().Changed("name") {
				name = &nameText
			}
			if cmd.Flags().Changed("color") {
				color = &colorText
			}
			if name == nil && color == nil && !clearColor {
				return errors.New("provide --name, --color, or --clear-color")
			}
			if color != nil && clearColor {
				return errors.New("cannot combine --color and --clear-color")
			}
			target, err := termui.ResolveTargetFlag(cmd.Context(), repository, service)
			if err != nil {
				return err
			}
			result, err := service.EditLabel(cmd.Context(), app.EditLabelInput{
				Target:      target,
				Selector:    args[0],
				Name:        name,
				Color:       color,
				ClearColor:  clearColor,
				ExpectedCID: expectedCID,
			})
			if err != nil {
				return err
			}
			return termui.OutputStatus(cmd, result, func(res *backend.LabelMutationResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Updated label %s (%s)\n", termui.SanitizeTerminalText(res.Name), termui.SanitizeTerminalText(res.Key))
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repository DID")
	command.Flags().StringVarP(&nameText, "name", "n", "", "New display name")
	command.Flags().StringVarP(&colorText, "color", "c", "", `New background hex color (such as a855f7 or #a855f7; pass "" to remove)`)
	command.Flags().BoolVar(&clearColor, "clear-color", false, "Remove the background color")
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject changes unless this record CID is current")
	return command
}

type labelListService interface {
	termui.CwdTargetResolver
	ListLabels(context.Context, backend.Target, app.LabelListOptions) (*backend.LabelListResult, error)
}

func newLabelListCommand(service labelListService) *cobra.Command {
	var repository, order string
	var limit int64

	command := &cobra.Command{
		Use:     "list [handle/repo | repo-did]",
		Aliases: []string{"ls"},
		Short:   "List repository labels",
		Long: `List label definitions on a repository.

Without a repository, tg uses the origin remote in the current directory.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("limit") && limit <= 0 {
				return errors.New("label list limit must be positive")
			}
			target, err := resolveLabelListTarget(cmd.Context(), args, repository, service)
			if err != nil {
				return err
			}
			result, err := service.ListLabels(cmd.Context(), target, app.LabelListOptions{
				Limit: limit,
				Order: order,
			})
			if err != nil {
				return err
			}
			return termui.OutputWithMarkdown(cmd, result, func(w io.Writer, res *backend.LabelListResult) error {
				err := termui.RenderLabelListMarkdown(w, res.Items)
				termui.RenderCommandRecordWarnings(cmd, res.Warnings)
				return err
			}, func(res *backend.LabelListResult) {
				renderLabelList(cmd.OutOrStdout(), res)
				termui.RenderCommandRecordWarnings(cmd, res.Warnings)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repository DID")
	command.Flags().Int64VarP(&limit, "limit", "L", 0, "Maximum number of results")
	command.Flags().StringVar(&order, "order", "", "Sort order: asc or desc")
	return command
}

func resolveLabelListTarget(ctx context.Context, args []string, repoFlag string, service termui.CwdTargetResolver) (backend.Target, error) {
	if len(args) == 1 && repoFlag != "" {
		return backend.Target{}, errors.New("specify a repository either positionally or with --repo, not both")
	}
	if len(args) == 1 {
		return backend.ParseTarget(args[0])
	}
	return termui.ResolveTargetFlag(ctx, repoFlag, service)
}

func renderLabelList(writer io.Writer, result *backend.LabelListResult) {
	header := []string{"NAME", "KEY", "COLOR", "CREATED"}
	if len(result.Items) == 0 {
		termui.RenderTable(writer, header, nil, "No labels found.")
		return
	}
	caps := termui.DetectTerminalCaps(writer)
	if !caps.Interactive {
		rows := make([][]string, 0, len(result.Items))
		for _, item := range result.Items {
			rows = append(rows, []string{
				termui.SanitizeTerminalText(item.Name),
				termui.SanitizeTerminalText(item.Key),
				termui.SanitizeTerminalText(item.Color),
				termui.SanitizeTerminalText(termui.ShortDate(item.CreatedAt)),
			})
		}
		termui.RenderPlainTable(writer, header, rows)
		return
	}

	theme := termui.NewTheme(caps)
	rows := make([][]string, 0, len(result.Items))
	for _, item := range result.Items {
		colorCell := "—"
		if item.Color != "" {
			colorCell = item.Color
		}
		createdCell := "—"
		if item.CreatedAt != "" {
			createdCell = termui.ShortDate(item.CreatedAt)
		}
		badge := theme.RenderLabelBadge(backend.Label{
			Name:  item.Name,
			Color: item.Color,
			URI:   item.URI,
		}, 0)
		rows = append(rows, []string{
			badge,
			item.Key,
			colorCell,
			createdCell,
		})
	}
	out := termui.FormatRuledTable(header, rows, theme, termui.RuledTableOptions{
		PreStyled: []bool{true, false, false, false},
	})
	summary := pluralCount(len(result.Items), "label", "labels")
	if result.Total != nil && *result.Total > int64(len(result.Items)) {
		summary = fmt.Sprintf("Showing %d of %d labels", len(result.Items), *result.Total)
	}
	out += theme.RenderSummaryFooter(summary)
	_ = termui.WriteStyledWithCaps(writer, caps, out)
}
