package termui

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"charm.land/glamour/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/termui/readme"
	"github.com/alyraffauf/tg/internal/base16"
)

type ListColumn string

const (
	ColumnRkey      = "rkey"
	columnID        = "id" // Short heading for the same key in default terminal output.
	columnState     = "state"
	ColumnTitle     = "title"
	ColumnAuthor    = "author"
	ColumnAssignees = "assignees"
	columnUpdated   = "updated"
	columnCreated   = "created"
	columnLabels    = "labels"
	columnComments  = "comments"
	columnBranch    = "branch"
)

const (
	narrowListBreakpoint = 36
	authorListBreakpoint = 60
	mediumListBreakpoint = 92
	wideListBreakpoint   = 118
	listColumnGap        = 2
	minTitleColumnWidth  = 22
	maxAuthorColumnWidth = 22
	maxBranchColumnWidth = 26
)

var validListColumns = []ListColumn{
	ColumnRkey,
	ColumnTitle,
	columnState,
	ColumnAuthor,
	ColumnAssignees,
	columnUpdated,
	columnCreated,
	columnLabels,
	columnComments,
	columnBranch,
}

var defaultPipedListColumns = []ListColumn{
	ColumnRkey,
	ColumnTitle,
	columnState,
	ColumnAuthor,
	ColumnAssignees,
	columnUpdated,
	columnLabels,
}

func ParseListColumns(raw string) ([]ListColumn, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}

	parts := strings.Split(raw, ",")
	columns := make([]ListColumn, 0, len(parts))
	for _, part := range parts {
		name := strings.ToLower(strings.TrimSpace(part))
		if name == "" {
			return nil, fmt.Errorf("column name cannot be empty (valid: %s)", ValidListColumnNames())
		}
		if name == "id" {
			name = string(ColumnRkey)
		}
		column := ListColumn(name)
		if !slices.Contains(validListColumns, column) {
			return nil, fmt.Errorf("unknown column %q (valid: %s)", part, ValidListColumnNames())
		}
		if slices.Contains(columns, column) {
			return nil, fmt.Errorf("duplicate column %q", name)
		}
		columns = append(columns, column)
	}
	return columns, nil
}

func ValidListColumnNames() string {
	names := make([]string, len(validListColumns))
	for i, column := range validListColumns {
		names[i] = string(column)
	}
	return strings.Join(names, ", ")
}

func CompleteListColumns(toComplete string) []string {
	prefix := ""
	current := toComplete
	used := map[string]bool{}
	if idx := strings.LastIndex(toComplete, ","); idx >= 0 {
		prefix = toComplete[:idx+1]
		current = toComplete[idx+1:]
		for part := range strings.SplitSeq(toComplete[:idx], ",") {
			name := strings.ToLower(strings.TrimSpace(part))
			if name == "id" {
				name = string(ColumnRkey)
			}
			if name != "" {
				used[name] = true
			}
		}
	}
	currentLower := strings.ToLower(strings.TrimSpace(current))
	candidates := make([]string, 0, len(validListColumns))
	for _, column := range validListColumns {
		name := string(column)
		if used[name] {
			continue
		}
		if strings.HasPrefix(name, currentLower) {
			candidates = append(candidates, prefix+name)
		}
	}
	return candidates
}

func (column ListColumn) header() string {
	return strings.ToUpper(string(column))
}

func (column ListColumn) plainValue(item backend.Item) string {
	switch column {
	case ColumnRkey, columnID:
		return sanitizeSingleLine(item.Rkey)
	case columnState:
		return sanitizeSingleLine(item.State)
	case ColumnTitle:
		return sanitizeSingleLine(item.Title)
	case ColumnAuthor:
		return sanitizeSingleLine(item.Author.Handle)
	case ColumnAssignees:
		return sanitizeSingleLine(AssigneeNames(item.Assignees))
	case columnUpdated:
		return ShortDate(item.UpdatedAt)
	case columnCreated:
		return ShortDate(item.CreatedAt)
	case columnLabels:
		return LabelNames(item.Labels)
	case columnComments:
		return strconv.FormatInt(item.CommentCount, 10)
	case columnBranch:
		return sanitizeSingleLine(itemBranchSummary(item))
	default:
		return ""
	}
}

func itemBranchSummary(item backend.Item) string {
	if item.SourceBranch == "" && item.TargetBranch == "" {
		return ""
	}
	if item.SourceBranch != "" && item.TargetBranch != "" {
		return item.SourceBranch + " → " + item.TargetBranch
	}
	if item.SourceBranch != "" {
		return item.SourceBranch
	}
	return item.TargetBranch
}

// RenderListWithColumns renders issue or pull-request items. Interactive
// terminals use tg's ruled table layout with semantic state indicators,
// colored label badges, and width-aware column sizing; piped output uses
// plain tab-aligned columns.
func RenderListWithColumns(writer io.Writer, items []backend.Item, columns []ListColumn, emptyMessage string) {
	RenderListWithColumnsAndAvatars(writer, items, columns, nil, backend.TicketKindIssue, emptyMessage)
}

