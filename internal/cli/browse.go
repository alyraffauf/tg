package cli

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

var openBrowseURL = openURL

func newBrowseCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "browse [handle/repo]",
		Short: "Open a repository in your browser",
		Long: `Open a repository in your browser.

Uses --web-url (or TG_WEB_URL / web-url in config.toml) as the base URL,
defaulting to ` + app.DefaultWebURL + `.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := resolveTarget(cmd.Context(), args, service)
			if err != nil {
				return err
			}

			repoURL, err := resolveBrowseURL(cmd.Context(), service, target)
			if err != nil {
				return err
			}
			stderr := cmd.ErrOrStderr()
			theme := themeFor(stderr)
			_ = writeStyledWithCaps(stderr, theme.caps, fmt.Sprintf("Opening %s in your browser.\n", renderHyperlink(theme, repoURL)))
			if err := openBrowseURL(cmd.Context(), repoURL); err != nil {
				return fmt.Errorf("open browser: %w", err)
			}
			return nil
		},
	}
}

type browseRepoViewer interface {
	ViewRepo(context.Context, app.Target) (*app.RepoItem, error)
	RepoWebURL(handle, name string) string
}

func resolveBrowseURL(ctx context.Context, service browseRepoViewer, target app.Target) (string, error) {
	handle, name := target.Handle, target.Repo
	if (handle == "" || name == "") && target.RepoDID != "" {
		repo, err := service.ViewRepo(ctx, target)
		if err != nil {
			return "", err
		}
		handle, name = repo.Author, repo.Name
	}
	if handle == "" || name == "" {
		return "", fmt.Errorf("cannot build browse URL for %q: missing repository owner or name", target.String())
	}
	return service.RepoWebURL(handle, name), nil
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
