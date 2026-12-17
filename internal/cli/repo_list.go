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
	renderRepoTable(writer, items, false)
}

func renderRepoTable(writer io.Writer, items []app.RepoItem, includeStars bool) {
	header := []string{"NAME", "KNOT", "DESCRIPTION", "CREATED"}
	if includeStars {
		header[3] = "STARS"
	}
	if len(items) == 0 {
		renderTable(writer, header, nil, "No repositories found.")
		return
	}
	caps := detectTerminalCaps(writer)
	if !caps.richLayout() {
		rows := repoRows(items, includeStars)
		if includeStars {
			for i, repo := range items {
				rows[i][0] = repo.Author + "/" + repo.Name
			}
		}
		renderPlainTable(writer, header, rows)
		return
	}

	theme := newTheme(caps)
	rows := make([][]string, 0, len(items))
	for _, repo := range items {
		name := theme.bold.Render(sanitizeTerminalText(repo.Name))
		if includeStars {
			name = theme.muted.Render(sanitizeTerminalText(repo.Author)) + theme.subtle.Render("/") + name
		}
		if repo.Private {
			name += "  " + theme.renderPill("private", theme.draftColor)
		}
		last := shortDate(repo.CreatedAt)
		if includeStars {
			if repo.Stars > 0 {
				last = theme.commitHash.Render("★ " + strconv.FormatInt(repo.Stars, 10))
			} else {
				last = theme.subtle.Render("☆ 0")
			}
		}
		rows = append(rows, []string{
			name,
			sanitizeTerminalText(repo.Knot),
			sanitizeTerminalText(repo.Description),
			last,
		})
	}

	out := formatRuledTable(header, rows, theme, ruledTableOptions{
		rightAlign:  []bool{false, false, false, includeStars},
		flexColumns: []int{2, 0, 1},
		preStyled:   []bool{true, false, false, includeStars},
	})
	out += theme.renderSummaryFooter(pluralCount(len(items), "repository", "repositories"))
	_ = writeStyledWithCaps(writer, caps, out)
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
