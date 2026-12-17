package cli

import (
	"fmt"
	"image/color"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	xterm "github.com/charmbracelet/x/term"
	"github.com/rivo/uniseg"

	"github.com/alyraffauf/tg/internal/app"
)

func unwrapTerminalWriter(w io.Writer) io.Writer {
	for {
		backed, ok := w.(terminalBackedWriter)
		if !ok {
			return w
		}
		w = backed.terminalTarget()
	}
}

// asFile returns w as an *os.File, or nil when w is not backed by a file.
func asFile(w io.Writer) *os.File {
	f, ok := unwrapTerminalWriter(w).(*os.File)
	if !ok {
		return nil
	}
	return f
}

// isTerminal reports whether w is an interactive terminal.
var isTerminal = func(w io.Writer) bool {
	f := asFile(w)
	return f != nil && xterm.IsTerminal(f.Fd())
}

func isTerminalWriter(w io.Writer) bool {
	return isTerminal(unwrapTerminalWriter(w))
}

// terminalWidth returns the column width of w's terminal, or 0 when w is
// not a terminal or the width can't be determined.
var terminalWidth = func(w io.Writer) int {
	f := asFile(w)
	if f == nil {
		return 0
	}
	if width, _, err := xterm.GetSize(f.Fd()); err == nil {
		return width
	}
	return 0
}

func terminalWidthFor(w io.Writer) int {
	return terminalWidth(unwrapTerminalWriter(w))
}

// terminalHeight returns the row count of w's terminal, or 0 when w is not a
// terminal or the height can't be determined.
var terminalHeight = func(w io.Writer) int {
	f := asFile(w)
	if f == nil {
		return 0
	}
	if _, height, err := xterm.GetSize(f.Fd()); err == nil {
		return height
	}
	return 0
}

// hasDarkBackground reports whether the terminal uses a dark background.
var hasDarkBackground = func(in, out *os.File) bool {
	return lipgloss.HasDarkBackground(in, out)
}

// lookupEnv reads environment variables for color policy checks.
var lookupEnv = os.LookupEnv

// nowFunc returns the current time for relative timestamps and is swappable in tests.
var nowFunc = time.Now

// detectColorProfile determines the color profile for a file-backed terminal.
var detectColorProfile = func(file *os.File) colorprofile.Profile {
	return colorprofile.Detect(file, os.Environ())
}

var (
	terminalCacheMu     sync.Mutex
	darkBackgroundCache = map[uintptr]bool{}
	colorProfileCache   = map[uintptr]colorprofile.Profile{}
)

type terminalCaps struct {
	interactive       bool
	colorEnabled      bool
	hyperlinksEnabled bool
	graphicsEnabled   bool
	darkBackground    bool
	width             int
	profile           colorprofile.Profile
	hasProfile        bool
}

// richLayout reports whether human renderers should use styled terminal layout
// (either on an interactive TTY or when colors are forced via ui.color=always).
func (caps terminalCaps) richLayout() bool {
	return caps.interactive || caps.colorEnabled
}

func detectTerminalCaps(writer io.Writer) terminalCaps {
	return detectTerminalCapsWithProbe(writer, true)
}

// detectJSONTerminalCaps resolves terminal color capabilities for JSON output
// without ever writing OSC background queries to stdout.
func detectJSONTerminalCaps(writer io.Writer) terminalCaps {
	return detectTerminalCapsWithProbe(writer, false)
}

func detectTerminalCapsWithProbe(writer io.Writer, allowBackgroundProbe bool) terminalCaps {
	cfg := getTerminalConfig()
	interactive := isTerminalWriter(writer)
	file := asFile(unwrapTerminalWriter(writer))

	caps := terminalCaps{
		interactive:    interactive,
		darkBackground: true,
	}
	if interactive {
		caps.width = terminalWidthFor(writer)
	}

	resolveCapsColor(&caps, cfg.Color, file)
	caps.hyperlinksEnabled = resolveCapsHyperlinks(cfg.Hyperlinks, interactive)
	if _, paged := writer.(terminalBackedWriter); !paged {
		caps.graphicsEnabled = resolveCapsGraphics(cfg.Graphics, caps)
	}

	if caps.colorEnabled {
		if dark, ok := darkBackgroundFromEnv(); ok {
			caps.darkBackground = dark
		} else if allowBackgroundProbe && interactive && file != nil && isTerminalWriter(os.Stdin) {
			caps.darkBackground = cachedDarkBackground(file)
		}
	}
	return caps
}

func resolveCapsColor(caps *terminalCaps, mode colorMode, file *os.File) {
	switch mode {
	case colorNever:
		caps.colorEnabled = false
		if file != nil {
			caps.profile = colorprofile.NoTTY
			caps.hasProfile = true
		}
	case colorAlways:
		caps.colorEnabled = true
		if file != nil {
			profile := cachedColorProfile(file)
			if profile <= colorprofile.Ascii {
				profile = colorprofile.TrueColor
			}
			caps.profile = profile
			caps.hasProfile = true
		}
	case colorAuto, "":
		if !caps.interactive || !allowsColor() {
			return
		}
		caps.colorEnabled = true
		if file != nil {
			profile := cachedColorProfile(file)
			caps.profile = profile
			caps.hasProfile = true
			if profile <= colorprofile.Ascii {
				caps.colorEnabled = false
			}
		}
	}
}

