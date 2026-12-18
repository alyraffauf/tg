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
Without --body, --body-file, or --attach, tg opens $EDITOR.

Attach local images (maximum 1,000,000 bytes each) or MP4 videos (maximum
5,000,000 bytes each) with repeatable --attach/-a flags. Attached files may be
referenced with ![alt](file) in the Markdown body; unreferenced attachments are
appended to the end of the body. Local Markdown images are also uploaded
automatically.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			body, err := commandBody(bodyText, bodyFile)
			if err != nil {
				return err
			}
			draft := commentDraft{}
			openEditor := !cmd.Flags().Changed("body") && !cmd.Flags().Changed("body-file") && len(attachments) == 0
			if !openEditor && body == "" && len(attachments) == 0 {
				return errors.New("provide --body, --body-file, or --attach")
			}
			target, rkey, err := resolveTicketFlag(ctx, repository, args[0], app.TicketKindIssue, service)
			if err != nil {
				return err
			}
			if openEditor {
				draft, err = editCommentDraft(ctx, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
				if errors.Is(err, errCommentCreationCanceled) {
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Comment creation canceled.")
					return nil
				}
				if err != nil {
					return err
				}
				body = draft.Body
			}
			result, err := service.CommentIssue(ctx, target, rkey, body, app.CommentOptions{
				ReplyTo:     replyTo,
				ImageDir:    bodyImageDir(bodyFile),
				Attachments: attachments,
			})
			if err != nil {
				return commentSubmissionError(err, draft)
			}
			if draft.Path != "" {
				removeCommentDraft(draft.Path, cmd.ErrOrStderr())
			}
			return output(cmd, result, func(result *app.CreatedRecordResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Added comment %s\n", result.URI)
			})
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
