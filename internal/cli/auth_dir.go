package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newAuthDirCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "dir",
		Short: "Print the directory where file-backed credentials are stored",
		Long: `Print the directory where tg stores file-backed credentials when using --insecure
($XDG_DATA_HOME/tg, or ~/.local/share/tg by default).

By default, tg stores OAuth and app-password sessions in the OS keyring rather
than on disk.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			result, err := service.AuthDir()
			if err != nil {
				return err
			}
			return output(cmd, result, func(r *app.AuthDirResult) {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), r.Path)
			})
		},
	}
}
