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

type artifactListService interface {
	ListArtifacts(context.Context, app.Target, app.ArtifactListOptions) (*app.ArtifactListResult, error)
	TargetFromCWD(context.Context) (app.Target, error)
}

func newArtifactListCommand(service artifactListService) *cobra.Command {
	var tag string
	var limit int64
	var order string
	var repository string

	command := &cobra.Command{
		Use:     "list [handle/repo | repo-did]",
		Aliases: []string{"ls"},
		Short:   "List release artifacts",
		Long: `List release artifacts for a repository, or only those attached to one tag.

Without a repository argument or --repo flag, tg detects the repository from
Git remotes in the current directory.`,
		Example: `  tg artifact list
  tg artifact list --tag v1.2.0
  tg artifact list aly.gg/tg --limit 10 --order oldest`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("limit") && (limit <= 0 || limit > 1000) {
				return errors.New("artifact list limit must be between 1 and 1000")
			}
			if len(args) > 0 && repository != "" {
				return errors.New("cannot specify both a positional repository and --repo")
			}
			ctx := cmd.Context()
			var target app.Target
			var err error
			if len(args) == 1 {
				target, err = app.ParseTarget(args[0])
			} else {
				target, err = resolveTargetFlag(ctx, repository, service)
			}
			if err != nil {
				return err
			}
			result, err := service.ListArtifacts(ctx, target, app.ArtifactListOptions{
				Tag:   tag,
				Limit: limit,
				Order: order,
			})
			if err != nil {
				return err
			}
			emptyMessage := artifactListEmptyMessage(tag)
			return outputWithMarkdown(cmd, result, func(w io.Writer, result *app.ArtifactListResult) error {
				err := renderArtifactListMarkdown(w, result.Items, emptyMessage)
				renderRecordWarnings(cmd.ErrOrStderr(), result.Warnings)
				return err
			}, func(result *app.ArtifactListResult) {
				renderArtifactList(cmd.OutOrStdout(), result.Items, emptyMessage)
				renderRecordWarnings(cmd.ErrOrStderr(), result.Warnings)
			})
		},
	}

	command.Flags().StringVar(&tag, "tag", "", "Only list artifacts attached to this tag")
	command.Flags().Int64VarP(&limit, "limit", "L", 0, "Maximum number of artifacts to return (1-1000)")
	command.Flags().StringVar(&order, "order", "", "Sort order: desc (newest) or asc (oldest)")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repo DID")
	return command
}

func artifactListEmptyMessage(tag string) string {
	trimmed := strings.TrimPrefix(strings.TrimSpace(tag), "refs/tags/")
	if trimmed != "" {
		return fmt.Sprintf("No artifacts found for tag %s.", trimmed)
	}
	return "No artifacts found."
}

func artifactAuthorDisplay(author app.Author) string {
	if author.Handle != "" {
		return author.Handle
	}
	if author.DID != "" {
		return author.DID
	}
	return "—"
}

func artifactTagDisplay(tags []string) string {
	if len(tags) == 0 {
		return "—"
	}
	return strings.Join(tags, ", ")
}

func renderArtifactList(writer io.Writer, items []app.Artifact, emptyMessage string) {
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		rows = append(rows, []string{
			item.Rkey,
			item.Name,
			artifactTagDisplay(item.Tags),
			shortCommit(item.Commit),
			formatByteSize(item.Size),
			artifactAuthorDisplay(item.Author),
			shortDate(item.CreatedAt),
		})
	}
	renderTable(writer, []string{"ID", "NAME", "TAG", "COMMIT", "SIZE", "AUTHOR", "CREATED"}, rows, emptyMessage)
}