func resolveCapsHyperlinks(mode hyperlinksMode, interactive bool) bool {
	switch mode {
	case hyperlinksAlways:
		return true
	case hyperlinksNever:
		return false
	case hyperlinksAuto, "":
		return interactive && allowsColor()
	default:
		return false
	}
}

func resolveCapsGraphics(mode graphicsMode, caps terminalCaps) bool {
	capable := caps.interactive && caps.colorEnabled && (!caps.hasProfile || caps.profile == colorprofile.TrueColor)
	switch mode {
	case graphicsNone:
		return false
	case graphicsKitty:
		return capable
	case graphicsAuto, "":
		return capable && supportsKittyGraphics()
	default:
		return false
	}
}

func cachedColorProfile(file *os.File) colorprofile.Profile {
	fd := file.Fd()
	terminalCacheMu.Lock()
	if profile, ok := colorProfileCache[fd]; ok {
		terminalCacheMu.Unlock()
		return profile
	}
	terminalCacheMu.Unlock()

	profile := detectColorProfile(file)

	terminalCacheMu.Lock()
	colorProfileCache[fd] = profile
	terminalCacheMu.Unlock()
	return profile
}

func cachedDarkBackground(file *os.File) bool {
	fd := file.Fd()
	terminalCacheMu.Lock()
	if dark, ok := darkBackgroundCache[fd]; ok {
		terminalCacheMu.Unlock()
		return dark
	}
	terminalCacheMu.Unlock()

	dark := hasDarkBackground(os.Stdin, file)

	terminalCacheMu.Lock()
	darkBackgroundCache[fd] = dark
	terminalCacheMu.Unlock()
	return dark
}

// darkBackgroundFromEnv parses COLORFGBG ("fg;bg" or "fg;extra;bg") when set
// so dark/light selection avoids an OSC 11 terminal round-trip.
func darkBackgroundFromEnv() (bool, bool) {
	raw, ok := lookupEnv("COLORFGBG")
	if !ok || strings.TrimSpace(raw) == "" {
		return false, false
	}
	parts := strings.Split(strings.TrimSpace(raw), ";")
	bg, err := strconv.Atoi(strings.TrimSpace(parts[len(parts)-1]))
	if err != nil {
		return false, false
	}
	// Standard ANSI 0-6 and 8 are dark backgrounds; 7 and 9-15 are light.
	return bg < 7 || bg == 8, true
}

func allowsColor() bool {
	if value, ok := lookupEnv("NO_COLOR"); ok && value != "" {
		return false
	}
	if termName, ok := lookupEnv("TERM"); ok && strings.EqualFold(strings.TrimSpace(termName), "dumb") {
		return false
	}
	return true
}

func writeStyledErr(writer io.Writer, text string) error {
	if file := asFile(writer); file != nil {
		profileWriter := colorprofile.Writer{
			Forward: writer,
			Profile: cachedColorProfile(file),
		}
		_, err := fmt.Fprint(&profileWriter, text)
		return err
	}
	_, err := fmt.Fprint(writer, text)
	return err
}

func writeStyledWithCaps(writer io.Writer, caps terminalCaps, text string) error {
	if !caps.colorEnabled {
		_, err := fmt.Fprint(writer, text)
		return err
	}
	if file := asFile(writer); file != nil && caps.hasProfile {
		profileWriter := colorprofile.Writer{
			Forward: writer,
			Profile: caps.profile,
		}
		_, err := fmt.Fprint(&profileWriter, text)
		return err
	}
	return writeStyledErr(writer, text)
}

