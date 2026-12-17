package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/alyraffauf/tg/internal/app"
)

type ruledTableOptions struct {
	rightAlign  []bool
	flexColumns []int
	preStyled   []bool
}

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
// is a terminal the table uses tg's flush-left ruled layout with semantic
// column styling; when piped or redirected it falls back to a plain
// tab-aligned table. emptyMessage is shown when rows is empty.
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

// renderTerminalTable renders a flush-left ruled table for interactive
// terminals, matching the visual grammar of tg's responsive issue/PR lists.
func renderTerminalTable(writer io.Writer, header []string, rows [][]string, theme uiTheme) {
	renderRuledTable(writer, header, rows, theme, ruledTableOptions{})
}

func renderRuledTable(writer io.Writer, header []string, rows [][]string, theme uiTheme, opts ruledTableOptions) {
	rendered := formatRuledTable(header, rows, theme, opts)
	_ = writeStyledWithCaps(writer, theme.caps, rendered)
}

func formatRuledTable(header []string, rows [][]string, theme uiTheme, opts ruledTableOptions) string {
	if len(header) == 0 {
		return ""
	}
	flexOrder := opts.flexColumns
	if len(flexOrder) == 0 {
		flexOrder = defaultFlexibleTableColumns(header)
	}
	widths := computeTableColumnWidths(header, rows, theme.caps.width, flexOrder, opts)
	gap := strings.Repeat(" ", listColumnGap)

	var builder strings.Builder
	builder.WriteByte('\n')
	builder.WriteString(formatRuledTableHeader(header, widths, theme, opts, gap))
	builder.WriteByte('\n')

	ruleWidth := totalColumnsWidth(widths)
	if theme.caps.width > 0 && ruleWidth > theme.caps.width {
		ruleWidth = theme.caps.width
	}
	builder.WriteString(theme.renderRule(ruleWidth))
	builder.WriteByte('\n')

	for rowIndex, row := range rows {
		builder.WriteString(formatRuledTableRow(header, row, rowIndex, widths, theme, opts, gap))
		builder.WriteByte('\n')
	}
	return builder.String()
}

func formatRuledTableHeader(header []string, widths []int, theme uiTheme, opts ruledTableOptions, gap string) string {
	headerStyle := theme.muted
	if theme.caps.colorEnabled {
		headerStyle = headerStyle.Bold(true)
	}
	var builder strings.Builder
	for colIndex, title := range header {
		width := widths[colIndex]
		if width <= 0 {
			continue
		}
		if colIndex > 0 {
			builder.WriteString(gap)
		}
		label := truncateDisplayWidth(title, width)
		cell := headerStyle.Render(label)
		cell = alignTableCell(cell, width, colIndex, len(header), tableColumnRightAligned(header, colIndex, opts))
		builder.WriteString(cell)
	}
	return builder.String()
}

func formatRuledTableRow(header, row []string, _ int, widths []int, theme uiTheme, opts ruledTableOptions, gap string) string {
	var builder strings.Builder
	for colIndex := range header {
		width := widths[colIndex]
		if width <= 0 {
			continue
		}
		if colIndex > 0 {
			builder.WriteString(gap)
		}
		raw := ""
		if colIndex < len(row) {
			raw = row[colIndex]
		}
		text, preStyled := tableCellText(opts, colIndex, raw)
		cell := renderRuledTableCell(header[colIndex], text, width, theme, preStyled)
		cell = alignTableCell(cell, width, colIndex, len(header), tableColumnRightAligned(header, colIndex, opts))
		builder.WriteString(cell)
	}
	return builder.String()
}

func alignTableCell(cell string, width, colIndex, colCount int, rightAlign bool) string {
	if rightAlign {
		return padCellLeft(cell, width)
	}
	if colIndex < colCount-1 {
		return padCellRight(cell, width)
	}
	return cell
}

func tableCellText(opts ruledTableOptions, colIndex int, raw string) (string, bool) {
	if colIndex < len(opts.preStyled) && opts.preStyled[colIndex] {
		return raw, true
	}
	return sanitizeTerminalText(raw), false
}

func tableColumnRightAligned(header []string, colIndex int, opts ruledTableOptions) bool {
	if colIndex < len(opts.rightAlign) {
		return opts.rightAlign[colIndex]
	}
	if colIndex < 0 || colIndex >= len(header) {
		return false
	}
	switch strings.ToLower(header[colIndex]) {
	case "size", "stars", "commits", "commit repos", "issues", "prs", "repos", "round", "age":
		return true
	default:
		return false
	}
}

func computeTableColumnWidths(header []string, rows [][]string, maxWidth int, flexOrder []int, opts ruledTableOptions) []int {
	widths := measureTableColumnWidths(header, rows, opts)
	if maxWidth <= 0 {
		return widths
	}

	available := maxWidth - listColumnGap*max(0, len(header)-1)
	if available <= 0 || sumInts(widths) <= available {
		return widths
	}

	shrinkFlexibleTableColumns(widths, flexOrder, available)
	trimWidestListColumns(widths, available)
	return widths
}

