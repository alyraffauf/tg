package cli

import (
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newPRChecksCommand(service *app.Service) *cobra.Command {
	var repository string
	var latestOnly bool

	command := &cobra.Command{
		Use:   "checks <record-key|url|at-uri>",
		Short: "List CI pipelines for a pull request",
		Long: `List CI pipelines triggered for a pull request's patch rounds.

Accepts a record key, Tangled web URL, or at:// URI. Without --repo or a repository-qualified reference, tg uses the origin remote in the current directory.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			target, rkey, err := resolveTicketFlag(ctx, repository, args[0], app.TicketKindPull, service)
			if err != nil {
				return err
			}
			pipelines, err := service.PullPipelines(ctx, target, rkey, latestOnly)
			if err != nil {
				return err
			}
			return outputPaged(cmd, pipelines, func(pipelines []app.Pipeline) {
				renderPipelineList(cmd.OutOrStdout(), pipelines)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().BoolVar(&latestOnly, "latest", false, "Only show the latest pipeline for the newest patch round")
	return command
}
