package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type labelListService interface {
	cwdTargetResolver
	ListLabels(context.Context, app.Target, app.LabelListOptions) (*app.LabelListResult, error)
}

func newLabelListCommand(service labelListService) *cobra.Command {
	var repository, order string
	var limit int64

	command := &cobra.Command{
		Use:     "list [handle/repo | repo-did]",
		Aliases: []string{"ls"},
		Short:   "List repository labels",
		Long: `List label definitions on a repository.

Without a repository, tg uses the origin remote in the current directory.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("limit") && limit <= 0 {
				return errors.New("label list limit must be positive")
			}
			target, err := resolveLabelListTarget(cmd.Context(), args, repository, service)
			if err != nil {
				return err
			}
			result, err := service.ListLabels(cmd.Context(), target, app.LabelListOptions{
				Limit: limit,
				Order: order,
			})
			if err != nil {
				return err
			}
			return outputWithMarkdown(cmd, result, func(w io.Writer, res *app.LabelListResult) error {
				err := renderLabelListMarkdown(w, res.Items)
				renderRecordWarnings(cmd.ErrOrStderr(), res.Warnings)
				return err
			}, func(res *app.LabelListResult) {
				renderLabelList(cmd.OutOrStdout(), res)
				renderRecordWarnings(cmd.ErrOrStderr(), res.Warnings)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repository DID")
	command.Flags().Int64VarP(&limit, "limit", "L", 0, "Maximum number of results")
	command.Flags().StringVar(&order, "order", "", "Sort order: asc or desc")
	return command
}

func resolveLabelListTarget(ctx context.Context, args []string, repoFlag string, service cwdTargetResolver) (app.Target, error) {
	if len(args) == 1 && repoFlag != "" {
		return app.Target{}, errors.New("specify a repository either positionally or with --repo, not both")
	}
	if len(args) == 1 {
		return app.ParseTarget(args[0])
	}
	return resolveTargetFlag(ctx, repoFlag, service)
}

func renderLabelList(writer io.Writer, result *app.LabelListResult) {
	header := []string{"NAME", "KEY", "COLOR", "CREATED"}
	if len(result.Items) == 0 {
		renderTable(writer, header, nil, "No labels found.")
		return
	}
	caps := detectTerminalCaps(writer)
	if !caps.interactive {
		rows := make([][]string, 0, len(result.Items))
		for _, item := range result.Items {
			rows = append(rows, []string{
				sanitizeTerminalText(item.Name),
				sanitizeTerminalText(item.Key),
				sanitizeTerminalText(item.Color),
				sanitizeTerminalText(shortDate(item.CreatedAt)),
			})
		}
		renderPlainTable(writer, header, rows)
		return
	}

	theme := newTheme(caps)
	rows := make([][]string, 0, len(result.Items))
	for _, item := range result.Items {
		colorCell := "—"
		if item.Color != "" {
			colorCell = item.Color
		}
		createdCell := "—"
		if item.CreatedAt != "" {
			createdCell = shortDate(item.CreatedAt)
		}
		badge := theme.renderLabelBadge(app.Label{
			Name:  item.Name,
			Color: item.Color,
			URI:   item.URI,
		}, 0)
		rows = append(rows, []string{
			badge,
			item.Key,
			colorCell,
			createdCell,
		})
	}
	out := formatRuledTable(header, rows, theme, ruledTableOptions{
		preStyled: []bool{true, false, false, false},
	})
	summary := pluralCount(len(result.Items), "label", "labels")
	if result.Total != nil && *result.Total > int64(len(result.Items)) {
		summary = fmt.Sprintf("Showing %d of %d labels", len(result.Items), *result.Total)
	}
	out += theme.renderSummaryFooter(summary)
	_ = writeStyledWithCaps(writer, caps, out)
}