func RenderListWithColumnsAndAvatars(writer io.Writer, items []backend.Item, columns []ListColumn, avatars *AvatarSet, kind backend.TicketKind, emptyMessage string) {
	if len(items) == 0 {
		_, _ = fmt.Fprintln(writer, emptyMessage)
		return
	}

	caps := DetectTerminalCaps(writer)
	if !caps.RichLayout() {
		pipedColumns := columns
		if len(pipedColumns) == 0 {
			pipedColumns = defaultPipedListColumns
		}
		renderPipedItemList(writer, items, pipedColumns)
		return
	}

	theme := NewTheme(caps)
	if len(columns) == 0 && caps.Width > 0 && caps.Width < narrowListBreakpoint {
		_ = WriteStyledWithCaps(writer, caps, renderNarrowItemList(items, theme, avatars, caps.Width))
		return
	}

	activeColumns := columns
	if len(activeColumns) == 0 {
		activeColumns = defaultInteractiveColumns(kind, caps.Width)
	}
	if caps.Width > 0 && !columnsFitSingleLine(activeColumns, caps.Width) {
		_ = WriteStyledWithCaps(writer, caps, renderNarrowExplicitItemList(items, activeColumns, theme, avatars, caps.Width))
		return
	}
	_ = WriteStyledWithCaps(writer, caps, renderRuledItemList(items, activeColumns, theme, avatars, caps.Width))
}

// ListAuthorDIDs skips profile lookups when a table omits the author.
func ListAuthorDIDs(out io.Writer, items []backend.Item, columns []ListColumn) []string {
	width := DetectTerminalCaps(out).Width
	if len(columns) == 0 {
		if width >= narrowListBreakpoint && width < authorListBreakpoint {
			return nil
		}
	} else if !slices.Contains(columns, ColumnAuthor) {
		return nil
	}
	dids := make([]string, 0, len(items))
	for _, item := range items {
		if item.Author.DID != "" {
			dids = append(dids, item.Author.DID)
		}
	}
	return dids
}

func columnsFitSingleLine(columns []ListColumn, maxWidth int) bool {
	if len(columns) == 0 {
		return true
	}
	minWidth := len(columns) + listColumnGap*(len(columns)-1)
	return maxWidth >= minWidth
}

func renderPipedItemList(writer io.Writer, items []backend.Item, columns []ListColumn) {
	header := make([]string, len(columns))
	for i, column := range columns {
		header[i] = column.header()
	}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		row := make([]string, len(columns))
		for i, column := range columns {
			row[i] = column.plainValue(item)
		}
		rows = append(rows, row)
	}
	RenderPlainTable(writer, header, rows)
}

// Only the terminal width and command determine the default columns. A
// different page, an empty label set or a missing branch must not move them.
func defaultInteractiveColumns(kind backend.TicketKind, width int) []ListColumn {
	if width <= 0 {
		width = DefaultTerminalWidth
	}
	columns := []ListColumn{columnID, columnState, ColumnTitle}
	if width >= authorListBreakpoint {
		columns = append(columns, ColumnAuthor, columnLabels)
	}
	if width >= wideListBreakpoint && kind == backend.TicketKindPull {
		columns = append(columns, columnBranch)
	}
	if width >= mediumListBreakpoint {
		columns = append(columns, columnUpdated)
	}
	return columns
}

func renderRuledItemList(items []backend.Item, columns []ListColumn, theme UITheme, avatars *AvatarSet, maxWidth int) string {
	widths := computeListColumnWidths(items, columns, theme, avatars, maxWidth)

	var builder strings.Builder
	builder.WriteByte('\n')
	gap := strings.Repeat(" ", listColumnGap)

	headerLine := formatListHeaderRow(columns, widths, theme, gap)
	builder.WriteString(headerLine)
	builder.WriteByte('\n')

	ruleWidth := TotalColumnsWidth(widths)
	if maxWidth > 0 && ruleWidth > maxWidth {
		ruleWidth = maxWidth
	}
	builder.WriteString(theme.RenderRule(ruleWidth))
	builder.WriteByte('\n')

	for _, item := range items {
		for colIndex, column := range columns {
			width := widths[colIndex]
			if width <= 0 {
				continue
			}
			if colIndex > 0 {
				builder.WriteString(gap)
			}
			cell := renderListCell(item, column, theme, avatars, width)
			builder.WriteString(alignTableCell(cell, width, colIndex, len(columns), column == columnID))
		}
		builder.WriteByte('\n')
	}
	return builder.String()
}

func formatListHeaderRow(columns []ListColumn, widths []int, theme UITheme, gap string) string {
	header := make([]string, len(columns))
	rightAlign := make([]bool, len(columns))
	for i, column := range columns {
		header[i] = column.header()
		rightAlign[i] = column == columnID
	}
	return formatRuledTableHeader(header, widths, theme, RuledTableOptions{RightAlign: rightAlign}, gap)
}

// renderNarrowExplicitItemList stacks explicitly selected columns in order
// when the terminal is too narrow to fit all selected columns on one line.
func renderNarrowExplicitItemList(items []backend.Item, columns []ListColumn, theme UITheme, avatars *AvatarSet, maxWidth int) string {
	var builder strings.Builder
	builder.WriteByte('\n')
	contentWidth := max(1, maxWidth-2)

	for i, item := range items {
		if i > 0 {
			builder.WriteByte('\n')
		}
		bar := renderStateAccentBar(item.State, theme)
		for _, column := range columns {
			label := column.header() + ": "
			if lipgloss.Width(label) >= contentWidth {
				val := renderListCell(item, column, theme, avatars, contentWidth)
				builder.WriteString(bar + " " + val + "\n")
				continue
			}
			valueBudget := contentWidth - lipgloss.Width(label)
			val := renderListCell(item, column, theme, avatars, valueBudget)
			builder.WriteString(bar + " " + theme.Muted.Render(label) + val + "\n")
		}
	}
	return builder.String()
}

