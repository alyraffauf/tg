package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

func NewPRCommand(service *app.Service) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "pr",
		Short: "Work with pull requests",
	}
	cmd.AddCommand(
		NewPRWatchCommand(service),
		newPRListCommand(service),
		newPRViewCommand(service),
		newPRChecksCommand(service),
		NewPRCreateCommand(service),
		NewPRCommentCommand(service),
		NewPRCommentPinCommand(service),
		newPRAssignCommand(service),
		newPRDiffCommand(service),
		newPRCheckoutCommand(service),
		newPRCloseCommand(service),
		newPRReopenCommand(service),
		NewPREditCommand(service),
		NewPRLabelCommand(service),
		NewPRUpdateCommand(service),
		newPRMergeCommand(service),
		newPRMarkMergedCommand(service),
		NewPRDeleteCommand(service),
	)
	return cmd
}

func newPRCheckoutCommand(service *app.Service) *cobra.Command {
	var repository, branch string
	var force bool

	command := &cobra.Command{
		Use:   "checkout <record-key|url|at-uri>",
		Short: "Check out a pull request in Git",
		Long:  "Apply the latest pull request round to a local branch. Accepts a record key, Tangled web URL, or at:// URI.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightDynamicTemplate(cmd, &backend.PRCheckoutResult{}); err != nil {
				return err
			}
			ctx := cmd.Context()
			target, rkey, err := service.ResolveOptionalTicketRef(ctx, repository, args[0], backend.TicketKindPull)
			if err != nil {
				return err
			}
			repoDir, err := termui.Getwd()
			if err != nil {
				return err
			}
			result, err := service.CheckoutPull(ctx, app.CheckoutPullInput{
				RepoDir: repoDir,
				Rkey:    rkey,
				Target:  target,
				Branch:  branch,
				Force:   force,
			})
			if err != nil {
				return err
			}
			return termui.OutputStatus(cmd, result, func(result *backend.PRCheckoutResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Checked out pull request %s as branch %s\n", result.Rkey, result.Branch)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVarP(&branch, "branch", "b", "", "Local branch name (default: pr-<record-key>)")
	command.Flags().BoolVarP(&force, "force", "f", false, "Reset an existing checkout branch")
	return command
}

func newPRChecksCommand(service *app.Service) *cobra.Command {
	var repository string
	var latestOnly bool

	command := &cobra.Command{
		Use:   "checks <record-key|url|at-uri>",
		Short: "List CI pipelines for a pull request",
		Long: `List CI pipelines triggered for a pull request's patch rounds.

Accepts a record key, Tangled web URL, or at:// URI. Without --repo or a repository-qualified reference, tg uses the origin remote in the current directory.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			target, rkey, err := termui.ResolveTicketFlag(ctx, repository, args[0], backend.TicketKindPull, service)
			if err != nil {
				return err
			}
			pipelines, err := service.PullPipelines(ctx, target, rkey, latestOnly)
			if err != nil {
				return err
			}
			return termui.OutputPaged(cmd, pipelines, func(pipelines []backend.Pipeline) {
				RenderPipelineList(cmd.OutOrStdout(), pipelines)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().BoolVar(&latestOnly, "latest", false, "Only show the latest pipeline for the newest patch round")
	return command
}

type pullCommentService interface {
	CommentPull(context.Context, backend.Target, string, string, ...app.CommentOptions) (*backend.CreatedRecordResult, error)
	TargetFromCWD(context.Context) (backend.Target, error)
}

type prCommentFlags struct {
	bodyText    string
	bodyFile    string
	repository  string
	replyTo     string
	revision    string
	attachments []string
}

func NewPRCommentCommand(service pullCommentService) *cobra.Command {
	var flags prCommentFlags

	command := &cobra.Command{
		Use:   "comment <record-key|url|at-uri>",
		Short: "Add a comment to a pull request",
		Long: `Add a comment to a pull request identified by record key, Tangled web URL, or
at:// URI. Without --body, --body-file, or --attach, tg opens your configured
editor (editor config, TG_EDITOR, VISUAL, or EDITOR). Set --non-interactive or
TG_INTERACTIVE=never to disable opening an editor.

Pass --revision with a full 40- or 64-character commit SHA or a local Git
revision to pin the comment to a commit.

Attach local images (maximum 1,000,000 bytes each) or MP4 videos (maximum
5,000,000 bytes each) with repeatable --attach/-a flags. Attached files may be
referenced with ![alt](file) in the Markdown body; unreferenced attachments are
appended to the end of the body. Local Markdown images are also uploaded
automatically.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPRComment(cmd, service, args[0], flags)
		},
	}
	command.Flags().StringVarP(&flags.bodyText, "body", "b", "", "Comment body")
	command.Flags().StringVarP(&flags.bodyFile, "body-file", "F", "", "Read comment body from file")
	command.MarkFlagsMutuallyExclusive("body", "body-file")
	command.Flags().StringArrayVarP(&flags.attachments, "attach", "a", nil, "Attach an image or MP4 video file (repeatable)")
	command.Flags().StringVarP(&flags.repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVar(&flags.replyTo, "reply-to", "", "Reply to a parent comment by record key or at:// URI")
	command.Flags().StringVarP(&flags.revision, "revision", "r", "", "Pin comment to a commit (full 40- or 64-character SHA or local Git revision)")
	return command
}

func runPRComment(cmd *cobra.Command, service pullCommentService, rkey string, flags prCommentFlags) error {
	if err := termui.PreflightWriteTemplate(cmd, termui.SlotCreated); err != nil {
		return err
	}
	ctx := cmd.Context()
	if err := validateExplicitRevision(cmd, flags.revision); err != nil {
		return err
	}
	body, openEditor, err := resolveCommentInput(cmd, flags.bodyText, flags.bodyFile, flags.attachments)
	if err != nil {
		return err
	}
	target, resolvedRkey, err := termui.ResolveTicketFlag(ctx, flags.repository, rkey, backend.TicketKindPull, service)
	if err != nil {
		return err
	}
	draft, canceled, err := loadCommentDraft(cmd, openEditor, body)
	if canceled || err != nil {
		return err
	}
	result, err := service.CommentPull(ctx, target, resolvedRkey, draft.Body, app.CommentOptions{
		ReplyTo:     flags.replyTo,
		Revision:    flags.revision,
		RepoDir:     revisionRepoDir(flags.revision),
		ImageDir:    termui.BodyImageDir(flags.bodyFile),
		Attachments: flags.attachments,
	})
	if err != nil {
		return commentSubmissionError(err, draft)
	}
	if draft.Path != "" {
		removeCommentDraft(draft.Path, termui.CommandWarningWriter(cmd))
	}
	termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), IsPull: true, WriteKind: "comment", WriteAction: "created"})
	return termui.OutputStatus(cmd, result, func(result *backend.CreatedRecordResult) {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Added comment %s\n", result.URI)
	})
}

