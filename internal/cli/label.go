package cli

import (
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newLabelCommand(_ *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "label",
		Short: "Manage repository labels",
		Long: `List, create, edit, and delete repository label definitions.

A label definition has a display name, an immutable record key, and an optional
hex background color. To apply or remove labels on issues or pull requests, use
tg issue edit or tg pr edit.`,
	}
}
