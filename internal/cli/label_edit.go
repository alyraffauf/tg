package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type labelEditService interface {
	cwdTargetResolver
	EditLabel(context.Context, app.EditLabelInput) (*app.LabelMutationResult, error)
}

func newLabelEditCommand(service labelEditService) *cobra.Command {
	var repository, nameText, colorText, expectedCID string
	var clearColor bool

	command := &cobra.Command{
		Use:   "edit <label>",
		Short: "Edit a repository label",
		Long: `Change the display name or background color of a repository label definition.

Select the label by its display name, record key, or AT-URI. Label keys are
immutable.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightDynamicTemplate(cmd, &app.LabelMutationResult{}); err != nil {
				return err
			}
			var name, color *string
			if cmd.Flags().Changed("name") {
				name = &nameText
			}
			if cmd.Flags().Changed("color") {
				color = &colorText
			}
			if name == nil && color == nil && !clearColor {
				return errors.New("provide --name, --color, or --clear-color")
			}
			if color != nil && clearColor {
				return errors.New("cannot combine --color and --clear-color")
			}
			target, err := resolveTargetFlag(cmd.Context(), repository, service)
			if err != nil {
				return err
			}
			result, err := service.EditLabel(cmd.Context(), app.EditLabelInput{
				Target:      target,
				Selector:    args[0],
				Name:        name,
				Color:       color,
				ClearColor:  clearColor,
				ExpectedCID: expectedCID,
			})
			if err != nil {
				return err
			}
			return outputStatus(cmd, result, func(res *app.LabelMutationResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Updated label %s (%s)\n", sanitizeTerminalText(res.Name), sanitizeTerminalText(res.Key))
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repository DID")
	command.Flags().StringVarP(&nameText, "name", "n", "", "New display name")
	command.Flags().StringVarP(&colorText, "color", "c", "", `New background hex color (such as a855f7 or #a855f7; pass "" to remove)`)
	command.Flags().BoolVar(&clearColor, "clear-color", false, "Remove the background color")
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject changes unless this record CID is current")
	return command
}