type pullCommentPinService interface {
	termui.CwdTargetResolver
	PinPullComment(context.Context, app.PinPullCommentInput) (*backend.UpdatedRecordResult, error)
}

func NewPRCommentPinCommand(service pullCommentPinService) *cobra.Command {
	var repository, revision, expectedCID string
	var unpin bool

	command := &cobra.Command{
		Use:   "comment-pin <comment-rkey>",
		Short: "Pin, move, or unpin a pull request comment's commit",
		Long: `Pin a pull request comment to a commit, move its pin to another commit, or remove its pin.

Pass the comment's record key or its at:// URI. Supply --revision with a full 40- or 64-character commit SHA or a revision in the local checkout, or pass --unpin to remove the pin.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightWriteTemplate(cmd, termui.SlotChanged); err != nil {
				return err
			}
			ctx := cmd.Context()
			trimmedRevision := strings.TrimSpace(revision)
			if !unpin && trimmedRevision == "" {
				return errors.New("provide --revision or --unpin")
			}
			commentRef := strings.TrimSpace(args[0])
			var target backend.Target
			var err error
			if repository != "" || !strings.HasPrefix(commentRef, "at://") {
				target, err = termui.ResolveTargetFlag(ctx, repository, service)
				if err != nil {
					return err
				}
			}
			result, err := service.PinPullComment(ctx, app.PinPullCommentInput{
				Target:      target,
				Comment:     commentRef,
				Revision:    trimmedRevision,
				Unpin:       unpin,
				RepoDir:     revisionRepoDir(trimmedRevision),
				ExpectedCID: expectedCID,
			})
			if err != nil {
				return err
			}
			action := "pinned"
			if unpin {
				action = "unpinned"
			}
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), IsPull: true, WriteKind: "comment", WriteAction: action})
			return termui.OutputStatus(cmd, result, func(result *backend.UpdatedRecordResult) {
				if unpin {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Unpinned comment %s\n", result.Rkey)
					return
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Pinned comment %s\n", result.Rkey)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVarP(&revision, "revision", "r", "", "Pin comment to a commit (full 40- or 64-character SHA or local Git revision)")
	command.Flags().BoolVar(&unpin, "unpin", false, "Remove the comment's commit pin")
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject changes unless this record CID is current")
	command.MarkFlagsMutuallyExclusive("revision", "unpin")
	return command
}

func validateExplicitRevision(cmd *cobra.Command, revision string) error {
	if cmd.Flags().Changed("revision") && strings.TrimSpace(revision) == "" {
		return errors.New("--revision must not be empty")
	}
	return nil
}

func revisionRepoDir(revision string) string {
	if strings.TrimSpace(revision) == "" {
		return ""
	}
	dir, err := termui.Getwd()
	if err != nil {
		return ""
	}
	return dir
}

type pullCreateService interface {
	CreatePull(context.Context, app.CreatePullInput) (*backend.PRCreateResult, error)
	TargetFromCWD(context.Context) (backend.Target, error)
}

type prCreateOptions struct {
	title            string
	bodyText         string
	bodyFile         string
	fill             bool
	attachments      []string
	base             string
	head             string
	labels           []string
	repository       string
	sourceRepository string
	assignees        []string
}

func NewPRCreateCommand(service pullCreateService) *cobra.Command {
	var opts prCreateOptions
	searcher, _ := service.(termui.HandleSearcher)

	command := &cobra.Command{
		Use:   "create",
		Short: "Create a pull request from the current branch or jj bookmark",
		Long: `Create a pull request from the current Git or jj repository.

In a Git checkout, the current branch is the source branch. In a jj workspace,
tg detects the local bookmark on @ or its ancestors above the target branch
(disambiguating stacked bookmarks by skipping ones that already have open pull
requests). The origin remote and its default branch are the target. For a fork,
set --repo, --source-repo, and --base. Push the source branch or bookmark first;
tg submits published commits without pushing. The base selects the target branch
by name (including jj bookmark@remote syntax). tg uses its published tip; fetch
the target remote first so that commit is available locally.

Use --fill to populate the title and body from the last commit on the source
branch. Explicit --title, --body, or --body-file flags override the filled
values.

Without title, body, or --fill flags, tg opens your configured editor (editor
config, TG_EDITOR, VISUAL, or EDITOR). Write the title on the first line, leave
the second line blank, and write the body below it. Set --non-interactive or
TG_INTERACTIVE=never to disable opening an editor.

Pass --label (repeatable) to apply repository labels by exact name, key, or
definition AT-URI.

Use --assign with a handle, DID, or "me" (repeatable) to assign accounts at
creation time. Only the repository owner and collaborators can set assignees.

Attach local images (maximum 1,000,000 bytes each) or MP4 videos (maximum
5,000,000 bytes each) with repeatable --attach/-a flags. Attached files may be
referenced with ![alt](file) in bodies supplied via --body, --body-file, or
$EDITOR; unreferenced attachments and attachments paired with --fill are
appended to the end of the body.

Local Markdown images are also uploaded automatically (maximum 1,000,000 bytes
each) when the body is supplied via --body, --body-file, or the editor. Image
paths are relative to the body file, or the current directory when using --body
or the editor. Commit messages adopted via --fill are not scanned for local
files, and remote image URLs are left unchanged.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runPRCreate(cmd, service, opts)
		},
	}
	command.Flags().StringVarP(&opts.title, "title", "t", "", "Pull request title")
	command.Flags().StringVarP(&opts.bodyText, "body", "b", "", "Pull request body")
	command.Flags().StringVarP(&opts.bodyFile, "body-file", "F", "", "Read pull request body from file")
	command.MarkFlagsMutuallyExclusive("body", "body-file")
	command.Flags().BoolVar(&opts.fill, "fill", false, "Populate title and body from the last commit")
	command.Flags().StringArrayVarP(&opts.attachments, "attach", "a", nil, "Attach an image or MP4 video file (repeatable)")
	command.Flags().StringVarP(&opts.base, "base", "B", "", "Local or remote-tracking branch/bookmark selecting the target branch (supports bookmark@remote in jj); uses its published tip (required for forks)")
	command.Flags().StringVarP(&opts.head, "head", "H", "", "Source branch or jj bookmark (default: current branch or nearest jj bookmark)")
	command.Flags().StringArrayVar(&opts.labels, "label", nil, "Label name or key to apply (repeatable)")
	command.Flags().StringVarP(&opts.repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVar(&opts.sourceRepository, "source-repo", "", "Source repository as handle/repo")
	command.Flags().StringArrayVar(&opts.assignees, "assign", nil, "Assign account by handle, DID, or me (repeatable)")
	_ = command.RegisterFlagCompletionFunc("assign", termui.CompleteAssigneeFlagWith(searcher))
	return command
}