// linkableURL reports whether rawURL is safe to wrap in an OSC 8 hyperlink.
func linkableURL(rawURL string) bool {
	if !strings.HasPrefix(rawURL, "https://") && !strings.HasPrefix(rawURL, "http://") {
		return false
	}
	for _, r := range rawURL {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// renderHyperlink renders url as an OSC 8 hyperlink when hyperlinks are enabled.
func renderHyperlink(theme uiTheme, url string) string {
	return renderHyperlinkText(theme, url, url)
}

// renderHyperlinkText renders label linked to url when hyperlinks are enabled.
func renderHyperlinkText(theme uiTheme, url, label string) string {
	if !theme.caps.hyperlinksEnabled || !linkableURL(url) {
		if theme.caps.colorEnabled {
			return theme.link.Render(label)
		}
		return label
	}
	if theme.caps.colorEnabled {
		return theme.link.Hyperlink(url).Render(label)
	}
	return lipgloss.NewStyle().Hyperlink(url).Render(label)
}

type uiTheme struct {
	caps terminalCaps

	heading    lipgloss.Style
	title      lipgloss.Style
	bold       lipgloss.Style
	identifier lipgloss.Style
	muted      lipgloss.Style
	subtle     lipgloss.Style
	rule       lipgloss.Style
	active     lipgloss.Style
	warning    lipgloss.Style
	error      lipgloss.Style
	link       lipgloss.Style
	directory  lipgloss.Style
	commitHash lipgloss.Style
	symlink    lipgloss.Style
	submodule  lipgloss.Style

	jsonKey    lipgloss.Style
	jsonString lipgloss.Style
	jsonNumber lipgloss.Style
	jsonBool   lipgloss.Style
	jsonNull   lipgloss.Style
	jsonPunct  lipgloss.Style

	diffHeader  lipgloss.Style
	diffHunk    lipgloss.Style
	diffAdded   lipgloss.Style
	diffRemoved lipgloss.Style

	stateStyles  map[string]lipgloss.Style
	statusStyles map[string]lipgloss.Style

	openColor      color.Color
	closedColor    color.Color
	mergedColor    color.Color
	draftColor     color.Color
	runningColor   color.Color
	accentColor    color.Color
	badgeFallback  color.Color
	badgeDarkText  color.Color
	badgeLightText color.Color
}

func themeFor(writer io.Writer) uiTheme {
	return newTheme(detectTerminalCaps(writer))
}

func newTheme(caps terminalCaps) uiTheme {
	theme := uiTheme{caps: caps}
	if !caps.colorEnabled {
		return theme
	}

	pick := lipgloss.LightDark(caps.darkBackground)

	theme.heading = lipgloss.NewStyle().Bold(true).Foreground(pick(lipgloss.Color("#111827"), lipgloss.Color("#F0F6FC")))
	theme.title = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#1F2937"), lipgloss.Color("#E6EDF3")))
	theme.bold = lipgloss.NewStyle().Bold(true)
	theme.accentColor = pick(lipgloss.Color("#2563EB"), lipgloss.Color("#7AA2F7"))
	theme.identifier = lipgloss.NewStyle().Foreground(theme.accentColor)
	theme.muted = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#6B7280"), lipgloss.Color("#8B949E")))
	theme.subtle = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#9CA3AF"), lipgloss.Color("#565F89")))
	theme.rule = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#D1D5DB"), lipgloss.Color("#30363D")))

	theme.openColor = pick(lipgloss.Color("#1A7F37"), lipgloss.Color("#3FB950"))
	theme.closedColor = pick(lipgloss.Color("#CF222E"), lipgloss.Color("#F85149"))
	theme.mergedColor = pick(lipgloss.Color("#8250DF"), lipgloss.Color("#A371F7"))
	theme.draftColor = pick(lipgloss.Color("#9A6700"), lipgloss.Color("#D29922"))
	theme.runningColor = pick(lipgloss.Color("#0969DA"), lipgloss.Color("#58A6FF"))

	theme.active = lipgloss.NewStyle().Bold(true).Foreground(theme.openColor)
	theme.warning = lipgloss.NewStyle().Bold(true).Foreground(theme.draftColor)
	theme.error = lipgloss.NewStyle().Bold(true).Foreground(theme.closedColor)
	theme.link = theme.identifier
	theme.directory = lipgloss.NewStyle().Bold(true).Foreground(theme.accentColor)
	theme.commitHash = lipgloss.NewStyle().Foreground(theme.draftColor)
	theme.symlink = lipgloss.NewStyle().Foreground(theme.mergedColor)
	theme.submodule = lipgloss.NewStyle().Foreground(theme.draftColor)

	theme.jsonKey = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#0550AE"), lipgloss.Color("#7AA2F7")))
	theme.jsonString = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#116329"), lipgloss.Color("#9ECE6A")))
	theme.jsonNumber = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#953800"), lipgloss.Color("#FF9E64")))
	theme.jsonBool = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#8250DF"), lipgloss.Color("#BB9AF7")))
	theme.jsonNull = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#CF222E"), lipgloss.Color("#F7768E")))
	theme.jsonPunct = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#6B7280"), lipgloss.Color("#6E7681")))

	theme.diffHeader = lipgloss.NewStyle().Bold(true).TabWidth(lipgloss.NoTabConversion)
	theme.diffHunk = lipgloss.NewStyle().Foreground(theme.runningColor).TabWidth(lipgloss.NoTabConversion)
	theme.diffAdded = lipgloss.NewStyle().Foreground(theme.openColor).TabWidth(lipgloss.NoTabConversion)
	theme.diffRemoved = lipgloss.NewStyle().Foreground(theme.closedColor).TabWidth(lipgloss.NoTabConversion)

	theme.badgeFallback = pick(lipgloss.Color("#E5E7EB"), lipgloss.Color("#30363D"))
	theme.badgeDarkText = lipgloss.Color("#0D1117")
	theme.badgeLightText = lipgloss.Color("#FFFFFF")

	applyColorOverrides(&theme, getTerminalConfig().Colors)
	return theme
}

func applyColorOverrides(theme *uiTheme, overrides map[string]styleSpec) {
	if len(overrides) == 0 {
		return
	}
	applyAlias := func(dst *lipgloss.Style, keys ...string) {
		for _, k := range keys {
			if spec, ok := overrides[k]; ok {
				*dst = spec.apply(*dst)
			}
		}
	}

	applyAlias(&theme.heading, "heading")
	applyAlias(&theme.title, "title")
	applyAlias(&theme.bold, "bold")
	applyAlias(&theme.identifier, "id", "identifier")
	theme.link = theme.identifier
	applyAlias(&theme.link, "hyperlink", "link")
	applyAlias(&theme.muted, "punct", "muted")
	applyAlias(&theme.subtle, "rest", "subtle")
	applyAlias(&theme.rule, "rule")
	applyAlias(&theme.active, "active")
	applyAlias(&theme.warning, "warning heading", "warning")
	applyAlias(&theme.error, "error heading", "error")
	applyAlias(&theme.directory, "directory")
	applyAlias(&theme.commitHash, "commit-hash", "commit")
	applyAlias(&theme.symlink, "symlink")
	applyAlias(&theme.submodule, "submodule")
	applyAlias(&theme.jsonKey, "json key")
	applyAlias(&theme.jsonString, "json string")
	applyAlias(&theme.jsonNumber, "json number")
	applyAlias(&theme.jsonBool, "json bool")
	applyAlias(&theme.jsonNull, "json null")
	applyAlias(&theme.jsonPunct, "json punct")
	applyAlias(&theme.diffHeader, "diff header")
	applyAlias(&theme.diffHunk, "diff hunk")
	applyAlias(&theme.diffAdded, "diff added")
	applyAlias(&theme.diffRemoved, "diff removed")

	for _, k := range []string{"prefix", "accent"} {
		if spec, ok := overrides[k]; ok && spec.fg.set && !spec.fg.isDefault {
			theme.accentColor = spec.fg.color
		}
	}

	applyStateColorOverrides(theme, overrides)
	applyStatusColorOverrides(theme, overrides)
}

func applyStateColorOverrides(theme *uiTheme, overrides map[string]styleSpec) {
	stateKeys := []struct {
		key   string
		name  string
		color *color.Color
	}{
		{"state open", "open", &theme.openColor},
		{"state closed", "closed", &theme.closedColor},
		{"state merged", "merged", &theme.mergedColor},
		{"state draft", "draft", &theme.draftColor},
	}
	for _, entry := range stateKeys {
		spec, ok := overrides[entry.key]
		if !ok {
			continue
		}
		if spec.fg.set && !spec.fg.isDefault {
			*entry.color = spec.fg.color
		}
		if theme.stateStyles == nil {
			theme.stateStyles = make(map[string]lipgloss.Style)
		}
		theme.stateStyles[entry.name] = spec.apply(lipgloss.NewStyle().Foreground(*entry.color))
	}
}

func applyStatusColorOverrides(theme *uiTheme, overrides map[string]styleSpec) {
	statusKeys := []struct {
		key  string
		name string
		base lipgloss.Style
	}{
		{"status success", "success", lipgloss.NewStyle().Foreground(theme.openColor)},
		{"status failed", "failed", lipgloss.NewStyle().Foreground(theme.closedColor)},
		{"status timeout", "timeout", lipgloss.NewStyle().Foreground(theme.closedColor)},
		{"status running", "running", lipgloss.NewStyle().Foreground(theme.runningColor)},
		{"status pending", "pending", lipgloss.NewStyle().Foreground(theme.draftColor)},
		{"status blocked", "blocked", lipgloss.NewStyle().Foreground(theme.draftColor)},
		{"status cancelled", "cancelled", theme.muted},
	}
	for _, entry := range statusKeys {
		spec, ok := overrides[entry.key]
		if !ok {
			continue
		}
		if entry.name == "running" && spec.fg.set && !spec.fg.isDefault {
			theme.runningColor = spec.fg.color
		}
		if theme.statusStyles == nil {
			theme.statusStyles = make(map[string]lipgloss.Style)
		}
		theme.statusStyles[entry.name] = spec.apply(entry.base)
	}
}

func (theme uiTheme) stateColor(state string) color.Color {
	if !theme.caps.colorEnabled {
		return nil
	}
	switch strings.ToLower(state) {
	case "open", "healthy", "owner", "attested", "active", "create":
		return theme.openColor
	case "closed", "unhealthy", "delete":
		return theme.closedColor
	case "merged", "completed", "knot", "spindle", "organization", "reader", "identity":
		return theme.mergedColor
	case "draft", "unattested", "private", "account":
		return theme.draftColor
	case "collaborator", "repo", "update":
		return theme.runningColor
	default:
		return nil
	}
}

func (theme uiTheme) stateStyle(state string) (lipgloss.Style, bool) {
	if !theme.caps.colorEnabled {
		return lipgloss.Style{}, false
	}
	lower := strings.ToLower(state)
	switch lower {
	case "open", "healthy", "owner", "attested", "active", "create":
		if style, ok := theme.stateStyles["open"]; ok {
			return style, true
		}
		return lipgloss.NewStyle().Foreground(theme.openColor), true
	case "closed", "unhealthy", "delete":
		if style, ok := theme.stateStyles["closed"]; ok {
			return style, true
		}
		return lipgloss.NewStyle().Foreground(theme.closedColor), true
	case "merged", "completed", "knot", "spindle", "organization", "reader", "identity":
		if style, ok := theme.stateStyles["merged"]; ok {
			return style, true
		}
		return lipgloss.NewStyle().Foreground(theme.mergedColor), true
	case "draft", "unattested", "private", "account":
		if style, ok := theme.stateStyles["draft"]; ok {
			return style, true
		}
		return lipgloss.NewStyle().Foreground(theme.draftColor), true
	case "collaborator", "repo", "update":
		return lipgloss.NewStyle().Foreground(theme.runningColor), true
	default:
		return lipgloss.Style{}, false
	}
}

var workflowStatusAliases = map[string]string{
	"success":           "success",
	"passed":            "success",
	"failed":            "failed",
	"timeout":           "timeout",
	"timed out":         "timeout",
	"running":           "running",
	"pending":           "pending",
	"blocked":           "blocked",
	"awaiting approval": "blocked",
	"cancelled":         "cancelled",
}

func (theme uiTheme) workflowStatusStyle(status string) (lipgloss.Style, bool) {
	if !theme.caps.colorEnabled {
		return lipgloss.Style{}, false
	}
	canonical, ok := workflowStatusAliases[strings.TrimLeft(strings.ToLower(status), "✓✗●○⊘ ")]
	if !ok {
		return lipgloss.Style{}, false
	}
	if style, overridden := theme.statusStyles[canonical]; overridden {
		return style, true
	}
	if canonical == "timeout" {
		if style, overridden := theme.statusStyles["failed"]; overridden {
			return style, true
		}
	}
	switch canonical {
	case "success":
		return lipgloss.NewStyle().Foreground(theme.openColor), true
	case "failed", "timeout":
		return lipgloss.NewStyle().Foreground(theme.closedColor), true
	case "running":
		return lipgloss.NewStyle().Foreground(theme.runningColor), true
	case "pending", "blocked":
		return lipgloss.NewStyle().Foreground(theme.draftColor), true
	default:
		return lipgloss.Style{}, false
	}
}

func (theme uiTheme) renderStateIndicator(state string) string {
	text := stateLabelWithSymbol(state)
	if !theme.caps.colorEnabled {
		return text
	}
	if style, ok := theme.stateStyle(state); ok {
		return style.Render(text)
	}
	return theme.muted.Render(text)
}

func stateLabelWithSymbol(state string) string {
	symbol := stateSymbol(state)
	if symbol == "" {
		return state
	}
	return symbol + " " + state
}

func (theme uiTheme) renderStatePill(state string) string {
	return theme.renderPill(stateLabelWithSymbol(state), theme.stateColor(state))
}

func (theme uiTheme) renderPill(text string, bg color.Color) string {
	if text == "" {
		return ""
	}
	if !theme.caps.colorEnabled {
		return text
	}
	if bg == nil {
		bg = theme.badgeFallback
	}
	fg := theme.contrastForeground(bg)
	return lipgloss.NewStyle().Background(bg).Foreground(fg).Bold(true).Padding(0, 1).Render(text)
}

func (theme uiTheme) renderRefPill(ref string) string {
	if ref == "" {
		return ""
	}
	return theme.renderPill(ref, theme.accentColor)
}

func (theme uiTheme) renderAccentBar(accent color.Color) string {
	if !theme.caps.colorEnabled {
		return "┃"
	}
	if accent == nil {
		accent = theme.accentColor
	}
	return lipgloss.NewStyle().Foreground(accent).Render("┃")
}

// renderHeaderBar renders a compact left-accent-bar context header for list and
// browse views, matching detailDocument's thick left border aesthetic.
func (theme uiTheme) renderHeaderBar(title, badge string, meta []string, maxWidth int) string {
	contentWidth := 0
	if maxWidth > 0 {
		contentWidth = max(1, maxWidth-2)
	}

	primary := formatHeaderBarPrimary(title, badge, contentWidth)
	metaLine := theme.formatHeaderBarMeta(meta)
	body := joinHeaderBarSections(primary, metaLine, theme.subtle.Render(" · "), contentWidth)
	if body == "" {
		return ""
	}
	if contentWidth > 0 {
		body = wrapTextHard(body, contentWidth)
	}

	blockStyle := lipgloss.NewStyle().
		Border(lipgloss.ThickBorder(), false, false, false, true).
		PaddingLeft(1)
	if theme.caps.colorEnabled {
		blockStyle = blockStyle.BorderForeground(theme.accentColor)
	}
	return blockStyle.Render(body)
}

func formatHeaderBarPrimary(title, badge string, contentWidth int) string {
	if title == "" {
		return badge
	}
	if badge == "" {
		return title
	}
	combined := title + "  " + badge
	if contentWidth == 0 || lipgloss.Width(combined) <= contentWidth {
		return combined
	}
	return title + "\n" + badge
}

func (theme uiTheme) formatHeaderBarMeta(meta []string) string {
	var metaStyled []string
	for _, part := range meta {
		if strings.TrimSpace(part) == "" {
			continue
		}
		if strings.Contains(part, "\x1b[") {
			metaStyled = append(metaStyled, part)
		} else {
			metaStyled = append(metaStyled, theme.muted.Render(part))
		}
	}
	return strings.Join(metaStyled, theme.subtle.Render(" · "))
}

func joinHeaderBarSections(primary, metaLine, sep string, contentWidth int) string {
	if primary == "" {
		return metaLine
	}
	if metaLine == "" {
		return primary
	}
	combined := primary + "  " + sep + metaLine
	if !strings.Contains(primary, "\n") && (contentWidth == 0 || lipgloss.Width(combined) <= contentWidth) {
		return combined
	}
	return primary + "\n" + metaLine
}

func (theme uiTheme) renderSummaryFooter(parts ...string) string {
	var clean []string
	for _, part := range parts {
		if strings.TrimSpace(part) == "" {
			continue
		}
		if strings.Contains(part, "\x1b[") {
			clean = append(clean, part)
		} else {
			clean = append(clean, theme.muted.Render(part))
		}
	}
	if len(clean) == 0 {
		return ""
	}
	sep := " · "
	if theme.caps.colorEnabled {
		sep = theme.subtle.Render(sep)
	}
	if theme.caps.width <= 0 {
		return "\n" + strings.Join(clean, sep) + "\n"
	}
	return "\n" + strings.Join(wrapFooterParts(clean, sep, theme.caps.width), "\n") + "\n"
}

func wrapFooterParts(parts []string, sep string, maxWidth int) []string {
	sepWidth := lipgloss.Width(sep)
	var lines []string
	var current []string
	lineWidth := 0
	flush := func() {
		if len(current) > 0 {
			lines = append(lines, strings.Join(current, sep))
			current = nil
			lineWidth = 0
		}
	}
	for _, part := range parts {
		partWidth := lipgloss.Width(part)
		if partWidth > maxWidth {
			flush()
			lines = append(lines, wrapTextHard(part, maxWidth))
			continue
		}
		if len(current) > 0 && lineWidth+sepWidth+partWidth > maxWidth {
			flush()
		}
		if len(current) > 0 {
			lineWidth += sepWidth
		}
		current = append(current, part)
		lineWidth += partWidth
	}
	flush()
	return lines
}

func stateSymbol(state string) string {
	switch strings.ToLower(state) {
	case "open", "healthy":
		return "●"
	case "closed", "unhealthy":
		return "⊘"
	case "merged", "completed", "attested":
		return "✓"
	case "draft", "unattested":
		return "○"
	default:
		return ""
	}
}

func labelDisplayName(label app.Label) string {
	if label.Name != "" {
		return sanitizeTerminalText(label.Name)
	}
	return sanitizeTerminalText(label.URI)
}

// sanitizeSingleLine replaces control whitespace such as tabs and newlines
// with single spaces so terminal width measurements match rendered cells.
func sanitizeSingleLine(text string) string {
	if !strings.ContainsAny(text, "\t\r\n") {
		return text
	}
	replacer := strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ", "\t", " ")
	return replacer.Replace(text)
}

// sanitizeTerminalText strips ANSI escapes and control runes and collapses
// newlines/tabs to spaces so untrusted remote strings render safely on one line.
func sanitizeTerminalText(text string) string {
	return sanitizeSingleLine(terminalCommentText(ansi.Strip(text)))
}

// padCellLeft pads cell on the left with spaces to reach width display cells.
func padCellLeft(cell string, width int) string {
	cellWidth := lipgloss.Width(cell)
	if cellWidth >= width {
		return cell
	}
	return strings.Repeat(" ", width-cellWidth) + cell
}

// formatByteSize formats a byte count as a compact human-readable string.
func formatByteSize(size int64) string {
	if size < 0 {
		return "0 B"
	}
	const unit = 1024
	if size < unit {
		return strconv.FormatInt(size, 10) + " B"
	}
	units := []string{"KB", "MB", "GB", "TB"}
	value := float64(size)
	for _, u := range units {
		value /= unit
		if value < unit || u == units[len(units)-1] {
			if value >= 100 {
				return fmt.Sprintf("%.0f %s", value, u)
			}
			return fmt.Sprintf("%.1f %s", value, u)
		}
	}
	return strconv.FormatInt(size, 10) + " B"
}

// relativeTime formats an RFC3339 timestamp as a compact relative age
// (e.g. "2d ago", "5mo ago"), falling back to a sanitized string when unparseable.
func relativeTime(timestamp string) string {
	if strings.TrimSpace(timestamp) == "" {
		return ""
	}
	parsed, err := time.Parse(time.RFC3339Nano, timestamp)
	if err != nil {
		parsed, err = time.Parse(time.RFC3339, timestamp)
		if err != nil {
			return sanitizeTerminalText(timestamp)
		}
	}
	diff := nowFunc().Sub(parsed)
	if diff < -time.Minute {
		return sanitizeTerminalText(shortDate(timestamp))
	}
	switch {
	case diff < time.Minute:
		return "just now"
	case diff < time.Hour:
		return fmt.Sprintf("%dm ago", int(diff.Minutes()))
	case diff < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(diff.Hours()))
	case diff < 14*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(diff.Hours()/24))
	case diff < 60*24*time.Hour:
		return fmt.Sprintf("%dw ago", int(diff.Hours()/(24*7)))
	case diff < 365*24*time.Hour:
		return fmt.Sprintf("%dmo ago", int(diff.Hours()/(24*30)))
	default:
		return fmt.Sprintf("%dy ago", int(diff.Hours()/(24*365)))
	}
}

