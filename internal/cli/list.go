package cli

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/alyraffauf/tg/internal/app"
)

type listColumn string

const (
	columnRkey      listColumn = "rkey"
	columnState     listColumn = "state"
	columnTitle     listColumn = "title"
	columnAuthor    listColumn = "author"
	columnAssignees listColumn = "assignees"
	columnUpdated   listColumn = "updated"
	columnCreated   listColumn = "created"
	columnLabels    listColumn = "labels"
	columnComments  listColumn = "comments"
	columnBranch    listColumn = "branch"
)

const (
	narrowListBreakpoint = 64
	mediumListBreakpoint = 92
	wideListBreakpoint   = 118
	listColumnGap        = 2
	minTitleColumnWidth  = 22
	maxAuthorColumnWidth = 22
	maxBranchColumnWidth = 26
)

var validListColumns = []listColumn{
	columnRkey,
	columnTitle,
	columnState,
	columnAuthor,
	columnAssignees,
	columnUpdated,
	columnCreated,
	columnLabels,
	columnComments,
	columnBranch,
}

var defaultPipedListColumns = []listColumn{
	columnRkey,
	columnTitle,
	columnState,
	columnAuthor,
	columnAssignees,
	columnUpdated,
	columnLabels,
}

func parseListColumns(raw string) ([]listColumn, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}

	parts := strings.Split(raw, ",")
	columns := make([]listColumn, 0, len(parts))
	for _, part := range parts {
		name := strings.ToLower(strings.TrimSpace(part))
		if name == "" {
			return nil, fmt.Errorf("column name cannot be empty (valid: %s)", validListColumnNames())
		}
		if name == "id" {
			name = string(columnRkey)
		}
		column := listColumn(name)
		if !slices.Contains(validListColumns, column) {
			return nil, fmt.Errorf("unknown column %q (valid: %s)", part, validListColumnNames())
		}
		if slices.Contains(columns, column) {
			return nil, fmt.Errorf("duplicate column %q", name)
		}
		columns = append(columns, column)
	}
	return columns, nil
}

func validListColumnNames() string {
	names := make([]string, len(validListColumns))
	for i, column := range validListColumns {
		names[i] = string(column)
	}
	return strings.Join(names, ", ")
}

