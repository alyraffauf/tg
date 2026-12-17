package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type artifactUploadService interface {
	UploadArtifacts(context.Context, app.Target, app.ArtifactUploadOptions) (*app.ArtifactUploadResult, error)
	TargetFromCWD(context.Context) (app.Target, error)
}

func newArtifactUploadCommand(service artifactUploadService) *cobra.Command {
	var tag string
	var name string
	var repository string

	command := &cobra.Command{
		Use:   "upload <file>...",
		Short: "Upload release artifacts to a tag",
		Long: `Upload one or more local files to a repository's knot and attach them to a tag.

Each file must be a non-empty regular file of at most 50 MiB (52,428,800 bytes).
If a file fails, the upload stops immediately and reports any artifacts already
uploaded. Use --name to override the artifact filename when uploading a single
file.`,
		Example: `  tg artifact upload --tag v1.2.0 dist/tg-linux.tar.gz dist/tg-linux.tar.gz.sha256
  tg artifact upload --tag v1.2.0 --name tg-v1.2.0.tar.gz dist/build.tar.gz`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			target, err := resolveTargetFlag(ctx, repository, service)
			if err != nil {
				return err
			}
			result, err := service.UploadArtifacts(ctx, target, app.ArtifactUploadOptions{
				Tag:   tag,
				Name:  name,
				Files: args,
			})
			// A multi-file upload can fail after earlier files succeeded; emit
			// completed receipts before returning the error.
			if result != nil && (err == nil || len(result.Items) > 0) {
				if outputErr := output(cmd, result, func(result *app.ArtifactUploadResult) {
					renderArtifactUpload(cmd.OutOrStdout(), result)
				}); outputErr != nil {
					return errors.Join(err, outputErr)
				}
			}
			return err
		},
	}

	command.Flags().StringVar(&tag, "tag", "", "Tag to attach the uploaded file(s) to (required)")
	command.Flags().StringVar(&name, "name", "", "Override the artifact name (only valid with a single file)")
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repo DID")
	_ = command.MarkFlagRequired("tag")
	return command
}

func renderArtifactUpload(writer io.Writer, result *app.ArtifactUploadResult) {
	for _, item := range result.Items {
		if item.DownloadURL != "" {
			_, _ = fmt.Fprintf(writer, "Uploaded %s (%s) to %s: %s\n", item.Name, formatByteSize(item.Size), item.Tag, item.DownloadURL)
		} else {
			_, _ = fmt.Fprintf(writer, "Uploaded %s (%s) to %s (%s)\n", item.Name, formatByteSize(item.Size), item.Tag, item.Rkey)
		}
	}
}
