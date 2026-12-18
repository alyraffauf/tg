package cli

import (
	"context"
	"errors"
	"io"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type secretListService interface {
	cwdTargetResolver
	ListSecrets(context.Context, app.Target) (*app.SecretListResult, error)
}

func newSecretListCommand(service secretListService) *cobra.Command {
	var repository string
	command := &cobra.Command{
		Use:     "list [handle/repo | repo-did]",
		Aliases: []string{"ls"},
		Short:   "List CI secret keys",
		Long: `List CI secret keys and metadata for a repository. Secret values are never returned.

Requires authentication as the repository owner or a collaborator. Without a
repository argument or --repo, tg uses the origin remote in the current directory.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if repository != "" && len(args) > 0 {
				return errors.New("cannot specify both --repo and a repository argument")
			}
			var target app.Target
			var err error
			if len(args) == 1 {
				target, err = app.ParseTarget(args[0])
			} else {
				target, err = resolveTargetFlag(cmd.Context(), repository, service)
			}
			if err != nil {
				return err
			}
			result, err := service.ListSecrets(cmd.Context(), target)
			if err != nil {
				return err
			}
			return output(cmd, result, func(result *app.SecretListResult) {
				renderSecretList(cmd.OutOrStdout(), result.Items)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repo DID")
	return command
}

func secretCreator(author app.Author) string {
	if author.Handle != "" {
		return author.Handle
	}
	return author.DID
}

func renderSecretList(writer io.Writer, items []app.SecretItem) {
	header := []string{"KEY", "ADDED BY", "CREATED"}
	if len(items) == 0 {
		renderTable(writer, header, nil, "No secrets found.")
		return
	}
	caps := detectTerminalCaps(writer)
	if !caps.interactive {
		rows := make([][]string, 0, len(items))
		for _, item := range items {
			rows = append(rows, []string{
				item.Key,
				secretCreator(item.CreatedBy),
				shortDate(item.CreatedAt),
			})
		}
		renderPlainTable(writer, header, rows)
		return
	}

	theme := newTheme(caps)
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		rows = append(rows, []string{
			sanitizeTerminalText(item.Key),
			sanitizeTerminalText(secretCreator(item.CreatedBy)),
			shortDate(item.CreatedAt),
		})
	}
	out := formatRuledTable(header, rows, theme, ruledTableOptions{})
	out += theme.renderSummaryFooter(pluralCount(len(items), "secret", "secrets"))
	_ = writeStyledWithCaps(writer, caps, out)
}
