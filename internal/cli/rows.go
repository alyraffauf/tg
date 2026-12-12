package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"

	"github.com/alyraffauf/tg/internal/app"
)

// shortDate renders an ISO 8601 timestamp as the date in the user's timezone.
func shortDate(timestamp string) string {
	parsed, err := time.Parse(time.RFC3339, timestamp)
	if err != nil {
		return timestamp
	}
	return parsed.Local().Format("2006-01-02")
}

// localTimestamp renders an ISO 8601 timestamp in the user's timezone.
func localTimestamp(timestamp string) string {
	parsed, err := time.Parse(time.RFC3339, timestamp)
	if err != nil {
		return timestamp
	}
	return parsed.Local().Format("2006-01-02 15:04:05 MST")
}

// renderTable writes a table of rows under header to writer. When writer
// is a terminal the table uses a muted header and separator; when piped or
// redirected it falls back to a plain tab-aligned table.
// emptyMessage is shown when rows is empty.
func renderTable(writer io.Writer, header []string, rows [][]string, emptyMessage string) {
	if len(rows) == 0 {
		_, _ = fmt.Fprintln(writer, emptyMessage)
		return
	}

	caps := detectTerminalCaps(writer)
	if caps.interactive {
		renderTerminalTable(writer, header, rows, newTheme(caps))
		return
	}

	renderPlainTable(writer, header, rows)
}

func renderPlainTable(writer io.Writer, header []string, rows [][]string) {
	tw := tabwriter.NewWriter(writer, 0, 0, 3, ' ', tabwriter.TabIndent)
	_, _ = fmt.Fprintln(tw, strings.Join(header, "\t"))
	for _, row := range rows {
		_, _ = fmt.Fprintln(tw, strings.Join(row, "\t"))
	}
	_ = tw.Flush()
}

// renderTerminalTable renders a styled table for interactive terminals. Cells
// truncate (with "…") rather than wrap; on narrow terminals the table is
// shrunk to fit the terminal width.
func renderTerminalTable(writer io.Writer, header []string, rows [][]string, theme uiTheme) {
	rendered := newTerminalTable(header, rows, theme).Render()

	// The top border spans the full table width, so it tells us whether
	// the natural width fits the terminal. If it overflows, re-render
	// with a width cap so lipgloss shrinks columns instead of spilling.
	if w := theme.caps.width; w > 0 {
		if first, _, _ := strings.Cut(rendered, "\n"); lipgloss.Width(first) > w {
			rendered = newTerminalTable(header, rows, theme).Width(w).Render()
		}
	}

	_ = writeStyledWithCaps(writer, theme.caps, rendered+"\n")
}

func newTerminalTable(header []string, rows [][]string, theme uiTheme) *table.Table {
	headerStyle := theme.muted
	borderStyle := theme.rule
	if theme.caps.colorEnabled {
		headerStyle = headerStyle.Bold(true)
	}

	return table.New().
		Headers(header...).
		Rows(rows...).
		Border(lipgloss.NormalBorder()).
		BorderTop(false).
		BorderBottom(false).
		BorderLeft(false).
		BorderRight(false).
		BorderColumn(false).
		BorderRow(false).
		BorderHeader(true).
		BorderStyle(borderStyle).
		Wrap(false).
		StyleFunc(func(row, column int) lipgloss.Style {
			base := lipgloss.NewStyle().Padding(0, 1)
			if row == table.HeaderRow {
				return headerStyle.Padding(0, 1)
			}
			return styleTableCell(base, header, rows, row, column, theme)
		})
}

func styleTableCell(style lipgloss.Style, header []string, rows [][]string, row, column int, theme uiTheme) lipgloss.Style {
	if !theme.caps.colorEnabled || !tableCellInBounds(header, rows, row, column) {
		return style
	}

	columnName := strings.ToLower(header[column])
	value := strings.ToLower(rows[row][column])
	switch columnName {
	case "active":
		if rows[row][column] == "✓" {
			return theme.active.Padding(0, 1)
		}
	case "state":
		if terminalColor := theme.stateColor(value); terminalColor != nil {
			return style.Foreground(terminalColor)
		}
	case "status":
		if terminalColor := theme.workflowStatusColor(value); terminalColor != nil {
			return style.Foreground(terminalColor)
		}
	case "title", "account", "name", "filename", "workflow":
		return theme.bold.Padding(0, 1)
	case "id", "rkey":
		return theme.identifier.Padding(0, 1)
	case "did", "method", "updated", "created", "added", "commit", "started", "finished":
		return theme.muted.Padding(0, 1)
	}
	return style
}

func tableCellInBounds(header []string, rows [][]string, row, column int) bool {
	return row >= 0 && row < len(rows) && column >= 0 && column < len(header) && column < len(rows[row])
}

func labelNames(labels []app.Label) string {
	names := make([]string, 0, len(labels))
	for _, label := range labels {
		names = append(names, labelDisplayName(label))
	}
	return strings.Join(names, ", ")
}