// truncateDisplayWidth truncates plain text on grapheme cluster boundaries
// using lipgloss.Width so the returned string never exceeds maxWidth cells.
func truncateDisplayWidth(text string, maxWidth int) string {
	text = sanitizeSingleLine(text)
	if maxWidth <= 0 {
		return ""
	}
	if lipgloss.Width(text) <= maxWidth {
		return text
	}
	const ellipsis = "…"
	ellipsisWidth := lipgloss.Width(ellipsis)
	if maxWidth <= ellipsisWidth {
		return ellipsis[:0] + strings.Repeat("…", maxWidth)
	}

	var out strings.Builder
	used := 0
	graphemes := uniseg.NewGraphemes(text)
	for graphemes.Next() {
		cluster := graphemes.Str()
		clusterWidth := lipgloss.Width(cluster)
		if used+clusterWidth+ellipsisWidth > maxWidth {
			break
		}
		out.WriteString(cluster)
		used += clusterWidth
	}
	out.WriteString(ellipsis)
	return out.String()
}

// wrapTextHard wraps text to maxWidth cells, breaking long unbroken tokens
// (such as URIs or long titles) so no output line exceeds maxWidth.
func wrapTextHard(text string, maxWidth int) string {
	if maxWidth <= 0 || lipgloss.Width(text) <= maxWidth {
		return text
	}
	wrapped := ansi.Wordwrap(text, maxWidth, "")
	lines := strings.Split(wrapped, "\n")
	var fitted []string
	for _, line := range lines {
		if lipgloss.Width(line) <= maxWidth {
			fitted = append(fitted, line)
			continue
		}
		hardWrapped := ansi.Hardwrap(line, maxWidth, false)
		fitted = append(fitted, strings.Split(hardWrapped, "\n")...)
	}
	return strings.Join(fitted, "\n")
}

