package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type artifactDeleteService interface {
	DeleteArtifact(context.Context, app.Target, app.ArtifactDeleteOptions) (*app.ArtifactDeleteResult, error)
	TargetFromCWD(context.Context) (app.Target, error)
}

func newArtifactDeleteCommand(service artifactDeleteService) *cobra.Command {
	var tag string
	var repository string

	command := &cobra.Command{
		Use:     "delete <artifact>",
		Aliases: []string{"rm"},
		Short:   "Delete a release artifact",
		Long: `Delete a release artifact by its record key, AT URI, or filename on a tag.

Without --tag, <artifact> is the artifact's record key (from "tg artifact list")
or its full at:// URI. With --tag, <artifact> is the artifact's name on that tag.`,
		Example: `  tg artifact delete --tag v1.2.0 tg-linux.tar.gz
  tg artifact delete 3mzcmrxt3wqeh
  tg artifact delete at://did:plc:example/org.tangled.repo.artifact/3mzcmrxt3wqeh`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			var target app.Target
			var err error
			switch {
			case repository != "":
				target, err = resolveTargetFlag(ctx, repository, service)
			case strings.TrimSpace(tag) == "" && strings.HasPrefix(strings.TrimSpace(args[0]), "at://"):
				target = app.Target{}
			default:
				target, err = service.TargetFromCWD(ctx)
			}
			if err != nil {
				return err
			}
			result, err := service.DeleteArtifact(ctx, target, app.ArtifactDeleteOptions{
				Artifact: args[0],
				Tag:      tag,
			})
			if err != nil {
				return err
			}
			return output(cmd, result, func(result *app.ArtifactDeleteResult) {
				if result.Name != "" && result.Tag != "" {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted artifact %s from %s (%s)\n", result.Name, result.Tag, result.Rkey)
					return
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted artifact %s\n", result.Rkey)
			})
		},
	}

	command.Flags().StringVar(&tag, "tag", "", "Look up the artifact by name on this tag")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repo DID")
	return command
}
