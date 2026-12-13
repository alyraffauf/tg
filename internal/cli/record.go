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
			return output(cmd, result, func(record *app.RecordResult) {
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
			return output(cmd, result, func(list *app.RecordListResult) {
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
			return output(cmd, result, func(history *app.RecordHistoryResult) {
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
	fields := []detailField{
		{"URI", terminalCommentText(record.URI)},
		{"Host", fmt.Sprintf("%s (%s)", terminalCommentText(record.Host), record.HostKind)},
	}
	if record.CID != "" {
		fields = append(fields, detailField{"CID", terminalCommentText(record.CID)})
	}
	renderDetail(writer, fields, "")
	if len(record.Value) > 0 {
		var pretty bytes.Buffer
		if json.Indent(&pretty, record.Value, "", "  ") == nil {
			_, _ = fmt.Fprintf(writer, "\n%s\n", terminalCommentText(pretty.String()))
		} else {
			_, _ = fmt.Fprintf(writer, "\n%s\n", terminalCommentText(string(record.Value)))
		}
	}
}

func renderRecordListResult(writer io.Writer, list *app.RecordListResult) {
	rows := make([][]string, 0, len(list.Items))
	for _, item := range list.Items {
		cidVal := item.CID
		if cidVal == "" {
			cidVal = "-"
		}
		rows = append(rows, []string{
			terminalCommentText(item.URI),
			terminalCommentText(cidVal),
		})
	}
	renderTable(writer, []string{"URI", "CID"}, rows, "No records found.")
	if list.Cursor != "" {
		_, _ = fmt.Fprintf(writer, "\nNext cursor: %s\n", terminalCommentText(list.Cursor))
	}
}

func renderRecordHistory(writer io.Writer, history *app.RecordHistoryResult) {
	rows := make([][]string, 0, len(history.Versions))
	for _, v := range history.Versions {
		status := "unattested"
		if v.Attested {
			status = "attested"
		}
		cidVal := v.CID
		if v.Deleted {
			cidVal = "(deleted)"
		}
		rows = append(rows, []string{
			terminalCommentText(v.ChangeID),
			terminalCommentText(v.Editor),
			terminalCommentText(localTimestamp(v.CreatedAt)),
			terminalCommentText(cidVal),
			status,
		})
	}
	renderTable(writer, []string{"CHANGE", "EDITOR", "CREATED", "CID", "ATTESTATION"}, rows, "No recorded versions.")
	for _, v := range history.Versions {
		if len(v.Value) == 0 {
			continue
		}
		_, _ = fmt.Fprintf(writer, "\nChange %s:\n", terminalCommentText(v.ChangeID))
		var pretty bytes.Buffer
		if json.Indent(&pretty, v.Value, "", "  ") == nil {
			_, _ = fmt.Fprintf(writer, "%s\n", terminalCommentText(pretty.String()))
		} else {
			_, _ = fmt.Fprintf(writer, "%s\n", terminalCommentText(string(v.Value)))
		}
	}
	for _, u := range history.UnreadEditors {
		_, _ = fmt.Fprintf(writer, "\nwarning: could not read attestations for %s: %s\n", terminalCommentText(u.Editor), terminalCommentText(u.Error))
	}
}
