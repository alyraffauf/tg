package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/editor"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

const (
	editorBytesPerMiB  = 1 << 20
	maxEditorDraftSize = 100 * editorBytesPerMiB
)

type editedDraft struct {
	Contents string
	Path     string
}

// editorOutputWriter selects the output stream for interactive editor UI so
// structured stdout (--json/--markdown) and redirected stdout are never
// corrupted by terminal editor escapes.
func editorOutputWriter(cmd *cobra.Command) io.Writer {
	if cmd == nil {
		return io.Discard
	}
	jsonOut, _ := cmd.Flags().GetBool("json")
	mdOut, _ := cmd.Flags().GetBool("markdown")
	if jsonOut || mdOut {
		return cmd.ErrOrStderr()
	}
	if termui.IsTerminalWriter(cmd.OutOrStdout()) {
		return cmd.OutOrStdout()
	}
	return cmd.ErrOrStderr()
}

func editDraft(ctx context.Context, kind, pattern, template string, input io.Reader, output, errorOutput io.Writer) (editedDraft, error) {
	spec, _, err := termui.ResolveEditorSetting(termui.ConfigRawValue{}, termui.FlagSettings{})
	if err != nil {
		return editedDraft{}, fmt.Errorf("open %s editor: %w", kind, err)
	}
	return editDraftWithEditor(ctx, spec, kind, pattern, template, input, output, errorOutput)
}

func editDraftWithEditor(ctx context.Context, spec termui.ProgramSpec, kind, pattern, template string, input io.Reader, output, errorOutput io.Writer) (editedDraft, error) {
	file, err := os.CreateTemp("", pattern)
	if err != nil {
		return editedDraft{}, fmt.Errorf("create %s draft: %w", kind, err)
	}
	path := file.Name()
	if _, err = file.WriteString(template); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return editedDraft{}, fmt.Errorf("write %s draft: %w", kind, err)
	}
	if err = file.Close(); err != nil {
		_ = os.Remove(path)
		return editedDraft{}, fmt.Errorf("close %s draft: %w", kind, err)
	}

	command, err := editorCommandContext(ctx, spec, path)
	if err != nil {
		_ = os.Remove(path)
		return editedDraft{}, fmt.Errorf("open %s editor: %w", kind, err)
	}
	command.Stdin = input
	command.Stdout = output
	command.Stderr = errorOutput
	if err = command.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			_ = os.Remove(path)
			return editedDraft{}, fmt.Errorf("run %s editor: %w (configure an editor with --editor, TG_EDITOR, editor in config.toml, VISUAL, or EDITOR)", kind, err)
		}
		return editedDraft{}, fmt.Errorf("run %s editor: %w; draft saved to %s", kind, err, path)
	}

	contents, err := readDraftContents(path, kind, maxEditorDraftSize)
	if err != nil {
		return editedDraft{}, err
	}
	return editedDraft{Contents: contents, Path: path}, nil
}

func editorCommandContext(ctx context.Context, spec termui.ProgramSpec, path string) (*exec.Cmd, error) {
	if os.Getenv("SNAP_REVISION") != "" {
		return editor.CommandContext(ctx, "tg", path)
	}
	if !spec.IsEmpty() {
		return spec.CommandContext(ctx, path), nil
	}
	return editor.CommandContext(ctx, "tg", path)
}

func readDraftContents(path, kind string, sizeMax int64) (string, error) {
	//nolint:gosec // reads temporary draft file created by tg for $EDITOR
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("read %s draft: %w; draft saved to %s", kind, err, path)
	}
	defer func() { _ = file.Close() }()

	contents, err := io.ReadAll(io.LimitReader(file, sizeMax+1))
	if err != nil {
		return "", fmt.Errorf("read %s draft: %w; draft saved to %s", kind, err, path)
	}
	if int64(len(contents)) > sizeMax {
		return "", fmt.Errorf("read %s draft: contents exceed the %d MiB limit; draft saved to %s", kind, sizeMax/editorBytesPerMiB, path)
	}
	return string(contents), nil
}

func removeDraft(path, kind string, errorOutput io.Writer) {
	if err := os.Remove(path); err != nil {
		_, _ = fmt.Fprintf(errorOutput, "warning: remove %s draft %s: %v\n", kind, path, err)
	}
}

const (
	CommentDraftSentinel = "<!-- tg: everything below this line is ignored -->"
	commentDraftTemplate = "\n" + CommentDraftSentinel + "\n" +
		"<!-- Enter a non-empty comment above. -->\n"
)

var (
	errCommentCreationCanceled = errors.New("comment creation canceled")
	errCommentEditCanceled     = errors.New("comment edit canceled")
)

