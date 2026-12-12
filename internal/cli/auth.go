package cli

import (
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newAuthCommand(_ *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "auth",
		Short: "Log in and manage accounts",
	}
}
