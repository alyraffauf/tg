package cli

import (
	"fmt"
	"image/color"
	"io"
	"slices"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/alyraffauf/tg/internal/app"
)

const (
	narrowTreeBreakpoint  = 54
	compactTreeBreakpoint = 74
	wideTreeBreakpoint    = 100
)

type treeColumn string

const (
	treeColName    treeColumn = "NAME"
	treeColSize    treeColumn = "SIZE"
	treeColCommit  treeColumn = "COMMIT"
	treeColMessage treeColumn = "LAST COMMIT"
	treeColUpdated treeColumn = "UPDATED"
)

func renderGitTree(writer io.Writer, tree *app.GitTreeResult) {
	renderGitTreeWithTarget(writer, tree, "")
}

func renderGitTreeWithTarget(writer io.Writer, tree *app.GitTreeResult, displayRepo string) {
	caps := detectTerminalCaps(writer)
	if !caps.richLayout() {
		renderPlainGitTree(writer, tree)
		return
	}

	theme := newTheme(caps)
	var out strings.Builder
	header := formatGitTreeHeader(tree, displayRepo, theme, caps.width)

	if len(tree.Entries) == 0 {
		if header != "" {
			out.WriteString(header)
			out.WriteString("\n\n")
		}
		out.WriteString(theme.muted.Render("Empty directory."))
		out.WriteByte('\n')
		_ = writeStyledWithCaps(writer, caps, out.String())
		return
	}

	sorted := sortGitTreeEntries(tree.Entries)
	if caps.width > 0 && caps.width < narrowTreeBreakpoint {
		if header != "" {
			out.WriteString(header)
			out.WriteString("\n\n")
		}
		out.WriteString(renderNarrowGitTree(sorted, theme, caps.width))
	} else {
		if header != "" {
			out.WriteString(header)
			out.WriteByte('\n')
		}
		out.WriteString(renderInteractiveGitTreeTable(sorted, theme))
	}
	out.WriteString(formatGitTreeFooter(sorted, theme))
	_ = writeStyledWithCaps(writer, caps, out.String())
}

func renderPlainGitTree(writer io.Writer, tree *app.GitTreeResult) {
	if len(tree.Entries) == 0 {
		_, _ = fmt.Fprintln(writer, "Empty tree.")
		return
	}
	rows := make([][]string, 0, len(tree.Entries))
	for _, entry := range tree.Entries {
		sizeStr := strconv.FormatInt(entry.Size, 10)
		if entry.Kind == "directory" {
			sizeStr = "-"
		}
		commitText := ""
		if entry.LastCommit != nil {
			commitText = shortGitOID(entry.LastCommit.OID)
			if entry.LastCommit.Subject != "" {
				commitText += " " + sanitizeTerminalText(entry.LastCommit.Subject)
			}
		}
		rows = append(rows, []string{
			sanitizeTerminalText(entry.Kind),
			sanitizeTerminalText(entry.Name),
			sizeStr,
			commitText,
		})
	}
	renderPlainTable(writer, []string{"KIND", "NAME", "SIZE", "LAST COMMIT"}, rows)
}

func formatGitTreeHeader(tree *app.GitTreeResult, displayRepo string, theme uiTheme, maxWidth int) string {
	return formatGitRepoHeader(displayRepo, tree.Repo, tree.Path, tree.Ref, tree.Source, theme, maxWidth)
}

func sortGitTreeEntries(entries []app.GitTreeEntry) []app.GitTreeEntry {
	sorted := slices.Clone(entries)
	slices.SortStableFunc(sorted, func(a, b app.GitTreeEntry) int {
		if ka, kb := treeKindOrder(a.Kind), treeKindOrder(b.Kind); ka != kb {
			return ka - kb
		}
		la, lb := strings.ToLower(a.Name), strings.ToLower(b.Name)
		if la != lb {
			return strings.Compare(la, lb)
		}
		return strings.Compare(a.Name, b.Name)
	})
	return sorted
}

func treeKindOrder(kind string) int {
	switch kind {
	case "directory":
		return 0
	case "submodule":
		return 1
	default:
		return 2
	}
}

