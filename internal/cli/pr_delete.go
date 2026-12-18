package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type pullDeleteService interface {
	cwdTargetResolver
	DeletePull(context.Context, app.DeletePullInput) (*app.TicketDeleteResult, error)
}

func newPRDeleteCommand(service pullDeleteService) *cobra.Command {
	var confirm, force bool
	var repository, expectedCID string

	command := &cobra.Command{
		Use:     "delete <record-key|url|at-uri>",
		Aliases: []string{"rm"},
		Short:   "Delete a pull request",
		Long: `Permanently delete a pull request record from the repository's Knot.

Accepts a record key, Tangled web URL, or at:// URI. Deletion cannot be undone
and requires repository owner or collaborator permissions. Pass --yes to confirm
permanent deletion. Merged pull requests also require --force. When using
--via knot, pass a repository DID (did:plc:...) with --repo or an at:// URI.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightWriteTemplate(cmd, slotDeleted); err != nil {
				return err
			}
			if !confirm {
				return errors.New("pass --yes to confirm deletion")
			}
			if cmd.Flags().Changed("expected-cid") && strings.TrimSpace(expectedCID) == "" {
				return errors.New("--expected-cid must not be empty")
			}
			ctx := cmd.Context()
			target, rkey, err := resolveTicketFlag(ctx, repository, args[0], app.TicketKindPull, service)
			if err != nil {
				return err
			}
			result, err := service.DeletePull(ctx, app.DeletePullInput{
				Target:      target,
				Rkey:        rkey,
				ExpectedCID: expectedCID,
				Force:       force,
			})
			if err != nil {
				return err
			}
			setTemplateMeta(cmd, templateMeta{repo: target.String(), isPull: true, writeKind: "pull request", writeAction: "deleted"})
			return outputStatus(cmd, result, func(result *app.TicketDeleteResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted pull request %s\n", result.Rkey)
			})
		},
	}
	command.Flags().BoolVar(&confirm, "yes", false, "Confirm permanent pull request deletion")
	command.Flags().BoolVar(&force, "force", false, "Allow deleting a merged pull request")
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject deletion unless this record CID is current")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repository DID (did:plc:...)")
	return command
}
