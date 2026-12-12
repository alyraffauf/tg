package cli

import (
	"context"
	"fmt"
	"net/url"
	"os/exec"
	"runtime"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newBrowseCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "browse [handle/repo]",
		Short: "Open a repository in your browser",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := resolveTarget(cmd.Context(), args, service)
			if err != nil {
				return err
			}

			repoURL := "https://tangled.org/" + url.PathEscape(target.Handle) + "/" + url.PathEscape(target.Repo)
			stderr := cmd.ErrOrStderr()
			theme := themeFor(stderr)
			_ = writeStyledWithCaps(stderr, theme.caps, fmt.Sprintf("Opening %s in your browser.\n", renderHyperlink(theme, repoURL)))
			if err := openURL(cmd.Context(), repoURL); err != nil {
				return fmt.Errorf("open browser: %w", err)
			}
			return nil
		},
	}
}

// openURL passes the URL as an argument instead of through a shell.
func openURL(ctx context.Context, rawURL string) error {
	switch runtime.GOOS {
	case "darwin":
		//nolint:gosec // opens system browser with the constructed repository URL without a shell
		return exec.CommandContext(ctx, "open", "--", rawURL).Start()
	case "windows":
		//nolint:gosec // opens system browser with the constructed repository URL without a shell
		return exec.CommandContext(ctx, "rundll32.exe", "url.dll,FileProtocolHandler", rawURL).Start()
	default:
		//nolint:gosec // opens system browser with the constructed repository URL without a shell
		return exec.CommandContext(ctx, "xdg-open", rawURL).Start()
	}
}