func completeListColumns(toComplete string) []string {
	prefix := ""
	current := toComplete
	used := map[string]bool{}
	if idx := strings.LastIndex(toComplete, ","); idx >= 0 {
		prefix = toComplete[:idx+1]
		current = toComplete[idx+1:]
		for part := range strings.SplitSeq(toComplete[:idx], ",") {
			name := strings.ToLower(strings.TrimSpace(part))
			if name == "id" {
				name = string(columnRkey)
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

func (column listColumn) header() string {
	return strings.ToUpper(string(column))
}

func (column listColumn) plainValue(item app.Item) string {
	switch column {
	case columnRkey:
		return sanitizeSingleLine(item.Rkey)
	case columnState:
		return sanitizeSingleLine(item.State)
	case columnTitle:
		return sanitizeSingleLine(item.Title)
	case columnAuthor:
		return sanitizeSingleLine(item.Author.Handle)
	case columnAssignees:
		return sanitizeSingleLine(assigneeNames(item.Assignees))
	case columnUpdated:
		return shortDate(item.UpdatedAt)
	case columnCreated:
		return shortDate(item.CreatedAt)
	case columnLabels:
		return labelNames(item.Labels)
	case columnComments:
		return strconv.FormatInt(item.CommentCount, 10)
	case columnBranch:
		return sanitizeSingleLine(itemBranchSummary(item))
	default:
		return ""
	}
}

func itemBranchSummary(item app.Item) string {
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

// renderListWithColumns renders issue or pull-request items. Interactive
// terminals use tg's ruled table layout with semantic state indicators,
// colored label badges, and width-aware column sizing; piped output uses
// plain tab-aligned columns.
func renderListWithColumns(writer io.Writer, items []app.Item, columns []listColumn, emptyMessage string) {
	renderListWithColumnsAndAvatars(writer, items, columns, nil, emptyMessage)
}

func renderListWithColumnsAndAvatars(writer io.Writer, items []app.Item, columns []listColumn, avatars *avatarSet, emptyMessage string) {
	if len(items) == 0 {
		_, _ = fmt.Fprintln(writer, emptyMessage)
		return
	}

	caps := detectTerminalCaps(writer)
	if !caps.richLayout() {
		pipedColumns := columns
		if len(pipedColumns) == 0 {
			pipedColumns = defaultPipedListColumns
		}
		renderPipedItemList(writer, items, pipedColumns)
		return
	}

	theme := newTheme(caps)
	if len(columns) == 0 && caps.width > 0 && caps.width < narrowListBreakpoint {
		_ = writeStyledWithCaps(writer, caps, renderNarrowItemList(items, theme, avatars, caps.width))
		return
	}

	activeColumns := columns
	if len(activeColumns) == 0 {
		activeColumns = defaultInteractiveColumns(items, caps.width)
	}
	if caps.width > 0 && !columnsFitSingleLine(activeColumns, caps.width) {
		_ = writeStyledWithCaps(writer, caps, renderNarrowExplicitItemList(items, activeColumns, theme, avatars, caps.width))
		return
	}
	_ = writeStyledWithCaps(writer, caps, renderRuledItemList(items, activeColumns, theme, avatars, caps.width))
}

func itemAuthorDIDs(items []app.Item) []string {
	dids := make([]string, 0, len(items))
	for _, item := range items {
		if item.Author.DID != "" {
			dids = append(dids, item.Author.DID)
		}
	}
	return dids
}

func columnsFitSingleLine(columns []listColumn, maxWidth int) bool {
	if len(columns) == 0 {
		return true
	}
	minWidth := len(columns) + listColumnGap*(len(columns)-1)
	return maxWidth >= minWidth
}

func renderPipedItemList(writer io.Writer, items []app.Item, columns []listColumn) {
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
	renderPlainTable(writer, header, rows)
}

func defaultInteractiveColumns(items []app.Item, width int) []listColumn {
	hasLabels := slices.ContainsFunc(items, func(item app.Item) bool {
		return len(item.Labels) > 0
	})
	switch {
	case width > 0 && width < mediumListBreakpoint:
		if hasLabels {
			return []listColumn{columnRkey, columnTitle, columnState, columnLabels}
		}
		return []listColumn{columnRkey, columnTitle, columnState, columnAuthor}
	case width > 0 && width < wideListBreakpoint:
		if hasLabels {
			return []listColumn{columnRkey, columnTitle, columnState, columnAuthor, columnLabels}
		}
		return []listColumn{columnRkey, columnTitle, columnState, columnAuthor, columnUpdated}
	default:
		if hasLabels {
			return []listColumn{columnRkey, columnTitle, columnState, columnAuthor, columnUpdated, columnLabels}
		}
		return []listColumn{columnRkey, columnTitle, columnState, columnAuthor, columnUpdated}
	}
}

func renderRuledItemList(items []app.Item, columns []listColumn, theme uiTheme, avatars *avatarSet, maxWidth int) string {
	widths := computeListColumnWidths(items, columns, theme, avatars, maxWidth)

	var builder strings.Builder
	builder.WriteByte('\n')
	gap := strings.Repeat(" ", listColumnGap)

	headerLine := formatListHeaderRow(columns, widths, theme, gap)
	builder.WriteString(headerLine)
	builder.WriteByte('\n')

	ruleWidth := totalColumnsWidth(widths)
	if maxWidth > 0 && ruleWidth > maxWidth {
		ruleWidth = maxWidth
	}
	builder.WriteString(theme.renderRule(ruleWidth))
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
			if colIndex < len(columns)-1 {
				cell = padCellRight(cell, width)
			}
			builder.WriteString(cell)
		}
		builder.WriteByte('\n')
	}
	return builder.String()
}

func formatListHeaderRow(columns []listColumn, widths []int, theme uiTheme, gap string) string {
	headerStyle := theme.muted
	if theme.caps.colorEnabled {
		headerStyle = headerStyle.Bold(true)
	}
	var builder strings.Builder
	for colIndex, column := range columns {
		width := widths[colIndex]
		if width <= 0 {
			continue
		}
		if colIndex > 0 {
			builder.WriteString(gap)
		}
		label := truncateDisplayWidth(column.header(), width)
		cell := headerStyle.Render(label)
		if colIndex < len(columns)-1 {
			cell = padCellRight(cell, width)
		}
		builder.WriteString(cell)
	}
	return builder.String()
}

// renderNarrowExplicitItemList stacks explicitly selected columns in order
// when the terminal is too narrow to fit all selected columns on one line.
func renderNarrowExplicitItemList(items []app.Item, columns []listColumn, theme uiTheme, avatars *avatarSet, maxWidth int) string {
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
			builder.WriteString(bar + " " + theme.muted.Render(label) + val + "\n")
		}
	}
	return builder.String()
}

func renderNarrowItemList(items []app.Item, theme uiTheme, avatars *avatarSet, maxWidth int) string {
	var builder strings.Builder
	builder.WriteByte('\n')
	contentWidth := max(1, maxWidth-2)

	for i, item := range items {
		if i > 0 {
			builder.WriteByte('\n')
		}
		bar := renderStateAccentBar(item.State, theme)

		rkeyPlain := "#" + sanitizeSingleLine(item.Rkey)
		statePlain := stateLabelWithSymbol(sanitizeSingleLine(item.State))
		if lipgloss.Width(rkeyPlain)+2+lipgloss.Width(statePlain) <= contentWidth {
			headerMeta := theme.identifier.Render(rkeyPlain) + "  " + theme.renderStateIndicator(item.State)
			builder.WriteString(bar + " " + headerMeta + "\n")
		} else {
			combined := truncateDisplayWidth(rkeyPlain+" "+statePlain, contentWidth)
			builder.WriteString(bar + " " + theme.identifier.Render(combined) + "\n")
		}

		title := theme.title.Render(truncateDisplayWidth(item.Title, contentWidth))
		builder.WriteString(bar + " " + title + "\n")

		secondary := renderNarrowSecondaryLine(item, theme, avatars, contentWidth)
		if secondary != "" {
			builder.WriteString(bar + " " + secondary + "\n")
		}
	}
	return builder.String()
}

func renderStateAccentBar(state string, theme uiTheme) string {
	if !theme.caps.colorEnabled {
		return "┃"
	}
	accent := theme.stateColor(state)
	if accent == nil {
		accent = theme.accentColor
	}
	return lipgloss.NewStyle().Foreground(accent).Render("┃")
}

func renderNarrowSecondaryLine(item app.Item, theme uiTheme, avatars *avatarSet, budget int) string {
	if budget <= 0 {
		return ""
	}

	metaParts := make([]string, 0, 2)
	if author := sanitizeSingleLine(item.Author.Handle); author != "" {
		metaParts = append(metaParts, author)
	}
	if date := shortDate(item.UpdatedAt); date != "" {
		metaParts = append(metaParts, date)
	}
	metaPlain := strings.Join(metaParts, " · ")

	hasMeta := metaPlain != ""
	hasLabels := len(item.Labels) > 0
	if !hasMeta && !hasLabels {
		return ""
	}

	ph := avatars.placeholder(item.Author.DID)
	if hasMeta && !hasLabels {
		if ph != "" && budget > 4 {
			return ph + " " + theme.muted.Render(truncateDisplayWidth(metaPlain, budget-3))
		}
		return theme.muted.Render(truncateDisplayWidth(metaPlain, budget))
	}
	if !hasMeta && hasLabels {
		return theme.renderLabelBadges(item.Labels, budget)
	}

	// On narrow screens, show author + badges if both fit; otherwise prefer badges.
	return renderNarrowAuthorWithBadges(item, theme, ph, budget)
}

func renderNarrowAuthorWithBadges(item app.Item, theme uiTheme, ph string, budget int) string {
	authorPlain := sanitizeSingleLine(item.Author.Handle)
	if authorPlain == "" {
		return theme.renderLabelBadges(item.Labels, budget)
	}
	authorPrefix := ""
	prefixWidth := 0
	if ph != "" && budget > 12 {
		authorPrefix = ph + " "
		prefixWidth = 3
	}
	authorBudget := max(1, min(lipgloss.Width(authorPlain), max(8, budget/2)-prefixWidth))
	authorText := authorPrefix + theme.muted.Render(truncateDisplayWidth(authorPlain, authorBudget))
	remaining := budget - lipgloss.Width(authorText) - 2
	if remaining < 8 {
		return theme.renderLabelBadges(item.Labels, budget)
	}
	badges := theme.renderLabelBadges(item.Labels, remaining)
	return authorText + "  " + badges
}

func computeListColumnWidths(items []app.Item, columns []listColumn, theme uiTheme, avatars *avatarSet, maxWidth int) []int {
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

func naturalListColumnWidths(items []app.Item, columns []listColumn, theme uiTheme, avatars *avatarSet) []int {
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
func capListColumnWidths(columns []listColumn, widths []int) {
	for colIndex, column := range columns {
		switch column {
		case columnAuthor:
			if widths[colIndex] > maxAuthorColumnWidth {
				widths[colIndex] = maxAuthorColumnWidth
			}
		case columnBranch:
			if widths[colIndex] > maxBranchColumnWidth {
				widths[colIndex] = maxBranchColumnWidth
			}
		case columnRkey, columnState, columnTitle, columnAssignees, columnUpdated, columnCreated, columnLabels, columnComments:
		}
	}
}

// balanceTitleAndLabelWidths balances title and labels so titles stay readable and badges stay intact.
func balanceTitleAndLabelWidths(columns []listColumn, widths []int, available int) {
	titleIdx := slices.Index(columns, columnTitle)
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
func trimTitleColumnWidth(columns []listColumn, widths []int, available int) {
	titleIdx := slices.Index(columns, columnTitle)
	excess := sumInts(widths) - available
	if excess <= 0 || titleIdx < 0 {
		return
	}
	if reducible := widths[titleIdx] - minTitleColumnWidth; reducible > 0 {
		widths[titleIdx] -= min(excess, reducible)
	}
}

// shrinkFlexibleListColumns shrinks flexible columns in priority order while protecting rkey and state.
func shrinkFlexibleListColumns(columns []listColumn, widths []int, available int) {
	for _, candidate := range []listColumn{columnLabels, columnAssignees, columnBranch, columnAuthor, columnTitle} {
		excess := sumInts(widths) - available
		if excess <= 0 {
			break
		}
		idx := slices.Index(columns, candidate)
		if idx < 0 {
			continue
		}
		floor := 10
		if candidate == columnTitle {
			floor = 14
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

func naturalCellWidth(item app.Item, column listColumn, theme uiTheme, avatars *avatarSet) int {
	switch column {
	case columnLabels:
		return lipgloss.Width(theme.renderLabelBadges(item.Labels, 0))
	case columnState:
		return lipgloss.Width(stateLabelWithSymbol(sanitizeSingleLine(item.State)))
	case columnAuthor:
		width := lipgloss.Width(column.plainValue(item))
		if avatars.has(item.Author.DID) {
			width += 3
		}
		return width
	case columnRkey, columnTitle, columnAssignees, columnUpdated, columnCreated, columnComments, columnBranch:
		return lipgloss.Width(column.plainValue(item))
	default:
		return lipgloss.Width(column.plainValue(item))
	}
}

func renderListCell(item app.Item, column listColumn, theme uiTheme, avatars *avatarSet, width int) string {
	switch column {
	case columnLabels:
		return theme.renderLabelBadges(item.Labels, width)
	case columnState:
		label := truncateDisplayWidth(stateLabelWithSymbol(item.State), width)
		if !theme.caps.colorEnabled {
			return label
		}
		if style, ok := theme.stateStyle(item.State); ok {
			return style.Render(label)
		}
		return theme.muted.Render(label)
	case columnRkey:
		return theme.identifier.Render(truncateDisplayWidth(column.plainValue(item), width))
	case columnTitle:
		return theme.title.Render(truncateDisplayWidth(column.plainValue(item), width))
	case columnAuthor:
		plain := column.plainValue(item)
		if ph := avatars.placeholder(item.Author.DID); ph != "" && width > 3 {
			return ph + " " + theme.muted.Render(truncateDisplayWidth(plain, width-3))
		}
		return theme.muted.Render(truncateDisplayWidth(plain, width))
	case columnAssignees, columnUpdated, columnCreated, columnComments, columnBranch:
		return theme.muted.Render(truncateDisplayWidth(column.plainValue(item), width))
	default:
		return truncateDisplayWidth(column.plainValue(item), width)
	}
}

func padCellRight(cell string, width int) string {
	cellWidth := lipgloss.Width(cell)
	if cellWidth >= width {
		return cell
	}
	return cell + strings.Repeat(" ", width-cellWidth)
}

func totalColumnsWidth(widths []int) int {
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

func renderListSummaryFooter(writer io.Writer, result *app.ItemListResult, pull bool) {
	if result == nil || (result.Total == nil && result.StateCounts == nil) {
		return
	}
	caps := detectTerminalCaps(writer)
	if !caps.richLayout() {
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
	if len(parts) == 0 {
		return
	}
	theme := newTheme(caps)
	_ = writeStyledWithCaps(writer, caps, "\n"+theme.muted.Render(strings.Join(parts, " · "))+"\n")
}
