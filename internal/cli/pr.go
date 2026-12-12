package cli

import (
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newPRCommand(_ *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "pr",
		Short: "Work with pull requests",
	}
}