func (theme uiTheme) renderLabelBadge(label app.Label, maxWidth int) string {
	name := labelDisplayName(label)
	if !theme.caps.colorEnabled {
		if maxWidth > 0 {
			return truncateDisplayWidth(name, maxWidth)
		}
		return name
	}

	bg := theme.badgeFallback
	if parsed, ok := parseHexColor(label.Color); ok {
		bg = parsed
	}
	fg := theme.contrastForeground(bg)

	if maxWidth > 0 {
		if maxWidth <= 2 {
			text := truncateDisplayWidth(name, maxWidth)
			return lipgloss.NewStyle().Background(bg).Foreground(fg).Render(text)
		}
		name = truncateDisplayWidth(name, maxWidth-2)
	}
	return lipgloss.NewStyle().Background(bg).Foreground(fg).Padding(0, 1).Render(name)
}

func (theme uiTheme) renderLabelBadges(labels []app.Label, maxWidth int) string {
	if len(labels) == 0 {
		return ""
	}
	if !theme.caps.colorEnabled {
		return renderPlainLabelNames(labels, maxWidth)
	}
	if maxWidth <= 0 {
		return theme.renderAllLabelBadges(labels)
	}

	var parts []string
	used := 0
	for i, label := range labels {
		remainingCount := len(labels) - i - 1
		badge := theme.renderLabelBadge(label, 0)
		badgeWidth := lipgloss.Width(badge)
		sepWidth := 0
		if len(parts) > 0 {
			sepWidth = 1
		}
		overflowReserve := theme.overflowReserveWidth(remainingCount)

		if theme.badgeFitsInBudget(labels[i:], used, sepWidth, badgeWidth, remainingCount, overflowReserve, maxWidth) {
			parts = append(parts, badge)
			used += sepWidth + badgeWidth
			continue
		}
		if len(parts) == 0 {
			parts = theme.renderFirstTruncatedBadge(label, remainingCount, maxWidth, overflowReserve)
			break
		}
		parts = theme.appendOverflowBadge(parts, used, len(labels)-i, maxWidth)
		break
	}
	return strings.Join(parts, " ")
}