func renderNarrowItemList(items []backend.Item, theme UITheme, avatars *AvatarSet, maxWidth int) string {
	var builder strings.Builder
	builder.WriteByte('\n')
	contentWidth := max(1, maxWidth-2)

	for i, item := range items {
		if i > 0 {
			builder.WriteByte('\n')
		}
		bar := renderStateAccentBar(item.State, theme)

		rkeyPlain := "#" + sanitizeSingleLine(item.Rkey)
		statePlain := StateLabelWithSymbol(sanitizeSingleLine(item.State))
		if lipgloss.Width(rkeyPlain)+2+lipgloss.Width(statePlain) <= contentWidth {
			headerMeta := theme.Identifier.Render(rkeyPlain) + "  " + theme.renderStateIndicator(item.State)
			builder.WriteString(bar + " " + headerMeta + "\n")
		} else {
			combined := TruncateDisplayWidth(rkeyPlain+" "+statePlain, contentWidth)
			builder.WriteString(bar + " " + theme.Identifier.Render(combined) + "\n")
		}

		title := renderListCell(item, ColumnTitle, theme, avatars, contentWidth)
		builder.WriteString(bar + " " + title + "\n")

		secondary := renderNarrowSecondaryLine(item, theme, avatars, contentWidth)
		builder.WriteString(bar + " " + secondary + "\n")
	}
	return builder.String()
}

func renderStateAccentBar(state string, theme UITheme) string {
	if !theme.Caps.ColorEnabled {
		return "┃"
	}
	accent := theme.StateColor(state)
	if accent == nil {
		accent = theme.AccentColor
	}
	return lipgloss.NewStyle().Foreground(accent).Render("┃")
}

func renderNarrowSecondaryLine(item backend.Item, theme UITheme, avatars *AvatarSet, budget int) string {
	if budget < 6 {
		return renderListCell(item, ColumnAuthor, theme, avatars, budget)
	}
	authorWidth := budget * 3 / 5
	author := renderListCell(item, ColumnAuthor, theme, avatars, authorWidth)
	labels := renderListCell(item, columnLabels, theme, avatars, budget-authorWidth-2)
	return padCellRight(author, authorWidth) + "  " + labels
}

// Reserve predictable positions even when a page contains only short titles.
// Keep enough space for a full ID and state. The title takes the remaining cells.
func defaultListWidths(items []backend.Item, columns []ListColumn, width int) []int {
	idWidth, stateWidth := 4, lipgloss.Width(StateLabelWithSymbol("completed"))
	for _, item := range items {
		idWidth = max(idWidth, lipgloss.Width(SanitizeTerminalText(item.Rkey)))
		stateWidth = max(stateWidth, lipgloss.Width(StateLabelWithSymbol(SanitizeTerminalText(item.State))))
	}
	widths := []int{idWidth, stateWidth, 0}
	if slices.Contains(columns, ColumnAuthor) {
		// Allow room for a portrait and a handle, then a compact badge.
		widths = append(widths, min(maxAuthorColumnWidth, width/4+1), min(18, width/7))
	}
	available := width - listColumnGap*(len(columns)-1)
	if slices.Contains(columns, columnBranch) {
		branchWidth := available - sumInts(widths) - minTitleColumnWidth - len(time.DateOnly)
		widths = append(widths, max(len("BRANCH"), min(maxBranchColumnWidth, branchWidth)))
	}
	if slices.Contains(columns, columnUpdated) {
		widths = append(widths, len(time.DateOnly))
	}
	// Take space from optional columns first. In a three-column pane the
	// title alone can shrink so that the ticket ID remains copyable.
	widths[2] = max(1, available-sumInts(widths))
	if len(columns) > 3 && widths[2] < 14 {
		widths[2] = 14
		shrinkFlexibleListColumns(columns, widths, available)
	}
	trimWidestListColumns(widths, available)
	return widths
}

func computeListColumnWidths(items []backend.Item, columns []ListColumn, theme UITheme, avatars *AvatarSet, maxWidth int) []int {
	if maxWidth > 0 && len(columns) > 0 && columns[0] == columnID {
		return defaultListWidths(items, columns, maxWidth)
	}
	widths := naturalListColumnWidths(items, columns, theme, avatars)
	if maxWidth <= 0 {
		return widths
	}

	totalGaps := listColumnGap * max(0, len(columns)-1)
	available := maxWidth - totalGaps
	if available <= 0 || sumInts(widths) <= available {
		return widths
	}

	capListColumnWidths(columns, widths)
	balanceTitleAndLabelWidths(columns, widths, available)
	trimTitleColumnWidth(columns, widths, available)
	shrinkFlexibleListColumns(columns, widths, available)
	trimWidestListColumns(widths, available)
	return widths
}

func naturalListColumnWidths(items []backend.Item, columns []ListColumn, theme UITheme, avatars *AvatarSet) []int {
	natural := make([]int, len(columns))
	for colIndex, column := range columns {
		natural[colIndex] = lipgloss.Width(column.header())
		for _, item := range items {
			if w := naturalCellWidth(item, column, theme, avatars); w > natural[colIndex] {
				natural[colIndex] = w
			}
		}
	}
	return natural
}

