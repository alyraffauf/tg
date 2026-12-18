package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newPRDiffCommand(service *app.Service) *cobra.Command {
	var repository string

	command := &cobra.Command{
		Use:   "diff <record-key|url|at-uri>",
		Short: "Print the latest patch for a pull request",
		Long:  "Print the latest patch for a pull request identified by record key, Tangled web URL, or at:// URI.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			target, rkey, err := resolveTicketFlag(ctx, repository, args[0], app.TicketKindPull, service)
			if err != nil {
				return err
			}
			patch, err := service.PullPatch(ctx, target, rkey)
			if err != nil {
				return err
			}
			jsonOutput, _ := cmd.Flags().GetBool("json")
			markdownOutput, _ := cmd.Flags().GetBool("markdown")
			if jsonOutput || markdownOutput {
				return output(cmd, app.PullDiffResult{Patch: string(patch.Patch)}, nil)
			}
			if _, err := cmd.OutOrStdout().Write(patch.Patch); err != nil {
				return fmt.Errorf("write patch: %w", err)
			}
			return nil
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	return command
}