func renderPlainLabelNames(labels []app.Label, maxWidth int) string {
	joined := labelNames(labels)
	if maxWidth > 0 {
		return truncateDisplayWidth(joined, maxWidth)
	}
	return joined
}

func (theme uiTheme) renderAllLabelBadges(labels []app.Label) string {
	rendered := make([]string, 0, len(labels))
	for _, label := range labels {
		rendered = append(rendered, theme.renderLabelBadge(label, 0))
	}
	return strings.Join(rendered, " ")
}

func (theme uiTheme) overflowReserveWidth(remainingCount int) int {
	if remainingCount <= 0 {
		return 0
	}
	return 1 + lipgloss.Width(theme.renderOverflowBadge(remainingCount))
}

func (theme uiTheme) badgeFitsInBudget(rest []app.Label, used, sepWidth, badgeWidth, remainingCount, overflowReserve, maxWidth int) bool {
	if used+sepWidth+badgeWidth > maxWidth {
		return false
	}
	return remainingCount == 0 ||
		used+sepWidth+badgeWidth+overflowReserve <= maxWidth ||
		theme.badgesFit(rest, maxWidth-used-sepWidth)
}

func (theme uiTheme) renderFirstTruncatedBadge(label app.Label, remainingCount, maxWidth, overflowReserve int) []string {
	budget := maxWidth
	if remainingCount > 0 && maxWidth >= overflowReserve+1 {
		budget = maxWidth - overflowReserve
	}
	first := theme.renderLabelBadge(label, budget)
	parts := []string{first}
	if remainingCount > 0 {
		parts = theme.appendOverflowBadge(parts, lipgloss.Width(first), remainingCount, maxWidth)
	}
	return parts
}

