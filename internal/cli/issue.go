package cli

import (
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newIssueCommand(_ *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "issue",
		Short: "Work with issues",
	}
}
