package cli

import (
	"io"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newAuthLogoutCommand(service *app.Service) *cobra.Command {
	var logoutAll bool

	command := &cobra.Command{
		Use:   "logout",
		Short: "Log out of an account",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightDynamicTemplate(cmd, &app.AuthLogoutResult{}); err != nil {
				return err
			}
			result, err := service.Logout(cmd.Context(), logoutAll)
			if err != nil {
				return err
			}
			return outputStatus(cmd, result, func(r *app.AuthLogoutResult) {
				renderAuthLogout(cmd.OutOrStdout(), r)
			})
		},
	}
	command.Flags().BoolVar(&logoutAll, "all", false, "Log out all accounts")
	return command
}

func renderAuthLogout(writer io.Writer, result *app.AuthLogoutResult) {
	styles := authOutputStylesFor(writer)
	if result.WasLoggedIn {
		writeAuthHeading(writer, styles, styles.active, "✓", "Logged out")
		return
	}
	writeAuthHeading(writer, styles, styles.inactive, "○", "Not logged in")
}