func (theme uiTheme) appendOverflowBadge(parts []string, used, count, maxWidth int) []string {
	overflow := theme.renderOverflowBadge(count)
	if used+1+lipgloss.Width(overflow) <= maxWidth {
		return append(parts, overflow)
	}
	return parts
}

func (theme uiTheme) badgesFit(labels []app.Label, budget int) bool {
	total := 0
	for i, label := range labels {
		if i > 0 {
			total++
		}
		total += lipgloss.Width(theme.renderLabelBadge(label, 0))
		if total > budget {
			return false
		}
	}
	return true
}

func (theme uiTheme) renderOverflowBadge(count int) string {
	text := fmt.Sprintf("+%d", count)
	if !theme.caps.colorEnabled {
		return text
	}
	fg := theme.contrastForeground(theme.badgeFallback)
	return lipgloss.NewStyle().Background(theme.badgeFallback).Foreground(fg).Padding(0, 1).Render(text)
}

// renderWrappedLabelBadges wraps label badges across lines when a repository
// or ticket carries many labels in a detail view, including under NO_COLOR.
func (theme uiTheme) renderWrappedLabelBadges(labels []app.Label, maxWidth int, continuationIndent string) string {
	if len(labels) == 0 {
		return ""
	}
	if !theme.caps.colorEnabled {
		joined := labelNames(labels)
		if maxWidth <= 0 {
			return joined
		}
		wrapped := wrapTextHard(joined, maxWidth)
		return strings.ReplaceAll(wrapped, "\n", "\n"+continuationIndent)
	}
	if maxWidth <= 0 {
		return theme.renderLabelBadges(labels, 0)
	}

	var lines []string
	var current []string
	lineWidth := 0
	for _, label := range labels {
		badge := theme.renderLabelBadge(label, maxWidth)
		badgeWidth := lipgloss.Width(badge)
		if len(current) > 0 && lineWidth+1+badgeWidth > maxWidth {
			lines = append(lines, strings.Join(current, " "))
			current = []string{badge}
			lineWidth = badgeWidth
			continue
		}
		if len(current) > 0 {
			lineWidth++
		}
		current = append(current, badge)
		lineWidth += badgeWidth
	}
	if len(current) > 0 {
		lines = append(lines, strings.Join(current, " "))
	}
	return strings.Join(lines, "\n"+continuationIndent)
}

