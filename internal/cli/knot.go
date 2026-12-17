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
			return outputPaged(cmd, info, func(result *app.KnotInfoResult) {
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
			return outputPaged(cmd, members, func(result *app.KnotMemberListResult) {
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
	state := "unhealthy"
	var meta []string
	if info.Healthy {
		state = "healthy"
		healthValue = fmt.Sprintf("ok (HTTP %d, %dms)", info.HealthStatus, info.HealthLatencyMs)
		meta = append(meta, fmt.Sprintf("HTTP %d", info.HealthStatus), fmt.Sprintf("%dms", info.HealthLatencyMs))
	} else if info.HealthError != "" {
		healthValue = "unhealthy (" + terminalCommentText(info.HealthError) + ")"
		meta = append(meta, sanitizeTerminalText(info.HealthError))
	}
	if info.Version != "" {
		meta = append(meta, "v"+strings.TrimPrefix(sanitizeTerminalText(info.Version), "v"))
	}
	if info.Legacy {
		meta = append(meta, "legacy")
	}

	plainFields := []detailField{
		{"Host", terminalCommentText(info.Host)},
	}
	var fields []detailField
	if info.DID != "" {
		plainFields = append(plainFields, detailField{"DID", terminalCommentText(info.DID)})
		fields = append(fields, detailField{"DID", sanitizeTerminalText(info.DID)})
	}
	if info.Version != "" {
		plainFields = append(plainFields, detailField{"Version", terminalCommentText(info.Version)})
	}
	if info.Legacy {
		plainFields = append(plainFields, detailField{"Legacy", "true"})
	}
	if len(info.Capabilities) > 0 {
		caps := terminalCommentText(strings.Join(info.Capabilities, ", "))
		plainFields = append(plainFields, detailField{"Capabilities", caps})
		fields = append(fields, detailField{"Capabilities", caps})
	}
	if info.ContactEmail != "" {
		plainFields = append(plainFields, detailField{"Contact", terminalCommentText(info.ContactEmail)})
		fields = append(fields, detailField{"Contact", sanitizeTerminalText(info.ContactEmail)})
	}
	if info.PrivacyPolicy != "" {
		plainFields = append(plainFields, detailField{"Privacy Policy", terminalCommentText(info.PrivacyPolicy)})
		fields = append(fields, detailField{"Privacy Policy", sanitizeTerminalText(info.PrivacyPolicy)})
	}
	if info.TermsOfService != "" {
		plainFields = append(plainFields, detailField{"Terms of Service", terminalCommentText(info.TermsOfService)})
		fields = append(fields, detailField{"Terms of Service", sanitizeTerminalText(info.TermsOfService)})
	}
	plainFields = append(plainFields, detailField{"Health", healthValue})

	renderDetailDocument(writer, detailDocument{
		title:       sanitizeTerminalText(info.Host),
		state:       state,
		meta:        meta,
		fields:      fields,
		plainFields: plainFields,
	})
}

func renderKnotMembers(writer io.Writer, result *app.KnotMemberListResult) {
	caps := detectTerminalCaps(writer)
	rich := caps.richLayout()
	rows := make([][]string, 0, len(result.Items))
	for _, member := range result.Items {
		handle := member.Handle
		if handle == "" {
			handle = "-"
			if rich {
				handle = "—"
			}
		}
		created := localTimestamp(member.CreatedAt)
		if rich {
			created = shortDate(member.CreatedAt)
		}
		rows = append(rows, []string{
			terminalCommentText(handle),
			terminalCommentText(member.DID),
			terminalCommentText(created),
		})
	}
	if !rich {
		renderTable(writer, []string{"HANDLE", "DID", "CREATED"}, rows, "No knot members.")
		if result.Cursor != "" {
			_, _ = fmt.Fprintf(writer, "\nNext cursor: %s\n", terminalCommentText(result.Cursor))
		}
		return
	}
	theme := newTheme(caps)
	if len(rows) == 0 {
		out := theme.muted.Render("No knot members.") + "\n"
		if result.Cursor != "" {
			out += theme.renderSummaryFooter("next cursor " + sanitizeTerminalText(result.Cursor))
		}
		_ = writeStyledWithCaps(writer, caps, out)
		return
	}
	out := formatRuledTable([]string{"HANDLE", "DID", "CREATED"}, rows, theme, ruledTableOptions{})
	parts := []string{pluralCount(len(result.Items), "member", "members")}
	if result.Cursor != "" {
		parts = append(parts, "next cursor "+sanitizeTerminalText(result.Cursor))
	}
	out += theme.renderSummaryFooter(parts...)
	_ = writeStyledWithCaps(writer, caps, out)
}
