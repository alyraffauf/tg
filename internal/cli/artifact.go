package cli

import (
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newArtifactCommand(_ *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "artifact",
		Short: "Manage release artifacts",
		Long: `List, upload, and delete release artifacts attached to repository tags.

An artifact is a file attached to a git tag's commit. The repository's knot
stores both the blob and its org.tangled.repo.artifact record.`,
	}
}
