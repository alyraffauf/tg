package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newRecordCommand(service *app.Service) *cobra.Command {
	command := &cobra.Command{
		Use:   "record",
		Short: "Inspect ATProto records and Knot edit history",
	}
	command.AddCommand(
		newRecordGetCommand(service),
		newRecordListCommand(service),
		newRecordHistoryCommand(service),
	)
	return command
}

func newRecordGetCommand(service *app.Service) *cobra.Command {
	var publicOnly bool
	command := &cobra.Command{
		Use:   "get <at-uri>",
		Short: "Fetch an ATProto record from its Knot or PDS",
		Long:  "Fetch a record by AT-URI, automatically routing repository DIDs to their Knot and account DIDs to their PDS.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := service.GetRecord(cmd.Context(), args[0], app.RecordProbeOptions{PublicOnly: publicOnly})
			if err != nil {
				return err
			}
			return outputPaged(cmd, result, func(record *app.RecordResult) {
				renderRecordResult(cmd.OutOrStdout(), record)
			})
		},
	}
	command.Flags().BoolVar(&publicOnly, "public-only", false, "Restrict direct reads to public HTTPS endpoints")
	_ = command.Flags().MarkHidden("public-only")
	return command
}

func newRecordListCommand(service *app.Service) *cobra.Command {
	var limit int
	var cursor string
	var publicOnly bool
	command := &cobra.Command{
		Use:               "list <did|handle> <collection>",
		Short:             "List records in a collection from a Knot or PDS",
		Long:              "List one page of records for a DID or handle and collection NSID, routing repository DIDs to their Knot and account DIDs to their PDS.",
		Args:              cobra.ExactArgs(2),
		ValidArgsFunction: completeHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 1 || limit > 100 {
				return errors.New("record list limit must be between 1 and 100")
			}
			result, err := service.ListRecords(cmd.Context(), args[0], args[1], limit, cursor, app.RecordProbeOptions{PublicOnly: publicOnly})
			if err != nil {
				return err
			}
			return outputPaged(cmd, result, func(list *app.RecordListResult) {
				renderRecordListResult(cmd.OutOrStdout(), list)
			})
		},
	}
	command.Flags().IntVarP(&limit, "limit", "L", 50, "Maximum number of records to return (1-100)")
	command.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor from a previous page")
	command.Flags().BoolVar(&publicOnly, "public-only", false, "Restrict direct reads to public HTTPS endpoints")
	_ = command.Flags().MarkHidden("public-only")
	return command
}

func newRecordHistoryCommand(service *app.Service) *cobra.Command {
	var includeValues bool
	var publicOnly bool
	command := &cobra.Command{
		Use:   "history <at-uri>",
		Short: "Show a Knot record's edit history and PDS attestations",
		Long:  "List every Knot revision of a record (oldest first) and check each editor's PDS for a matching org.tangled.graph.attestation record.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := service.RecordHistory(cmd.Context(), args[0], app.RecordHistoryOptions{
				IncludeValues: includeValues,
				PublicOnly:    publicOnly,
			})
			if err != nil {
				return err
			}
			return outputPaged(cmd, result, func(history *app.RecordHistoryResult) {
				renderRecordHistory(cmd.OutOrStdout(), history)
			})
		},
	}
	command.Flags().BoolVar(&includeValues, "values", false, "Fetch and include each revision's JSON value from the Knot")
	command.Flags().BoolVar(&publicOnly, "public-only", false, "Restrict direct reads to public HTTPS endpoints")
	_ = command.Flags().MarkHidden("public-only")
	return command
}

func renderRecordResult(writer io.Writer, record *app.RecordResult) {
	plainFields := []detailField{
		{"URI", terminalCommentText(record.URI)},
		{"Host", fmt.Sprintf("%s (%s)", terminalCommentText(record.Host), record.HostKind)},
	}
	var fields []detailField
	if record.CID != "" {
		plainFields = append(plainFields, detailField{"CID", terminalCommentText(record.CID)})
		fields = append(fields, detailField{"CID", sanitizeTerminalText(record.CID)})
	}
	renderDetailDocument(writer, detailDocument{
		title:       sanitizeTerminalText(record.URI),
		state:       record.HostKind,
		meta:        []string{sanitizeTerminalText(record.Host)},
		fields:      fields,
		plainFields: plainFields,
	})
	if len(record.Value) > 0 {
		renderRecordJSONPayload(writer, record.Value)
	}
}

func renderRecordJSONPayload(writer io.Writer, raw []byte) {
	caps := detectTerminalCaps(writer)
	var pretty bytes.Buffer
	text := terminalCommentText(string(raw))
	if json.Indent(&pretty, raw, "", "  ") == nil {
		text = terminalCommentText(pretty.String())
	}
	if !caps.richLayout() {
		_, _ = fmt.Fprintf(writer, "\n%s\n", text)
		return
	}
	theme := newTheme(caps)
	width := caps.width
	if width <= 0 {
		width = defaultTerminalWidth
	}
	_ = writeStyledWithCaps(writer, caps, "\n"+theme.renderRule(width)+"\n\n"+highlightJSON(text, theme)+"\n")
}

