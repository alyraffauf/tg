package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newSSHKeyDeleteCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "delete <record-key>",
		Short: "Delete an SSH key",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightWriteTemplate(cmd, slotDeleted); err != nil {
				return err
			}
			ctx := cmd.Context()
			result, err := service.DeleteSSHKey(ctx, args[0])
			if err != nil {
				return err
			}
			setTemplateMeta(cmd, templateMeta{writeKind: "ssh key", writeAction: "deleted"})
			return outputStatus(cmd, result, func(result *app.DeletedRecordResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted SSH key %s\n", result.Rkey)
			})
		},
	}
}