func measureTableColumnWidths(header []string, rows [][]string, opts ruledTableOptions) []int {
	widths := make([]int, len(header))
	for i, title := range header {
		widths[i] = lipgloss.Width(title)
	}
	for _, row := range rows {
		for colIndex := 0; colIndex < len(header) && colIndex < len(row); colIndex++ {
			cell, _ := tableCellText(opts, colIndex, row[colIndex])
			if w := lipgloss.Width(cell); w > widths[colIndex] {
				widths[colIndex] = w
			}
		}
	}
	return widths
}

func shrinkFlexibleTableColumns(widths, flexOrder []int, available int) {
	const floor = 12
	for _, colIndex := range flexOrder {
		excess := sumInts(widths) - available
		if excess <= 0 {
			return
		}
		if colIndex < 0 || colIndex >= len(widths) {
			continue
		}
		if reducible := widths[colIndex] - floor; reducible > 0 {
			widths[colIndex] -= min(excess, reducible)
		}
	}
}

func defaultFlexibleTableColumns(header []string) []int {
	priority := map[string]int{
		"description": 1,
		"subject":     1,
		"last commit": 1,
		"error":       2,
		"key":         2,
		"endpoint":    2,
		"trigger":     3,
		"uri":         3,
		"cid":         4,
		"did":         4,
		"branch":      5,
		"knot":        5,
		"author":      6,
		"name":        7,
		"title":       7,
	}
	var cols []int
	for rank := 1; rank <= 7; rank++ {
		for i, title := range header {
			if priority[strings.ToLower(title)] == rank {
				cols = append(cols, i)
			}
		}
	}
	return cols
}

func renderRuledTableCell(columnHeader, raw string, width int, theme uiTheme, preStyled bool) string {
	if preStyled {
		if lipgloss.Width(raw) <= width {
			return raw
		}
		return ansi.Truncate(raw, width, "…")
	}

	plain := truncateDisplayWidth(raw, width)
	if !theme.caps.colorEnabled {
		return plain
	}
	return styleTableCellValue(columnHeader, raw, plain, theme)
}

func styleTableCellValue(columnHeader, raw, plain string, theme uiTheme) string {
	columnName := strings.ToLower(columnHeader)
	if styled, ok := styleSemanticTableCell(columnName, raw, plain, theme); ok {
		return styled
	}

	switch columnName {
	case "title", "account", "name", "filename", "workflow", "handle", "branch", "collaborator", "editor", "month", "remote":
		return theme.bold.Render(plain)
	case "subject", "trigger", "description":
		return theme.title.Render(plain)
	case "id", "rkey", "pipeline", "uri", "service", "round":
		return theme.identifier.Render(plain)
	case "commit", "head", "base", "stars":
		return theme.commitHash.Render(plain)
	case "change":
		return theme.symlink.Render(plain)
	case "did", "method", "knot", "host", "author", "added by", "type", "endpoint", "key", "cid",
		"updated", "created", "added", "date", "committed", "started", "finished", "effective", "size", "age", "last commit":
		return styleMutedOrDash(raw, plain, theme)
	case "commits", "commit repos", "issues", "prs", "repos":
		if strings.TrimSpace(raw) == "0" {
			return theme.subtle.Render(plain)
		}
		return theme.title.Render(plain)
	default:
		return plain
	}
}

func styleSemanticTableCell(columnName, raw, plain string, theme uiTheme) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	value := strings.ToLower(trimmed)
	switch columnName {
	case "active", "default":
		if trimmed == "✓" {
			return theme.active.Render(plain), true
		}
		return plain, true
	case "state", "attestation":
		if terminalColor := theme.stateColor(strings.TrimLeft(value, "✓✗●○⊘ ")); terminalColor != nil {
			return lipgloss.NewStyle().Foreground(terminalColor).Render(plain), true
		}
		return theme.muted.Render(plain), true
	case "status":
		if terminalColor := theme.workflowStatusColor(value); terminalColor != nil {
			return lipgloss.NewStyle().Foreground(terminalColor).Render(plain), true
		}
		return plain, true
	case "verified":
		if trimmed == "" || trimmed == "—" || trimmed == "-" {
			return theme.subtle.Render(plain), true
		}
		return lipgloss.NewStyle().Foreground(theme.openColor).Render(plain), true
	case "error":
		if trimmed != "" {
			return theme.error.Render(plain), true
		}
		return plain, true
	default:
		return "", false
	}
}

func styleMutedOrDash(raw, plain string, theme uiTheme) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "—" || trimmed == "-" {
		return theme.subtle.Render(plain)
	}
	return theme.muted.Render(plain)
}

func labelNames(labels []app.Label) string {
	names := make([]string, 0, len(labels))
	for _, label := range labels {
		names = append(names, labelDisplayName(label))
	}
	return strings.Join(names, ", ")
}