func renderInteractiveGitTreeTable(entries []app.GitTreeEntry, theme uiTheme) string {
	cols := selectGitTreeColumns(entries, theme.caps.width)
	header := make([]string, len(cols))
	rightAlign := make([]bool, len(cols))
	preStyled := make([]bool, len(cols))
	var flexCols []int

	for i, col := range cols {
		header[i] = string(col)
		switch col {
		case treeColName:
			preStyled[i] = true
		case treeColSize:
			rightAlign[i] = true
			preStyled[i] = true
		case treeColCommit:
			preStyled[i] = true
		case treeColMessage:
			flexCols = append(flexCols, i)
		case treeColUpdated:
			rightAlign[i] = true
			preStyled[i] = true
		}
	}
	if nameIdx := slices.Index(cols, treeColName); nameIdx >= 0 {
		flexCols = append(flexCols, nameIdx)
	}

	rows := make([][]string, 0, len(entries))
	for _, entry := range entries {
		row := make([]string, len(cols))
		for i, col := range cols {
			row[i] = formatGitTreeCell(entry, col, theme)
		}
		rows = append(rows, row)
	}

	return formatRuledTable(header, rows, theme, ruledTableOptions{
		rightAlign:  rightAlign,
		flexColumns: flexCols,
		preStyled:   preStyled,
	})
}

func selectGitTreeColumns(entries []app.GitTreeEntry, width int) []treeColumn {
	hasCommits := slices.ContainsFunc(entries, func(e app.GitTreeEntry) bool {
		return e.LastCommit != nil && (e.LastCommit.OID != "" || e.LastCommit.Subject != "")
	})
	if !hasCommits {
		return []treeColumn{treeColName, treeColSize}
	}

	hasDates := slices.ContainsFunc(entries, func(e app.GitTreeEntry) bool {
		return e.LastCommit != nil && strings.TrimSpace(e.LastCommit.Committer.When) != ""
	})

	switch {
	case width > 0 && width < compactTreeBreakpoint:
		return []treeColumn{treeColName, treeColSize, treeColMessage}
	case width > 0 && width < wideTreeBreakpoint:
		return []treeColumn{treeColName, treeColSize, treeColCommit, treeColMessage}
	case hasDates:
		return []treeColumn{treeColName, treeColSize, treeColCommit, treeColMessage, treeColUpdated}
	default:
		return []treeColumn{treeColName, treeColSize, treeColCommit, treeColMessage}
	}
}

func formatGitTreeCell(entry app.GitTreeEntry, col treeColumn, theme uiTheme) string {
	switch col {
	case treeColName:
		return formatGitTreeEntryName(entry, theme)
	case treeColSize:
		if entry.Kind == "directory" || entry.Kind == "submodule" {
			return theme.subtle.Render("—")
		}
		return theme.muted.Render(formatByteSize(entry.Size))
	case treeColCommit:
		if entry.LastCommit == nil || entry.LastCommit.OID == "" {
			return theme.subtle.Render("—")
		}
		return theme.commitHash.Render(shortCommit(sanitizeTerminalText(entry.LastCommit.OID)))
	case treeColMessage:
		if entry.LastCommit == nil || entry.LastCommit.Subject == "" {
			return "—"
		}
		return sanitizeTerminalText(entry.LastCommit.Subject)
	case treeColUpdated:
		if entry.LastCommit == nil {
			return theme.subtle.Render("—")
		}
		age := relativeTime(entry.LastCommit.Committer.When)
		if age == "" {
			return theme.subtle.Render("—")
		}
		return theme.muted.Render(age)
	default:
		return ""
	}
}

func formatGitTreeEntryName(entry app.GitTreeEntry, theme uiTheme) string {
	name := sanitizeTerminalText(entry.Name)
	switch entry.Kind {
	case "directory":
		glyph := "▸"
		if theme.caps.colorEnabled {
			glyph = lipgloss.NewStyle().Foreground(theme.accentColor).Render(glyph)
		}
		return glyph + " " + theme.directory.Render(name) + theme.subtle.Render("/")
	case "submodule":
		glyph := "◆"
		if theme.caps.colorEnabled {
			glyph = theme.submodule.Render(glyph)
		}
		return glyph + " " + theme.submodule.Render(name) + theme.subtle.Render("@")
	case "symlink":
		glyph := "→"
		if theme.caps.colorEnabled {
			glyph = theme.symlink.Render(glyph)
		}
		return glyph + " " + theme.symlink.Render(name)
	default:
		return theme.subtle.Render("·") + " " + theme.title.Render(name)
	}
}