type commentDraft struct {
	Body string
	Path string
}

func editCommentDraftWithEditor(ctx context.Context, spec termui.ProgramSpec, input io.Reader, output, errorOutput io.Writer) (commentDraft, error) {
	edited, err := editDraftWithEditor(ctx, spec, "comment", "tg-comment-*.md", commentDraftTemplate, input, output, errorOutput)
	if err != nil {
		return commentDraft{}, err
	}
	body := parseCommentDraft(edited.Contents)
	if strings.TrimSpace(body) == "" {
		removeCommentDraft(edited.Path, errorOutput)
		return commentDraft{}, errCommentCreationCanceled
	}
	return commentDraft{Body: body, Path: edited.Path}, nil
}

func editExistingCommentDraftWithEditor(ctx context.Context, spec termui.ProgramSpec, currentBody string, input io.Reader, output, errorOutput io.Writer) (commentDraft, error) {
	normalized := strings.ReplaceAll(currentBody, "\r\n", "\n")
	sentinel := uniqueCommentEditSentinel(normalized)
	template := strings.TrimRight(normalized, "\n") + "\n" + sentinel + "\n" +
		"<!-- Edit the comment above. Clearing the body cancels the edit. -->\n"
	edited, err := editDraftWithEditor(ctx, spec, "comment", "tg-comment-*.md", template, input, output, errorOutput)
	if err != nil {
		return commentDraft{}, err
	}
	body := parseCommentDraftWithSentinel(edited.Contents, sentinel)
	if strings.TrimSpace(body) == "" {
		removeCommentDraft(edited.Path, errorOutput)
		return commentDraft{}, errCommentEditCanceled
	}
	return commentDraft{Body: body, Path: edited.Path}, nil
}

func uniqueCommentEditSentinel(body string) string {
	sentinel := CommentDraftSentinel
	for i := 1; strings.Contains(body, sentinel); i++ {
		sentinel = fmt.Sprintf("<!-- tg: everything below this line is ignored (%d) -->", i)
	}
	return sentinel
}

func parseCommentDraft(document string) string {
	return parseCommentDraftWithSentinel(document, CommentDraftSentinel)
}