func renderRecordListResult(writer io.Writer, list *app.RecordListResult) {
	caps := detectTerminalCaps(writer)
	rich := caps.richLayout()
	rows := make([][]string, 0, len(list.Items))
	for _, item := range list.Items {
		cidVal := item.CID
		if cidVal == "" {
			cidVal = "-"
			if rich {
				cidVal = "—"
			}
		}
		rows = append(rows, []string{
			terminalCommentText(item.URI),
			terminalCommentText(cidVal),
		})
	}
	if !rich {
		renderTable(writer, []string{"URI", "CID"}, rows, "No records found.")
		if list.Cursor != "" {
			_, _ = fmt.Fprintf(writer, "\nNext cursor: %s\n", terminalCommentText(list.Cursor))
		}
		return
	}
	theme := newTheme(caps)
	if len(rows) == 0 {
		out := theme.muted.Render("No records found.") + "\n"
		if list.Cursor != "" {
			out += theme.renderSummaryFooter("next cursor " + sanitizeTerminalText(list.Cursor))
		}
		_ = writeStyledWithCaps(writer, caps, out)
		return
	}
	header := []string{"URI", "CID"}
	if caps.width > 0 && totalColumnsWidth(measureTableColumnWidths(header, rows, ruledTableOptions{})) > caps.width {
		header[0] = "RKEY"
		for i := range rows {
			rows[i][0] = shortRecordKey(rows[i][0])
		}
	}
	out := formatRuledTable(header, rows, theme, ruledTableOptions{})
	parts := []string{pluralCount(len(list.Items), "record", "records")}
	if list.Cursor != "" {
		parts = append(parts, "next cursor "+sanitizeTerminalText(list.Cursor))
	}
	out += theme.renderSummaryFooter(parts...)
	_ = writeStyledWithCaps(writer, caps, out)
}

func renderRecordHistory(writer io.Writer, history *app.RecordHistoryResult) {
	caps := detectTerminalCaps(writer)
	rows := buildRecordHistoryRows(history.Versions, caps.richLayout())
	renderTable(writer, []string{"CHANGE", "EDITOR", "CREATED", "CID", "ATTESTATION"}, rows, "No recorded versions.")
	renderRecordHistoryValues(writer, caps, history.Versions)
	renderRecordHistoryWarnings(writer, caps, history.UnreadEditors)
}

func buildRecordHistoryRows(versions []app.RecordHistoryEntry, interactive bool) [][]string {
	rows := make([][]string, 0, len(versions))
	for _, v := range versions {
		status := "unattested"
		if v.Attested {
			status = "attested"
		}
		if interactive {
			status = stateLabelWithSymbol(status)
		}
		cidVal := v.CID
		if v.Deleted {
			cidVal = "(deleted)"
		}
		created := localTimestamp(v.CreatedAt)
		if interactive {
			created = shortDate(v.CreatedAt)
		}
		rows = append(rows, []string{
			terminalCommentText(v.ChangeID),
			terminalCommentText(v.Editor),
			terminalCommentText(created),
			terminalCommentText(cidVal),
			status,
		})
	}
	return rows
}

func renderRecordHistoryValues(writer io.Writer, caps terminalCaps, versions []app.RecordHistoryEntry) {
	theme := newTheme(caps)
	for _, v := range versions {
		if len(v.Value) == 0 {
			continue
		}
		var pretty bytes.Buffer
		text := terminalCommentText(string(v.Value))
		if json.Indent(&pretty, v.Value, "", "  ") == nil {
			text = terminalCommentText(pretty.String())
		}
		if caps.richLayout() {
			_ = writeStyledWithCaps(writer, caps, "\n"+theme.heading.Render("Change "+sanitizeTerminalText(v.ChangeID))+"\n"+highlightJSON(text, theme)+"\n")
			continue
		}
		_, _ = fmt.Fprintf(writer, "\nChange %s:\n%s\n", terminalCommentText(v.ChangeID), text)
	}
}

func renderRecordHistoryWarnings(writer io.Writer, caps terminalCaps, unread []app.RecordHistoryUnread) {
	for _, u := range unread {
		if caps.richLayout() {
			renderWarning(writer, fmt.Sprintf("could not read attestations for %s: %s", sanitizeTerminalText(u.Editor), sanitizeTerminalText(u.Error)))
			continue
		}
		_, _ = fmt.Fprintf(writer, "\nwarning: could not read attestations for %s: %s\n", terminalCommentText(u.Editor), terminalCommentText(u.Error))
	}
}
