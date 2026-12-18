package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type issueDeleteService interface {
	cwdTargetResolver
	DeleteIssue(context.Context, app.Target, string, ...string) (*app.TicketDeleteResult, error)
}

func newIssueDeleteCommand(service issueDeleteService) *cobra.Command {
	var confirm bool
	var repository, expectedCID string

	command := &cobra.Command{
		Use:     "delete <record-key|url|at-uri>",
		Aliases: []string{"rm"},
		Short:   "Permanently delete an issue",
		Long: `Permanently delete an issue from a repository.

Accepts a record key, Tangled web URL, or at:// URI. Deletion cannot be undone;
prefer "tg issue close" or "tg issue complete" unless permanent removal is
intended. Pass --yes to confirm deletion. Only repository owners and
collaborators can delete issues. Pull requests are rejected by this command.
Pass --expected-cid to abort if the issue changed since it was last read.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightWriteTemplate(cmd, slotDeleted); err != nil {
				return err
			}
			if !confirm {
				return errors.New(`pass --yes to confirm permanent issue deletion (use "tg issue close" to close without deleting)`)
			}
			if cmd.Flags().Changed("expected-cid") && strings.TrimSpace(expectedCID) == "" {
				return errors.New("--expected-cid must not be empty")
			}
			ctx := cmd.Context()
			target, rkey, err := resolveTicketFlag(ctx, repository, args[0], app.TicketKindIssue, service)
			if err != nil {
				return err
			}
			result, err := service.DeleteIssue(ctx, target, rkey, expectedCID)
			if err != nil {
				return fmt.Errorf("delete issue: %w", err)
			}
			setTemplateMeta(cmd, templateMeta{repo: target.String(), writeKind: "issue", writeAction: "deleted"})
			return outputStatus(cmd, result, func(result *app.TicketDeleteResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted issue %s\n", result.Rkey)
			})
		},
	}
	command.Flags().BoolVar(&confirm, "yes", false, "Confirm permanent issue deletion")
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject deletion unless this record CID is current")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	return command
}
