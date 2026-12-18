package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newIssueLabelCommand(service issueEditService) *cobra.Command {
	return newTicketLabelCommand("an issue", "issue", app.TicketKindIssue, service, func(ctx context.Context, input app.EditTicketInput) (*app.UpdatedRecordResult, error) {
		return service.EditIssue(ctx, input)
	})
}

func newPRLabelCommand(service pullEditService) *cobra.Command {
	return newTicketLabelCommand("a pull request", "pull request", app.TicketKindPull, service, func(ctx context.Context, input app.EditTicketInput) (*app.UpdatedRecordResult, error) {
		return service.EditPull(ctx, input)
	})
}

func newTicketLabelCommand(
	articleNoun, noun string,
	kind app.TicketKind,
	resolver cwdTargetResolver,
	apply func(context.Context, app.EditTicketInput) (*app.UpdatedRecordResult, error),
) *cobra.Command {
	var repository, expectedCID string
	var labels app.LabelEditInput

	command := &cobra.Command{
		Use:   "label <record-key|url|at-uri> [label...]",
		Short: "Add, remove, or replace labels on " + articleNoun,
		Long: fmt.Sprintf(`Add, remove, or replace labels on %s.

Accepts a record key, Tangled web URL, or at:// URI. Positional labels are
added. Pass -r/--remove (repeatable) to remove labels, or --clear to remove all
existing labels before adding any given labels. Labels match repository
definitions by exact name, key, or definition AT-URI.

Non-clear edits also drop references to deleted definitions and report a
warning.`, articleNoun),
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightWriteTemplate(cmd, slotChanged); err != nil {
				return err
			}
			labels.AddLabels = args[1:]
			if labels.ClearLabels && len(labels.RemoveLabels) > 0 {
				return errors.New("cannot combine --clear with --remove")
			}
			if !labels.ClearLabels && len(labels.AddLabels) == 0 && len(labels.RemoveLabels) == 0 {
				return errors.New("provide label names or keys to add, --remove, or --clear")
			}
			target, rkey, err := resolveTicketFlag(cmd.Context(), repository, args[0], kind, resolver)
			if err != nil {
				return err
			}
			result, err := apply(cmd.Context(), app.EditTicketInput{
				Target:      target,
				Rkey:        rkey,
				Labels:      labels,
				ExpectedCID: expectedCID,
			})
			if err != nil {
				return err
			}
			setTemplateMeta(cmd, templateMeta{
				repo:        target.String(),
				isPull:      kind == app.TicketKindPull,
				writeKind:   noun,
				writeAction: "edited",
			})
			return outputStatus(cmd, result, func(result *app.UpdatedRecordResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Updated %s %s labels\n", noun, result.Rkey)
			})
		},
	}
	command.Flags().StringArrayVarP(&labels.RemoveLabels, "remove", "r", nil, "Label name or key to remove (repeatable)")
	command.Flags().BoolVar(&labels.ClearLabels, "clear", false, "Remove all existing labels before adding any given labels")
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject changes unless this record CID is current")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	return command
}