func parseCommentDraftWithSentinel(document, sentinel string) string {
	document = strings.ReplaceAll(document, "\r\n", "\n")
	lines := strings.Split(document, "\n")
	for index, line := range lines {
		if line == sentinel {
			lines = lines[:index]
			break
		}
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}

func removeCommentDraft(path string, errorOutput io.Writer) {
	removeDraft(path, "comment", errorOutput)
}

func commentSubmissionError(err error, draft commentDraft) error {
	if draft.Path == "" {
		return err
	}
	return fmt.Errorf("%w; draft saved to %s", err, draft.Path)
}

func editCommentFromCommand(cmd *cobra.Command) (commentDraft, error) {
	ui := termui.UISettingsFromCommand(cmd)
	return editCommentDraftWithEditor(cmd.Context(), ui.Editor, cmd.InOrStdin(), editorOutputWriter(cmd), cmd.ErrOrStderr())
}

func editExistingCommentFromCommand(cmd *cobra.Command, currentBody string) (commentDraft, error) {
	ui := termui.UISettingsFromCommand(cmd)
	return editExistingCommentDraftWithEditor(cmd.Context(), ui.Editor, currentBody, cmd.InOrStdin(), editorOutputWriter(cmd), cmd.ErrOrStderr())
}

type commentViewService interface {
	termui.CwdTargetResolver
	ViewComment(context.Context, backend.Target, string) (*backend.CommentViewResult, error)
}

type commentEditService interface {
	termui.CwdTargetResolver
	ViewComment(context.Context, backend.Target, string) (*backend.CommentViewResult, error)
	EditComment(context.Context, app.EditCommentInput) (*backend.UpdatedRecordResult, error)
}

type commentDeleteService interface {
	termui.CwdTargetResolver
	DeleteComment(context.Context, app.DeleteCommentInput) (*backend.CommentDeleteResult, error)
}

func NewCommentCommand(service *app.Service) *cobra.Command {
	command := &cobra.Command{
		Use:   "comment",
		Short: "View, edit, and delete issue and pull request comments",
	}
	command.AddCommand(
		NewCommentViewCommand(service),
		NewCommentEditCommand(service),
		NewCommentDeleteCommand(service),
	)
	return command
}

func resolveCommentTarget(ctx context.Context, repository, commentRef string, service termui.CwdTargetResolver) (backend.Target, error) {
	ref, err := app.ParseCommentRef(commentRef)
	if err != nil {
		return backend.Target{}, err
	}
	if repository != "" {
		return backend.ParseTarget(repository)
	}
	if ref.Target != nil {
		return *ref.Target, nil
	}
	return service.TargetFromCWD(ctx)
}

func NewCommentViewCommand(service commentViewService) *cobra.Command {
	var repository string

	command := &cobra.Command{
		Use:   "view <comment>",
		Short: "View an issue or pull request comment",
		Long: `View an individual comment by its record key, at:// URI, or Tangled URL ending in #comment-<rkey>.

Without --repo, tg uses the repository from the comment URI/URL or the origin remote in the current directory.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			target, err := resolveCommentTarget(ctx, repository, args[0], service)
			if err != nil {
				return err
			}
			view, err := service.ViewComment(ctx, target, args[0])
			if err != nil {
				return err
			}
			return termui.OutputPaged(cmd, view, func(view *backend.CommentViewResult) {
				renderCommentView(cmd.OutOrStdout(), view)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repository DID")
	return command
}

func renderCommentView(writer io.Writer, view *backend.CommentViewResult) {
	subjectLabel, subjectValue := commentSubjectField(view)
	plainFields := []termui.DetailField{
		{Label: "Comment", Value: termui.SanitizeTerminalText(view.Rkey)},
		{Label: "Author", Value: termui.SanitizeTerminalText(view.Author.Handle)},
		{Label: "Created", Value: termui.LocalTimestamp(view.CreatedAt)},
	}
	var fields []termui.DetailField
	if subjectValue != "" {
		plainFields = append(plainFields, termui.DetailField{Label: subjectLabel, Value: subjectValue})
		fields = append(fields, termui.DetailField{Label: subjectLabel, Value: subjectValue})
	}
	if view.ReplyTo != "" {
		replyKey := termui.SanitizeTerminalText(termui.ShortRecordKey(view.ReplyTo))
		plainFields = append(plainFields, termui.DetailField{Label: "Reply To", Value: replyKey})
		fields = append(fields, termui.DetailField{Label: "Reply To", Value: replyKey})
	}
	if view.Commit != "" {
		commit := termui.SanitizeTerminalText(termui.ShortCommit(view.Commit))
		plainFields = append(plainFields, termui.DetailField{Label: "Commit", Value: commit})
		fields = append(fields, termui.DetailField{Label: "Commit", Value: commit})
	}
	if view.URI != "" {
		uri := termui.SanitizeTerminalText(view.URI)
		plainFields = append(plainFields, termui.DetailField{Label: "URI", Value: uri})
	}
	termui.RenderDetailDocument(writer, termui.DetailDocument{
		Title:       "Comment",
		Identifier:  "#" + termui.SanitizeTerminalText(view.Rkey),
		Meta:        []string{termui.SanitizeTerminalText(termui.AuthorDisplay(view.Author)), termui.LocalTimestamp(view.CreatedAt)},
		Fields:      fields,
		Body:        termui.TerminalCommentText(view.Body),
		PlainFields: plainFields,
	})
}

func commentSubjectField(view *backend.CommentViewResult) (label, value string) {
	label = "Subject"
	switch view.SubjectKind {
	case "issue":
		label = "Issue"
	case "pull":
		label = "Pull Request"
	}
	switch {
	case view.SubjectRkey != "" && view.SubjectTitle != "":
		value = fmt.Sprintf("#%s %s", termui.SanitizeTerminalText(view.SubjectRkey), termui.SanitizeTerminalText(view.SubjectTitle))
	case view.SubjectRkey != "":
		value = "#" + termui.SanitizeTerminalText(view.SubjectRkey)
	case view.SubjectURI != "":
		value = termui.SanitizeTerminalText(view.SubjectURI)
	}
	return label, value
}

func NewCommentEditCommand(service commentEditService) *cobra.Command {
	var bodyText, bodyFile, repository, revision, expectedCID string
	var attachments []string
	var unpin, explicitAttachmentsOnly bool

	command := &cobra.Command{
		Use:   "edit <comment>",
		Short: "Edit an issue or pull request comment",
		Long: `Edit the body, attachments, or commit pin of a comment.

Pass a record key, an at:// URI, or a Tangled URL ending in #comment-<rkey>.
Without --body, --body-file, --attach, --revision, or --unpin, tg opens your
configured editor (editor config, TG_EDITOR, VISUAL, or EDITOR) with the current
comment body. Set --non-interactive or TG_INTERACTIVE=never to disable opening
an editor.

Local Markdown images (maximum 1,000,000 bytes) and MP4 videos (maximum
5,000,000 bytes) are uploaded to the repository's Knot. Pass --attach to upload
files directly; referenced files are replaced in place and unreferenced files
are appended to the end of the comment body. Existing attachments that remain
referenced in the edited body are preserved.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCommentEdit(cmd, service, args[0], commentEditFlags{
				bodyText:                bodyText,
				bodyFile:                bodyFile,
				repository:              repository,
				revision:                revision,
				expectedCID:             expectedCID,
				attachments:             attachments,
				unpin:                   unpin,
				explicitAttachmentsOnly: explicitAttachmentsOnly,
			})
		},
	}
	command.Flags().StringVarP(&bodyText, "body", "b", "", "New comment body in Markdown")
	command.Flags().StringVarP(&bodyFile, "body-file", "F", "", "Read new comment body from file")
	command.MarkFlagsMutuallyExclusive("body", "body-file")
	command.Flags().StringArrayVarP(&attachments, "attach", "a", nil, "Attach an image or MP4 video (repeatable)")
	command.Flags().BoolVar(&explicitAttachmentsOnly, "explicit-attachments-only", false, "Only upload files explicitly passed with --attach")
	_ = command.Flags().MarkHidden("explicit-attachments-only")
	command.Flags().StringVarP(&revision, "revision", "r", "", "Pin a pull request comment to a commit hash or local Git revision")
	command.Flags().BoolVar(&unpin, "unpin", false, "Remove the commit pin from a pull request comment")
	command.MarkFlagsMutuallyExclusive("revision", "unpin")
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject changes unless this record CID is current")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repository DID")
	return command
}

