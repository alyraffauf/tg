package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newIdentityCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:               "identity <did|handle>",
		Short:             "Resolve and classify a DID or handle",
		Long:              "Resolve a DID or handle and classify it as account, repo, knot, or spindle along with its service endpoints.",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := service.InspectIdentity(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return output(cmd, result, func(ident *app.IdentityResult) {
				renderIdentity(cmd.OutOrStdout(), ident)
			})
		},
	}
}

func renderIdentity(writer io.Writer, ident *app.IdentityResult) {
	fields := []detailField{
		{"DID", terminalCommentText(ident.DID)},
		{"Kind", terminalCommentText(ident.Kind)},
	}
	if ident.Handle != "" {
		fields = append(fields, detailField{"Handle", terminalCommentText(ident.Handle)})
	}
	if ident.PDS != "" {
		fields = append(fields, detailField{"PDS", terminalCommentText(ident.PDS)})
	}
	if ident.Knot != "" {
		fields = append(fields, detailField{"Knot", terminalCommentText(ident.Knot)})
	}
	if ident.Spindle != "" {
		fields = append(fields, detailField{"Spindle", terminalCommentText(ident.Spindle)})
	}
	renderDetail(writer, fields, "")
	if len(ident.Services) > 0 {
		_, _ = fmt.Fprintln(writer)
		rows := make([][]string, 0, len(ident.Services))
		for _, svc := range ident.Services {
			rows = append(rows, []string{
				terminalCommentText(svc.ID),
				terminalCommentText(svc.Type),
				terminalCommentText(svc.Endpoint),
			})
		}
		renderTable(writer, []string{"SERVICE", "TYPE", "ENDPOINT"}, rows, "")
	}
}
