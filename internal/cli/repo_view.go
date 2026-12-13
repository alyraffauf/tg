package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newRepoViewCommand(service *app.Service) *cobra.Command {
	command := &cobra.Command{
		Use:   "view <handle/repo | repo-did>",
		Short: "View a repository",
		Long:  `View a repository and its latest pipeline status, when available.`,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			target, err := app.ParseTarget(args[0])
			if err != nil {
				return err
			}
			item, err := service.ViewRepo(ctx, target)
			if err != nil {
				return err
			}
			if status, statusErr := service.PipelineStatus(ctx, target); statusErr == nil {
				item.Pipeline = status.Pipeline
			} else {
				renderWarning(cmd.ErrOrStderr(), fmt.Sprintf("pipeline status unavailable: %v", statusErr))
			}
			return outputWithMarkdown(cmd, item, func(w io.Writer, item *app.RepoItem) error {
				readme := loadRepoReadme(ctx, service, target, cmd.ErrOrStderr())
				return renderRepoViewMarkdown(w, item, readme)
			}, func(item *app.RepoItem) {
				readme := loadRepoReadme(ctx, service, target, cmd.ErrOrStderr())
				renderRepoViewDetail(cmd.OutOrStdout(), item, readme)
			})
		},
	}
	return command
}

func loadRepoReadme(ctx context.Context, service *app.Service, target app.Target, errOut io.Writer) string {
	readme, err := service.RepoReadme(ctx, target)
	if err != nil {
		renderWarning(errOut, fmt.Sprintf("readme unavailable: %v", err))
	}
	return readme
}

func renderRepoViewDetail(out io.Writer, item *app.RepoItem, readme string) {
	plainFields := []detailField{
		{"Name", item.Name},
		{"Description", item.Description},
		{"URI", item.URI},
		{"Knot", item.Knot},
		{"Created", localTimestamp(item.CreatedAt)},
	}
	fields := []detailField{
		{"Knot", item.Knot},
		{"URI", item.URI},
		{"Created", localTimestamp(item.CreatedAt)},
	}
	if item.Private {
		plainFields = append(plainFields, detailField{"Visibility", "private"})
		fields = append(fields, detailField{"Visibility", "private"})
	}
	if item.Website != "" {
		plainFields = append(plainFields, detailField{"Website", item.Website})
		fields = append(fields, detailField{"Website", item.Website})
	}
	if item.Spindle != "" {
		plainFields = append(plainFields, detailField{"Spindle", item.Spindle})
		fields = append(fields, detailField{"Spindle", item.Spindle})
	}
	if item.ContributionPolicy != "" {
		plainFields = append(plainFields, detailField{"Contributions", item.ContributionPolicy})
		fields = append(fields, detailField{"Contributions", item.ContributionPolicy})
	}
	if len(item.Topics) > 0 {
		topics := strings.Join(item.Topics, ", ")
		plainFields = append(plainFields, detailField{"Topics", topics})
		fields = append(fields, detailField{"Topics", topics})
	}
	if source := formatRepoSource(item.Source); source != "" {
		plainFields = append(plainFields, detailField{"Source", source})
		fields = append(fields, detailField{"Source", source})
	}
	if labels := labelNames(item.Labels); labels != "" {
		plainFields = append(plainFields, detailField{"Labels", labels})
	}
	if item.RepoDid != "" {
		plainFields = append(plainFields, detailField{"Repo DID", item.RepoDid})
		fields = append(fields, detailField{"Repo DID", item.RepoDid})
	}
	if item.Pipeline != nil {
		summary := pipelineStatusSummary(out, item.Pipeline.Workflows)
		plainFields = append(plainFields, detailField{"Pipeline", summary})
		fields = append(fields, detailField{"Pipeline", summary})
	}
	renderDetailDocument(out, detailDocument{
		title:       item.Name,
		identifier:  item.Author,
		subtitle:    item.Description,
		fields:      fields,
		labels:      item.Labels,
		body:        readme,
		plainFields: plainFields,
	})
}

func formatRepoSource(source *app.RepoSource) string {
	if source == nil {
		return ""
	}
	if source.Kind == "tangled" {
		return source.Repo
	}
	return source.URL
}
