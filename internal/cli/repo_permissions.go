package cli

import (
	"io"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newRepoPermissionsCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "permissions [handle/repo | repo-did]",
		Short: "Check your permissions on a repository",
		Long: `Inspect your advisory role and permissions (owner, collaborator, reader, or
anonymous) on a repository.

Without a repository, tg uses the origin remote in the current directory.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			target, err := resolveTarget(ctx, args, service)
			if err != nil {
				return err
			}
			result, err := service.RepoPermissions(ctx, target)
			if err != nil {
				return err
			}
			return outputPaged(cmd, result, func(perms *app.RepoPermissionsResult) {
				renderRepoPermissions(cmd.OutOrStdout(), perms)
			})
		},
	}
}

func renderRepoPermissions(writer io.Writer, perms *app.RepoPermissionsResult) {
	plainFields := []detailField{
		{"Repo DID", perms.RepoDID},
	}
	if perms.Viewer != "" {
		plainFields = append(plainFields, detailField{"Viewer", perms.Viewer})
	}
	plainFields = append(plainFields,
		detailField{"Role", perms.Role},
		detailField{"Can Push", strconv.FormatBool(perms.CanPush)},
		detailField{"Can Contribute", formatOptionalBool(perms.CanContribute)},
	)
	if perms.ContributionPolicy != "" {
		plainFields = append(plainFields, detailField{"Policy", perms.ContributionPolicy})
	}

	theme := themeFor(writer)
	fields := []detailField{
		{"Repo DID", theme.muted.Render(sanitizeTerminalText(perms.RepoDID))},
		{"Can Push", renderPermissionBool(theme, &perms.CanPush)},
		{"Can Contribute", renderPermissionBool(theme, perms.CanContribute)},
	}
	if perms.ContributionPolicy != "" {
		fields = append(fields, detailField{"Policy", sanitizeTerminalText(perms.ContributionPolicy)})
	}
	var meta []string
	if perms.Viewer != "" {
		meta = append(meta, sanitizeTerminalText(perms.Viewer))
	}
	renderDetailDocument(writer, detailDocument{
		title:       "Repository Permissions",
		state:       perms.Role,
		meta:        meta,
		fields:      fields,
		plainFields: plainFields,
	})
}

func renderPermissionBool(theme uiTheme, value *bool) string {
	if value == nil {
		return theme.muted.Render("unknown")
	}
	if *value {
		return theme.active.Render("✓ yes")
	}
	return theme.muted.Render("✗ no")
}

func formatOptionalBool(value *bool) string {
	if value == nil {
		return "unknown"
	}
	return strconv.FormatBool(*value)
}