func runPRCreate(cmd *cobra.Command, service pullCreateService, opts prCreateOptions) error {
	if err := termui.PreflightWriteTemplate(cmd, termui.SlotCreated); err != nil {
		return err
	}
	ctx := cmd.Context()
	body, titleChanged, bodyChanged, openEditor, err := resolvePRCreateBody(cmd, opts)
	if err != nil {
		return err
	}
	repoDir, err := termui.Getwd()
	if err != nil {
		return err
	}
	target, err := termui.ResolveTargetFlag(ctx, opts.repository, service)
	if err != nil {
		return err
	}
	var source *backend.Target
	if parsedSource, ok, parseErr := parseOptionalTarget(opts.sourceRepository); parseErr != nil {
		return parseErr
	} else if ok {
		source = &parsedSource
	}

	title := opts.title
	var draftPath string
	if openEditor {
		draft, canceled, draftErr := editPRCreateDraft(cmd)
		if canceled || draftErr != nil {
			return draftErr
		}
		title, body, draftPath = draft.Title, draft.Body, draft.Path
	}

	result, createErr := service.CreatePull(ctx, app.CreatePullInput{
		RepoDir:     repoDir,
		ImageDir:    termui.BodyImageDir(opts.bodyFile),
		Attachments: opts.attachments,
		Title:       title,
		TitleSet:    titleChanged,
		Body:        body,
		BodySet:     bodyChanged,
		Fill:        opts.fill,
		Base:        opts.base,
		Head:        opts.head,
		Labels:      opts.labels,
		Target:      target,
		Source:      source,
		Assignees:   opts.assignees,
	})
	termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), IsPull: true, WriteKind: "pull request", WriteAction: "created"})
	return finishPRCreate(cmd, result, draftPath, createErr)
}

func resolvePRCreateBody(cmd *cobra.Command, opts prCreateOptions) (string, bool, bool, bool, error) {
	body, err := termui.CommandBody(opts.bodyText, opts.bodyFile)
	if err != nil {
		return "", false, false, false, err
	}
	titleChanged := cmd.Flags().Changed("title")
	bodyChanged := cmd.Flags().Changed("body") || cmd.Flags().Changed("body-file")
	openEditor := !titleChanged && !bodyChanged && !opts.fill
	if !titleChanged && !opts.fill && !openEditor {
		return "", false, false, false, errors.New("provide --title or --fill when --body or --body-file is used")
	}
	if openEditor {
		if err = termui.RequireInteractiveEditor(cmd, "provide --title (and optionally --body or --body-file)"); err != nil {
			return "", false, false, false, err
		}
	}
	return body, titleChanged, bodyChanged, openEditor, nil
}

func parseOptionalTarget(repository string) (backend.Target, bool, error) {
	if repository == "" {
		return backend.Target{}, false, nil
	}
	parsed, err := backend.ParseTarget(repository)
	if err != nil {
		return backend.Target{}, false, err
	}
	return parsed, true, nil
}

func editPRCreateDraft(cmd *cobra.Command) (titledDraft, bool, error) {
	ui := termui.UISettingsFromCommand(cmd)
	draft, err := editTitledDraftWithEditor(cmd.Context(), ui.Editor, "pull request", "tg-pull-request-*.md", titledDraftTemplate, cmd.InOrStdin(), editorOutputWriter(cmd), cmd.ErrOrStderr())
	if errors.Is(err, ErrTitledDraftCanceled) {
		if !termui.IsQuiet(cmd) {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Pull request creation canceled.")
		}
		return titledDraft{}, true, nil
	}
	if err != nil {
		return titledDraft{}, false, err
	}
	return draft, false, nil
}

func finishPRCreate(cmd *cobra.Command, result *backend.PRCreateResult, draftPath string, createErr error) error {
	// A failed submission can leave a ticket behind; report it before the error.
	if result != nil {
		if outputErr := termui.Output(cmd, result, func(created *backend.PRCreateResult) { renderPullCreate(cmd, created) }); outputErr != nil {
			return errors.Join(createErr, outputErr)
		}
	}
	if createErr != nil {
		if draftPath != "" {
			return fmt.Errorf("%w; draft saved to %s", createErr, draftPath)
		}
		return createErr
	}
	if draftPath != "" {
		removeTitledDraft(draftPath, "pull request", termui.CommandWarningWriter(cmd))
	}
	return nil
}

func renderPullCreate(cmd *cobra.Command, created *backend.PRCreateResult) {
	switch created.PatchStatus {
	case backend.PatchRejected:
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Created ticket %s, but its patch was rejected; remove or reuse the ticket before retrying\n", created.URI)
	case backend.PatchUnknown:
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Created ticket %s, but its patch may not have been saved; inspect it before retrying\n", created.URI)
	default:
		if !termui.IsQuiet(cmd) {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Created pull request %s (%s -> %s)\n", created.URI, created.Head, created.Base)
		}
	}
}

type pullDeleteService interface {
	termui.CwdTargetResolver
	DeletePull(context.Context, app.DeletePullInput) (*backend.TicketDeleteResult, error)
}

