package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type issueAssignService interface {
	cwdTargetResolver
	AssignIssue(context.Context, app.AssignTicketInput) (*app.AssignResult, error)
}

type pullAssignService interface {
	cwdTargetResolver
	AssignPull(context.Context, app.AssignTicketInput) (*app.AssignResult, error)
}

func newIssueAssignCommand(service issueAssignService) *cobra.Command {
	return newTicketAssignCommand(
		"issue",
		"Issue",
		app.TicketKindIssue,
		service,
		func(ctx context.Context, input app.AssignTicketInput) (*app.AssignResult, error) {
			return service.AssignIssue(ctx, input)
		},
	)
}

func newPRAssignCommand(service pullAssignService) *cobra.Command {
	return newTicketAssignCommand(
		"pull request",
		"Pull request",
		app.TicketKindPull,
		service,
		func(ctx context.Context, input app.AssignTicketInput) (*app.AssignResult, error) {
			return service.AssignPull(ctx, input)
		},
	)
}

func newTicketAssignCommand(
	kindLower string,
	kindTitle string,
	kind app.TicketKind,
	resolver cwdTargetResolver,
	assign func(context.Context, app.AssignTicketInput) (*app.AssignResult, error),
) *cobra.Command {
	var repository, expectedCID string
	var remove []string
	var clearAssignees bool

	searcher, _ := resolver.(handleSearcher)

	command := &cobra.Command{
		Use:   "assign <record-key|url|at-uri> [user]...",
		Short: "Assign or unassign accounts on a " + kindLower,
		Long: fmt.Sprintf(`Assign or unassign accounts on a %s.

Accepts a record key, Tangled web URL, or at:// URI. Each user argument can be
a handle, a DID, or "me" for the active account. Use --remove (-r) to unassign
accounts, or --clear to unassign everyone before assigning any listed accounts.
Only the repository owner and collaborators can change assignees.`, kindLower),
		Args: cobra.MinimumNArgs(1),
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			if len(args) == 0 {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			return completeAssignees(cmd, searcher, toComplete)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightWriteTemplate(cmd, slotChanged); err != nil {
				return err
			}
			add := args[1:]
			if !clearAssignees && len(add) == 0 && len(remove) == 0 {
				return errors.New("provide at least one account to assign, --remove, or --clear")
			}
			if clearAssignees && len(remove) > 0 {
				return errors.New("cannot combine --clear with --remove")
			}
			ctx := cmd.Context()
			target, rkey, err := resolveTicketFlag(ctx, repository, args[0], kind, resolver)
			if err != nil {
				return err
			}
			result, err := assign(ctx, app.AssignTicketInput{
				Target:      target,
				Rkey:        rkey,
				ExpectedCID: expectedCID,
				Assignees: app.AssigneeEditInput{
					Add:    add,
					Remove: remove,
					Clear:  clearAssignees,
				},
			})
			if err != nil {
				return err
			}
			setTemplateMeta(cmd, templateMeta{
				repo:        target.String(),
				isPull:      kind == app.TicketKindPull,
				writeKind:   kindLower,
				writeAction: "edited",
			})
			return outputStatus(cmd, result, func(result *app.AssignResult) {
				if len(result.Assignees) == 0 {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s %s assignees: none\n", kindTitle, result.Rkey)
					return
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s %s assignees: %s\n", kindTitle, result.Rkey, assigneeNames(result.Assignees))
			})
		},
	}
	command.Flags().StringArrayVarP(&remove, "remove", "r", nil, "Unassign account by handle, DID, or me (repeatable)")
	command.Flags().BoolVar(&clearAssignees, "clear", false, "Unassign everyone before assigning any listed accounts")
	command.MarkFlagsMutuallyExclusive("clear", "remove")
	command.Flags().StringVar(&expectedCID, "expected-cid", "", "Reject changes unless this record CID is current")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	_ = command.RegisterFlagCompletionFunc("remove", completeAssigneeFlagWith(searcher))
	return command
}

func assigneeNames(assignees []app.Author) string {
	names := make([]string, 0, len(assignees))
	for _, assignee := range assignees {
		name := assignee.Handle
		if name == "" {
			name = assignee.DID
		}
		if name != "" {
			names = append(names, name)
		}
	}
	return strings.Join(names, ", ")
}
