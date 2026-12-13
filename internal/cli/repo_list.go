package cli

import (
	"io"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newRepoListCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "list [handle]",
		Short: "List an account's repositories",
		Long: `List repositories owned by a Tangled account.

Without a handle, tg lists repositories owned by your account.`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			handle, err := resolveHandleOrSelf(ctx, args, service)
			if err != nil {
				return err
			}
			result, err := service.ListRepos(ctx, handle)
			if err != nil {
				return err
			}
			return outputWithMarkdown(cmd, result, func(w io.Writer, result *app.RepoListResult) error {
				err := renderRepoListMarkdown(w, result.Items, false)
				renderRecordWarnings(cmd.ErrOrStderr(), result.Warnings)
				return err
			}, func(result *app.RepoListResult) {
				renderRepoList(cmd.OutOrStdout(), result.Items)
				renderRecordWarnings(cmd.ErrOrStderr(), result.Warnings)
			})
		},
	}
}

func renderRepoList(writer io.Writer, items []app.RepoItem) {
	rows := repoRows(items, false)
	renderTable(writer, []string{"NAME", "KNOT", "DESCRIPTION", "CREATED"}, rows, "No repositories found.")
}

func repoRows(items []app.RepoItem, includeStars bool) [][]string {
	rows := make([][]string, 0, len(items))
	for _, repo := range items {
		name := repo.Name
		if repo.Private {
			name += " [private]"
		}
		row := []string{name, repo.Knot, repo.Description}
		if includeStars {
			row = append(row, strconv.FormatInt(repo.Stars, 10))
		} else {
			row = append(row, shortDate(repo.CreatedAt))
		}
		rows = append(rows, row)
	}
	return rows
}
