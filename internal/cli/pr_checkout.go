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
		Use:   "checkout <record-key|url|at-uri>",
		Short: "Check out a pull request in Git",
		Long:  "Apply the latest pull request round to a local branch. Accepts a record key, Tangled web URL, or at:// URI.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightDynamicTemplate(cmd, &app.PRCheckoutResult{}); err != nil {
				return err
			}
			ctx := cmd.Context()
			target, rkey, err := service.ResolveOptionalTicketRef(ctx, repository, args[0], app.TicketKindPull)
			if err != nil {
				return err
			}
			repoDir, err := getwd()
			if err != nil {
				return err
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
			return outputStatus(cmd, result, func(result *app.PRCheckoutResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Checked out pull request %s as branch %s\n", result.Rkey, result.Branch)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVarP(&branch, "branch", "b", "", "Local branch name (default: pr-<record-key>)")
	command.Flags().BoolVarP(&force, "force", "f", false, "Reset an existing checkout branch")
	return command
}