type commentEditFlags struct {
	bodyText                string
	bodyFile                string
	repository              string
	revision                string
	expectedCID             string
	attachments             []string
	unpin                   bool
	explicitAttachmentsOnly bool
}

func runCommentEdit(cmd *cobra.Command, service commentEditService, commentArg string, flags commentEditFlags) error {
	if err := termui.PreflightWriteTemplate(cmd, termui.SlotChanged); err != nil {
		return err
	}
	ctx := cmd.Context()
	hasBodyFlag := cmd.Flags().Changed("body") || cmd.Flags().Changed("body-file")
	openEditor := !hasBodyFlag && len(flags.attachments) == 0 && !cmd.Flags().Changed("revision") && !flags.unpin

	var bodyPtr *string
	if hasBodyFlag {
		body, err := parseCommentEditBodyFlag(flags)
		if err != nil {
			return err
		}
		bodyPtr = &body
	}
	target, err := resolveCommentTarget(ctx, flags.repository, commentArg, service)
	if err != nil {
		return err
	}
	if openEditor {
		return runCommentEditInEditor(cmd, service, target, commentArg, flags.expectedCID, flags.explicitAttachmentsOnly)
	}
	return submitCommentEdit(cmd, service, app.EditCommentInput{
		Target:                  target,
		Comment:                 commentArg,
		Body:                    bodyPtr,
		ImageDir:                termui.BodyImageDir(flags.bodyFile),
		Attachments:             flags.attachments,
		ExplicitAttachmentsOnly: flags.explicitAttachmentsOnly,
		Revision:                flags.revision,
		Unpin:                   flags.unpin,
		RepoDir:                 commentEditRepoDir(flags.revision),
		ExpectedCID:             flags.expectedCID,
	}, commentDraft{})
}

func parseCommentEditBodyFlag(flags commentEditFlags) (string, error) {
	body, err := termui.CommandBody(flags.bodyText, flags.bodyFile)
	if err != nil {
		return "", err
	}
	if len(flags.attachments) == 0 && strings.TrimSpace(body) == "" {
		return "", errors.New("comment body must not be empty")
	}
	return body, nil
}

func commentEditRepoDir(revision string) string {
	if revision == "" {
		return ""
	}
	dir, _ := termui.Getwd()
	return dir
}

