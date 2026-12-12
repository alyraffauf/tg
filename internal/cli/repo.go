package cli

import (
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newRepoCommand(_ *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "repo",
		Short: "Work with repositories",
	}
}
