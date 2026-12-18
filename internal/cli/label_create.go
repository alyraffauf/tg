package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type labelCreateService interface {
	cwdTargetResolver
	CreateLabel(context.Context, app.CreateLabelInput) (*app.LabelMutationResult, error)
}

func newLabelCreateCommand(service labelCreateService) *cobra.Command {
	var repository, key, color string

	command := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a repository label",
		Long: `Create a label definition on a repository.

By default, the immutable record key is derived from the name in lowercase with
dashes replacing runs of spaces and punctuation (for example, "Needs Review"
gets key "needs-review"). Pass --key to choose a custom key. Deleted keys
cannot be reclaimed.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightDynamicTemplate(cmd, &app.LabelMutationResult{}); err != nil {
				return err
			}
			target, err := resolveTargetFlag(cmd.Context(), repository, service)
			if err != nil {
				return err
			}
			result, err := service.CreateLabel(cmd.Context(), app.CreateLabelInput{
				Target: target,
				Name:   args[0],
				Key:    key,
				Color:  color,
			})
			if err != nil {
				return err
			}
			return outputStatus(cmd, result, func(res *app.LabelMutationResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Created label %s (%s)\n", sanitizeTerminalText(res.Name), sanitizeTerminalText(res.Key))
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repository DID")
	command.Flags().StringVarP(&color, "color", "c", "", "Background hex color (such as a855f7 or #a855f7)")
	command.Flags().StringVar(&key, "key", "", "Immutable record key stored by tickets (default: derived from name)")
	return command
}
