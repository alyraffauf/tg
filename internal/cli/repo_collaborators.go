package cli

import (
	"io"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newRepoCollaboratorsCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "collaborators [handle/repo | repo-did]",
		Short: "List repository collaborators",
		Long: `List collaborator grants on a repository.

Without a repository, tg uses the origin remote in the current directory.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			target, err := resolveTarget(ctx, args, service)
			if err != nil {
				return err
			}
			result, err := service.ListCollaborators(ctx, target)
			if err != nil {
				return err
			}
			return outputWithMarkdown(cmd, result, func(w io.Writer, res *app.CollaboratorListResult) error {
				err := renderCollaboratorListMarkdown(w, res.Items)
				renderRecordWarnings(cmd.ErrOrStderr(), res.Warnings)
				return err
			}, func(res *app.CollaboratorListResult) {
				renderCollaboratorList(cmd.OutOrStdout(), res.Items)
				renderRecordWarnings(cmd.ErrOrStderr(), res.Warnings)
			})
		},
	}
}

func renderCollaboratorList(writer io.Writer, items []app.Collaborator) {
	header := []string{"COLLABORATOR", "ADDED BY", "EFFECTIVE", "VERIFIED"}
	if len(items) == 0 {
		renderTable(writer, header, nil, "No collaborators found.")
		return
	}
	caps := detectTerminalCaps(writer)
	if !caps.interactive {
		rows := make([][]string, 0, len(items))
		for _, item := range items {
			verified := ""
			if item.VerifiedAt != "" {
				verified = shortDate(item.VerifiedAt)
			}
			rows = append(rows, []string{
				item.Subject.Handle,
				item.AddedBy.Handle,
				shortDate(item.EffectiveSince),
				verified,
			})
		}
		renderPlainTable(writer, header, rows)
		return
	}

	theme := newTheme(caps)
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		verified := "—"
		if item.VerifiedAt != "" {
			verified = "✓ " + shortDate(item.VerifiedAt)
		}
		rows = append(rows, []string{
			sanitizeTerminalText(item.Subject.Handle),
			sanitizeTerminalText(item.AddedBy.Handle),
			shortDate(item.EffectiveSince),
			verified,
		})
	}
	out := formatRuledTable(header, rows, theme, ruledTableOptions{})
	out += theme.renderSummaryFooter(pluralCount(len(items), "collaborator", "collaborators"))
	_ = writeStyledWithCaps(writer, caps, out)
}
