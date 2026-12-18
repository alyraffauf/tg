package cli

import (
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newSecretCommand(_ *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "secret",
		Short: "Manage CI pipeline secrets",
		Long: `Manage write-only CI pipeline secrets stored on a repository's spindle.

Secrets are exposed to workflow steps as environment variables named after each
key. Listing, adding, and deleting secrets require owner or collaborator
authentication; secret values can never be read back. Secrets are immutable:
delete and re-add a secret to rotate its value.`,
	}
}
