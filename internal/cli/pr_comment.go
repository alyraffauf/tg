package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type pullCommentService interface {
	CommentPull(context.Context, app.Target, string, string, ...app.CommentOptions) (*app.CreatedRecordResult, error)
	TargetFromCWD(context.Context) (app.Target, error)
}

func newPRCommentCommand(service pullCommentService) *cobra.Command {
	var bodyText, bodyFile, repository, replyTo string

	command := &cobra.Command{
		Use:   "comment <record-key>",
		Short: "Add a comment to a pull request",
		Long:  "Add a comment to a pull request. Without --body or --body-file, tg opens $EDITOR.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			body, err := commandBody(bodyText, bodyFile)
			if err != nil {
				return err
			}
			draft := commentDraft{}
			openEditor := !cmd.Flags().Changed("body") && !cmd.Flags().Changed("body-file")
			if !openEditor && body == "" {
				return errors.New("provide --body or --body-file")
			}
			target, err := resolveTargetFlag(ctx, repository, service)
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
			result, err := service.CommentPull(ctx, target, args[0], body, app.CommentOptions{ReplyTo: replyTo})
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
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVar(&replyTo, "reply-to", "", "Reply to a parent comment by record key or at:// URI")
	return command
}
