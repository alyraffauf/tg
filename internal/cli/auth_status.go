package cli

import (
	"fmt"
	"io"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newAuthStatusCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the active account",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := service.AuthStatus(cmd.Context())
			if err != nil {
				return err
			}
			return outputPaged(cmd, result, func(r *app.AuthStatusResult) {
				out := cmd.OutOrStdout()
				var avatars *avatarSet
				if r.Authenticated {
					avatars = loadAvatarsForWriter(cmd.Context(), service, out, []string{r.DID, r.ControllerDID})
					avatars.transmit(out)
				}
				renderAuthStatusWithAvatars(out, r, avatars)
			})
		},
	}
}

func renderAuthStatus(writer io.Writer, result *app.AuthStatusResult) {
	renderAuthStatusWithAvatars(writer, result, nil)
}

func renderAuthStatusWithAvatars(writer io.Writer, result *app.AuthStatusResult, avatars *avatarSet) {
	styles := authOutputStylesFor(writer)
	if !result.Authenticated {
		writeAuthHeading(writer, styles, styles.inactive, "○", "Not logged in")
		writeAuthDetail(writer, styles, "Action", "tg auth login <handle>")
		return
	}

	switch result.Status {
	case app.SessionStatusActive:
		writeAuthHeading(writer, styles, styles.active, "✓", "Authenticated")
		writeAuthIdentity(writer, styles, result, avatars)
		writeAuthDetail(writer, styles, "Session", "Active")
	case app.SessionStatusExpired:
		writeAuthHeading(writer, styles, styles.warning, "!", "Session expired")
		writeAuthIdentity(writer, styles, result, avatars)
		writeAuthDetail(writer, styles, "Action", "tg auth login "+result.Handle)
	case app.SessionStatusUnknown:
		writeAuthHeading(writer, styles, styles.warning, "?", "Could not verify session")
		writeAuthIdentity(writer, styles, result, avatars)
		writeAuthDetail(writer, styles, "Reason", "Network error")
		writeAuthDetail(writer, styles, "Retry", "tg auth status")
	}
}

type authOutputStyles struct {
	caps     terminalCaps
	active   lipgloss.Style
	inactive lipgloss.Style
	warning  lipgloss.Style
	label    lipgloss.Style
	value    lipgloss.Style
	dim      lipgloss.Style
}

func authOutputStylesFor(writer io.Writer) authOutputStyles {
	theme := themeFor(writer)
	return authOutputStyles{
		caps:     theme.caps,
		active:   theme.active,
		inactive: theme.muted,
		warning:  theme.warning,
		label:    theme.muted,
		value:    theme.bold,
		dim:      theme.muted,
	}
}

func writeAuthHeading(writer io.Writer, styles authOutputStyles, style lipgloss.Style, icon, text string) {
	_ = writeStyledWithCaps(writer, styles.caps, fmt.Sprintf("%s %s\n", style.Render(icon), style.Render(text)))
}

func writeAuthIdentity(writer io.Writer, styles authOutputStyles, result *app.AuthStatusResult, avatars *avatarSet) {
	if result.Handle != "" {
		writeAuthDetail(writer, styles, "Account", avatars.prefix(result.DID, styles.value.Render(terminalCommentText(result.Handle))))
	}
	if result.DID != "" {
		writeAuthDetail(writer, styles, "DID", styles.dim.Render(terminalCommentText(result.DID)))
	}
	if result.Pinned {
		writeAuthDetail(writer, styles, "Pinned", styles.dim.Render(".git/config (tangled.user)"))
	}
	if result.ControllerHandle != "" {
		writeAuthDetail(writer, styles, "Controller", avatars.prefix(result.ControllerDID, styles.value.Render(terminalCommentText(result.ControllerHandle))))
	}
	if result.ControllerDID != "" {
		writeAuthDetail(writer, styles, "Controller DID", styles.dim.Render(terminalCommentText(result.ControllerDID)))
	}
}

func writeAuthDetail(writer io.Writer, styles authOutputStyles, label, value string) {
	_ = writeStyledWithCaps(writer, styles.caps, fmt.Sprintf("  %s  %s\n", styles.label.Render(label), value))
}
