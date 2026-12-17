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
	bodyText    string
	bodyFile    string
	repository  string
	replyTo     string
	revision    string
	attachments []string
}

func newPRCommentCommand(service pullCommentService) *cobra.Command {
	var flags prCommentFlags

	command := &cobra.Command{
		Use:   "comment <record-key|url|at-uri>",
		Short: "Add a comment to a pull request",
		Long: `Add a comment to a pull request identified by record key, Tangled web URL, or
at:// URI. Without --body, --body-file, or --attach, tg opens $EDITOR.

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
	ctx := cmd.Context()
	if err := validateExplicitRevision(cmd, flags.revision); err != nil {
		return err
	}
	body, err := commandBody(flags.bodyText, flags.bodyFile)
	if err != nil {
		return err
	}
	draft := commentDraft{}
	openEditor := !cmd.Flags().Changed("body") && !cmd.Flags().Changed("body-file") && len(flags.attachments) == 0
	if !openEditor && body == "" && len(flags.attachments) == 0 {
		return errors.New("provide --body, --body-file, or --attach")
	}
	target, resolvedRkey, err := resolveTicketFlag(ctx, flags.repository, rkey, app.TicketKindPull, service)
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
	result, err := service.CommentPull(ctx, target, resolvedRkey, body, app.CommentOptions{
		ReplyTo:     flags.replyTo,
		Revision:    flags.revision,
		RepoDir:     revisionRepoDir(flags.revision),
		ImageDir:    bodyImageDir(flags.bodyFile),
		Attachments: flags.attachments,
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
