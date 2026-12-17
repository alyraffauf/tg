package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type issueCreateService interface {
	CreateIssueWithInput(context.Context, app.CreateIssueInput) (*app.CreatedRecordResult, error)
	TargetFromCWD(context.Context) (app.Target, error)
}

func newIssueCreateCommand(service issueCreateService) *cobra.Command {
	var bodyText, bodyFile, repository string
	var attachments, labels, assignees []string

	searcher, _ := service.(handleSearcher)

	command := &cobra.Command{
		Use:   "create [title]",
		Short: "Create an issue",
		Long: `Create an issue.

Without a title or body flag, tg opens your configured editor (editor config,
TG_EDITOR, VISUAL, or EDITOR). Write the title on the first line, leave the
second line blank, and write the body below it. Set --non-interactive or
TG_INTERACTIVE=never to disable opening an editor.

Pass --label (repeatable) to apply repository labels by exact name, key, or
definition AT-URI.

Use --assign with a handle, DID, or "me" (repeatable) to assign accounts at
creation time. Only the repository owner and collaborators can set assignees.

Attach local images (maximum 1,000,000 bytes each) or MP4 videos (maximum
5,000,000 bytes each) with repeatable --attach/-a flags. Attached files may be
referenced with ![alt](file) in the Markdown body; unreferenced attachments are
appended to the end of the body.

Local Markdown images are also uploaded automatically (maximum 1,000,000 bytes
each). Image paths are relative to the body file, or the current directory when
using --body or the editor. Remote image URLs are left unchanged.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightWriteTemplate(cmd, slotCreated); err != nil {
				return err
			}
			if len(args) == 0 {
				return createIssueFromEditor(cmd, service, repository, attachments, labels, assignees)
			}
			return createIssueFromFlags(cmd, service, repository, args[0], bodyText, bodyFile, attachments, labels, assignees)
		},
	}
	command.Flags().StringVarP(&bodyText, "body", "b", "", "Issue body")
	command.Flags().StringVarP(&bodyFile, "body-file", "F", "", "Read issue body from file")
	command.MarkFlagsMutuallyExclusive("body", "body-file")
	command.Flags().StringArrayVarP(&attachments, "attach", "a", nil, "Attach an image or MP4 video file (repeatable)")
	command.Flags().StringArrayVar(&labels, "label", nil, "Label name or key to apply (repeatable)")
	command.Flags().StringArrayVar(&assignees, "assign", nil, "Assign account by handle, DID, or me (repeatable)")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	_ = command.RegisterFlagCompletionFunc("assign", completeAssigneeFlagWith(searcher))
	return command
}

func createIssueFromEditor(cmd *cobra.Command, service issueCreateService, repository string, attachments, labels, assignees []string) error {
	if cmd.Flags().Changed("body") || cmd.Flags().Changed("body-file") {
		return errors.New("title is required when --body or --body-file is used")
	}
	if err := requireInteractiveEditor(cmd, "provide a title argument (and optionally --body or --body-file)"); err != nil {
		return err
	}
	ctx := cmd.Context()
	target, err := resolveTargetFlag(ctx, repository, service)
	if err != nil {
		return err
	}
	ui := uiSettingsFromCommand(cmd)
	draft, err := editIssueDraftWithEditor(ctx, ui.Editor, cmd.InOrStdin(), editorOutputWriter(cmd), cmd.ErrOrStderr())
	if errors.Is(err, errTitledDraftCanceled) {
		if !isQuiet(cmd) {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Issue creation canceled.")
		}
		return nil
	}
	if err != nil {
		return err
	}
	result, err := service.CreateIssueWithInput(ctx, app.CreateIssueInput{
		Target:      target,
		Title:       draft.Title,
		Body:        draft.Body,
		Attachments: attachments,
		Labels:      labels,
		Assignees:   assignees,
	})
	if err != nil {
		return fmt.Errorf("%w; draft saved to %s", err, draft.Path)
	}
	removeTitledDraft(draft.Path, "issue", commandWarningWriter(cmd))
	setTemplateMeta(cmd, templateMeta{repo: target.String(), writeKind: "issue", writeAction: "created", writeName: draft.Title})
	return outputCreatedIssue(cmd, result)
}

func createIssueFromFlags(cmd *cobra.Command, service issueCreateService, repository, title, bodyText, bodyFile string, attachments, labels, assignees []string) error {
	body, err := commandBody(bodyText, bodyFile)
	if err != nil {
		return err
	}
	ctx := cmd.Context()
	target, err := resolveTargetFlag(ctx, repository, service)
	if err != nil {
		return err
	}
	result, err := service.CreateIssueWithInput(ctx, app.CreateIssueInput{
		Target:      target,
		Title:       title,
		Body:        body,
		ImageDir:    bodyImageDir(bodyFile),
		Attachments: attachments,
		Labels:      labels,
		Assignees:   assignees,
	})
	if err != nil {
		return err
	}
	setTemplateMeta(cmd, templateMeta{repo: target.String(), writeKind: "issue", writeAction: "created", writeName: title})
	return outputCreatedIssue(cmd, result)
}

func outputCreatedIssue(cmd *cobra.Command, result *app.CreatedRecordResult) error {
	return outputStatus(cmd, result, func(result *app.CreatedRecordResult) {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Created issue %s\n", result.URI)
	})
}
