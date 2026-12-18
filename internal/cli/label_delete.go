package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type labelDeleteService interface {
	cwdTargetResolver
	DeleteLabel(context.Context, app.DeleteLabelInput) (*app.LabelDeleteResult, error)
}

func newLabelDeleteCommand(service labelDeleteService) *cobra.Command {
	var repository, expectedCID string

	command := &cobra.Command{
		Use:     "delete <label>",
		Aliases: []string{"rm"},
		Short:   "Delete a repository label",
		Long: `Delete a repository label definition.

Select the label by its display name, record key, or AT-URI. Tickets that carry
this label keep its key reference, but the deleted label is no longer viewable
or editable. Deleted label keys are permanently retired and cannot be reused.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightDynamicTemplate(cmd, &app.LabelDeleteResult{}); err != nil {
				return err
			}
			target, err := resolveTargetFlag(cmd.Context(), repository, service)
			if err != nil {
				return err
			}
			result, err := service.DeleteLabel(cmd.Context(), app.DeleteLabelInput{
				Target:      target,
				Selector:    args[0],
				ExpectedCID: expectedCID,
			})
			if err != nil {
				return err
			}
			return outputStatus(cmd, result, func(res *app.LabelDeleteResult) {
				name := sanitizeTerminalText(res.Name)
				key := sanitizeTerminalText(res.Key)
				if name != "" && name != key {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted label %s (%s)\n", name, key)
					return
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted label %s\n", key)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repository DID")
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject deletion unless this record CID is current")
	return command
}
