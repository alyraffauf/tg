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
			return outputPaged(cmd, result, func(ident *app.IdentityResult) {
				renderIdentity(cmd.OutOrStdout(), ident)
			})
		},
	}
}

func renderIdentity(writer io.Writer, ident *app.IdentityResult) {
	plainFields := []detailField{
		{"DID", terminalCommentText(ident.DID)},
		{"Kind", terminalCommentText(ident.Kind)},
	}
	var fields []detailField
	if ident.Handle != "" {
		plainFields = append(plainFields, detailField{"Handle", terminalCommentText(ident.Handle)})
	}
	if ident.PDS != "" {
		plainFields = append(plainFields, detailField{"PDS", terminalCommentText(ident.PDS)})
		fields = append(fields, detailField{"PDS", sanitizeTerminalText(ident.PDS)})
	}
	if ident.Knot != "" {
		plainFields = append(plainFields, detailField{"Knot", terminalCommentText(ident.Knot)})
		fields = append(fields, detailField{"Knot", sanitizeTerminalText(ident.Knot)})
	}
	if ident.Spindle != "" {
		plainFields = append(plainFields, detailField{"Spindle", terminalCommentText(ident.Spindle)})
		fields = append(fields, detailField{"Spindle", sanitizeTerminalText(ident.Spindle)})
	}

	title := sanitizeTerminalText(ident.DID)
	identifier := ""
	if ident.Handle != "" {
		title = "@" + sanitizeTerminalText(ident.Handle)
		identifier = sanitizeTerminalText(ident.DID)
	}
	renderDetailDocument(writer, detailDocument{
		title:       title,
		identifier:  identifier,
		state:       ident.Kind,
		fields:      fields,
		plainFields: plainFields,
	})

	if len(ident.Services) > 0 {
		if !detectTerminalCaps(writer).richLayout() {
			_, _ = fmt.Fprintln(writer)
		}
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
