package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type issueCreateService interface {
	CreateIssue(context.Context, app.Target, string, string, ...string) (*app.CreatedRecordResult, error)
	TargetFromCWD(context.Context) (app.Target, error)
}

func newIssueCreateCommand(service issueCreateService) *cobra.Command {
	var bodyText, bodyFile, repository string

	command := &cobra.Command{
		Use:   "create [title]",
		Short: "Create an issue",
		Long: `Create an issue.

Without a title or body flag, tg opens $EDITOR. Write the title on the first
line, leave the second line blank, and write the body below it.

Local Markdown images are uploaded automatically (maximum 1,000,000 bytes each).
Image paths are relative to the body file, or the current directory when using
--body or the editor. Remote image URLs are left unchanged.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return createIssueFromEditor(cmd, service, repository)
			}
			return createIssueFromFlags(cmd, service, repository, args[0], bodyText, bodyFile)
		},
	}
	command.Flags().StringVarP(&bodyText, "body", "b", "", "Issue body")
	command.Flags().StringVarP(&bodyFile, "body-file", "F", "", "Read issue body from file")
	command.MarkFlagsMutuallyExclusive("body", "body-file")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	return command
}

func createIssueFromEditor(cmd *cobra.Command, service issueCreateService, repository string) error {
	if cmd.Flags().Changed("body") || cmd.Flags().Changed("body-file") {
		return errors.New("title is required when --body or --body-file is used")
	}
	ctx := cmd.Context()
	target, err := resolveTargetFlag(ctx, repository, service)
	if err != nil {
		return err
	}
	draft, err := editIssueDraft(ctx, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
	if errors.Is(err, errTitledDraftCanceled) {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Issue creation canceled.")
		return nil
	}
	if err != nil {
		return err
	}
	result, err := service.CreateIssue(ctx, target, draft.Title, draft.Body)
	if err != nil {
		return fmt.Errorf("%w; draft saved to %s", err, draft.Path)
	}
	removeTitledDraft(draft.Path, "issue", cmd.ErrOrStderr())
	return outputCreatedIssue(cmd, result)
}

func createIssueFromFlags(cmd *cobra.Command, service issueCreateService, repository, title, bodyText, bodyFile string) error {
	body, err := commandBody(bodyText, bodyFile)
	if err != nil {
		return err
	}
	ctx := cmd.Context()
	target, err := resolveTargetFlag(ctx, repository, service)
	if err != nil {
		return err
	}
	result, err := service.CreateIssue(ctx, target, title, body, bodyImageDir(bodyFile))
	if err != nil {
		return err
	}
	return outputCreatedIssue(cmd, result)
}

func outputCreatedIssue(cmd *cobra.Command, result *app.CreatedRecordResult) error {
	return output(cmd, result, func(result *app.CreatedRecordResult) {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Created issue %s\n", result.URI)
	})
}
