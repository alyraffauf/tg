package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newRepoEditCommand(service *app.Service) *cobra.Command {
	var description, website, spindle, policy, visibility string
	var addLabels, removeLabels []string

	command := &cobra.Command{
		Use:   "edit [handle/repo]",
		Short: "Edit a repository",
		Long: `Edit metadata, visibility, or topics on a repository you own.

Publishing a private repository is permanent. By default, publishing lets anyone
contribute. Set --contribution-policy to choose a different policy.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Changed("contribution-policy") && !cmd.Flags().Changed("description") && !cmd.Flags().Changed("website") && !cmd.Flags().Changed("spindle") && !cmd.Flags().Changed("visibility") && len(addLabels) == 0 && len(removeLabels) == 0 {
				return errors.New("provide a repository field to update")
			}
			ctx := cmd.Context()
			target, err := resolveTarget(ctx, args, service)
			if err != nil {
				return err
			}
			in := app.EditRepoInput{AddLabels: addLabels, RemoveLabels: removeLabels}
			if cmd.Flags().Changed("contribution-policy") {
				in.ContributionPolicy = &policy
			}
			if cmd.Flags().Changed("description") {
				in.Description = &description
			}
			if cmd.Flags().Changed("website") {
				in.Website = &website
			}
			if cmd.Flags().Changed("spindle") {
				in.Spindle = &spindle
			}
			if cmd.Flags().Changed("visibility") {
				in.Visibility = &visibility
			}
			result, err := service.EditRepo(ctx, target, in)
			if err != nil {
				return err
			}
			return output(cmd, result, func(result *app.RepoEditResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Updated repository %s\n", result.URI)
			})
		},
	}
	command.Flags().StringVar(&policy, "contribution-policy", "", "Who may contribute: anyone, members or collaborators")
	command.Flags().StringVarP(&description, "description", "d", "", "Repository description")
	command.Flags().StringVar(&website, "website", "", "Repository website")
	command.Flags().StringVar(&spindle, "spindle", "", "Spindle host for CI pipelines")
	command.Flags().StringVar(&visibility, "visibility", "", "Repository visibility: public (permanent; sets contribution policy to anyone unless --contribution-policy is set)")
	command.Flags().StringSliceVar(&addLabels, "add-label", nil, "Repository topic to add")
	command.Flags().StringSliceVar(&removeLabels, "remove-label", nil, "Repository topic to remove")
	return command
}
