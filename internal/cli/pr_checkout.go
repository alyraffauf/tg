package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newPRCheckoutCommand(service *app.Service) *cobra.Command {
	var repository, branch string
	var force bool

	command := &cobra.Command{
		Use:   "checkout <record-key>",
		Short: "Check out a pull request in Git",
		Long:  "Apply the latest pull request round to a local branch.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			rkey := args[0]
			repoDir, err := getwd()
			if err != nil {
				return err
			}
			var target *app.Target
			if parsedTarget, ok, parseErr := parseOptionalTarget(repository); parseErr != nil {
				return parseErr
			} else if ok {
				target = &parsedTarget
			}
			result, err := service.CheckoutPull(ctx, app.CheckoutPullInput{
				RepoDir: repoDir,
				Rkey:    rkey,
				Target:  target,
				Branch:  branch,
				Force:   force,
			})
			if err != nil {
				return err
			}
			return output(cmd, result, func(result *app.PRCheckoutResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Checked out pull request %s as branch %s\n", result.Rkey, result.Branch)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVarP(&branch, "branch", "b", "", "Local branch name (default: pr-<record-key>)")
	command.Flags().BoolVarP(&force, "force", "f", false, "Reset an existing checkout branch")
	return command
}