func NewPRDeleteCommand(service pullDeleteService) *cobra.Command {
	var confirm, force bool
	var repository, expectedCID string

	command := &cobra.Command{
		Use:     "delete <record-key|url|at-uri>",
		Aliases: []string{"rm"},
		Short:   "Delete a pull request",
		Long: `Permanently delete a pull request record from the repository's Knot.

Accepts a record key, Tangled web URL, or at:// URI. Deletion cannot be undone
and requires repository owner or collaborator permissions. Pass --yes to confirm
permanent deletion. Merged pull requests also require --force. When using
--via knot, pass a repository DID (did:plc:...) with --repo or an at:// URI.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightWriteTemplate(cmd, termui.SlotDeleted); err != nil {
				return err
			}
			if !confirm {
				return errors.New("pass --yes to confirm deletion")
			}
			if cmd.Flags().Changed("expected-cid") && strings.TrimSpace(expectedCID) == "" {
				return errors.New("--expected-cid must not be empty")
			}
			ctx := cmd.Context()
			target, rkey, err := termui.ResolveTicketFlag(ctx, repository, args[0], backend.TicketKindPull, service)
			if err != nil {
				return err
			}
			result, err := service.DeletePull(ctx, app.DeletePullInput{
				Target:      target,
				Rkey:        rkey,
				ExpectedCID: expectedCID,
				Force:       force,
			})
			if err != nil {
				return err
			}
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), IsPull: true, WriteKind: "pull request", WriteAction: "deleted"})
			return termui.OutputStatus(cmd, result, func(result *backend.TicketDeleteResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted pull request %s\n", result.Rkey)
			})
		},
	}
	command.Flags().BoolVar(&confirm, "yes", false, "Confirm permanent pull request deletion")
	command.Flags().BoolVar(&force, "force", false, "Allow deleting a merged pull request")
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject deletion unless this record CID is current")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repository DID (did:plc:...)")
	return command
}

func newPRDiffCommand(service *app.Service) *cobra.Command {
	var repository string

	command := &cobra.Command{
		Use:   "diff <record-key|url|at-uri>",
		Short: "Print the latest patch for a pull request",
		Long: `Print the latest unified diff patch for a pull request identified by record key,
Tangled web URL, or at:// URI.

On a terminal, human output is piped through diff-pager (or pager when
diff-pager is unset). Use --diff-pager, TG_DIFF_PAGER, or --no-pager to
control paging.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			target, rkey, err := termui.ResolveTicketFlag(ctx, repository, args[0], backend.TicketKindPull, service)
			if err != nil {
				return err
			}
			patch, err := service.PullPatch(ctx, target, rkey)
			if err != nil {
				return err
			}
			return writePRDiff(cmd, patch.Patch)
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	return command
}

func writePRDiff(cmd *cobra.Command, patch []byte) error {
	mode, err := termui.ResolveOutputMode(cmd)
	if err != nil {
		return err
	}
	if mode.Kind != termui.OutputHuman {
		var writeErr error
		if outErr := termui.Output(cmd, backend.PullDiffResult{Patch: string(patch)}, func(diff backend.PullDiffResult) {
			if wErr := renderPatchDiff(cmd.OutOrStdout(), []byte(diff.Patch)); wErr != nil {
				writeErr = fmt.Errorf("write patch: %w", wErr)
			}
		}); outErr != nil {
			return outErr
		}
		return writeErr
	}
	ui := termui.UISettingsFromCommand(cmd)
	if ui.DiffPager.Enabled() && termui.IsTerminalWriter(cmd.OutOrStdout()) {
		payload := patch
		if !ui.DiffPagerExplicit {
			buf := termui.NewTerminalBuffer(cmd.OutOrStdout())
			if err := renderPatchDiff(buf, patch); err != nil {
				return fmt.Errorf("write patch: %w", err)
			}
			payload = buf.Bytes()
		}
		return termui.WriteDiffOutput(cmd, payload)
	}
	if err := renderPatchDiff(cmd.OutOrStdout(), patch); err != nil {
		return fmt.Errorf("write patch: %w", err)
	}
	return nil
}

func renderPatchDiff(writer io.Writer, patch []byte) error {
	caps := termui.DetectTerminalCaps(writer)
	if !caps.ColorEnabled {
		_, err := writer.Write(patch)
		return err
	}
	theme := termui.NewTheme(caps)
	return termui.WriteStyledWithCaps(writer, caps, colorizePatchDiff(string(patch), theme))
}

func colorizePatchDiff(raw string, theme termui.UITheme) string {
	if !theme.Caps.ColorEnabled || raw == "" {
		return raw
	}
	var out strings.Builder
	out.Grow(len(raw) * 2)
	var state diffColorState
	for raw != "" {
		line, rest, hasNewline := strings.Cut(raw, "\n")
		suffix := ""
		if hasNewline {
			suffix = "\n"
		}
		cr := ""
		if strings.HasSuffix(line, "\r") {
			cr = "\r"
			line = strings.TrimSuffix(line, "\r")
		}
		out.WriteString(state.styleLine(line, theme))
		out.WriteString(cr)
		out.WriteString(suffix)
		raw = rest
	}
	return out.String()
}

type diffColorState struct {
	oldRemaining int
	newRemaining int
}

func (s *diffColorState) inHunk() bool {
	return s.oldRemaining > 0 || s.newRemaining > 0
}

func (s *diffColorState) styleLine(line string, theme termui.UITheme) string {
	if strings.HasPrefix(line, "diff --git ") {
		s.oldRemaining = 0
		s.newRemaining = 0
		return theme.DiffHeader.Render(line)
	}
	if s.inHunk() {
		return s.styleHunkLine(line, theme)
	}
	if oldCount, newCount, ok := parseUnifiedHunkCounts(line); ok {
		s.oldRemaining = oldCount
		s.newRemaining = newCount
		return theme.DiffHunk.Render(line)
	}
	if isDiffHeaderLine(line) {
		return theme.DiffHeader.Render(line)
	}
	return line
}

func (s *diffColorState) styleHunkLine(line string, theme termui.UITheme) string {
	switch {
	case strings.HasPrefix(line, "+"):
		s.newRemaining = max(0, s.newRemaining-1)
		return theme.DiffAdded.Render(line)
	case strings.HasPrefix(line, "-"):
		s.oldRemaining = max(0, s.oldRemaining-1)
		return theme.DiffRemoved.Render(line)
	case strings.HasPrefix(line, `\ `):
		return line
	default:
		s.oldRemaining = max(0, s.oldRemaining-1)
		s.newRemaining = max(0, s.newRemaining-1)
		return line
	}
}

func isDiffHeaderLine(line string) bool {
	for _, prefix := range []string{
		"diff --git ",
		"index ",
		"--- ",
		"+++ ",
		"new file mode ",
		"deleted file mode ",
		"old mode ",
		"new mode ",
		"similarity index ",
		"rename from ",
		"rename to ",
		"Binary files ",
	} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

func parseUnifiedHunkCounts(line string) (oldCount, newCount int, ok bool) {
	rest, found := strings.CutPrefix(line, "@@ -")
	if !found {
		return 0, 0, false
	}
	header, _, found := strings.Cut(rest, " @@")
	if !found {
		return 0, 0, false
	}
	oldPart, newPart, found := strings.Cut(header, " +")
	if !found {
		return 0, 0, false
	}
	oldCount, ok = parseHunkRangeCount(oldPart)
	if !ok {
		return 0, 0, false
	}
	newCount, ok = parseHunkRangeCount(newPart)
	if !ok {
		return 0, 0, false
	}
	return oldCount, newCount, true
}

func parseHunkRangeCount(part string) (int, bool) {
	startStr, countStr, hasCount := strings.Cut(part, ",")
	if _, err := strconv.Atoi(startStr); err != nil {
		return 0, false
	}
	if !hasCount {
		return 1, true
	}
	count, err := strconv.Atoi(countStr)
	if err != nil || count < 0 {
		return 0, false
	}
	return count, true
}

func newPRListCommand(service *app.Service) *cobra.Command {
	var flags ListFlags
	command := &cobra.Command{
		Use:   "list [handle/repo]",
		Short: "List pull requests",
		Long: `List pull requests for a repository.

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
			result, err := service.ListPulls(ctx, target, options)
			if err != nil {
				return err
			}
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), IsPull: true})
			return termui.OutputWithMarkdownPaged(cmd, result, func(w io.Writer, result *backend.ItemListResult) error {
				err := termui.RenderItemListMarkdown(w, result.Items, columns, "No pull requests found.")
				termui.RenderCommandRecordWarnings(cmd, result.Warnings)
				return err
			}, func(result *backend.ItemListResult) {
				out := cmd.OutOrStdout()
				avatars := termui.LoadAvatarsForWriter(ctx, service, out, termui.ItemAuthorDIDs(result.Items))
				avatars.Transmit(out)
				termui.RenderListWithColumnsAndAvatars(out, result.Items, columns, avatars, "No pull requests found.")
				if !termui.IsQuiet(cmd) {
					termui.RenderListSummaryFooter(out, result, true)
				}
				termui.RenderCommandRecordWarnings(cmd, result.Warnings)
			})
		},
	}
	flags.add(command, service, "open, closed, or merged")
	return command
}

func newPRMarkMergedCommand(service *app.Service) *cobra.Command {
	var repository, expectedCID string
	command := &cobra.Command{
		Use:   "mark-merged <record-key|url|at-uri>",
		Short: "Record an existing manual merge",
		Long:  "Record a pull request as manually merged. Accepts a record key, Tangled web URL, or at:// URI. The code must already be integrated. This only updates the pull request status.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightWriteTemplate(cmd, termui.SlotChanged); err != nil {
				return err
			}
			target, rkey, err := termui.ResolveTicketFlag(cmd.Context(), repository, args[0], backend.TicketKindPull, service)
			if err != nil {
				return err
			}
			result, err := service.MarkPullMerged(cmd.Context(), app.MarkPullMergedInput{Target: target, Rkey: rkey, ExpectedCID: expectedCID})
			if err != nil {
				return err
			}
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), IsPull: true, WriteKind: "pull request", WriteAction: "merged"})
			return termui.OutputStatus(cmd, result, func(result *backend.StateResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Pull request %s recorded as merged\n", result.Rkey)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject changes unless this record CID is current")
	return command
}

type pullMergeService interface {
	termui.CwdTargetResolver
	MergePull(context.Context, app.MergePullInput) (*backend.MergePullResult, error)
}

func newPRMergeCommand(service pullMergeService) *cobra.Command {
	var repository, message, authorRaw string
	var mergeFlag, squashFlag, rebaseFlag bool

	command := &cobra.Command{
		Use:   "merge <record-key|url|at-uri>",
		Short: "Merge a pull request",
		Long:  "Merge a pull request into its target branch. Accepts a record key, Tangled web URL, or at:// URI. Creates a merge commit by default; pass --squash or --rebase to choose another strategy.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightWriteTemplate(cmd, termui.SlotChanged); err != nil {
				return err
			}
			style, msg, author, err := parseMergeOptions(cmd, mergeFlag, squashFlag, rebaseFlag, message, authorRaw)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			target, rkey, err := termui.ResolveTicketFlag(ctx, repository, args[0], backend.TicketKindPull, service)
			if err != nil {
				return err
			}
			result, err := service.MergePull(ctx, app.MergePullInput{
				Target:  target,
				Rkey:    rkey,
				Style:   style,
				Message: msg,
				Author:  author,
			})
			if err != nil {
				return err
			}
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), IsPull: true, WriteKind: "pull request", WriteAction: "merged"})
			return termui.OutputStatus(cmd, result, func(result *backend.MergePullResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Pull request %s merged\n", result.Rkey)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().BoolVar(&mergeFlag, "merge", false, "Create a merge commit (default)")
	command.Flags().BoolVar(&squashFlag, "squash", false, "Squash commits into one commit")
	command.Flags().BoolVar(&rebaseFlag, "rebase", false, "Rebase commits onto the target branch")
	command.Flags().StringVarP(&message, "message", "m", "", "Commit message for merge or squash commits; pass - to read from stdin (default: Merge pull request #<rkey> and the PR title)")
	command.Flags().StringVar(&authorRaw, "author", "", `Author for merge or squash commits in "Name <email>" format (default: the knot's committer)`)
	return command
}

func parseMergeOptions(cmd *cobra.Command, mergeFlag, squashFlag, rebaseFlag bool, message, authorRaw string) (app.MergeStyle, string, *app.MergeAuthor, error) {
	style, err := selectedMergeStyle(mergeFlag, squashFlag, rebaseFlag)
	if err != nil {
		return "", "", nil, err
	}
	if style == app.MergeStyleRebase {
		if cmd.Flags().Changed("message") {
			return "", "", nil, errors.New("--message cannot be used with --rebase")
		}
		if cmd.Flags().Changed("author") {
			return "", "", nil, errors.New("--author cannot be used with --rebase")
		}
		return style, "", nil, nil
	}
	if cmd.Flags().Changed("message") && message == "-" {
		message, err = readMergeMessageStdin(cmd.InOrStdin())
		if err != nil {
			return "", "", nil, err
		}
	}
	var author *app.MergeAuthor
	if cmd.Flags().Changed("author") {
		author, err = app.ParseMergeAuthor(authorRaw)
		if err != nil {
			return "", "", nil, err
		}
	}
	return style, message, author, nil
}

func selectedMergeStyle(mergeFlag, squashFlag, rebaseFlag bool) (app.MergeStyle, error) {
	selected := 0
	style := app.MergeStyleMerge
	if mergeFlag {
		selected++
		style = app.MergeStyleMerge
	}
	if squashFlag {
		selected++
		style = app.MergeStyleSquash
	}
	if rebaseFlag {
		selected++
		style = app.MergeStyleRebase
	}
	if selected > 1 {
		return "", errors.New("--merge, --squash, and --rebase cannot be used together")
	}
	return style, nil
}

func readMergeMessageStdin(reader io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(reader, app.MaxMergeCommitMessageBytes+1))
	if err != nil {
		return "", fmt.Errorf("read merge message from stdin: %w", err)
	}
	if len(data) > app.MaxMergeCommitMessageBytes {
		return "", fmt.Errorf("commit message exceeds %d bytes", app.MaxMergeCommitMessageBytes)
	}
	return strings.TrimRightFunc(string(data), unicode.IsSpace), nil
}

type pullUpdateService interface {
	termui.CwdTargetResolver
	UpdatePullRound(context.Context, app.UpdatePullRoundInput) (*backend.PRUpdateResult, error)
}

type prUpdateOptions struct {
	base             string
	head             string
	repository       string
	sourceRepository string
	sourceBranch     string
	after            string
}

func NewPRUpdateCommand(service pullUpdateService) *cobra.Command {
	var opts prUpdateOptions

	command := &cobra.Command{
		Use:   "update [record-key|url|at-uri]",
		Short: "Submit a new round for a pull request",
		Long: `Submit a new immutable patch round for an open pull request.

Accepts a record key, Tangled web URL, or at:// URI. Push the commits first; tg
does not push automatically.

Without a record key, tg infers the open pull request for the current Git
branch and push repository (pass --source-repo to override fork detection).

By default, --head uses the published tip of the source branch and --base
computes the merge base with the pull request's target branch. Override either
with a full 40- or 64-character commit hash or a revision in the current Git
or jj checkout (such as HEAD, HEAD~1, @-, or a jj bookmark).

Use --source-branch to set the branch containing the head commit (default: the
latest round's source branch unless --source-repo is changed). Use --after to
perform a client-side pre-submit snapshot check requiring the latest observed
patch version to match a 0-based decimal index (0 is the first patch,
roundCount - 1 is the latest).`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var rkey string
			if len(args) == 1 {
				if strings.TrimSpace(args[0]) == "" {
					return errors.New("pull request record key must not be empty")
				}
				rkey = args[0]
			}
			return runPRUpdate(cmd, service, opts, rkey)
		},
	}
	command.Flags().StringVarP(&opts.repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVar(&opts.sourceRepository, "source-repo", "", "Source repository as handle/repo (default: latest round's source repo)")
	command.Flags().StringVar(&opts.sourceBranch, "source-branch", "", "Branch or jj bookmark containing the head commit (default: latest round's source branch)")
	command.Flags().StringVarP(&opts.head, "head", "H", "", "Head commit hash or local Git/jj revision (default: published tip of the source branch)")
	command.Flags().StringVarP(&opts.base, "base", "B", "", "Base commit hash or local Git/jj revision (default: merge base with target branch)")
	command.Flags().StringVar(&opts.after, "after", "", "Only update if the latest observed patch version matches this 0-based decimal index")
	return command
}

func runPRUpdate(cmd *cobra.Command, service pullUpdateService, opts prUpdateOptions, rkey string) error {
	if err := termui.PreflightWriteTemplate(cmd, termui.SlotChanged); err != nil {
		return err
	}
	if err := validatePRUpdateTextFlags(cmd, opts); err != nil {
		return err
	}
	after, hasAfter, err := parsePRUpdateAfter(cmd, opts.after)
	if err != nil {
		return err
	}
	var afterVersion *int
	if hasAfter {
		afterVersion = &after
	}
	repoDir, err := termui.Getwd()
	if err != nil {
		return err
	}
	target, resolvedRkey, err := termui.ResolveOptionalPullTarget(cmd.Context(), opts.repository, rkey, service)
	if err != nil {
		return err
	}
	var source *backend.Target
	if parsedSource, ok, parseErr := parseOptionalTarget(opts.sourceRepository); parseErr != nil {
		return parseErr
	} else if ok {
		source = &parsedSource
	}
	result, err := service.UpdatePullRound(cmd.Context(), app.UpdatePullRoundInput{
		Target:       target,
		Source:       source,
		SourceBranch: opts.sourceBranch,
		Head:         opts.head,
		Base:         opts.base,
		After:        afterVersion,
		RepoDir:      repoDir,
		Rkey:         resolvedRkey,
	})
	if err != nil {
		return err
	}
	termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), IsPull: true, WriteKind: "pull request", WriteAction: "updated"})
	return termui.Output(cmd, result, func(*backend.PRUpdateResult) {})
}