func renderNarrowGitTree(entries []app.GitTreeEntry, theme uiTheme, maxWidth int) string {
	var out strings.Builder
	contentWidth := max(1, maxWidth-2)

	for i, entry := range entries {
		if i > 0 {
			out.WriteByte('\n')
		}
		bar := theme.renderAccentBar(gitTreeEntryAccent(entry.Kind, theme))
		name := formatGitTreeEntryName(entry, theme)
		if entry.Kind != "directory" && entry.Kind != "submodule" {
			sizeText := theme.muted.Render(formatByteSize(entry.Size))
			if lipgloss.Width(name)+2+lipgloss.Width(sizeText) <= contentWidth {
				out.WriteString(bar + " " + name + "  " + sizeText + "\n")
			} else {
				out.WriteString(bar + " " + truncateStyled(name, contentWidth) + "\n")
			}
		} else {
			out.WriteString(bar + " " + truncateStyled(name, contentWidth) + "\n")
		}

		if commitLine := formatNarrowTreeCommitLine(entry.LastCommit, theme, contentWidth); commitLine != "" {
			out.WriteString(bar + " " + commitLine + "\n")
		}
	}
	return out.String()
}

func gitTreeEntryAccent(kind string, theme uiTheme) color.Color {
	switch kind {
	case "directory":
		return theme.accentColor
	case "submodule":
		return theme.draftColor
	case "symlink":
		return theme.mergedColor
	default:
		return theme.subtle.GetForeground()
	}
}

func formatNarrowTreeCommitLine(commit *app.GitCommitSummary, theme uiTheme, budget int) string {
	if commit == nil || budget <= 0 {
		return ""
	}
	var parts []string
	used := 0
	sep := theme.subtle.Render(" · ")
	sepW := lipgloss.Width(sep)

	if oid := shortCommit(sanitizeTerminalText(commit.OID)); oid != "" && lipgloss.Width(oid) <= budget {
		parts = append(parts, theme.commitHash.Render(oid))
		used += lipgloss.Width(oid)
	}
	if age := relativeTime(commit.Committer.When); age != "" && used+sepW+lipgloss.Width(age) <= budget {
		parts = append(parts, theme.muted.Render(age))
		used += sepW + lipgloss.Width(age)
	}
	if subj := sanitizeTerminalText(commit.Subject); subj != "" {
		rem := budget - used
		if len(parts) > 0 {
			rem -= sepW
		}
		if rem >= 6 {
			parts = append(parts, theme.muted.Render(truncateDisplayWidth(subj, rem)))
		}
	}
	return strings.Join(parts, sep)
}

func formatGitTreeFooter(entries []app.GitTreeEntry, theme uiTheme) string {
	var dirs, files, symlinks, submodules int
	var totalBytes int64
	for _, entry := range entries {
		switch entry.Kind {
		case "directory":
			dirs++
		case "submodule":
			submodules++
		case "symlink":
			symlinks++
		default:
			files++
			if entry.Size > 0 {
				totalBytes += entry.Size
			}
		}
	}

	var parts []string
	if dirs > 0 {
		parts = append(parts, pluralCount(dirs, "directory", "directories"))
	}
	if files > 0 {
		parts = append(parts, pluralCount(files, "file", "files"))
	}
	if symlinks > 0 {
		parts = append(parts, pluralCount(symlinks, "symlink", "symlinks"))
	}
	if submodules > 0 {
		parts = append(parts, pluralCount(submodules, "submodule", "submodules"))
	}
	if files > 0 {
		parts = append(parts, formatByteSize(totalBytes))
	}
	return theme.renderSummaryFooter(parts...)
}

func pluralCount(count int, singular, plural string) string {
	if count == 1 {
		return "1 " + singular
	}
	return fmt.Sprintf("%d %s", count, plural)
}

func truncateStyled(cell string, maxWidth int) string {
	if maxWidth <= 0 || lipgloss.Width(cell) <= maxWidth {
		return cell
	}
	return renderRuledTableCell("", cell, maxWidth, uiTheme{}, true)
}
