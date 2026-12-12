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
	columns string
}

func (flags *listFlags) add(command *cobra.Command, states string) {
	command.Flags().StringArrayVar(&flags.labels, "label", nil, "Filter by exact label name (repeat to require all labels)")
	command.Flags().StringVar(&flags.author, "author", "", "Filter by author handle or DID")
	command.Flags().StringVar(&flags.state, "state", "", "Filter by state: "+states)
	command.Flags().Int64Var(&flags.limit, "limit", 0, "Maximum number of results")
	command.Flags().StringVar(&flags.order, "order", "", "Sort order: asc or desc")
	command.Flags().StringVar(&flags.columns, "columns", "", "Comma-separated table columns for human and Markdown output (branch is for PRs): "+validListColumnNames())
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
		Author: flags.author,
		State:  flags.state,
		Limit:  flags.limit,
		Order:  flags.order,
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
			return outputWithMarkdown(cmd, result, func(w io.Writer, result *app.ItemListResult) error {
				err := renderItemListMarkdown(w, result.Items, columns, "No issues found.")
				renderRecordWarnings(cmd.ErrOrStderr(), result.Warnings)
				return err
			}, func(result *app.ItemListResult) {
				renderListWithColumns(cmd.OutOrStdout(), result.Items, columns, "No issues found.")
				renderRecordWarnings(cmd.ErrOrStderr(), result.Warnings)
			})
		},
	}
	flags.add(command, "open, closed or completed")
	return command
}