func validatePRUpdateTextFlags(cmd *cobra.Command, opts prUpdateOptions) error {
	if cmd.Flags().Changed("head") && strings.TrimSpace(opts.head) == "" {
		return errors.New("--head must not be empty")
	}
	if cmd.Flags().Changed("base") && strings.TrimSpace(opts.base) == "" {
		return errors.New("--base must not be empty")
	}
	if cmd.Flags().Changed("source-branch") && strings.TrimSpace(opts.sourceBranch) == "" {
		return errors.New("--source-branch must not be empty")
	}
	return nil
}

func parsePRUpdateAfter(cmd *cobra.Command, raw string) (int, bool, error) {
	if !cmd.Flags().Changed("after") {
		return 0, false, nil
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.HasPrefix(trimmed, "+") {
		return 0, false, fmt.Errorf("invalid --after value %q: must be a non-negative base-10 integer", raw)
	}
	value, err := strconv.Atoi(trimmed)
	if err != nil {
		return 0, false, fmt.Errorf("invalid --after value %q: must be a non-negative base-10 integer", raw)
	}
	if value < 0 {
		return 0, false, errors.New("--after must be 0 or greater")
	}
	return value, true, nil
}

func newPRCloseCommand(service *app.Service) *cobra.Command {
	return newPRStateCommand(service, "close", "closed")
}

func newPRReopenCommand(service *app.Service) *cobra.Command {
	return newPRStateCommand(service, "reopen", "open")
}

type pullEditService interface {
	termui.CwdTargetResolver
	ViewPull(context.Context, backend.Target, string, ...app.ViewOptions) (*backend.ViewResult, error)
	EditPull(context.Context, app.EditTicketInput) (*backend.UpdatedRecordResult, error)
}

func NewPREditCommand(service pullEditService) *cobra.Command {
	var titleText, bodyText, repository, expectedCID string
	var attachments []string
	var labels backend.LabelEditInput

	command := &cobra.Command{
		Use:   "edit <record-key|url|at-uri>",
		Short: "Edit a pull request",
		Long: `Edit a pull request's title, body, attachments, or labels. Accepts a record key,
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
				return editTicketInEditor(cmd, "pull request", backend.TicketKindPull, "tg-pull-request-*.md", repository, args[0], expectedCID, service, service.ViewPull, service.EditPull)
			}
			target, rkey, err := termui.ResolveTicketFlag(cmd.Context(), repository, args[0], backend.TicketKindPull, service)
			if err != nil {
				return err
			}
			result, err := service.EditPull(cmd.Context(), app.EditTicketInput{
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
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), IsPull: true, WriteKind: "pull request", WriteAction: "edited"})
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

func newPRStateCommand(service *app.Service, use, status string) *cobra.Command {
	var repository, expectedCID string

	command := &cobra.Command{
		Use:   use + " <record-key|url|at-uri>",
		Short: use + " a pull request",
		Long:  use + " a pull request identified by record key, Tangled web URL, or at:// URI.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightWriteTemplate(cmd, termui.SlotChanged); err != nil {
				return err
			}
			ctx := cmd.Context()
			target, rkey, err := termui.ResolveTicketFlag(ctx, repository, args[0], backend.TicketKindPull, service)
			if err != nil {
				return err
			}
			result, err := service.SetPullState(ctx, target, rkey, status, expectedCID)
			if err != nil {
				return fmt.Errorf("%s pull request: %w", use, err)
			}
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), IsPull: true, WriteKind: "pull request", WriteAction: termui.TicketStateAction(use, status)})
			return termui.OutputStatus(cmd, result, func(result *backend.StateResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Pull request %s %s\n", result.Rkey, result.State)
			})
		},
	}
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject changes unless this record CID is current")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	return command
}

type prViewService interface {
	termui.CwdTargetResolver
	ViewPull(context.Context, backend.Target, string, ...app.ViewOptions) (*backend.ViewResult, error)
	PullWebURL(context.Context, backend.Target, string, ...app.ViewOptions) (string, error)
}

func newPRViewCommand(service prViewService) *cobra.Command {
	var repository, sourceRepository string
	var showComments bool
	var showChecks bool
	var openWeb bool

	command := &cobra.Command{
		Use:   "view [record-key|url|at-uri]",
		Short: "View a pull request",
		Long: `View a pull request by its record key, Tangled web URL, or at:// URI.

Without a record key, tg infers the open pull request for the current Git
branch and checkout repository (or --source-repo for forks). When a URL or
at:// URI is given, tg resolves the repository from it and rejects conflicting
--repo values. Without --repo or a repository-qualified reference, tg uses the
origin remote in the current directory. Pass --web to open the pull request in
your browser instead of printing it. To open an individual comment in your
browser, use "tg browse --comment <record-key | at://...>".`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPRView(cmd, args, service, prViewFlags{
				repository:       repository,
				sourceRepository: sourceRepository,
				showComments:     showComments,
				showChecks:       showChecks,
				openWeb:          openWeb,
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVar(&sourceRepository, "source-repo", "", "Source repository as handle/repo when inferring a fork pull request")
	command.Flags().BoolVarP(&showComments, "comments", "c", false, "Show comments on the pull request")
	command.Flags().BoolVar(&showChecks, "checks", false, "Show CI pipelines for the pull request")
	command.Flags().BoolVarP(&openWeb, "web", "w", false, "Open the pull request in your browser")
	return command
}

type prViewFlags struct {
	repository       string
	sourceRepository string
	showComments     bool
	showChecks       bool
	openWeb          bool
}

func runPRView(cmd *cobra.Command, args []string, service prViewService, flags prViewFlags) error {
	if flags.openWeb {
		if err := rejectWebOutputConflict(cmd); err != nil {
			return err
		}
	}
	ctx := cmd.Context()
	rkey, repoDir, err := optionalPullRecordKey(args)
	if err != nil {
		return err
	}
	source, err := parseOptionalViewSource(rkey, flags.sourceRepository)
	if err != nil {
		return err
	}
	target, resolvedRkey, err := termui.ResolveOptionalPullTarget(ctx, flags.repository, rkey, service)
	if err != nil {
		return err
	}
	if flags.openWeb {
		targetURL, urlErr := service.PullWebURL(ctx, target, resolvedRkey, app.ViewOptions{
			RepoDir: repoDir,
			Source:  source,
		})
		if urlErr != nil {
			return urlErr
		}
		return openInBrowser(cmd, targetURL)
	}
	termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: target.String(), IsPull: true, ShowComments: flags.showComments, ShowChecks: flags.showChecks})
	fetchComments := flags.showComments ||
		termui.TemplateUsesField(cmd, termui.SlotTicketView, "Ticket", "comments") ||
		termui.TemplateUsesField(cmd, termui.SlotTicketView, "Ticket", "comment_count")
	fetchChecks := flags.showChecks || termui.TemplateUsesField(cmd, termui.SlotTicketView, "Ticket", "pipelines")
	view, err := service.ViewPull(ctx, target, resolvedRkey, app.ViewOptions{
		Comments: fetchComments,
		Checks:   fetchChecks,
		RepoDir:  repoDir,
		Source:   source,
	})
	if err != nil {
		return err
	}
	return termui.OutputPaged(cmd, view, func(view *backend.ViewResult) {
		out := cmd.OutOrStdout()
		fetcher, _ := service.(termui.AvatarFetcher)
		avatars := termui.LoadAvatarsForWriter(ctx, fetcher, out, ticketViewAvatarDIDs(view, flags.showComments))
		avatars.Transmit(out)
		renderPRView(out, view, avatars, flags.showChecks, flags.showComments)
	})
}

func renderPRView(out io.Writer, view *backend.ViewResult, avatars *termui.AvatarSet, showChecks, showComments bool) {
	theme := termui.ThemeFor(out)
	branch := view.SourceBranch + " → " + view.TargetBranch
	round := strconv.Itoa(view.RoundCount)
	if view.Head != "" {
		round += fmt.Sprintf(" (head %.7s)", view.Head)
	}
	plainFields := []termui.DetailField{
		{Label: "Title", Value: view.Title},
		{Label: "Status", Value: view.State},
		{Label: "Author", Value: view.Author.Handle},
		{Label: "Created", Value: termui.LocalTimestamp(view.CreatedAt)},
		{Label: "Branch", Value: branch},
		{Label: "Round", Value: round},
	}
	fields := []termui.DetailField{
		{Label: "Branch", Value: branch},
		{Label: "Round", Value: round},
	}
	if assignees := termui.AssigneeNames(view.Assignees); assignees != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Assignees", Value: assignees})
		fields = append(fields, termui.DetailField{Label: "Assignees", Value: assignees})
	}
	if labels := termui.LabelNames(view.Labels); labels != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Labels", Value: labels})
	}
	authorMeta := view.Author.Handle
	if avatars.Has(view.Author.DID) {
		authorMeta = avatars.Prefix(view.Author.DID, theme.Muted.Render(termui.SanitizeTerminalText(view.Author.Handle)))
	}
	termui.RenderDetailDocument(out, termui.DetailDocument{
		Title:       view.Title,
		Identifier:  "#" + view.Rkey,
		State:       view.State,
		Meta:        []string{authorMeta, termui.LocalTimestamp(view.CreatedAt)},
		Fields:      fields,
		Labels:      view.Labels,
		Body:        view.Body,
		PlainFields: plainFields,
	})
	if len(view.Rounds) > 1 {
		renderPatchRounds(out, view.Rounds)
	}
	if showChecks {
		renderPullChecksSection(out, view.Pipelines)
	}
	if showComments {
		renderTicketCommentsWithAvatars(out, view.Comments, avatars)
	}
}

func optionalPullRecordKey(args []string) (rkey, repoDir string, err error) {
	if len(args) == 1 {
		if strings.TrimSpace(args[0]) == "" {
			return "", "", errors.New("pull request record key must not be empty")
		}
		return args[0], "", nil
	}
	repoDir, err = termui.Getwd()
	if err != nil {
		return "", "", err
	}
	return "", repoDir, nil
}

func parseOptionalViewSource(rkey, sourceRepository string) (*backend.Target, error) {
	parsedSource, ok, err := parseOptionalTarget(sourceRepository)
	if err != nil || !ok {
		return nil, err
	}
	if rkey != "" {
		return nil, errors.New("--source-repo is only used when omitting the pull request record key")
	}
	return &parsedSource, nil
}

func renderPatchRounds(writer io.Writer, rounds []backend.PatchRound) {
	caps := termui.DetectTerminalCaps(writer)
	if caps.RichLayout() {
		theme := termui.NewTheme(caps)
		_ = termui.WriteStyledWithCaps(writer, caps, "\n"+theme.Heading.Render(fmt.Sprintf("Rounds (%d)", len(rounds)))+"\n")
	} else {
		_, _ = fmt.Fprintf(writer, "\nRounds (%d):\n", len(rounds))
	}
	header := []string{"ROUND", "BASE", "HEAD", "BRANCH", "CREATED"}
	rows := make([][]string, 0, len(rounds))
	for i, round := range rounds {
		rows = append(rows, []string{
			strconv.Itoa(i + 1),
			termui.ShortCommit(round.Base),
			termui.ShortCommit(round.Head),
			round.SourceBranch,
			termui.ShortDate(round.CreatedAt),
		})
	}
	if caps.RichLayout() {
		termui.RenderTerminalTable(writer, header, rows, termui.NewTheme(caps))
		return
	}
	termui.RenderPlainTable(writer, header, rows)
}

func renderPullChecksSection(writer io.Writer, pipelines []backend.Pipeline) {
	caps := termui.DetectTerminalCaps(writer)
	if caps.RichLayout() {
		theme := termui.NewTheme(caps)
		suffix := "\n"
		if len(pipelines) == 0 {
			suffix = "\n\n"
		}
		_ = termui.WriteStyledWithCaps(writer, caps, "\n"+theme.Heading.Render("Checks")+suffix)
	} else {
		_, _ = fmt.Fprintln(writer, "\nChecks:")
	}
	RenderPipelineList(writer, pipelines)
}

type pullWatchService interface {
	TargetFromCWD(context.Context) (backend.Target, error)
	WatchPullBatch(context.Context, backend.PullWatchInput) (*backend.PullWatchResult, error)
}

func NewPRWatchCommand(service pullWatchService) *cobra.Command {
	var repository, cursor string
	var interval, timeout time.Duration
	var batch bool
	var maxEvents, maxBytes int
	command := &cobra.Command{
		Use: "watch <record-key|url|at-uri>", Short: "Watch pull request activity",
		Long: `Watch pull request records, discussion, patch rounds, and Spindle workflow changes.

Accepts a record key, Tangled web URL, or at:// URI.

JSON output is one event per line. Each event includes a continuation cursor.
Use --batch for one bounded JSON result containing events and a cursor, suitable
for MCP callers. Resume with --cursor on the same host and state directory.

The initial snapshot discovers current items. For public repositories, subsequent
ticket, patch round, comment, reaction, and attestation events stream live over
Jetstream (configured via --jetstream / TG_JETSTREAM, empty to disable), while
Spindle CI status polls on --interval. Private repositories and Jetstream outages
fall back automatically to Bobbin and Knot polling (note that polling cannot
discover new reactions or attestations during a Jetstream outage; those rely on
stream replay after recovery). Logs are available separately through pipeline
logs. Collection runs only while this command runs.

Sessions expire after seven days and retain at most 16 MiB each, with 32 sessions
per state directory. Errors and source coverage appear in structured output.
An oversized event leaves the cursor unchanged; increase --max-bytes to retry.

Without --repo or a repository-qualified reference, tg uses the origin remote in the current directory.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, rkey, err := termui.ResolveTicketFlag(cmd.Context(), repository, args[0], backend.TicketKindPull, service)
			if err != nil {
				return err
			}
			input := backend.PullWatchInput{Target: target, Rkey: rkey, Cursor: cursor, Timeout: timeout, Interval: interval, MaxEvents: maxEvents, MaxBytes: maxBytes}
			if batch {
				return runPRWatchBatch(cmd, service, input)
			}
			return runPRWatchStream(cmd, service, input)
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVar(&cursor, "cursor", "", "Resume a retained watch session")
	command.Flags().BoolVar(&batch, "batch", false, "Return one bounded result instead of streaming")
	command.Flags().DurationVar(&interval, "interval", 5*time.Second, "Minimum time between observations")
	command.Flags().DurationVar(&timeout, "timeout", 20*time.Second, "Maximum collection time per batch (up to 1m)")
	command.Flags().IntVar(&maxEvents, "max-events", 100, "Maximum events per batch (up to 10000)")
	command.Flags().IntVar(&maxBytes, "max-bytes", 1<<20, "Maximum encoded event bytes per batch (up to 16777216)")
	return command
}

func runPRWatchBatch(cmd *cobra.Command, service pullWatchService, input backend.PullWatchInput) error {
	result, err := service.WatchPullBatch(cmd.Context(), input)
	if err != nil {
		return err
	}
	return termui.Output(cmd, result, func(result *backend.PullWatchResult) {
		for _, event := range result.Events {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s %s %s\n", event.ObservedAt, event.Type, event.Source)
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Cursor: %s\n", result.Cursor)
	})
}

func runPRWatchStream(cmd *cobra.Command, service pullWatchService, input backend.PullWatchInput) error {
	mode, err := termui.ResolveOutputMode(cmd)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(cmd.OutOrStdout())
	for {
		result, err := service.WatchPullBatch(cmd.Context(), input)
		if err != nil {
			return err
		}
		if err = writePRWatchEvents(cmd, encoder, result.Events, mode); err != nil {
			return err
		}
		if err = checkPRWatchErrors(result); err != nil {
			return err
		}
		input.Cursor = result.Cursor
	}
}

func writePRWatchEvents(cmd *cobra.Command, encoder *json.Encoder, events []backend.PullWatchEvent, mode termui.ResolvedOutputMode) error {
	for _, event := range events {
		var err error
		switch mode.Kind {
		case termui.OutputJSON:
			err = encoder.Encode(event)
		case termui.OutputMarkdown:
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "- %s **%s** (%s) %s\n", termui.MarkdownCode(event.ObservedAt), event.Type, termui.MarkdownCode(event.Source), termui.MarkdownCode(string(event.Data)))
		case termui.OutputTemplate:
			if mode.Inline {
				err = termui.RenderDynamicInlineTemplate(cmd, mode, event, termui.TemplateMeta{})
			} else {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s %s %s %s\n", event.ObservedAt, event.Type, event.Source, event.Data)
			}
		case termui.OutputHuman:
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s %s %s %s\n", event.ObservedAt, event.Type, event.Source, event.Data)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func checkPRWatchErrors(result *backend.PullWatchResult) error {
	for _, failure := range result.Errors {
		if failure.Code == "event_too_large" {
			return fmt.Errorf("event_too_large: %s (%s); resume with --cursor %s", failure.Message, failure.EventID, result.Cursor)
		}
	}
	return nil
}
