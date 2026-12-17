package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type issueCommentService interface {
	CommentIssue(context.Context, app.Target, string, string, ...app.CommentOptions) (*app.CreatedRecordResult, error)
	TargetFromCWD(context.Context) (app.Target, error)
}

func newIssueCommentCommand(service issueCommentService) *cobra.Command {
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
	if err := preflightWriteTemplate(cmd, slotCreated); err != nil {
		return err
	}
	ctx := cmd.Context()
	body, openEditor, err := resolveCommentInput(cmd, bodyText, bodyFile, attachments)
	if err != nil {
		return err
	}
	target, resolvedRkey, err := resolveTicketFlag(ctx, repository, rkey, app.TicketKindIssue, service)
	if err != nil {
		return err
	}
	draft, canceled, err := loadCommentDraft(cmd, openEditor, body)
	if canceled || err != nil {
		return err
	}
	result, err := service.CommentIssue(ctx, target, resolvedRkey, draft.Body, app.CommentOptions{
		ReplyTo:     replyTo,
		ImageDir:    bodyImageDir(bodyFile),
		Attachments: attachments,
	})
	if err != nil {
		return commentSubmissionError(err, draft)
	}
	if draft.Path != "" {
		removeCommentDraft(draft.Path, commandWarningWriter(cmd))
	}
	setTemplateMeta(cmd, templateMeta{repo: target.String(), writeKind: "comment", writeAction: "created"})
	return outputStatus(cmd, result, func(result *app.CreatedRecordResult) {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Added comment %s\n", result.URI)
	})
}

func resolveCommentInput(cmd *cobra.Command, bodyText, bodyFile string, attachments []string) (string, bool, error) {
	body, err := commandBody(bodyText, bodyFile)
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
	if err := requireInteractiveEditor(cmd, "provide --body, --body-file, or --attach"); err != nil {
		return commentDraft{}, false, err
	}
	draft, err := editCommentFromCommand(cmd)
	if errors.Is(err, errCommentCreationCanceled) {
		printCommandNotice(cmd, "Comment creation canceled.")
		return commentDraft{}, true, nil
	}
	if err != nil {
		return commentDraft{}, false, err
	}
	return draft, false, nil
}
