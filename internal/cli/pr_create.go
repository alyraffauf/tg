package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/alyraffauf/tg/internal/app"
	"github.com/spf13/cobra"
)

type pullCreateService interface {
	CreatePull(context.Context, app.CreatePullInput) (*app.PRCreateResult, error)
	TargetFromCWD(context.Context) (app.Target, error)
}

func newPRCreateCommand(service pullCreateService) *cobra.Command {
	var title, bodyText, bodyFile, base, head, repository, sourceRepository string

	command := &cobra.Command{
		Use:   "create",
		Short: "Create a pull request from the current branch",
		Long: `Create a pull request from the current Git repository.

The current branch is the source branch. The origin remote and its default
branch are the target. For a fork, set --repo, --source-repo, and --base.
Push the source branch first. tg submits published commits without pushing.
The base selects the target branch by name. tg uses its published tip; fetch
the target remote first so that commit is available locally.

Without title or body flags, tg opens $EDITOR. Write the title on the first line,
leave the second line blank, and write the body below it.

Local Markdown images are uploaded automatically (maximum 1,000,000 bytes each).
Image paths are relative to the body file, or the current directory when using
--body or the editor. Remote image URLs are left unchanged.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			body, err := commandBody(bodyText, bodyFile)
			if err != nil {
				return err
			}
			openEditor := !cmd.Flags().Changed("title") && !cmd.Flags().Changed("body") && !cmd.Flags().Changed("body-file")
			if !cmd.Flags().Changed("title") && !openEditor {
				return fmt.Errorf("provide --title when --body or --body-file is used")
			}
			repoDir, err := getwd()
			if err != nil {
				return err
			}
			target, err := resolveTargetFlag(ctx, repository, service)
			if err != nil {
				return err
			}
			var source *app.Target
			if sourceRepository != "" {
				st, err := app.ParseTarget(sourceRepository)
				if err != nil {
					return err
				}
				source = &st
			}
			draft := titledDraft{}
			if openEditor {
				draft, err = editTitledDraft(ctx, "pull request", "tg-pull-request-*.md", titledDraftTemplate, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
				if errors.Is(err, errTitledDraftCanceled) {
					fmt.Fprintln(cmd.ErrOrStderr(), "Pull request creation canceled.")
					return nil
				}
				if err != nil {
					return err
				}
				title = draft.Title
				body = draft.Body
			}
			result, err := service.CreatePull(ctx, app.CreatePullInput{
				RepoDir:  repoDir,
				ImageDir: bodyImageDir(bodyFile),
				Title:    title,
				Body:     body,
				Base:     base,
				Head:     head,
				Target:   target,
				Source:   source,
			})
			// A failed submission can leave a ticket behind; report it before the error.
			if result != nil {
				if outputErr := output(cmd, result, func(created *app.PRCreateResult) { renderPullCreate(cmd, created) }); outputErr != nil {
					return errors.Join(err, outputErr)
				}
			}
			if err != nil {
				if draft.Path != "" {
					return fmt.Errorf("%w; draft saved to %s", err, draft.Path)
				}
				return err
			}
			if draft.Path != "" {
				removeTitledDraft(draft.Path, "pull request", cmd.ErrOrStderr())
			}
			return nil
		},
	}
	command.Flags().StringVarP(&title, "title", "t", "", "Pull request title")
	command.Flags().StringVarP(&bodyText, "body", "b", "", "Pull request body")
	command.Flags().StringVarP(&bodyFile, "body-file", "F", "", "Read pull request body from file")
	command.MarkFlagsMutuallyExclusive("body", "body-file")
	command.Flags().StringVarP(&base, "base", "B", "", "Local or remote-tracking ref selecting the target branch; uses its published tip (required for forks)")
	command.Flags().StringVarP(&head, "head", "H", "", "Source branch (default: current branch)")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVar(&sourceRepository, "source-repo", "", "Source repository as handle/repo")
	return command
}

func renderPullCreate(cmd *cobra.Command, created *app.PRCreateResult) {
	switch created.PatchStatus {
	case app.PatchRejected:
		fmt.Fprintf(cmd.ErrOrStderr(), "Created ticket %s, but its patch was rejected; remove or reuse the ticket before retrying\n", created.URI)
	case app.PatchUnknown:
		fmt.Fprintf(cmd.ErrOrStderr(), "Created ticket %s, but its patch may not have been saved; inspect it before retrying\n", created.URI)
	default:
		fmt.Fprintf(cmd.OutOrStdout(), "Created pull request %s (%s -> %s)\n", created.URI, created.Head, created.Base)
	}
}
