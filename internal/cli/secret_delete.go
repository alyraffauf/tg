package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type secretDeleteService interface {
	cwdTargetResolver
	DeleteSecret(context.Context, app.Target, string) (*app.SecretDeleteResult, error)
}

func newSecretDeleteCommand(service secretDeleteService) *cobra.Command {
	var repository string
	command := &cobra.Command{
		Use:     "delete <key>",
		Aliases: []string{"rm"},
		Short:   "Delete a CI secret",
		Long: `Delete a CI secret from a repository's spindle.

Without --repo, tg uses the origin remote in the current directory.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightDynamicTemplate(cmd, &app.SecretDeleteResult{}); err != nil {
				return err
			}
			target, err := resolveTargetFlag(cmd.Context(), repository, service)
			if err != nil {
				return err
			}
			result, err := service.DeleteSecret(cmd.Context(), target, args[0])
			if err != nil {
				return err
			}
			return outputStatus(cmd, result, func(result *app.SecretDeleteResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted secret %s.\n", result.Key)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repo DID")
	return command
}