// capListColumnWidths caps long author and branch handles before squeezing titles or labels.
func capListColumnWidths(columns []ListColumn, widths []int) {
	for colIndex, column := range columns {
		switch column {
		case ColumnAuthor:
			if widths[colIndex] > maxAuthorColumnWidth {
				widths[colIndex] = maxAuthorColumnWidth
			}
		case columnBranch:
			if widths[colIndex] > maxBranchColumnWidth {
				widths[colIndex] = maxBranchColumnWidth
			}
		case columnID, ColumnRkey, columnState, ColumnTitle, ColumnAssignees, columnUpdated, columnCreated, columnLabels, columnComments:
		}
	}
}

// balanceTitleAndLabelWidths balances title and labels so titles stay readable and badges stay intact.
func balanceTitleAndLabelWidths(columns []ListColumn, widths []int, available int) {
	titleIdx := slices.Index(columns, ColumnTitle)
	labelsIdx := slices.Index(columns, columnLabels)
	if sumInts(widths) <= available || labelsIdx < 0 || titleIdx < 0 {
		return
	}
	otherWidth := sumInts(widths) - widths[titleIdx] - widths[labelsIdx]
	shared := available - otherWidth
	if shared <= 0 {
		return
	}
	maxLabels := max(16, shared*2/5)
	if widths[labelsIdx] > maxLabels {
		widths[labelsIdx] = maxLabels
	}
}

// trimTitleColumnWidth trims title down to its minimum comfortable width.
func trimTitleColumnWidth(columns []ListColumn, widths []int, available int) {
	titleIdx := slices.Index(columns, ColumnTitle)
	excess := sumInts(widths) - available
	if excess <= 0 || titleIdx < 0 {
		return
	}
	if reducible := widths[titleIdx] - minTitleColumnWidth; reducible > 0 {
		widths[titleIdx] -= min(excess, reducible)
	}
}

// shrinkFlexibleListColumns shrinks flexible columns in priority order while protecting rkey and state.
func shrinkFlexibleListColumns(columns []ListColumn, widths []int, available int) {
	for _, candidate := range []ListColumn{columnLabels, ColumnAssignees, columnBranch, ColumnAuthor, ColumnTitle} {
		excess := sumInts(widths) - available
		if excess <= 0 {
			break
		}
		idx := slices.Index(columns, candidate)
		if idx < 0 {
			continue
		}
		floor := 10
		switch candidate {
		case ColumnTitle:
			floor = 14
		case columnLabels:
			floor = len("LABELS")
		case ColumnAuthor:
			floor = 8
		}
		if reducible := widths[idx] - floor; reducible > 0 {
			widths[idx] -= min(excess, reducible)
		}
	}
}

// trimWidestListColumns performs a final safety pass so every line strictly fits available width.
func trimWidestListColumns(widths []int, available int) {
	for sumInts(widths) > available {
		widest := 0
		for i := 1; i < len(widths); i++ {
			if widths[i] > widths[widest] {
				widest = i
			}
		}
		if widths[widest] <= 1 {
			break
		}
		widths[widest]--
	}
}

func naturalCellWidth(item backend.Item, column ListColumn, theme UITheme, avatars *AvatarSet) int {
	switch column {
	case columnLabels:
		return lipgloss.Width(theme.renderLabelBadges(item.Labels, 0))
	case columnState:
		return lipgloss.Width(StateLabelWithSymbol(sanitizeSingleLine(item.State)))
	case ColumnAuthor:
		width := lipgloss.Width(SanitizeTerminalText(AuthorDisplay(item.Author)))
		if avatars.Has(item.Author.DID) {
			width += 3
		}
		return width
	case columnID, ColumnRkey, ColumnTitle, ColumnAssignees, columnUpdated, columnCreated, columnComments, columnBranch:
		return lipgloss.Width(column.plainValue(item))
	default:
		return lipgloss.Width(column.plainValue(item))
	}
}

func renderListCell(item backend.Item, column ListColumn, theme UITheme, avatars *AvatarSet, width int) string {
	switch column {
	case columnLabels:
		if len(item.Labels) == 0 {
			return theme.Title.Render("—")
		}
		return theme.renderLabelBadges(item.Labels, width)
	case columnState:
		label := TruncateDisplayWidth(StateLabelWithSymbol(SanitizeTerminalText(item.State)), width)
		if !theme.Caps.ColorEnabled {
			return label
		}
		if style, ok := theme.stateStyle(item.State); ok {
			return style.Render(label)
		}
		return theme.Muted.Render(label)
	case ColumnRkey, columnID:
		return theme.Identifier.Render(TruncateDisplayWidth(SanitizeTerminalText(column.plainValue(item)), width))
	case ColumnAuthor:
		plain := SanitizeTerminalText(AuthorDisplay(item.Author))
		if ph := avatars.Placeholder(item.Author.DID); ph != "" && width > 3 {
			return ph + " " + theme.Title.Render(TruncateDisplayWidth(plain, width-3))
		}
		return theme.Title.Render(TruncateDisplayWidth(plain, width))
	case ColumnTitle, ColumnAssignees, columnUpdated, columnCreated, columnComments, columnBranch:
		value := SanitizeTerminalText(column.plainValue(item))
		if value == "" {
			return theme.Title.Render("—")
		}
		return theme.Title.Render(TruncateDisplayWidth(value, width))
	default:
		return TruncateDisplayWidth(SanitizeTerminalText(column.plainValue(item)), width)
	}
}

func padCellRight(cell string, width int) string {
	cellWidth := lipgloss.Width(cell)
	if cellWidth >= width {
		return cell
	}
	return cell + strings.Repeat(" ", width-cellWidth)
}

