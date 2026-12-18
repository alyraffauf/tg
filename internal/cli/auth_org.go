package cli

import (
	"io"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newAuthActAsCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:               "act-as <handle-or-did>",
		Short:             "Act on behalf of an organization account",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightDynamicTemplate(cmd, &app.AuthDelegationResult{}); err != nil {
				return err
			}
			result, err := service.ActAs(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return outputStatus(cmd, result, func(item *app.AuthDelegationResult) {
				renderAuthDelegation(cmd.OutOrStdout(), item)
			})
		},
	}
}

func newAuthExitOrgCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "exit-org",
		Short: "Stop acting as an organization and return to the controller account",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := preflightDynamicTemplate(cmd, &app.AuthDelegationResult{}); err != nil {
				return err
			}
			result, err := service.ExitOrg(cmd.Context())
			if err != nil {
				return err
			}
			return outputStatus(cmd, result, func(item *app.AuthDelegationResult) {
				renderAuthDelegation(cmd.OutOrStdout(), item)
			})
		},
	}
}

func renderAuthDelegation(writer io.Writer, result *app.AuthDelegationResult) {
	styles := authOutputStylesFor(writer)
	if result.ExitedOrgDID != "" {
		writeAuthHeading(writer, styles, styles.active, "✓", "Returned to controller account")
		writeAuthDetail(writer, styles, "Account", styles.value.Render(terminalCommentText(result.Handle)))
		writeAuthDetail(writer, styles, "DID", styles.dim.Render(terminalCommentText(result.DID)))
		writeAuthDetail(writer, styles, "Exited", styles.dim.Render(terminalCommentText(result.ExitedOrgDID)))
		return
	}
	writeAuthHeading(writer, styles, styles.active, "✓", "Acting as organization")
	writeAuthDetail(writer, styles, "Account", styles.value.Render(terminalCommentText(result.Handle)))
	writeAuthDetail(writer, styles, "DID", styles.dim.Render(terminalCommentText(result.DID)))
	if result.ControllerHandle != "" {
		writeAuthDetail(writer, styles, "Controller", styles.value.Render(terminalCommentText(result.ControllerHandle)))
	}
	if result.ControllerDID != "" {
		writeAuthDetail(writer, styles, "Controller DID", styles.dim.Render(terminalCommentText(result.ControllerDID)))
	}
}
