package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type repoForkService interface {
	ForkRepoWithOptions(ctx context.Context, in app.ForkRepoInput) (*app.RepoForkResult, error)
}

func newRepoForkCommand(service repoForkService) *cobra.Command {
	var knotHost string
	var private bool
	command := &cobra.Command{
		Use:   "fork <handle/repo> [name]",
		Short: "Fork a repository",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightWriteTemplate(cmd, slotCreated); err != nil {
				return err
			}
			ctx := cmd.Context()
			source, err := app.ParseTarget(args[0])
			if err != nil {
				return err
			}
			name := source.Repo
			if len(args) == 2 {
				name = args[1]
			}
			result, err := service.ForkRepoWithOptions(ctx, app.ForkRepoInput{
				Source: source, Name: name, KnotHost: knotHost, Private: private,
			})
			// A failed fork can leave a repository behind; report it before the error.
			if result != nil {
				if outputErr := output(cmd, result, func(fork *app.RepoForkResult) { renderRepoFork(cmd, source, fork) }); outputErr != nil {
					return errors.Join(err, outputErr)
				}
			}
			return err
		},
	}
	command.Flags().StringVar(&knotHost, "knot", "", "Knot host (default: source repository's Knot)")
	command.Flags().BoolVar(&private, "private", false, "Make the fork private. Forks of private repositories are always private.")
	return command
}

func renderRepoFork(cmd *cobra.Command, source app.Target, fork *app.RepoForkResult) {
	if !fork.Declared && fork.RepoDID != "" {
		if fork.Private {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Could not confirm setup for private repository %s/%s. Check repository DID %s before retrying.\n", fork.Handle, fork.Name, fork.RepoDID)
		} else {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Repository %s has no confirmed owner declaration; inspect it before retrying\n", fork.RepoDID)
		}
		return
	}
	if isQuiet(cmd) {
		return
	}
	if fork.Private {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Forked %s as private repository %s/%s\n", source, fork.Handle, fork.Name)
	} else {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Forked %s as %s/%s\n", source, fork.Handle, fork.Name)
	}
	if fork.ImportStatus != "" {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Import: %s\n", fork.ImportStatus)
	}
}
