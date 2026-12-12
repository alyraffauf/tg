package cli

import (
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newStringCommand(_ *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "string",
		Short: "Manage strings",
	}
}
