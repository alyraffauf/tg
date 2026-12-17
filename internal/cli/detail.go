package cli

import (
	"fmt"
	"io"
	"strings"

	"charm.land/glamour/v2"
	"charm.land/lipgloss/v2"

	"github.com/alyraffauf/tg/internal/app"
)

// defaultTerminalWidth is used when the terminal width can't be detected.
const defaultTerminalWidth = 80

type detailField struct {
	label string
	value string
}

type detailDocument struct {
	title       string
	titlePrefix string
	identifier  string
	subtitle    string
	state       string
	meta        []string
	fields      []detailField
	labels      []app.Label
	body        string
	plainFields []detailField
}

// renderDetailDocument writes a structured detail header with a left accent
// bar, status pill, colored label badges, and optional markdown body on
// interactive terminals. Piped output stays plain key/value pairs + raw body.
func renderDetailDocument(writer io.Writer, doc detailDocument) {
	caps := detectTerminalCaps(writer)
	if !caps.richLayout() {
		renderDetail(writer, doc.plainFields, doc.body)
		return
	}

	theme := newTheme(caps)
	width := caps.width
	if width <= 0 {
		width = defaultTerminalWidth
	}
	contentWidth := max(1, width-2)

	var headerLines []string
	if titleLine := formatDetailTitleLine(doc.titlePrefix, doc.title, doc.identifier, theme, contentWidth); titleLine != "" {
		headerLines = append(headerLines, titleLine)
	}
	if doc.subtitle != "" {
		headerLines = append(headerLines, theme.muted.Render(wrapTextHard(doc.subtitle, contentWidth)))
	}
	if summary := formatDetailSummaryLine(doc.state, doc.meta, theme, contentWidth); summary != "" {
		headerLines = append(headerLines, summary)
	}
	headerLines = append(headerLines, renderDetailMetaLines(doc, theme, contentWidth)...)

	blockStyle := detailBlockStyle(caps, theme, doc.state)

	var out strings.Builder
	out.WriteString(blockStyle.Render(strings.Join(headerLines, "\n")))
	out.WriteByte('\n')
	_ = writeStyledWithCaps(writer, caps, out.String())

	if doc.body == "" {
		return
	}

	_ = writeStyledWithCaps(writer, caps, "\n"+theme.renderRule(width)+"\n\n")
	renderMarkdownWithCaps(writer, doc.body, caps)
}