func runCommentEditInEditor(
	cmd *cobra.Command,
	service commentEditService,
	target backend.Target,
	commentArg, expectedCID string,
	explicitAttachmentsOnly bool,
) error {
	if err := termui.RequireInteractiveEditor(cmd, "provide --body, --body-file, --attach, --revision, or --unpin"); err != nil {
		return err
	}
	ctx := cmd.Context()
	current, err := service.ViewComment(ctx, target, commentArg)
	if err != nil {
		return err
	}
	draft, err := editExistingCommentFromCommand(cmd, current.Body)
	if errors.Is(err, errCommentEditCanceled) {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Comment edit canceled.")
		return nil
	}
	if err != nil {
		return err
	}
	if draft.Body == strings.Trim(strings.ReplaceAll(current.Body, "\r\n", "\n"), "\n") {
		removeCommentDraft(draft.Path, cmd.ErrOrStderr())
		termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: commentTemplateRepo(target, commentArg), WriteKind: "comment", WriteAction: "unchanged"})
		return termui.OutputStatus(cmd, &backend.UpdatedRecordResult{Rkey: current.Rkey, URI: current.URI, CID: current.CID}, func(*backend.UpdatedRecordResult) {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Comment unchanged.")
		})
	}
	if expectedCID == "" {
		expectedCID = current.CID
	}
	return submitCommentEdit(cmd, service, app.EditCommentInput{
		Target:                  target,
		Comment:                 commentArg,
		Body:                    &draft.Body,
		ExplicitAttachmentsOnly: explicitAttachmentsOnly,
		ExpectedCID:             expectedCID,
	}, draft)
}

func submitCommentEdit(cmd *cobra.Command, service commentEditService, input app.EditCommentInput, draft commentDraft) error {
	result, err := service.EditComment(cmd.Context(), input)
	if err != nil {
		return commentSubmissionError(err, draft)
	}
	if draft.Path != "" {
		removeCommentDraft(draft.Path, cmd.ErrOrStderr())
	}
	termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: commentTemplateRepo(input.Target, input.Comment), WriteKind: "comment", WriteAction: "updated"})
	return termui.OutputStatus(cmd, result, func(result *backend.UpdatedRecordResult) {
		if result.URI != "" {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Updated comment %s\n", result.URI)
			return
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Updated comment %s\n", result.Rkey)
	})
}

func commentTemplateRepo(target backend.Target, commentArg string) string {
	if repo := target.String(); repo != "" {
		return repo
	}
	if ref, err := app.ParseCommentRef(commentArg); err == nil {
		return ref.Target.String()
	}
	return ""
}

