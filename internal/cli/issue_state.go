package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newIssueCloseCommand(service *app.Service) *cobra.Command {
	return newIssueStateCommand(service, "close", "closed")
}

func newIssueCompleteCommand(service *app.Service) *cobra.Command {
	return newIssueStateCommand(service, "complete", "completed")
}

func newIssueReopenCommand(service *app.Service) *cobra.Command {
	return newIssueStateCommand(service, "reopen", "open")
}

type issueEditService interface {
	cwdTargetResolver
	EditIssue(context.Context, app.EditTicketInput) (*app.UpdatedRecordResult, error)
}

func newIssueEditCommand(service issueEditService) *cobra.Command {
	var titleText, bodyText, repository, expectedCID string
	var attachments []string
	var labels app.LabelEditInput

	command := &cobra.Command{
		Use:   "edit <record-key|url|at-uri>",
		Short: "Edit an issue",
		Long: `Edit an issue's title, body, attachments, or labels. Accepts a record key,
Tangled web URL, or at:// URI. Labels match repository definitions by exact
name, key, or definition AT-URI.

Use --clear-labels to remove all labels, or combine it with --add-label to
replace them.

Attach local images (maximum 1,000,000 bytes each) or MP4 videos (maximum
5,000,000 bytes each) with repeatable --attach/-a flags. Attached files may be
referenced with ![alt](file) in the Markdown body; unreferenced attachments are
appended to the end of the body. Local Markdown images in --body are also
uploaded automatically.

Non-clear label edits also drop references to deleted definitions and report a
warning.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightWriteTemplate(cmd, slotChanged); err != nil {
				return err
			}
			var title, body *string
			if cmd.Flags().Changed("title") {
				title = &titleText
			}
			if cmd.Flags().Changed("body") {
				body = &bodyText
			}
			if labels.ClearLabels && len(labels.RemoveLabels) > 0 {
				return errors.New("cannot combine --clear-labels with --remove-label")
			}
			if title == nil && body == nil && len(attachments) == 0 && !labels.ClearLabels && len(labels.AddLabels) == 0 && len(labels.RemoveLabels) == 0 {
				return errors.New("provide --title, --body, --attach, --add-label, --remove-label or --clear-labels")
			}
			target, rkey, err := resolveTicketFlag(cmd.Context(), repository, args[0], app.TicketKindIssue, service)
			if err != nil {
				return err
			}
			result, err := service.EditIssue(cmd.Context(), app.EditTicketInput{
				Target:      target,
				Rkey:        rkey,
				Title:       title,
				Body:        body,
				Attachments: attachments,
				Labels:      labels,
				ExpectedCID: expectedCID,
			})
			if err != nil {
				return err
			}
			setTemplateMeta(cmd, templateMeta{repo: target.String(), writeKind: "issue", writeAction: "edited"})
			return output(cmd, result, func(*app.UpdatedRecordResult) {})
		},
	}
	command.Flags().StringArrayVarP(&attachments, "attach", "a", nil, "Attach an image or MP4 video file (repeatable)")
	command.Flags().StringArrayVar(&labels.AddLabels, "add-label", nil, "Label name or key to add (repeatable)")
	command.Flags().StringArrayVar(&labels.RemoveLabels, "remove-label", nil, "Label name or key to remove (repeatable)")
	command.Flags().BoolVar(&labels.ClearLabels, "clear-labels", false, "Remove all existing labels before applying --add-label")
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject changes unless this record CID is current")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVarP(&titleText, "title", "t", "", "New title")
	command.Flags().StringVarP(&bodyText, "body", "b", "", "New body")
	return command
}

func newIssueStateCommand(service *app.Service, use, state string) *cobra.Command {
	var repository, expectedCID string

	command := &cobra.Command{
		Use:   use + " <record-key|url|at-uri>",
		Short: use + " an issue",
		Long:  use + " an issue identified by record key, Tangled web URL, or at:// URI.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightWriteTemplate(cmd, slotChanged); err != nil {
				return err
			}
			ctx := cmd.Context()
			target, rkey, err := resolveTicketFlag(ctx, repository, args[0], app.TicketKindIssue, service)
			if err != nil {
				return err
			}
			result, err := service.SetIssueState(ctx, target, rkey, state, expectedCID)
			if err != nil {
				return fmt.Errorf("%s issue: %w", use, err)
			}
			setTemplateMeta(cmd, templateMeta{repo: target.String(), writeKind: "issue", writeAction: ticketStateAction(use, state)})
			return outputStatus(cmd, result, func(result *app.StateResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Issue %s %s\n", result.Rkey, result.State)
			})
		},
	}
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject changes unless this record CID is current")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	return command
}
