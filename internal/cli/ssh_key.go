package cli

import (
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newSSHKeyCommand(_ *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "ssh-key",
		Short: "Manage SSH keys",
	}
}
