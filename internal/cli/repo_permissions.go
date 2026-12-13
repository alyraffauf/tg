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
			return output(cmd, result, func(perms *app.RepoPermissionsResult) {
				renderRepoPermissions(cmd.OutOrStdout(), perms)
			})
		},
	}
}

func renderRepoPermissions(writer io.Writer, perms *app.RepoPermissionsResult) {
	fields := []detailField{
		{"Repo DID", perms.RepoDID},
	}
	if perms.Viewer != "" {
		fields = append(fields, detailField{"Viewer", perms.Viewer})
	}
	fields = append(fields,
		detailField{"Role", perms.Role},
		detailField{"Can Push", strconv.FormatBool(perms.CanPush)},
		detailField{"Can Contribute", formatOptionalBool(perms.CanContribute)},
	)
	if perms.ContributionPolicy != "" {
		fields = append(fields, detailField{"Policy", perms.ContributionPolicy})
	}
	renderDetail(writer, fields, "")
}

func formatOptionalBool(value *bool) string {
	if value == nil {
		return "unknown"
	}
	return strconv.FormatBool(*value)
}