func TotalColumnsWidth(widths []int) int {
	visible := 0
	total := 0
	for _, width := range widths {
		if width > 0 {
			visible++
			total += width
		}
	}
	if visible > 1 {
		total += listColumnGap * (visible - 1)
	}
	return total
}

func sumInts(values []int) int {
	total := 0
	for _, value := range values {
		total += value
	}
	return total
}

func RenderListSummaryFooter(writer io.Writer, result *backend.ItemListResult, pull bool) {
	if result == nil || (result.Total == nil && result.StateCounts == nil) {
		return
	}
	caps := DetectTerminalCaps(writer)
	if !caps.RichLayout() {
		return
	}
	var parts []string
	if result.Total != nil {
		parts = append(parts, fmt.Sprintf("Showing %d of %d", len(result.Items), *result.Total))
	}
	if counts := result.StateCounts; counts != nil {
		completedLabel := "completed"
		if pull {
			completedLabel = "merged"
		}
		parts = append(parts, fmt.Sprintf("%d open · %d closed · %d %s", counts.Open, counts.Closed, counts.Completed, completedLabel))
	}
	_ = WriteStyledWithCaps(writer, caps, NewTheme(caps).RenderSummaryFooter(parts...))
}

type RuledTableOptions struct {
	RightAlign  []bool
	FlexColumns []int
	PreStyled   []bool
	// CompactCell can replace a cell that would be truncated. Return "" to
	// keep the original. The replacement uses the same styling as the column.
	CompactCell func(row, column int) string
}

// ShortDate renders an ISO 8601 timestamp as the date in the user's timezone.
func ShortDate(timestamp string) string {
	parsed, err := time.Parse(time.RFC3339, timestamp)
	if err != nil {
		return timestamp
	}
	return parsed.Local().Format("2006-01-02")
}

// LocalTimestamp renders an ISO 8601 timestamp in the user's timezone.
func LocalTimestamp(timestamp string) string {
	parsed, err := time.Parse(time.RFC3339, timestamp)
	if err != nil {
		return timestamp
	}
	return parsed.Local().Format("2006-01-02 15:04:05 MST")
}

// RenderTable writes a table of rows under header to writer. When writer
// is a terminal the table uses tg's flush-left ruled layout with semantic
// column styling; when piped or redirected it falls back to a plain
// tab-aligned table. emptyMessage is shown when rows is empty.
func RenderTable(writer io.Writer, header []string, rows [][]string, emptyMessage string) {
	RenderTableWithPlainOrder(writer, header, rows, emptyMessage)
}

// RenderTableWithPlainOrder keeps the established order for pipes while
// letting commands declare headers and values in terminal reading order.
func RenderTableWithPlainOrder(writer io.Writer, header []string, rows [][]string, emptyMessage string, plainOrder ...int) {
	if len(rows) == 0 {
		_, _ = fmt.Fprintln(writer, emptyMessage)
		return
	}

	caps := DetectTerminalCaps(writer)
	if caps.RichLayout() {
		RenderTerminalTable(writer, header, rows, NewTheme(caps))
		return
	}

	RenderPlainTable(writer, header, rows, plainOrder...)
}

// RenderPlainTable applies the same optional column order to the header and every row.
func RenderPlainTable(writer io.Writer, header []string, rows [][]string, order ...int) {
	tw := tabwriter.NewWriter(writer, 0, 0, 3, ' ', tabwriter.TabIndent)
	fields := make([]string, len(order))
	write := func(row []string) {
		if len(order) > 0 {
			for i, index := range order {
				fields[i] = row[index]
			}
			row = fields
		}
		_, _ = fmt.Fprintln(tw, strings.Join(row, "\t"))
	}
	write(header)
	for _, row := range rows {
		write(row)
	}
	_ = tw.Flush()
}

// RenderTerminalTable renders a flush-left ruled table for interactive
// terminals, matching the visual grammar of tg's responsive issue/PR lists.
func RenderTerminalTable(writer io.Writer, header []string, rows [][]string, theme UITheme) {
	RenderRuledTable(writer, header, rows, theme, RuledTableOptions{})
}

func RenderRuledTable(writer io.Writer, header []string, rows [][]string, theme UITheme, opts RuledTableOptions) {
	rendered := FormatRuledTable(header, rows, theme, opts)
	_ = WriteStyledWithCaps(writer, theme.Caps, rendered)
}

func FormatRuledTable(header []string, rows [][]string, theme UITheme, opts RuledTableOptions) string {
	if len(header) == 0 {
		return ""
	}
	flexOrder := opts.FlexColumns
	if len(flexOrder) == 0 {
		flexOrder = defaultFlexibleTableColumns(header)
	}
	widths := computeTableColumnWidths(header, rows, theme.Caps.Width, flexOrder, opts)
	gap := strings.Repeat(" ", listColumnGap)

	var builder strings.Builder
	builder.WriteByte('\n')
	builder.WriteString(formatRuledTableHeader(header, widths, theme, opts, gap))
	builder.WriteByte('\n')

	ruleWidth := TotalColumnsWidth(widths)
	if theme.Caps.Width > 0 && ruleWidth > theme.Caps.Width {
		ruleWidth = theme.Caps.Width
	}
	builder.WriteString(theme.RenderRule(ruleWidth))
	builder.WriteByte('\n')

	for rowIndex, row := range rows {
		builder.WriteString(formatRuledTableRow(header, row, rowIndex, widths, theme, opts, gap))
		builder.WriteByte('\n')
	}
	return builder.String()
}

