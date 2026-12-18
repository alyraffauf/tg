package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type defaultRemoteService interface {
	InspectDefaultRemote(context.Context) (*app.RepoDefaultRemoteResult, error)
	SetDefaultRemote(context.Context, string) (*app.RepoDefaultRemoteResult, error)
	UnsetDefaultRemote(context.Context) (*app.RepoDefaultRemoteResult, error)
}

func newRepoSetDefaultCommand(service *app.Service) *cobra.Command {
	var svc defaultRemoteService
	if service != nil {
		svc = service
	}
	return newRepoSetDefaultCommandWith(svc)
}

func newRepoSetDefaultCommandWith(service defaultRemoteService) *cobra.Command {
	var unset bool

	command := &cobra.Command{
		Use:   "set-default [remote]",
		Short: "Choose which Git remote to use in this checkout",
		Long: `Persist, inspect, or unset the preferred Git remote used to detect the
Tangled repository in the current checkout.

The selection is stored in local Git config (.git/config, shared across linked
worktrees) as remote.<name>.tangled-resolved, matching the official tangled CLI.
Without arguments, tg shows the active preference and candidate Tangled remotes
in this checkout.`,
		Args: cobra.MaximumNArgs(1),
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			if unset {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			return completeDefaultRemoteArg(cmd.Context(), service, args, toComplete)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightDynamicTemplate(cmd, &app.RepoDefaultRemoteResult{}); err != nil {
				return err
			}
			if unset && len(args) > 0 {
				return errors.New("cannot specify both a remote name and --unset")
			}
			ctx := cmd.Context()
			var (
				result *app.RepoDefaultRemoteResult
				err    error
			)
			switch {
			case unset:
				result, err = service.UnsetDefaultRemote(ctx)
			case len(args) == 1:
				result, err = service.SetDefaultRemote(ctx, args[0])
			default:
				result, err = service.InspectDefaultRemote(ctx)
			}
			if err != nil {
				return err
			}
			if unset || len(args) == 1 {
				return outputStatus(cmd, result, func(res *app.RepoDefaultRemoteResult) {
					renderRepoDefaultRemote(cmd.OutOrStdout(), res)
				})
			}
			return output(cmd, result, func(res *app.RepoDefaultRemoteResult) {
				renderRepoDefaultRemote(cmd.OutOrStdout(), res)
			})
		},
	}
	command.Flags().BoolVar(&unset, "unset", false, "Unset the persisted preferred Git remote")
	return command
}

func completeDefaultRemoteArg(ctx context.Context, service defaultRemoteService, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if service == nil || len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	result, err := service.InspectDefaultRemote(ctx)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	completions := make([]string, 0, len(result.Candidates))
	for _, candidate := range result.Candidates {
		if toComplete != "" && !strings.HasPrefix(candidate.Remote, toComplete) {
			continue
		}
		if candidate.Target != "" {
			completions = append(completions, candidate.Remote+"\t"+candidate.Target)
			continue
		}
		completions = append(completions, candidate.Remote)
	}
	return completions, cobra.ShellCompDirectiveNoFileComp
}

func renderRepoDefaultRemote(writer io.Writer, result *app.RepoDefaultRemoteResult) {
	switch result.Action {
	case app.DefaultRemoteActionSet:
		remote := sanitizeTerminalText(result.Remote)
		target := sanitizeTerminalText(result.Target)
		if target != "" {
			_, _ = fmt.Fprintf(writer, "Set preferred Git remote to %s (%s)\n", remote, target)
			return
		}
		_, _ = fmt.Fprintf(writer, "Set preferred Git remote to %s\n", remote)
	case app.DefaultRemoteActionUnset:
		switch len(result.Cleared) {
		case 0:
			_, _ = fmt.Fprintln(writer, "No preferred Git remote was set.")
		case 1:
			_, _ = fmt.Fprintf(writer, "Unset preferred Git remote %s\n", sanitizeTerminalText(result.Cleared[0]))
		default:
			sanitized := make([]string, len(result.Cleared))
			for i, name := range result.Cleared {
				sanitized[i] = sanitizeTerminalText(name)
			}
			_, _ = fmt.Fprintf(writer, "Unset preferred Git remotes: %s\n", strings.Join(sanitized, ", "))
		}
	default:
		rows := make([][]string, 0, len(result.Candidates))
		for _, candidate := range result.Candidates {
			preferred := ""
			if candidate.Preferred {
				preferred = "✓"
			}
			rows = append(rows, []string{
				preferred,
				sanitizeTerminalText(candidate.Remote),
				sanitizeTerminalText(candidate.Target),
				sanitizeTerminalText(candidate.Host),
			})
		}
		renderTable(writer, []string{"DEFAULT", "REMOTE", "REPOSITORY", "HOST"}, rows, "No Git remotes point to a Tangled repository.")
	}
}
