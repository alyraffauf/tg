package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type commentViewService interface {
	cwdTargetResolver
	ViewComment(context.Context, app.Target, string) (*app.CommentViewResult, error)
}

type commentEditService interface {
	cwdTargetResolver
	ViewComment(context.Context, app.Target, string) (*app.CommentViewResult, error)
	EditComment(context.Context, app.EditCommentInput) (*app.UpdatedRecordResult, error)
}

type commentDeleteService interface {
	cwdTargetResolver
	DeleteComment(context.Context, app.DeleteCommentInput) (*app.CommentDeleteResult, error)
}

func newCommentCommand(service *app.Service) *cobra.Command {
	command := &cobra.Command{
		Use:   "comment",
		Short: "View, edit, and delete issue and pull request comments",
	}
	command.AddCommand(
		newCommentViewCommand(service),
		newCommentEditCommand(service),
		newCommentDeleteCommand(service),
	)
	return command
}

func resolveCommentTarget(ctx context.Context, repository, commentRef string, service cwdTargetResolver) (app.Target, error) {
	ref, err := app.ParseCommentRef(commentRef)
	if err != nil {
		return app.Target{}, err
	}
	if repository != "" {
		return app.ParseTarget(repository)
	}
	if ref.Target != nil {
		return *ref.Target, nil
	}
	return service.TargetFromCWD(ctx)
}

func newCommentViewCommand(service commentViewService) *cobra.Command {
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
			return outputPaged(cmd, view, func(view *app.CommentViewResult) {
				renderCommentView(cmd.OutOrStdout(), view)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repository DID")
	return command
}

func renderCommentView(writer io.Writer, view *app.CommentViewResult) {
	subjectLabel, subjectValue := commentSubjectField(view)
	plainFields := []detailField{
		{"Comment", sanitizeTerminalText(view.Rkey)},
		{"Author", sanitizeTerminalText(view.Author.Handle)},
		{"Created", localTimestamp(view.CreatedAt)},
	}
	var fields []detailField
	if subjectValue != "" {
		plainFields = append(plainFields, detailField{subjectLabel, subjectValue})
		fields = append(fields, detailField{subjectLabel, subjectValue})
	}
	if view.ReplyTo != "" {
		replyKey := sanitizeTerminalText(shortRecordKey(view.ReplyTo))
		plainFields = append(plainFields, detailField{"Reply To", replyKey})
		fields = append(fields, detailField{"Reply To", replyKey})
	}
	if view.Commit != "" {
		commit := sanitizeTerminalText(shortCommit(view.Commit))
		plainFields = append(plainFields, detailField{"Commit", commit})
		fields = append(fields, detailField{"Commit", commit})
	}
	if view.URI != "" {
		uri := sanitizeTerminalText(view.URI)
		plainFields = append(plainFields, detailField{"URI", uri})
	}
	renderDetailDocument(writer, detailDocument{
		title:       "Comment",
		identifier:  "#" + sanitizeTerminalText(view.Rkey),
		meta:        []string{sanitizeTerminalText(view.Author.Handle), localTimestamp(view.CreatedAt)},
		fields:      fields,
		body:        terminalCommentText(view.Body),
		plainFields: plainFields,
	})
}

func commentSubjectField(view *app.CommentViewResult) (label, value string) {
	label = "Subject"
	switch view.SubjectKind {
	case "issue":
		label = "Issue"
	case "pull":
		label = "Pull Request"
	}
	switch {
	case view.SubjectRkey != "" && view.SubjectTitle != "":
		value = fmt.Sprintf("#%s %s", sanitizeTerminalText(view.SubjectRkey), sanitizeTerminalText(view.SubjectTitle))
	case view.SubjectRkey != "":
		value = "#" + sanitizeTerminalText(view.SubjectRkey)
	case view.SubjectURI != "":
		value = sanitizeTerminalText(view.SubjectURI)
	}
	return label, value
}

func newCommentEditCommand(service commentEditService) *cobra.Command {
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
	if err := preflightWriteTemplate(cmd, slotChanged); err != nil {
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
		ImageDir:                bodyImageDir(flags.bodyFile),
		Attachments:             flags.attachments,
		ExplicitAttachmentsOnly: flags.explicitAttachmentsOnly,
		Revision:                flags.revision,
		Unpin:                   flags.unpin,
		RepoDir:                 commentEditRepoDir(flags.revision),
		ExpectedCID:             flags.expectedCID,
	}, commentDraft{})
}

func parseCommentEditBodyFlag(flags commentEditFlags) (string, error) {
	body, err := commandBody(flags.bodyText, flags.bodyFile)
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
	dir, _ := getwd()
	return dir
}

func runCommentEditInEditor(
	cmd *cobra.Command,
	service commentEditService,
	target app.Target,
	commentArg, expectedCID string,
	explicitAttachmentsOnly bool,
) error {
	if err := requireInteractiveEditor(cmd, "provide --body, --body-file, --attach, --revision, or --unpin"); err != nil {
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
		setTemplateMeta(cmd, templateMeta{repo: commentTemplateRepo(target, commentArg), writeKind: "comment", writeAction: "unchanged"})
		return outputStatus(cmd, &app.UpdatedRecordResult{Rkey: current.Rkey, URI: current.URI, CID: current.CID}, func(*app.UpdatedRecordResult) {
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
	setTemplateMeta(cmd, templateMeta{repo: commentTemplateRepo(input.Target, input.Comment), writeKind: "comment", writeAction: "updated"})
	return outputStatus(cmd, result, func(result *app.UpdatedRecordResult) {
		if result.URI != "" {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Updated comment %s\n", result.URI)
			return
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Updated comment %s\n", result.Rkey)
	})
}

func commentTemplateRepo(target app.Target, commentArg string) string {
	if repo := target.String(); repo != "" {
		return repo
	}
	if ref, err := app.ParseCommentRef(commentArg); err == nil {
		return ref.Target.String()
	}
	return ""
}

func newCommentDeleteCommand(service commentDeleteService) *cobra.Command {
	var repository, expectedCID string

	command := &cobra.Command{
		Use:     "delete <comment>",
		Aliases: []string{"rm"},
		Short:   "Delete an issue or pull request comment",
		Long: `Delete an individual comment by its record key, at:// URI, or Tangled URL ending in #comment-<rkey>.

Without --repo, tg uses the repository from the comment URI/URL or the origin remote in the current directory.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightWriteTemplate(cmd, slotDeleted); err != nil {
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
			setTemplateMeta(cmd, templateMeta{repo: commentTemplateRepo(target, args[0]), writeKind: "comment", writeAction: "deleted"})
			return outputStatus(cmd, result, func(result *app.CommentDeleteResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted comment %s\n", result.Rkey)
			})
		},
	}
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject deletion unless this record CID is current")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repository DID")
	return command
}
