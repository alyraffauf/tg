package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newRepoDeleteCommand(service *app.Service) *cobra.Command {
	var confirm bool

	command := &cobra.Command{
		Use:   "delete [handle/repo]",
		Short: "Delete a repository",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !confirm {
				return errors.New("pass --yes to confirm deletion")
			}
			ctx := cmd.Context()
			target, err := resolveTarget(ctx, args, service)
			if err != nil {
				return err
			}
			result, err := service.DeleteRepo(ctx, target)
			if err != nil {
				return err
			}
			return output(cmd, result, func(result *app.RepoDeleteResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted repository %s\n", result.URI)
			})
		},
	}
	command.Flags().BoolVar(&confirm, "yes", false, "Confirm permanent repository deletion")
	return command
}
