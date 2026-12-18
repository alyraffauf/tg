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

type prCommentFlags struct {
	bodyText   string
	bodyFile   string
	repository string
	replyTo    string
	revision   string
}

func newPRCommentCommand(service pullCommentService) *cobra.Command {
	var flags prCommentFlags

	command := &cobra.Command{
		Use:   "comment <record-key>",
		Short: "Add a comment to a pull request",
		Long:  "Add a comment to a pull request. Without --body or --body-file, tg opens $EDITOR.\n\nPass --revision with a full 40- or 64-character commit SHA or a local Git revision to pin the comment to a commit.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPRComment(cmd, service, args[0], flags)
		},
	}
	command.Flags().StringVarP(&flags.bodyText, "body", "b", "", "Comment body")
	command.Flags().StringVarP(&flags.bodyFile, "body-file", "F", "", "Read comment body from file")
	command.MarkFlagsMutuallyExclusive("body", "body-file")
	command.Flags().StringVarP(&flags.repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVar(&flags.replyTo, "reply-to", "", "Reply to a parent comment by record key or at:// URI")
	command.Flags().StringVarP(&flags.revision, "revision", "r", "", "Pin comment to a commit (full 40- or 64-character SHA or local Git revision)")
	return command
}

func runPRComment(cmd *cobra.Command, service pullCommentService, rkey string, flags prCommentFlags) error {
	ctx := cmd.Context()
	if err := validateExplicitRevision(cmd, flags.revision); err != nil {
		return err
	}
	body, err := commandBody(flags.bodyText, flags.bodyFile)
	if err != nil {
		return err
	}
	draft := commentDraft{}
	openEditor := !cmd.Flags().Changed("body") && !cmd.Flags().Changed("body-file")
	if !openEditor && body == "" {
		return errors.New("provide --body or --body-file")
	}
	target, err := resolveTargetFlag(ctx, flags.repository, service)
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
	result, err := service.CommentPull(ctx, target, rkey, body, app.CommentOptions{
		ReplyTo:  flags.replyTo,
		Revision: flags.revision,
		RepoDir:  revisionRepoDir(flags.revision),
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
}
