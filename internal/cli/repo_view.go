package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type repoViewService interface {
	ViewRepo(context.Context, app.Target) (*app.RepoItem, error)
	PipelineStatus(context.Context, app.Target, ...app.PipelineStatusOptions) (*app.PipelineStatusResult, error)
	RepoReadme(context.Context, app.Target) (string, error)
	ResolveRepoWebURL(context.Context, app.Target) (string, error)
}

func newRepoViewCommand(service repoViewService) *cobra.Command {
	var openWeb bool

	command := &cobra.Command{
		Use:   "view <handle/repo | repo-did>",
		Short: "View a repository",
		Long:  `View a repository and its latest pipeline status, when available. Pass --web to open the repository in your browser instead of printing it.`,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if openWeb {
				if err := rejectWebOutputConflict(cmd); err != nil {
					return err
				}
			}
			ctx := cmd.Context()
			target, err := app.ParseTarget(args[0])
			if err != nil {
				return err
			}
			if openWeb {
				targetURL, urlErr := service.ResolveRepoWebURL(ctx, target)
				if urlErr != nil {
					return urlErr
				}
				return openInBrowser(cmd, targetURL)
			}
			item, err := service.ViewRepo(ctx, target)
			if err != nil {
				return err
			}
			if status, statusErr := service.PipelineStatus(ctx, target); statusErr == nil {
				item.Pipeline = status.Pipeline
			} else {
				renderCommandWarning(cmd, fmt.Sprintf("pipeline status unavailable: %v", statusErr))
			}
			meta := templateMeta{repo: target.String()}
			if templateUsesField(cmd, slotRepoView, "Repo", "readme") {
				meta.readme = loadRepoReadme(ctx, service, target, cmd.ErrOrStderr())
			}
			setTemplateMeta(cmd, meta)
			return outputWithMarkdownPaged(cmd, item, func(w io.Writer, item *app.RepoItem) error {
				readme := loadRepoReadme(ctx, service, target, commandWarningWriter(cmd))
				return renderRepoViewMarkdown(w, item, readme)
			}, func(item *app.RepoItem) {
				readme := loadRepoReadme(ctx, service, target, commandWarningWriter(cmd))
				renderRepoViewDetail(cmd.OutOrStdout(), item, readme)
			})
		},
	}
	command.Flags().BoolVarP(&openWeb, "web", "w", false, "Open the repository in your browser")
	return command
}

func loadRepoReadme(ctx context.Context, service repoViewService, target app.Target, errOut io.Writer) string {
	readme, err := service.RepoReadme(ctx, target)
	if err != nil {
		renderWarning(errOut, fmt.Sprintf("readme unavailable: %v", err))
	}
	return readme
}

func renderRepoViewDetail(out io.Writer, item *app.RepoItem, readme string) {
	theme := themeFor(out)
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
		website := renderHyperlink(theme, sanitizeTerminalText(item.Website))
		plainFields = append(plainFields, detailField{"Website", website})
		fields = append(fields, detailField{"Website", website})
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
		styledSource := sanitizeTerminalText(source)
		if linkableURL(styledSource) {
			styledSource = renderHyperlink(theme, styledSource)
		}
		plainFields = append(plainFields, detailField{"Source", styledSource})
		fields = append(fields, detailField{"Source", styledSource})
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
