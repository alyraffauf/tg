package cli

import (
	"errors"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newAuthSetupGitCommand(service *app.Service, explicitAccount string, accountExplicit bool) *cobra.Command {
	var repository string
	command := &cobra.Command{
		Use:   "setup-git",
		Short: "Configure Git HTTPS credentials for this checkout",
		Long: `Configure Git to push to this repository over HTTPS using tg as the credential helper.

This writes credential.https://<knot>.helper and credential.https://<knot>.useHttpPath
to the repository's local Git config so Git calls "tg auth git-credential" on
HTTPS pushes and requests a fresh short-lived service-auth token from your PDS.

By default, pushes use the active account. Pass --account (or set TG_ACCOUNT)
to pin a logged-in account in the repository's local Git config (tangled.user)
so future tg commands and HTTPS pushes use that account automatically. Because
Git's --local config is shared across linked worktrees by default, the pin
applies to all worktrees of the same clone (matching the official tangled CLI).

Examples:
  tg auth setup-git
  tg auth setup-git --account alice.work.example.com
  tg auth setup-git --repo alice.example/project --account alice.example`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := preflightDynamicTemplate(cmd, &app.AuthSetupGitResult{}); err != nil {
				return err
			}
			pinAccount, err := resolveSetupGitPinAccount(cmd, explicitAccount, accountExplicit)
			if err != nil {
				return err
			}
			var target app.Target
			if repository != "" {
				target, err = app.ParseTarget(repository)
				if err != nil {
					return err
				}
			}
			result, err := service.SetupGit(cmd.Context(), app.SetupGitInput{
				Target:     target,
				PinAccount: pinAccount,
			})
			if err != nil {
				return err
			}
			return outputStatus(cmd, result, func(item *app.AuthSetupGitResult) {
				renderAuthSetupGit(cmd.OutOrStdout(), item)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	return command
}

func resolveSetupGitPinAccount(cmd *cobra.Command, explicitAccount string, accountExplicit bool) (string, error) {
	if flag := cmd.Flags().Lookup("account"); flag != nil && flag.Changed {
		value := strings.TrimSpace(flag.Value.String())
		if value == "" {
			return "", errors.New("--account cannot be empty")
		}
		return value, nil
	}
	if accountExplicit {
		value := strings.TrimSpace(explicitAccount)
		if value == "" {
			return "", errors.New("--account cannot be empty")
		}
		return value, nil
	}
	return "", nil
}

func renderAuthSetupGit(writer io.Writer, result *app.AuthSetupGitResult) {
	styles := authOutputStylesFor(writer)
	writeAuthHeading(writer, styles, styles.active, "✓", "Configured Git HTTPS credentials")
	writeAuthDetail(writer, styles, "Repository", terminalCommentText(result.Repo))
	writeAuthDetail(writer, styles, "Knot", styles.value.Render(terminalCommentText(result.Knot)))
	configs := result.CredentialConfigs
	if len(configs) == 0 && result.CredentialConfig != "" {
		configs = []string{result.CredentialConfig}
	}
	for _, cfg := range configs {
		writeAuthDetail(writer, styles, "Config", styles.dim.Render(terminalCommentText(cfg)))
	}
	usePathConfigs := result.UseHTTPPathConfigs
	if len(usePathConfigs) == 0 && result.UseHTTPPathConfig != "" {
		usePathConfigs = []string{result.UseHTTPPathConfig}
	}
	for _, cfg := range usePathConfigs {
		writeAuthDetail(writer, styles, "HTTP Path", styles.dim.Render(terminalCommentText(cfg+" = true")))
	}
	writeAuthDetail(writer, styles, "Helper", styles.dim.Render(terminalCommentText(result.Helper)))
	if result.PinnedDID != "" {
		account := result.PinnedHandle
		if account == "" {
			account = result.PinnedDID
		}
		writeAuthDetail(writer, styles, "Pinned", styles.value.Render(terminalCommentText(account)))
		writeAuthDetail(writer, styles, "Pinned DID", styles.dim.Render(terminalCommentText(result.PinnedDID)))
		writeAuthDetail(writer, styles, "Pin Scope", styles.dim.Render("local Git config (tangled.user)"))
	}
}
