package cli

import (
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newPipelineCommand(_ *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "pipeline",
		Short: "Inspect and manage CI pipelines",
	}
}