func NewCommentDeleteCommand(service commentDeleteService) *cobra.Command {
	var repository, expectedCID string

	command := &cobra.Command{
		Use:     "delete <comment>",
		Aliases: []string{"rm"},
		Short:   "Delete an issue or pull request comment",
		Long: `Delete an individual comment by its record key, at:// URI, or Tangled URL ending in #comment-<rkey>.

Without --repo, tg uses the repository from the comment URI/URL or the origin remote in the current directory.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightWriteTemplate(cmd, termui.SlotDeleted); err != nil {
				return err
			}
			ctx := cmd.Context()
			target, err := resolveCommentTarget(ctx, repository, args[0], service)
			if err != nil {
				return err
			}
			result, err := service.DeleteComment(ctx, app.DeleteCommentInput{
				Target:      target,
				Comment:     args[0],
				ExpectedCID: expectedCID,
			})
			if err != nil {
				return err
			}
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{Repo: commentTemplateRepo(target, args[0]), WriteKind: "comment", WriteAction: "deleted"})
			return termui.OutputStatus(cmd, result, func(result *backend.CommentDeleteResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted comment %s\n", result.Rkey)
			})
		},
	}
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject deletion unless this record CID is current")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repository DID")
	return command
}

type reactionService interface {
	CreateReaction(context.Context, backend.Target, app.CreateReactionInput) (*backend.ReactionCreateResult, error)
	DeleteReaction(context.Context, backend.Target, app.DeleteReactionInput) (*backend.ReactionDeleteResult, error)
	TargetFromCWD(context.Context) (backend.Target, error)
}

func NewReactionCommand(service reactionService) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "reaction",
		Short: "React to issues, pull requests, and comments",
	}
	cmd.AddCommand(
		NewReactionCreateCommand(service),
		NewReactionDeleteCommand(service),
	)
	return cmd
}

func reactionHelpTable() string {
	var b strings.Builder
	b.WriteString("Supported reactions (pass an emoji or its name):\n")
	for _, opt := range app.SupportedReactions() {
		fmt.Fprintf(&b, "  %s  %s\n", opt.Emoji, opt.Name)
	}
	return strings.TrimRight(b.String(), "\n")
}

func NewReactionCreateCommand(service reactionService) *cobra.Command {
	var onTicket, onComment, repository string

	command := &cobra.Command{
		Use:   "create <reaction>",
		Short: "Add an emoji reaction to a ticket or comment",
		Long: "Add an emoji reaction to an issue, pull request, or comment.\n\n" +
			"Use --on for an issue or pull request, and --on-comment for a comment.\n\n" +
			reactionHelpTable(),
		Example: "  tg reaction create rocket --on 42\n" +
			"  tg reaction create 👍 --on-comment 3mzcomment222\n" +
			"  tg reaction create heart --on at://did:plc:example/org.tangled.track.ticket/42",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightDynamicTemplate(cmd, &backend.ReactionCreateResult{}); err != nil {
				return err
			}
			ctx := cmd.Context()
			if err := validateExplicitTargetFlags(cmd, onTicket, onComment); err != nil {
				return err
			}
			subjectArg := onTicket
			if subjectArg == "" {
				subjectArg = onComment
			}
			target, err := resolveReactionTarget(ctx, repository, subjectArg, service)
			if err != nil {
				return err
			}
			result, err := service.CreateReaction(ctx, target, app.CreateReactionInput{
				Reaction: args[0],
				Ticket:   onTicket,
				Comment:  onComment,
			})
			if err != nil {
				return err
			}
			return termui.Output(cmd, result, func(result *backend.ReactionCreateResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Added reaction %s (%s)\n", result.Reaction, result.URI)
			})
		},
	}
	command.Flags().StringVar(&onTicket, "on", "", "Issue or pull request to react to (record key, Tangled URL, or at:// URI)")
	command.Flags().StringVar(&onComment, "on-comment", "", "Comment to react to (record key, at:// URI, or Tangled URL ending in #comment-<rkey>)")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repository DID")
	command.MarkFlagsMutuallyExclusive("on", "on-comment")
	command.MarkFlagsOneRequired("on", "on-comment")
	return command
}

func NewReactionDeleteCommand(service reactionService) *cobra.Command {
	var onTicket, onComment, repository string

	command := &cobra.Command{
		Use:     "delete <reaction>",
		Aliases: []string{"rm"},
		Short:   "Remove an emoji reaction",
		Long: "Remove an emoji reaction from an issue, pull request, or comment.\n\n" +
			"Pass a reaction record key or at:// URI to delete it directly, or pass an emoji/name together with --on or --on-comment to remove your matching reaction from that ticket or comment.",
		Example: "  tg reaction delete 3n4vbmtwbkkuy\n" +
			"  tg reaction rm at://did:plc:example/org.tangled.feed.reaction/3n4vbmtwbkkuy\n" +
			"  tg reaction delete rocket --on 42\n" +
			"  tg reaction rm 👍 --on-comment 3mzcomment222",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightDynamicTemplate(cmd, &backend.ReactionDeleteResult{}); err != nil {
				return err
			}
			ctx := cmd.Context()
			if err := validateExplicitTargetFlags(cmd, onTicket, onComment); err != nil {
				return err
			}
			impliedArg := args[0]
			if onTicket != "" {
				impliedArg = onTicket
			} else if onComment != "" {
				impliedArg = onComment
			}
			target, err := resolveReactionTarget(ctx, repository, impliedArg, service)
			if err != nil {
				return err
			}
			result, err := service.DeleteReaction(ctx, target, app.DeleteReactionInput{
				Reaction: args[0],
				Ticket:   onTicket,
				Comment:  onComment,
			})
			if err != nil {
				return err
			}
			return termui.Output(cmd, result, func(result *backend.ReactionDeleteResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted reaction %s\n", result.URI)
			})
		},
	}
	command.Flags().StringVar(&onTicket, "on", "", "Issue or pull request to remove your reaction from (record key, Tangled URL, or at:// URI)")
	command.Flags().StringVar(&onComment, "on-comment", "", "Comment to remove your reaction from (record key, at:// URI, or Tangled URL ending in #comment-<rkey>)")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repository DID")
	command.MarkFlagsMutuallyExclusive("on", "on-comment")
	return command
}

func validateExplicitTargetFlags(cmd *cobra.Command, onTicket, onComment string) error {
	if cmd.Flags().Changed("on") && strings.TrimSpace(onTicket) == "" {
		return errors.New("--on must not be empty")
	}
	if cmd.Flags().Changed("on-comment") && strings.TrimSpace(onComment) == "" {
		return errors.New("--on-comment must not be empty")
	}
	return nil
}

func resolveReactionTarget(ctx context.Context, repoFlag, refArg string, service termui.CwdTargetResolver) (backend.Target, error) {
	if repoFlag != "" {
		return backend.ParseTarget(repoFlag)
	}
	if app.ReactionTargetImpliesRepo(refArg) {
		return backend.Target{}, nil
	}
	return service.TargetFromCWD(ctx)
}

func NewStringCommand(service *app.Service) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "string",
		Short: "Manage strings",
	}
	cmd.AddCommand(
		NewStringCreateCommand(service),
		newStringListCommand(service),
		newStringViewCommand(service),
		newStringDeleteCommand(service),
	)
	return cmd
}

const bytesPerMiB = 1 << 20

// maxStringContents caps string contents at 100 MiB, a client-side sanity
// limit for a text record.
const maxStringContents = 100 * bytesPerMiB

type stringCreateService interface {
	CreateString(context.Context, backend.CreateStringInput) (*backend.CreatedRecordResult, error)
}

func NewStringCreateCommand(service stringCreateService) *cobra.Command {
	var description, filenameFlag string

	command := &cobra.Command{
		Use:   "create [<file>]",
		Short: "Create a string",
		Long: `Create a string from a file, standard input, or your configured editor.

Pass a file to read it. Pass "-" to read standard input. Without a file, tg
opens your configured editor (editor config, TG_EDITOR, VISUAL, or EDITOR)
when run interactively and otherwise reads standard input. Set --non-interactive
or TG_INTERACTIVE=never to disable opening an editor.

When reading from standard input or an editor, set --filename. Contents must be
valid UTF-8 and no larger than 100 MiB. Run "tg auth login" first.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightWriteTemplate(cmd, termui.SlotCreated); err != nil {
				return err
			}
			contents, filename, draftPath, canceled, err := loadStringInput(cmd, args, filenameFlag)
			if err != nil {
				return wrapDraftError(err, draftPath)
			}
			if canceled {
				return nil
			}

			result, err := service.CreateString(cmd.Context(), backend.CreateStringInput{
				Filename:    filename,
				Description: description,
				Contents:    contents,
			})
			if err != nil {
				return wrapDraftError(err, draftPath)
			}
			if draftPath != "" {
				removeDraft(draftPath, "string", termui.CommandWarningWriter(cmd))
			}
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{WriteKind: "string", WriteAction: "created", WriteName: filename})
			return termui.OutputStatus(cmd, result, func(result *backend.CreatedRecordResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Created string %s\n", result.URI)
			})
		},
	}
	command.Flags().StringVarP(&description, "description", "d", "", "String description")
	command.Flags().StringVarP(&filenameFlag, "filename", "f", "", "Filename (default: source file's name)")
	return command
}

