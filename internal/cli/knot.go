package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newKnotCommand(service *app.Service) *cobra.Command {
	command := &cobra.Command{
		Use:   "knot",
		Short: "Inspect Tangled knot servers, health, and members",
	}
	command.AddCommand(
		newKnotInfoCommand(service),
		newKnotMembersCommand(service),
	)
	return command
}

func newKnotInfoCommand(service *app.Service) *cobra.Command {
	var publicOnly bool
	command := &cobra.Command{
		Use:   "info <host|did>",
		Short: "Describe a Knot server and probe its health",
		Long:  "Call org.tangled.knot.describeKnot and probe /xrpc/_health on a Knot server.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			info, err := service.KnotInfo(cmd.Context(), args[0], app.KnotProbeOptions{PublicOnly: publicOnly})
			if err != nil {
				return err
			}
			return output(cmd, info, func(result *app.KnotInfoResult) {
				renderKnotInfo(cmd.OutOrStdout(), result)
			})
		},
	}
	command.Flags().BoolVar(&publicOnly, "public-only", false, "Restrict probes to public HTTPS endpoints (unless approved in TG_KNOT_ALLOW_PRIVATE)")
	_ = command.Flags().MarkHidden("public-only")
	return command
}

func newKnotMembersCommand(service *app.Service) *cobra.Command {
	var limit int
	var cursor string
	var publicOnly bool
	command := &cobra.Command{
		Use:   "members <host|did>",
		Short: "List members of a Knot server",
		Long:  "List one page of org.tangled.knot.member records from a Knot server's did:web repository.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 1 || limit > 100 {
				return errors.New("knot members limit must be between 1 and 100")
			}
			members, err := service.KnotMembers(cmd.Context(), args[0], app.KnotProbeOptions{
				PublicOnly: publicOnly,
				Limit:      limit,
				Cursor:     cursor,
			})
			if err != nil {
				return err
			}
			return output(cmd, members, func(result *app.KnotMemberListResult) {
				renderKnotMembers(cmd.OutOrStdout(), result)
			})
		},
	}
	command.Flags().IntVarP(&limit, "limit", "L", 50, "Maximum number of members to return (1-100)")
	command.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor from a previous page")
	command.Flags().BoolVar(&publicOnly, "public-only", false, "Restrict probes to public HTTPS endpoints (unless approved in TG_KNOT_ALLOW_PRIVATE)")
	_ = command.Flags().MarkHidden("public-only")
	return command
}

func renderKnotInfo(writer io.Writer, info *app.KnotInfoResult) {
	healthValue := "unhealthy"
	if info.Healthy {
		healthValue = fmt.Sprintf("ok (HTTP %d, %dms)", info.HealthStatus, info.HealthLatencyMs)
	} else if info.HealthError != "" {
		healthValue = "unhealthy (" + terminalCommentText(info.HealthError) + ")"
	}
	fields := []detailField{
		{"Host", terminalCommentText(info.Host)},
	}
	if info.DID != "" {
		fields = append(fields, detailField{"DID", terminalCommentText(info.DID)})
	}
	if info.Version != "" {
		fields = append(fields, detailField{"Version", terminalCommentText(info.Version)})
	}
	if info.Legacy {
		fields = append(fields, detailField{"Legacy", "true"})
	}
	if len(info.Capabilities) > 0 {
		fields = append(fields, detailField{"Capabilities", terminalCommentText(strings.Join(info.Capabilities, ", "))})
	}
	if info.ContactEmail != "" {
		fields = append(fields, detailField{"Contact", terminalCommentText(info.ContactEmail)})
	}
	if info.PrivacyPolicy != "" {
		fields = append(fields, detailField{"Privacy Policy", terminalCommentText(info.PrivacyPolicy)})
	}
	if info.TermsOfService != "" {
		fields = append(fields, detailField{"Terms of Service", terminalCommentText(info.TermsOfService)})
	}
	fields = append(fields, detailField{"Health", healthValue})
	renderDetail(writer, fields, "")
}

func renderKnotMembers(writer io.Writer, result *app.KnotMemberListResult) {
	rows := make([][]string, 0, len(result.Items))
	for _, member := range result.Items {
		handle := member.Handle
		if handle == "" {
			handle = "-"
		}
		rows = append(rows, []string{
			terminalCommentText(handle),
			terminalCommentText(member.DID),
			terminalCommentText(localTimestamp(member.CreatedAt)),
		})
	}
	renderTable(writer, []string{"HANDLE", "DID", "CREATED"}, rows, "No knot members.")
	if result.Cursor != "" {
		_, _ = fmt.Fprintf(writer, "\nNext cursor: %s\n", terminalCommentText(result.Cursor))
	}
}