func formatRuledTableHeader(header []string, widths []int, theme UITheme, opts RuledTableOptions, gap string) string {
	var builder strings.Builder
	for colIndex, title := range header {
		width := widths[colIndex]
		if width <= 0 {
			continue
		}
		if colIndex > 0 {
			builder.WriteString(gap)
		}
		label := TruncateDisplayWidth(title, width)
		cell := theme.Heading.Render(label)
		cell = alignTableCell(cell, width, colIndex, len(header), tableColumnRightAligned(header, colIndex, opts))
		builder.WriteString(cell)
	}
	return builder.String()
}

func formatRuledTableRow(header, row []string, rowIndex int, widths []int, theme UITheme, opts RuledTableOptions, gap string) string {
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
		if opts.CompactCell != nil && lipgloss.Width(text) > width {
			if compact := opts.CompactCell(rowIndex, colIndex); compact != "" {
				text, preStyled = tableCellText(opts, colIndex, compact)
			}
		}
		// Keep unselected marker columns blank. Other empty cells denote missing data.
		if text == "" && header[colIndex] != "ACTIVE" && header[colIndex] != "DEFAULT" {
			text = "—"
		}
		cell := RenderRuledTableCell(header[colIndex], text, width, theme, preStyled)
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

func tableCellText(opts RuledTableOptions, colIndex int, raw string) (string, bool) {
	if colIndex < len(opts.PreStyled) && opts.PreStyled[colIndex] {
		return raw, true
	}
	return SanitizeTerminalText(raw), false
}

func tableColumnRightAligned(header []string, colIndex int, opts RuledTableOptions) bool {
	if colIndex < len(opts.RightAlign) {
		return opts.RightAlign[colIndex]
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

func computeTableColumnWidths(header []string, rows [][]string, maxWidth int, flexOrder []int, opts RuledTableOptions) []int {
	widths := MeasureTableColumnWidths(header, rows, opts)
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

func MeasureTableColumnWidths(header []string, rows [][]string, opts RuledTableOptions) []int {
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
		"tag":         5,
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

func RenderRuledTableCell(columnHeader, raw string, width int, theme UITheme, preStyled bool) string {
	if preStyled {
		if lipgloss.Width(raw) <= width {
			return raw
		}
		return ansi.Truncate(raw, width, "…")
	}

	plain := TruncateDisplayWidth(raw, width)
	if !theme.Caps.ColorEnabled {
		return plain
	}
	return styleTableCellValue(columnHeader, raw, plain, theme)
}

func styleTableCellValue(columnHeader, raw, plain string, theme UITheme) string {
	columnName := strings.ToLower(columnHeader)
	if styled, ok := styleSemanticTableCell(columnName, raw, plain, theme); ok {
		return styled
	}

	switch columnName {
	case "title", "account", "name", "filename", "workflow", "handle", "branch", "tag", "collaborator", "editor", "month", "remote":
		return theme.Bold.Render(plain)
	case "subject", "trigger", "description", "author", "added by":
		return theme.Title.Render(plain)
	case "id", "rkey", "pipeline", "uri", "service", "round":
		return theme.Identifier.Render(plain)
	case "commit", "head", "base", "stars":
		return theme.CommitHash.Render(plain)
	case "change":
		return theme.Symlink.Render(plain)
	case "did", "method", "knot", "host", "type", "endpoint", "key", "cid",
		"updated", "created", "added", "date", "committed", "started", "finished", "effective", "size", "age", "last commit":
		return theme.Title.Render(plain)
	case "commits", "commit repos", "issues", "prs", "repos":
		if strings.TrimSpace(raw) == "0" {
			return theme.Subtle.Render(plain)
		}
		return theme.Title.Render(plain)
	default:
		return plain
	}
}

func styleSemanticTableCell(columnName, raw, plain string, theme UITheme) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	value := strings.ToLower(trimmed)
	switch columnName {
	case "active", "default":
		if trimmed == "✓" {
			return theme.Active.Render(plain), true
		}
		return plain, true
	case "state", "attestation":
		if style, ok := theme.stateStyle(strings.TrimLeft(value, "✓✗●○⊘ ")); ok {
			return style.Render(plain), true
		}
		return theme.Muted.Render(plain), true
	case "status":
		if style, ok := theme.workflowStatusStyle(value); ok {
			return style.Render(plain), true
		}
		return plain, true
	case "verified":
		if trimmed == "" || trimmed == "—" || trimmed == "-" {
			return theme.Subtle.Render(plain), true
		}
		return lipgloss.NewStyle().Foreground(theme.OpenColor).Render(plain), true
	case "error", "failed":
		if trimmed != "" && trimmed != "—" {
			return theme.error.Render(plain), true
		}
		return plain, true
	default:
		return "", false
	}
}

func LabelNames(labels []backend.Label) string {
	names := make([]string, 0, len(labels))
	for _, label := range labels {
		names = append(names, labelDisplayName(label))
	}
	return strings.Join(names, ", ")
}

// DefaultTerminalWidth is used when the terminal width can't be detected.
const DefaultTerminalWidth = 80

type DetailField struct {
	Label string
	Value string
}

// ImageLoader reads a repository-relative path from the README's repository.
type ImageLoader func(string) ([]byte, error)

type DetailDocument struct {
	Title       string
	TitlePrefix string
	Identifier  string
	Subtitle    string
	State       string
	Meta        []string
	Fields      []DetailField
	Labels      []backend.Label
	Body        string
	LoadImage   ImageLoader
	PlainFields []DetailField
}

// RenderDetailDocument writes a structured detail header with a left accent
// bar, status pill, colored label badges, and optional markdown body on
// interactive terminals. Piped output stays plain key/value pairs + raw body.
func RenderDetailDocument(writer io.Writer, doc DetailDocument) {
	caps := DetectTerminalCaps(writer)
	if !caps.RichLayout() {
		renderDetail(writer, doc.PlainFields, doc.Body)
		return
	}

	theme := NewTheme(caps)
	width := caps.Width
	if width <= 0 {
		width = DefaultTerminalWidth
	}
	contentWidth := max(1, width-2)

	var headerLines []string
	if titleLine := formatDetailTitleLine(doc.TitlePrefix, doc.Title, doc.Identifier, theme, contentWidth); titleLine != "" {
		headerLines = append(headerLines, titleLine)
	}
	if description := strings.Join(strings.Fields(SanitizeTerminalText(doc.Subtitle)), " "); description != "" {
		headerLines = append(headerLines, theme.Title.Render(wrapTextHard(description, contentWidth)))
		if len(doc.Fields) > 0 || len(doc.Labels) > 0 {
			headerLines = append(headerLines, "")
		}
	}
	if summary := formatDetailSummaryLine(doc.State, doc.Meta, theme, contentWidth); summary != "" {
		headerLines = append(headerLines, summary)
	}
	headerLines = append(headerLines, renderDetailMetaLines(doc, theme, contentWidth)...)

	blockStyle := detailBlockStyle(caps, theme, doc.State)

	var out strings.Builder
	out.WriteString(blockStyle.Render(strings.Join(headerLines, "\n")))
	out.WriteByte('\n')
	_ = WriteStyledWithCaps(writer, caps, out.String())

	if doc.Body == "" {
		return
	}

	_ = WriteStyledWithCaps(writer, caps, "\n"+theme.RenderRule(width)+"\n\n")
	renderMarkdown(writer, doc.Body, caps, doc.LoadImage)
}

func renderDetailMetaLines(doc DetailDocument, theme UITheme, contentWidth int) []string {
	metaFields := make([]DetailField, 0, len(doc.Fields)+1)
	metaFields = append(metaFields, doc.Fields...)
	if len(doc.Labels) > 0 {
		metaFields = append(metaFields, DetailField{Label: "Labels"})
	}
	if len(metaFields) == 0 {
		return nil
	}

	keyWidth := labelColumnWidth(metaFields)
	if keyWidth >= contentWidth {
		return renderStackedDetailMeta(doc, theme, contentWidth)
	}
	return renderAlignedDetailMeta(doc, theme, contentWidth, keyWidth)
}

func renderStackedDetailMeta(doc DetailDocument, theme UITheme, contentWidth int) []string {
	lines := make([]string, 0, len(doc.Fields)*2+2)
	for _, field := range doc.Fields {
		lines = append(lines, theme.Title.Render(wrapTextHard(field.Label+":", contentWidth)))
		lines = append(lines, wrapTextHard(field.Value, contentWidth))
	}
	if len(doc.Labels) > 0 {
		lines = append(lines, theme.Title.Render(wrapTextHard("Labels:", contentWidth)))
		lines = append(lines, theme.renderWrappedLabelBadges(doc.Labels, contentWidth, ""))
	}
	return lines
}

func renderAlignedDetailMeta(doc DetailDocument, theme UITheme, contentWidth, keyWidth int) []string {
	valueWidth := contentWidth - keyWidth
	indent := strings.Repeat(" ", keyWidth)
	labelStyle := theme.Title.Width(keyWidth)

	lines := make([]string, 0, len(doc.Fields)+1)
	for _, field := range doc.Fields {
		wrappedValue := wrapDetailValue(field.Value, valueWidth, indent)
		lines = append(lines, labelStyle.Render(field.Label+":")+wrappedValue)
	}
	if len(doc.Labels) > 0 {
		badges := theme.renderWrappedLabelBadges(doc.Labels, valueWidth, indent)
		lines = append(lines, labelStyle.Render("Labels:")+badges)
	}
	return lines
}

func detailBlockStyle(caps TerminalCaps, theme UITheme, state string) lipgloss.Style {
	blockStyle := lipgloss.NewStyle().
		Border(lipgloss.ThickBorder(), false, false, false, true).
		PaddingLeft(1)
	if !caps.ColorEnabled {
		return blockStyle
	}
	accent := theme.StateColor(state)
	if accent == nil {
		accent = theme.AccentColor
	}
	return blockStyle.BorderForeground(accent)
}

func formatDetailTitleLine(titlePrefix, title, identifier string, theme UITheme, maxWidth int) string {
	prefix := ""
	prefixWidth := 0
	if titlePrefix != "" {
		prefix = titlePrefix + " "
		prefixWidth = lipgloss.Width(prefix)
	}
	switch {
	case title == "" && identifier == "":
		return strings.TrimRight(prefix, " ")
	case title == "":
		return prefix + theme.Identifier.Render(wrapTextHard(identifier, max(1, maxWidth-prefixWidth)))
	case identifier == "":
		return prefix + theme.Heading.Render(wrapTextHard(title, max(1, maxWidth-prefixWidth)))
	}
	combined := title + "  " + identifier
	if prefixWidth+lipgloss.Width(combined) <= maxWidth {
		return prefix + theme.Heading.Render(title) + "  " + theme.Identifier.Render(identifier)
	}
	return prefix + theme.Heading.Render(wrapTextHard(title, max(1, maxWidth-prefixWidth))) + "\n" + theme.Identifier.Render(wrapTextHard(identifier, maxWidth))
}

func formatDetailSummaryLine(state string, meta []string, theme UITheme, maxWidth int) string {
	styledParts := make([]string, 0, len(meta))
	for _, part := range meta {
		if strings.TrimSpace(part) == "" {
			continue
		}
		if strings.Contains(part, "\x1b[") {
			styledParts = append(styledParts, part)
		} else {
			styledParts = append(styledParts, theme.Title.Render(part))
		}
	}
	sep := theme.Subtle.Render(" · ")
	metaRendered := strings.Join(styledParts, sep)

	switch {
	case state != "" && metaRendered != "":
		pill := theme.renderStatePill(state)
		if lipgloss.Width(pill)+2+lipgloss.Width(metaRendered) <= maxWidth {
			return pill + "  " + metaRendered
		}
		return wrapTextHard(pill, maxWidth) + "\n" + wrapTextHard(metaRendered, maxWidth)
	case state != "":
		return wrapTextHard(theme.renderStatePill(state), maxWidth)
	case metaRendered != "":
		return wrapTextHard(metaRendered, maxWidth)
	default:
		return ""
	}
}

func wrapDetailValue(value string, maxWidth int, continuationIndent string) string {
	if maxWidth <= 0 || lipgloss.Width(value) <= maxWidth {
		return value
	}
	return strings.ReplaceAll(wrapTextHard(value, maxWidth), "\n", "\n"+continuationIndent)
}

// renderDetail writes aligned label/value pairs plus an optional markdown
// body. The body renders as markdown on a terminal, verbatim otherwise.
func renderDetail(writer io.Writer, fields []DetailField, body string) {
	caps := DetectTerminalCaps(writer)
	theme := NewTheme(caps)

	keyWidth := labelColumnWidth(fields)
	labelStyle := lipgloss.NewStyle().Width(keyWidth)
	if caps.ColorEnabled {
		labelStyle = theme.Title.Width(keyWidth)
	}

	var out strings.Builder
	for _, field := range fields {
		value := field.Value
		if caps.Interactive && caps.Width > keyWidth+12 {
			value = wrapDetailValue(value, caps.Width-keyWidth, strings.Repeat(" ", keyWidth))
		}
		fmt.Fprintf(&out, "%s%s\n", labelStyle.Render(field.Label+":"), value)
	}
	if caps.RichLayout() {
		_ = WriteStyledWithCaps(writer, caps, out.String())
	} else {
		_, _ = fmt.Fprint(writer, out.String())
	}

	if body == "" {
		return
	}

	_, _ = fmt.Fprintln(writer)
	RenderMarkdownWithCaps(writer, body, caps)
}

// labelColumnWidth returns the width to pad every label to; the +2 accounts
// for the trailing colon and one separator space.
func labelColumnWidth(fields []DetailField) int {
	maxLabelLength := 0
	for _, field := range fields {
		if len(field.Label) > maxLabelLength {
			maxLabelLength = len(field.Label)
		}
	}
	return maxLabelLength + 2
}

// Only the implicit pager may be bypassed for inline graphics.
func canShowReadmeImages(writer io.Writer, caps TerminalCaps) bool {
	if buf, ok := writer.(*terminalBuffer); ok {
		return buf.implicitPager && DetectTerminalCaps(buf.target).graphicsEnabled
	}
	return caps.graphicsEnabled
}

func RenderMarkdownWithCaps(writer io.Writer, body string, caps TerminalCaps) {
	renderMarkdown(writer, body, caps, nil)
}

func renderMarkdown(writer io.Writer, body string, caps TerminalCaps, loadImage ImageLoader) {
	if !caps.ColorEnabled {
		_, _ = fmt.Fprintln(writer, body)
		return
	}

	width := caps.Width
	if width == 0 {
		width = DefaultTerminalWidth
	}

	var styleOption glamour.TermRendererOption
	if b16 := GetTerminalConfig().Base16; b16 != nil {
		styleOption = glamour.WithStyles(base16.GlamourStyle(b16))
	} else {
		style := "dark"
		if !caps.DarkBackground {
			style = "light"
		}
		styleOption = glamour.WithStandardStyle(style)
	}

	renderer, err := glamour.NewTermRenderer(styleOption, glamour.WithWordWrap(width))
	if err != nil {
		_, _ = fmt.Fprintln(writer, body)
		return
	}

	var images readme.Images
	source := body
	if loadImage != nil && canShowReadmeImages(writer, caps) {
		source, images = readme.Prepare(body, width, animateReadmeGIFs(), loadImage)
	}
	rendered, err := renderer.Render(source)
	if err != nil {
		_, _ = fmt.Fprintln(writer, body)
		return
	}

	rendered, commands := images.Place(rendered)
	if len(commands) > 0 {
		if buf, ok := writer.(*terminalBuffer); ok {
			buf.directGraphics = true
		}
		for _, command := range commands {
			_, _ = io.WriteString(writer, command)
		}
	}
	_ = WriteStyledWithCaps(writer, caps, strings.TrimSpace(rendered)+"\n")
}

func AssigneeNames(assignees []backend.Author) string {
	names := make([]string, 0, len(assignees))
	for _, assignee := range assignees {
		name := assignee.Handle
		if name == "" {
			name = assignee.DID
		}
		if name != "" {
			names = append(names, name)
		}
	}
	return strings.Join(names, ", ")
}