func loadStringInput(cmd *cobra.Command, args []string, filenameFlag string) (contents, filename, draftPath string, canceled bool, err error) {
	input := cmd.InOrStdin()
	if len(args) == 0 {
		ui := termui.UISettingsFromCommand(cmd)
		switch ui.Interactive {
		case termui.InteractiveAlways:
			return editStringInput(cmd, filenameFlag)
		case termui.InteractiveNever:
			if termui.IsTerminalInput(input) {
				return "", "", "", false, errors.New("cannot open editor in non-interactive mode; pass a file path or pipe contents via standard input")
			}
		case termui.InteractiveAuto:
			if termui.IsTerminalInput(input) {
				if err = termui.RequireInteractiveEditor(cmd, "pass a file path or pipe contents via standard input"); err != nil {
					return "", "", "", false, err
				}
				return editStringInput(cmd, filenameFlag)
			}
		}
	}
	contents, filename, err = stringContents(input, args, filenameFlag)
	return contents, filename, "", false, err
}

func editStringInput(cmd *cobra.Command, filenameFlag string) (contents, filename, draftPath string, canceled bool, err error) {
	if filenameFlag == "" {
		return "", "", "", false, errors.New("provide --filename when composing in an editor")
	}
	ui := termui.UISettingsFromCommand(cmd)
	draft, err := editDraftWithEditor(cmd.Context(), ui.Editor, "string", "tg-string-*", "", cmd.InOrStdin(), editorOutputWriter(cmd), cmd.ErrOrStderr())
	if err != nil {
		return "", "", "", false, err
	}
	if draft.Contents == "" {
		removeDraft(draft.Path, "string", termui.CommandWarningWriter(cmd))
		if !termui.IsQuiet(cmd) {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "String creation canceled.")
		}
		return "", "", "", true, nil
	}
	contents, filename, err = validateStringContents(draft.Contents, filenameFlag)
	return contents, filename, draft.Path, false, err
}

func wrapDraftError(err error, draftPath string) error {
	if draftPath != "" {
		return fmt.Errorf("%w; draft saved to %s", err, draftPath)
	}
	return err
}