func (theme uiTheme) renderRule(width int) string {
	if width <= 0 {
		width = defaultTerminalWidth
	}
	line := strings.Repeat("─", width)
	if !theme.caps.colorEnabled {
		return line
	}
	return theme.rule.Render(line)
}

func (theme uiTheme) contrastForeground(bg color.Color) color.Color {
	if relativeLuminance(bg) > 0.30 {
		return theme.badgeDarkText
	}
	return theme.badgeLightText
}

// parseHexColor parses #RGB, #RGBA, #RRGGBB, and #RRGGBBAA (with or without
// leading #) into RGBA using the RGB channels for terminal color rendering.
func parseHexColor(raw string) (color.RGBA, bool) {
	cleaned := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	switch len(cleaned) {
	case 3, 4:
		r, errR := strconv.ParseUint(strings.Repeat(cleaned[0:1], 2), 16, 8)
		g, errG := strconv.ParseUint(strings.Repeat(cleaned[1:2], 2), 16, 8)
		b, errB := strconv.ParseUint(strings.Repeat(cleaned[2:3], 2), 16, 8)
		if errR != nil || errG != nil || errB != nil {
			return color.RGBA{}, false
		}
		if len(cleaned) == 4 {
			if _, errA := strconv.ParseUint(cleaned[3:4], 16, 8); errA != nil {
				return color.RGBA{}, false
			}
		}
		return color.RGBA{R: uint8(r), G: uint8(g), B: uint8(b), A: 0xff}, true
	case 6, 8:
		value, err := strconv.ParseUint(cleaned[:6], 16, 32)
		if err != nil {
			return color.RGBA{}, false
		}
		if len(cleaned) == 8 {
			if _, errA := strconv.ParseUint(cleaned[6:8], 16, 8); errA != nil {
				return color.RGBA{}, false
			}
		}
		return color.RGBA{
			R: uint8((value >> 16) & 0xff),
			G: uint8((value >> 8) & 0xff),
			B: uint8(value & 0xff),
			A: 0xff,
		}, true
	default:
		return color.RGBA{}, false
	}
}

func relativeLuminance(c color.Color) float64 {
	if c == nil {
		return 0
	}
	r16, g16, b16, _ := c.RGBA()
	return 0.2126*linearizeChannel(float64(r16)/65535.0) +
		0.7152*linearizeChannel(float64(g16)/65535.0) +
		0.0722*linearizeChannel(float64(b16)/65535.0)
}

func linearizeChannel(channel float64) float64 {
	if channel <= 0.03928 {
		return channel / 12.92
	}
	return math.Pow((channel+0.055)/1.055, 2.4)
}