func renderDetailMetaLines(doc detailDocument, theme uiTheme, contentWidth int) []string {
	metaFields := make([]detailField, 0, len(doc.fields)+1)
	metaFields = append(metaFields, doc.fields...)
	if len(doc.labels) > 0 {
		metaFields = append(metaFields, detailField{label: "Labels"})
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

func renderStackedDetailMeta(doc detailDocument, theme uiTheme, contentWidth int) []string {
	lines := make([]string, 0, len(doc.fields)*2+2)
	for _, field := range doc.fields {
		lines = append(lines, theme.muted.Render(wrapTextHard(field.label+":", contentWidth)))
		lines = append(lines, wrapTextHard(field.value, contentWidth))
	}
	if len(doc.labels) > 0 {
		lines = append(lines, theme.muted.Render(wrapTextHard("Labels:", contentWidth)))
		lines = append(lines, theme.renderWrappedLabelBadges(doc.labels, contentWidth, ""))
	}
	return lines
}

func renderAlignedDetailMeta(doc detailDocument, theme uiTheme, contentWidth, keyWidth int) []string {
	valueWidth := contentWidth - keyWidth
	indent := strings.Repeat(" ", keyWidth)
	labelStyle := theme.muted.Width(keyWidth)

	lines := make([]string, 0, len(doc.fields)+1)
	for _, field := range doc.fields {
		wrappedValue := wrapDetailValue(field.value, valueWidth, indent)
		lines = append(lines, labelStyle.Render(field.label+":")+wrappedValue)
	}
	if len(doc.labels) > 0 {
		badges := theme.renderWrappedLabelBadges(doc.labels, valueWidth, indent)
		lines = append(lines, labelStyle.Render("Labels:")+badges)
	}
	return lines
}

func detailBlockStyle(caps terminalCaps, theme uiTheme, state string) lipgloss.Style {
	blockStyle := lipgloss.NewStyle().
		Border(lipgloss.ThickBorder(), false, false, false, true).
		PaddingLeft(1)
	if !caps.colorEnabled {
		return blockStyle
	}
	accent := theme.stateColor(state)
	if accent == nil {
		accent = theme.accentColor
	}
	return blockStyle.BorderForeground(accent)
}

func formatDetailTitleLine(titlePrefix, title, identifier string, theme uiTheme, maxWidth int) string {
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
		return prefix + theme.identifier.Render(wrapTextHard(identifier, max(1, maxWidth-prefixWidth)))
	case identifier == "":
		return prefix + theme.heading.Render(wrapTextHard(title, max(1, maxWidth-prefixWidth)))
	}
	combined := title + "  " + identifier
	if prefixWidth+lipgloss.Width(combined) <= maxWidth {
		return prefix + theme.heading.Render(title) + "  " + theme.identifier.Render(identifier)
	}
	return prefix + theme.heading.Render(wrapTextHard(title, max(1, maxWidth-prefixWidth))) + "\n" + theme.identifier.Render(wrapTextHard(identifier, maxWidth))
}

func formatDetailSummaryLine(state string, meta []string, theme uiTheme, maxWidth int) string {
	styledParts := make([]string, 0, len(meta))
	for _, part := range meta {
		if strings.TrimSpace(part) == "" {
			continue
		}
		if strings.Contains(part, "\x1b[") {
			styledParts = append(styledParts, part)
		} else {
			styledParts = append(styledParts, theme.muted.Render(part))
		}
	}
	sep := theme.subtle.Render(" · ")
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
func renderDetail(writer io.Writer, fields []detailField, body string) {
	caps := detectTerminalCaps(writer)
	theme := newTheme(caps)

	keyWidth := labelColumnWidth(fields)
	labelStyle := lipgloss.NewStyle().Width(keyWidth)
	if caps.colorEnabled {
		labelStyle = theme.muted.Width(keyWidth)
	}

	var out strings.Builder
	for _, field := range fields {
		value := field.value
		if caps.interactive && caps.width > keyWidth+12 {
			value = wrapDetailValue(value, caps.width-keyWidth, strings.Repeat(" ", keyWidth))
		}
		fmt.Fprintf(&out, "%s%s\n", labelStyle.Render(field.label+":"), value)
	}
	if caps.richLayout() {
		_ = writeStyledWithCaps(writer, caps, out.String())
	} else {
		_, _ = fmt.Fprint(writer, out.String())
	}

	if body == "" {
		return
	}

	_, _ = fmt.Fprintln(writer)
	renderMarkdownWithCaps(writer, body, caps)
}

// labelColumnWidth returns the width to pad every label to; the +2 accounts
// for the trailing colon and one separator space.
func labelColumnWidth(fields []detailField) int {
	maxLabelLength := 0
	for _, field := range fields {
		if len(field.label) > maxLabelLength {
			maxLabelLength = len(field.label)
		}
	}
	return maxLabelLength + 2
}

func renderMarkdownWithCaps(writer io.Writer, body string, caps terminalCaps) {
	if !caps.colorEnabled {
		_, _ = fmt.Fprintln(writer, body)
		return
	}

	width := caps.width
	if width == 0 {
		width = defaultTerminalWidth
	}

	style := "dark"
	if !caps.darkBackground {
		style = "light"
	}

	renderer, err := glamour.NewTermRenderer(glamour.WithStandardStyle(style), glamour.WithWordWrap(width))
	if err != nil {
		_, _ = fmt.Fprintln(writer, body)
		return
	}

	rendered, err := renderer.Render(body)
	if err != nil {
		_, _ = fmt.Fprintln(writer, body)
		return
	}

	_ = writeStyledWithCaps(writer, caps, strings.TrimSpace(rendered)+"\n")
}