// stringContents reads string contents from the file named in args (or stdin
// when absent or "-") and resolves the filename: the flag wins, then the
// file's basename. Contents must be non-empty, valid UTF-8, and within
// maxStringContents.
func stringContents(stdin io.Reader, args []string, filenameFlag string) (contents, filename string, err error) {
	if len(args) == 0 || args[0] == "-" {
		if filenameFlag == "" {
			return "", "", errors.New("provide --filename when reading from standard input")
		}
		data, err := io.ReadAll(io.LimitReader(stdin, maxStringContents+1))
		if err != nil {
			return "", "", fmt.Errorf("read standard input: %w", err)
		}
		contents, filename = string(data), filenameFlag
	} else {
		source, err := os.Open(args[0])
		if err != nil {
			return "", "", fmt.Errorf("open file %q: %w", args[0], err)
		}
		defer func() { _ = source.Close() }()
		data, err := io.ReadAll(io.LimitReader(source, maxStringContents+1))
		if err != nil {
			return "", "", fmt.Errorf("read file %q: %w", args[0], err)
		}
		contents, filename = string(data), filenameFlag
		if filename == "" {
			filename = filepath.Base(args[0])
		}
	}

	return validateStringContents(contents, filename)
}

func validateStringContents(contents, filename string) (string, string, error) {
	if contents == "" {
		return "", "", errors.New("contents must not be empty")
	}
	if len(contents) > maxStringContents {
		return "", "", fmt.Errorf("contents exceed the %d MiB limit", maxStringContents/bytesPerMiB)
	}
	if !utf8.ValidString(contents) {
		return "", "", errors.New("contents must be valid UTF-8")
	}
	return contents, filename, nil
}

func newStringDeleteCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "delete <record-key>",
		Short: "Delete a string",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightWriteTemplate(cmd, termui.SlotDeleted); err != nil {
				return err
			}
			ctx := cmd.Context()
			result, err := service.DeleteString(ctx, args[0])
			if err != nil {
				return err
			}
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{WriteKind: "string", WriteAction: "deleted"})
			return termui.OutputStatus(cmd, result, func(result *backend.DeletedRecordResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted string %s\n", result.Rkey)
			})
		},
	}
}

func newStringListCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "list [handle]",
		Short: "List an account's strings",
		Long: `List strings on a Tangled account.

Without a handle, tg lists strings on your account.`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: termui.CompleteHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			handle, err := termui.ResolveHandleOrSelf(ctx, args, service)
			if err != nil {
				return err
			}
			result, err := service.ListStrings(ctx, handle)
			if err != nil {
				return err
			}
			return termui.OutputWithMarkdownPaged(cmd, result, func(w io.Writer, result *backend.StringListResult) error {
				err := termui.RenderStringListMarkdown(w, result.Items)
				termui.RenderCommandRecordWarnings(cmd, result.Warnings)
				return err
			}, func(result *backend.StringListResult) {
				renderStringList(cmd.OutOrStdout(), result.Items)
				termui.RenderCommandRecordWarnings(cmd, result.Warnings)
			})
		},
	}
}

func renderStringList(writer io.Writer, items []backend.StringItem) {
	rows := make([][]string, 0, len(items))
	for _, str := range items {
		rows = append(rows, []string{str.Rkey, str.Filename, str.Description, termui.ShortDate(str.CreatedAt)})
	}
	termui.RenderTable(writer, []string{"RKEY", "FILENAME", "DESCRIPTION", "CREATED"}, rows, "No strings found.")
}

func newStringViewCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "view <record-key> [handle]",
		Short: "View a string",
		Long: `View a string by its record key, the last part of its at:// URI.

Without a handle, tg uses your account.`,
		Args:              cobra.RangeArgs(1, 2),
		ValidArgsFunction: termui.CompleteHandleArgAt(service, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			rkey := args[0]

			handle, err := termui.ResolveHandleOrSelf(ctx, args[1:], service)
			if err != nil {
				return err
			}
			result, err := service.ViewString(ctx, handle, rkey)
			if err != nil {
				return err
			}
			return termui.OutputPaged(cmd, result, func(view *backend.StringViewResult) {
				out := cmd.OutOrStdout()
				plainFields := []termui.DetailField{
					{Label: "Filename", Value: view.Filename},
					{Label: "Author", Value: view.Author.Handle},
					{Label: "Created", Value: termui.LocalTimestamp(view.CreatedAt)},
				}
				if view.Description != "" {
					plainFields = append(plainFields, termui.DetailField{Label: "Description", Value: view.Description})
				}
				termui.RenderDetailDocument(out, termui.DetailDocument{
					Title:       view.Filename,
					Identifier:  view.Rkey,
					Subtitle:    view.Description,
					Meta:        []string{termui.SanitizeTerminalText(termui.AuthorDisplay(view.Author)), termui.LocalTimestamp(view.CreatedAt)},
					PlainFields: plainFields,
				})
				_, _ = fmt.Fprintf(out, "\n%s\n", view.Contents)
			})
		},
	}
}
