package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type listFlags struct {
	labels  []string
	author  string
	state   string
	limit   int64
	order   string
	query   string
	since   string
	until   string
	sort    string
	columns string
}

func (flags *listFlags) add(command *cobra.Command, service *app.Service, states string) {
	command.Flags().StringArrayVar(&flags.labels, "label", nil, "Filter by label name or key (repeat to require all labels)")
	command.Flags().StringVar(&flags.author, "author", "", "Filter by author handle or DID")
	command.Flags().StringVar(&flags.state, "state", "", "Filter by state: "+states)
	command.Flags().Int64Var(&flags.limit, "limit", 0, "Maximum number of results")
	command.Flags().StringVar(&flags.order, "order", "", "Sort order: asc or desc")
	command.Flags().StringVarP(&flags.query, "query", "q", "", "Search query (free text and Bobbin qualifiers)")
	command.Flags().StringVar(&flags.since, "since", "", "Only items created at or after this RFC 3339 timestamp or YYYY-MM-DD date")
	command.Flags().StringVar(&flags.until, "until", "", "Only items created at or before this RFC 3339 timestamp or YYYY-MM-DD date")
	command.Flags().StringVar(&flags.sort, "sort", "", "Sort mode: created or relevance")
	command.Flags().StringVar(&flags.columns, "columns", "", "Comma-separated table columns for human and Markdown output (branch is for PRs): "+validListColumnNames())
	_ = command.RegisterFlagCompletionFunc("author", completeHandleFlag(service))
	_ = command.RegisterFlagCompletionFunc("columns", func(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		return completeListColumns(toComplete), cobra.ShellCompDirectiveNoSpace | cobra.ShellCompDirectiveNoFileComp
	})
}

func (flags *listFlags) parsedColumns(command *cobra.Command) ([]listColumn, error) {
	if !command.Flags().Changed("columns") {
		return nil, nil
	}
	if strings.TrimSpace(flags.columns) == "" {
		return nil, fmt.Errorf("columns cannot be empty (valid: %s)", validListColumnNames())
	}
	return parseListColumns(flags.columns)
}

func (flags *listFlags) options(command *cobra.Command) (app.ListOptions, error) {
	if command.Flags().Changed("limit") && flags.limit <= 0 {
		return app.ListOptions{}, errors.New("list limit must be positive")
	}
	return app.ListOptions{
		Labels: flags.labels,
		Author: strings.TrimPrefix(flags.author, "@"),
		State:  flags.state,
		Limit:  flags.limit,
		Order:  flags.order,
		Query:  flags.query,
		Since:  flags.since,
		Until:  flags.until,
		Sort:   flags.sort,
	}, nil
}

func newIssueListCommand(service *app.Service) *cobra.Command {
	var flags listFlags
	command := &cobra.Command{
		Use:   "list [handle/repo]",
		Short: "List issues",
		Long: `List issues for a repository.

Without a repository, tg uses the origin remote in the current directory.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options, err := flags.options(cmd)
			if err != nil {
				return err
			}
			columns, err := flags.parsedColumns(cmd)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			target, err := resolveTarget(ctx, args, service)
			if err != nil {
				return err
			}
			result, err := service.ListIssues(ctx, target, options)
			if err != nil {
				return err
			}
			setTemplateMeta(cmd, templateMeta{repo: target.String()})
			return outputWithMarkdownPaged(cmd, result, func(w io.Writer, result *app.ItemListResult) error {
				err := renderItemListMarkdown(w, result.Items, columns, "No issues found.")
				renderCommandRecordWarnings(cmd, result.Warnings)
				return err
			}, func(result *app.ItemListResult) {
				out := cmd.OutOrStdout()
				avatars := loadAvatarsForWriter(ctx, service, out, itemAuthorDIDs(result.Items))
				avatars.transmit(out)
				renderListWithColumnsAndAvatars(out, result.Items, columns, avatars, "No issues found.")
				if !isQuiet(cmd) {
					renderListSummaryFooter(out, result, false)
				}
				renderCommandRecordWarnings(cmd, result.Warnings)
			})
		},
	}
	flags.add(command, service, "open, closed or completed")
	return command
}
