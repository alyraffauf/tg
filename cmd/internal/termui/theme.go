package termui

import (
	"context"
	"encoding/base64"
	"fmt"
	"hash/fnv"
	"image/color"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	xterm "github.com/charmbracelet/x/term"
	"github.com/rivo/uniseg"

	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/internal/base16"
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

// IsTerminal reports whether w is an interactive terminal.
var IsTerminal = func(w io.Writer) bool {
	f := asFile(w)
	return f != nil && xterm.IsTerminal(f.Fd())
}

func IsTerminalWriter(w io.Writer) bool {
	return IsTerminal(unwrapTerminalWriter(w))
}

// TerminalWidth returns the column width of w's terminal, or 0 when w is
// not a terminal or the width can't be determined.
var TerminalWidth = func(w io.Writer) int {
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
	return TerminalWidth(unwrapTerminalWriter(w))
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

// HasDarkBackground reports whether the terminal uses a dark background.
var HasDarkBackground = func(in, out *os.File) bool {
	return lipgloss.HasDarkBackground(in, out)
}

// LookupEnv reads environment variables for color policy checks.
var LookupEnv = os.LookupEnv

// NowFunc returns the current time for relative timestamps and is swappable in tests.
var NowFunc = time.Now

// DetectColorProfile determines the color profile for a file-backed terminal.
var DetectColorProfile = func(file *os.File) colorprofile.Profile {
	return colorprofile.Detect(file, os.Environ())
}

var (
	TerminalCacheMu     sync.Mutex
	DarkBackgroundCache = map[uintptr]bool{}
	ColorProfileCache   = map[uintptr]colorprofile.Profile{}
)

type TerminalCaps struct {
	Interactive       bool
	ColorEnabled      bool
	hyperlinksEnabled bool
	graphicsEnabled   bool
	DarkBackground    bool
	Width             int
	profile           colorprofile.Profile
	hasProfile        bool
}

// RichLayout reports whether human renderers should use styled terminal layout
// (either on an interactive TTY or when colors are forced via ui.color=always).
func (caps TerminalCaps) RichLayout() bool {
	return caps.Interactive || caps.ColorEnabled
}

func DetectTerminalCaps(writer io.Writer) TerminalCaps {
	return detectTerminalCapsWithProbe(writer, true)
}

// DetectJSONTerminalCaps resolves terminal color capabilities for JSON output
// without ever writing OSC background queries to stdout.
func DetectJSONTerminalCaps(writer io.Writer) TerminalCaps {
	return detectTerminalCapsWithProbe(writer, false)
}

func detectTerminalCapsWithProbe(writer io.Writer, allowBackgroundProbe bool) TerminalCaps {
	cfg := GetTerminalConfig()
	interactive := IsTerminalWriter(writer)
	file := asFile(unwrapTerminalWriter(writer))

	caps := TerminalCaps{
		Interactive:    interactive,
		DarkBackground: true,
	}
	if interactive {
		caps.Width = terminalWidthFor(writer)
	}

	resolveCapsColor(&caps, cfg.Color, file)
	caps.hyperlinksEnabled = resolveCapsHyperlinks(cfg.Hyperlinks, interactive)
	if _, paged := writer.(terminalBackedWriter); !paged {
		caps.graphicsEnabled = resolveCapsGraphics(cfg.Graphics, caps)
	}

	if caps.ColorEnabled {
		if dark, ok := darkBackgroundFromEnv(); ok {
			caps.DarkBackground = dark
		} else if allowBackgroundProbe && interactive && file != nil && IsTerminalWriter(os.Stdin) {
			caps.DarkBackground = cachedDarkBackground(file)
		}
	}
	return caps
}

func resolveCapsColor(caps *TerminalCaps, mode colorMode, file *os.File) {
	switch mode {
	case ColorNever:
		caps.ColorEnabled = false
		if file != nil {
			caps.profile = colorprofile.NoTTY
			caps.hasProfile = true
		}
	case ColorAlways:
		caps.ColorEnabled = true
		if file != nil {
			profile := cachedColorProfile(file)
			if profile <= colorprofile.Ascii {
				profile = colorprofile.TrueColor
			}
			caps.profile = profile
			caps.hasProfile = true
		}
	case ColorAuto, "":
		if !caps.Interactive || !allowsColor() {
			return
		}
		caps.ColorEnabled = true
		if file != nil {
			profile := cachedColorProfile(file)
			caps.profile = profile
			caps.hasProfile = true
			if profile <= colorprofile.Ascii {
				caps.ColorEnabled = false
			}
		}
	}
}

func resolveCapsHyperlinks(mode hyperlinksMode, interactive bool) bool {
	switch mode {
	case HyperlinksAlways:
		return true
	case HyperlinksNever:
		return false
	case HyperlinksAuto, "":
		return interactive && allowsColor()
	default:
		return false
	}
}

func resolveCapsGraphics(mode graphicsMode, caps TerminalCaps) bool {
	capable := caps.Interactive && caps.ColorEnabled && (!caps.hasProfile || caps.profile == colorprofile.TrueColor)
	switch mode {
	case GraphicsNone:
		return false
	case graphicsKitty:
		return capable
	case GraphicsAuto, graphicsStatic, "":
		return capable && supportsKittyGraphics()
	default:
		return false
	}
}

func cachedColorProfile(file *os.File) colorprofile.Profile {
	fd := file.Fd()
	TerminalCacheMu.Lock()
	if profile, ok := ColorProfileCache[fd]; ok {
		TerminalCacheMu.Unlock()
		return profile
	}
	TerminalCacheMu.Unlock()

	profile := DetectColorProfile(file)

	TerminalCacheMu.Lock()
	ColorProfileCache[fd] = profile
	TerminalCacheMu.Unlock()
	return profile
}

func cachedDarkBackground(file *os.File) bool {
	fd := file.Fd()
	TerminalCacheMu.Lock()
	if dark, ok := DarkBackgroundCache[fd]; ok {
		TerminalCacheMu.Unlock()
		return dark
	}
	TerminalCacheMu.Unlock()

	dark := HasDarkBackground(os.Stdin, file)

	TerminalCacheMu.Lock()
	DarkBackgroundCache[fd] = dark
	TerminalCacheMu.Unlock()
	return dark
}

// darkBackgroundFromEnv parses COLORFGBG ("fg;bg" or "fg;extra;bg") when set
// so dark/light selection avoids an OSC 11 terminal round-trip.
func darkBackgroundFromEnv() (bool, bool) {
	raw, ok := LookupEnv("COLORFGBG")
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
	if value, ok := LookupEnv("NO_COLOR"); ok && value != "" {
		return false
	}
	if termName, ok := LookupEnv("TERM"); ok && strings.EqualFold(strings.TrimSpace(termName), "dumb") {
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

func WriteStyledWithCaps(writer io.Writer, caps TerminalCaps, text string) error {
	if !caps.ColorEnabled {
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

// LinkableURL reports whether rawURL is safe to wrap in an OSC 8 hyperlink.
func LinkableURL(rawURL string) bool {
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

// RenderHyperlink renders url as an OSC 8 hyperlink when hyperlinks are enabled.
func RenderHyperlink(theme UITheme, url string) string {
	return renderHyperlinkText(theme, url, url)
}

// renderHyperlinkText renders label linked to url when hyperlinks are enabled.
func renderHyperlinkText(theme UITheme, url, label string) string {
	if !theme.Caps.hyperlinksEnabled || !LinkableURL(url) {
		if theme.Caps.ColorEnabled {
			return theme.link.Render(label)
		}
		return label
	}
	if theme.Caps.ColorEnabled {
		return theme.link.Hyperlink(url).Render(label)
	}
	return lipgloss.NewStyle().Hyperlink(url).Render(label)
}

type UITheme struct {
	Caps TerminalCaps

	Heading    lipgloss.Style
	Title      lipgloss.Style
	Bold       lipgloss.Style
	Identifier lipgloss.Style
	Muted      lipgloss.Style
	Subtle     lipgloss.Style
	rule       lipgloss.Style
	Active     lipgloss.Style
	Warning    lipgloss.Style
	error      lipgloss.Style
	link       lipgloss.Style
	Directory  lipgloss.Style
	CommitHash lipgloss.Style
	Symlink    lipgloss.Style
	Submodule  lipgloss.Style

	jsonKey    lipgloss.Style
	jsonString lipgloss.Style
	jsonNumber lipgloss.Style
	jsonBool   lipgloss.Style
	jsonNull   lipgloss.Style
	jsonPunct  lipgloss.Style

	DiffHeader  lipgloss.Style
	DiffHunk    lipgloss.Style
	DiffAdded   lipgloss.Style
	DiffRemoved lipgloss.Style

	stateStyles  map[string]lipgloss.Style
	statusStyles map[string]lipgloss.Style

	OpenColor      color.Color
	closedColor    color.Color
	MergedColor    color.Color
	DraftColor     color.Color
	runningColor   color.Color
	AccentColor    color.Color
	badgeFallback  color.Color
	badgeDarkText  color.Color
	badgeLightText color.Color
	wcagContrast   bool

	workflowColors []color.Color
	LogStderr      lipgloss.Style
}

// WorkflowColor deterministically selects a workflow tag color from the active theme.
func (theme UITheme) WorkflowColor(workflow string) color.Color {
	if len(theme.workflowColors) == 0 {
		return nil
	}
	var hash int
	for _, r := range workflow {
		hash += int(r)
	}
	return theme.workflowColors[hash%len(theme.workflowColors)]
}

func ThemeFor(writer io.Writer) UITheme {
	return NewTheme(DetectTerminalCaps(writer))
}

func NewTheme(caps TerminalCaps) UITheme {
	theme := UITheme{Caps: caps}
	if !caps.ColorEnabled {
		return theme
	}

	cfg := GetTerminalConfig()
	if cfg.Base16 != nil {
		populateBase16Theme(&theme, cfg.Base16)
	} else {
		populateDefaultTheme(&theme, caps.DarkBackground)
	}

	applyColorOverrides(&theme, cfg.Colors)
	return theme
}

func populateDefaultTheme(theme *UITheme, darkBackground bool) {
	pick := lipgloss.LightDark(darkBackground)

	theme.Heading = lipgloss.NewStyle().Bold(true).Foreground(pick(lipgloss.Color("#111827"), lipgloss.Color("#F0F6FC")))
	theme.Title = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#1F2937"), lipgloss.Color("#E6EDF3")))
	theme.Bold = lipgloss.NewStyle().Bold(true)
	theme.AccentColor = pick(lipgloss.Color("#2563EB"), lipgloss.Color("#7AA2F7"))
	theme.Identifier = lipgloss.NewStyle().Foreground(theme.AccentColor)
	theme.Muted = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#6B7280"), lipgloss.Color("#8B949E")))
	theme.Subtle = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#9CA3AF"), lipgloss.Color("#565F89")))
	theme.rule = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#D1D5DB"), lipgloss.Color("#30363D")))

	theme.OpenColor = pick(lipgloss.Color("#1A7F37"), lipgloss.Color("#3FB950"))
	theme.closedColor = pick(lipgloss.Color("#CF222E"), lipgloss.Color("#F85149"))
	theme.MergedColor = pick(lipgloss.Color("#8250DF"), lipgloss.Color("#A371F7"))
	theme.DraftColor = pick(lipgloss.Color("#9A6700"), lipgloss.Color("#D29922"))
	theme.runningColor = pick(lipgloss.Color("#0969DA"), lipgloss.Color("#58A6FF"))

	theme.Active = lipgloss.NewStyle().Bold(true).Foreground(theme.OpenColor)
	theme.Warning = lipgloss.NewStyle().Bold(true).Foreground(theme.DraftColor)
	theme.error = lipgloss.NewStyle().Bold(true).Foreground(theme.closedColor)
	theme.link = theme.Identifier
	theme.Directory = lipgloss.NewStyle().Bold(true).Foreground(theme.AccentColor)
	theme.CommitHash = lipgloss.NewStyle().Foreground(theme.DraftColor)
	theme.Symlink = lipgloss.NewStyle().Foreground(theme.MergedColor)
	theme.Submodule = lipgloss.NewStyle().Foreground(theme.DraftColor)

	theme.jsonKey = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#0550AE"), lipgloss.Color("#7AA2F7")))
	theme.jsonString = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#116329"), lipgloss.Color("#9ECE6A")))
	theme.jsonNumber = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#953800"), lipgloss.Color("#FF9E64")))
	theme.jsonBool = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#8250DF"), lipgloss.Color("#BB9AF7")))
	theme.jsonNull = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#CF222E"), lipgloss.Color("#F7768E")))
	theme.jsonPunct = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#6B7280"), lipgloss.Color("#6E7681")))

	theme.DiffHeader = lipgloss.NewStyle().Bold(true).TabWidth(lipgloss.NoTabConversion)
	theme.DiffHunk = lipgloss.NewStyle().Foreground(theme.runningColor).TabWidth(lipgloss.NoTabConversion)
	theme.DiffAdded = lipgloss.NewStyle().Foreground(theme.OpenColor).TabWidth(lipgloss.NoTabConversion)
	theme.DiffRemoved = lipgloss.NewStyle().Foreground(theme.closedColor).TabWidth(lipgloss.NoTabConversion)

	theme.badgeFallback = pick(lipgloss.Color("#E5E7EB"), lipgloss.Color("#30363D"))
	theme.badgeDarkText = lipgloss.Color("#0D1117")
	theme.badgeLightText = lipgloss.Color("#FFFFFF")

	theme.workflowColors = []color.Color{
		lipgloss.Cyan, lipgloss.Magenta, lipgloss.Green,
		lipgloss.Yellow, lipgloss.Blue, lipgloss.Red,
	}
	theme.LogStderr = lipgloss.NewStyle().Foreground(lipgloss.Yellow)
}

func populateBase16Theme(theme *UITheme, p *base16.Palette) {
	theme.Heading = lipgloss.NewStyle().Bold(true).Foreground(p.Color(0x05))
	theme.Title = lipgloss.NewStyle().Foreground(p.Color(0x05))
	theme.Bold = lipgloss.NewStyle().Bold(true)
	theme.AccentColor = p.Color(0x0D)
	theme.Identifier = lipgloss.NewStyle().Foreground(theme.AccentColor)
	theme.Muted = lipgloss.NewStyle().Foreground(p.Color(0x04))
	theme.Subtle = lipgloss.NewStyle().Foreground(p.Color(0x03))
	theme.rule = lipgloss.NewStyle().Foreground(p.Color(0x02))

	theme.OpenColor = p.Color(0x0B)
	theme.closedColor = p.Color(0x08)
	theme.MergedColor = p.Color(0x0E)
	theme.DraftColor = p.Color(0x0A)
	theme.runningColor = p.Color(0x0C)

	theme.Active = lipgloss.NewStyle().Bold(true).Foreground(theme.OpenColor)
	theme.Warning = lipgloss.NewStyle().Bold(true).Foreground(theme.DraftColor)
	theme.error = lipgloss.NewStyle().Bold(true).Foreground(theme.closedColor)
	theme.link = theme.Identifier
	theme.Directory = lipgloss.NewStyle().Bold(true).Foreground(theme.AccentColor)
	theme.CommitHash = lipgloss.NewStyle().Foreground(p.Color(0x0A))
	theme.Symlink = lipgloss.NewStyle().Foreground(p.Color(0x0E))
	theme.Submodule = lipgloss.NewStyle().Foreground(p.Color(0x09))

	theme.jsonKey = lipgloss.NewStyle().Foreground(p.Color(0x0D))
	theme.jsonString = lipgloss.NewStyle().Foreground(p.Color(0x0B))
	theme.jsonNumber = lipgloss.NewStyle().Foreground(p.Color(0x09))
	theme.jsonBool = lipgloss.NewStyle().Foreground(p.Color(0x0E))
	theme.jsonNull = lipgloss.NewStyle().Foreground(p.Color(0x08))
	theme.jsonPunct = lipgloss.NewStyle().Foreground(p.Color(0x04))

	theme.DiffHeader = lipgloss.NewStyle().Bold(true).TabWidth(lipgloss.NoTabConversion)
	theme.DiffHunk = lipgloss.NewStyle().Foreground(p.Color(0x0C)).TabWidth(lipgloss.NoTabConversion)
	theme.DiffAdded = lipgloss.NewStyle().Foreground(p.Color(0x0B)).TabWidth(lipgloss.NoTabConversion)
	theme.DiffRemoved = lipgloss.NewStyle().Foreground(p.Color(0x08)).TabWidth(lipgloss.NoTabConversion)

	theme.badgeFallback = p.Color(0x02)
	theme.badgeDarkText, theme.badgeLightText = base16.BadgeContrastColors(p)
	theme.wcagContrast = true

	theme.workflowColors = []color.Color{
		p.Color(0x0C), p.Color(0x0E), p.Color(0x0B),
		p.Color(0x0A), p.Color(0x0D), p.Color(0x08),
	}
	theme.LogStderr = lipgloss.NewStyle().Foreground(p.Color(0x0A))
}

func applyColorOverrides(theme *UITheme, overrides map[string]StyleSpec) {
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

	applyAlias(&theme.Heading, "heading")
	applyAlias(&theme.Title, "title")
	applyAlias(&theme.Bold, "bold")
	applyAlias(&theme.Identifier, "id", "identifier")
	theme.link = theme.Identifier
	applyAlias(&theme.link, "hyperlink", "link")
	applyAlias(&theme.Muted, "punct", "muted")
	applyAlias(&theme.Subtle, "rest", "subtle")
	applyAlias(&theme.rule, "rule")
	applyAlias(&theme.Active, "active")
	applyAlias(&theme.Warning, "warning heading", "warning")
	applyAlias(&theme.error, "error heading", "error")
	applyAlias(&theme.Directory, "directory")
	applyAlias(&theme.CommitHash, "commit-hash", "commit")
	applyAlias(&theme.Symlink, "symlink")
	applyAlias(&theme.Submodule, "submodule")
	applyAlias(&theme.jsonKey, "json key")
	applyAlias(&theme.jsonString, "json string")
	applyAlias(&theme.jsonNumber, "json number")
	applyAlias(&theme.jsonBool, "json bool")
	applyAlias(&theme.jsonNull, "json null")
	applyAlias(&theme.jsonPunct, "json punct")
	applyAlias(&theme.DiffHeader, "diff header")
	applyAlias(&theme.DiffHunk, "diff hunk")
	applyAlias(&theme.DiffAdded, "diff added")
	applyAlias(&theme.DiffRemoved, "diff removed")

	for _, k := range []string{"prefix", "accent"} {
		if spec, ok := overrides[k]; ok && spec.Fg.Set && !spec.Fg.isDefault {
			theme.AccentColor = spec.Fg.Color
		}
	}

	applyStateColorOverrides(theme, overrides)
	applyStatusColorOverrides(theme, overrides)
}

func applyStateColorOverrides(theme *UITheme, overrides map[string]StyleSpec) {
	stateKeys := []struct {
		key   string
		name  string
		color *color.Color
	}{
		{"state open", "open", &theme.OpenColor},
		{"state closed", "closed", &theme.closedColor},
		{"state merged", "merged", &theme.MergedColor},
		{"state draft", "draft", &theme.DraftColor},
	}
	for _, entry := range stateKeys {
		spec, ok := overrides[entry.key]
		if !ok {
			continue
		}
		if spec.Fg.Set && !spec.Fg.isDefault {
			*entry.color = spec.Fg.Color
		}
		if theme.stateStyles == nil {
			theme.stateStyles = make(map[string]lipgloss.Style)
		}
		theme.stateStyles[entry.name] = spec.apply(lipgloss.NewStyle().Foreground(*entry.color))
	}
}

func applyStatusColorOverrides(theme *UITheme, overrides map[string]StyleSpec) {
	statusKeys := []struct {
		key  string
		name string
		base lipgloss.Style
	}{
		{"status success", "success", lipgloss.NewStyle().Foreground(theme.OpenColor)},
		{"status failed", "failed", lipgloss.NewStyle().Foreground(theme.closedColor)},
		{"status timeout", "timeout", lipgloss.NewStyle().Foreground(theme.closedColor)},
		{"status running", "running", lipgloss.NewStyle().Foreground(theme.runningColor)},
		{"status pending", "pending", lipgloss.NewStyle().Foreground(theme.DraftColor)},
		{"status blocked", "blocked", lipgloss.NewStyle().Foreground(theme.DraftColor)},
		{"status cancelled", "cancelled", theme.Muted},
	}
	for _, entry := range statusKeys {
		spec, ok := overrides[entry.key]
		if !ok {
			continue
		}
		if entry.name == "running" && spec.Fg.Set && !spec.Fg.isDefault {
			theme.runningColor = spec.Fg.Color
		}
		if theme.statusStyles == nil {
			theme.statusStyles = make(map[string]lipgloss.Style)
		}
		theme.statusStyles[entry.name] = spec.apply(entry.base)
	}
}

func (theme UITheme) StateColor(state string) color.Color {
	if !theme.Caps.ColorEnabled {
		return nil
	}
	switch strings.ToLower(state) {
	case "open", "healthy", "owner", "attested", "active", "create":
		return theme.OpenColor
	case "closed", "unhealthy", "delete":
		return theme.closedColor
	case "merged", "completed", "knot", "spindle", "organization", "reader", "identity":
		return theme.MergedColor
	case "draft", "unattested", "private", "account":
		return theme.DraftColor
	case "collaborator", "repo", "update":
		return theme.runningColor
	default:
		return nil
	}
}

func (theme UITheme) stateStyle(state string) (lipgloss.Style, bool) {
	if !theme.Caps.ColorEnabled {
		return lipgloss.Style{}, false
	}
	lower := strings.ToLower(state)
	switch lower {
	case "open", "healthy", "owner", "attested", "active", "create":
		if style, ok := theme.stateStyles["open"]; ok {
			return style, true
		}
		return lipgloss.NewStyle().Foreground(theme.OpenColor), true
	case "closed", "unhealthy", "delete":
		if style, ok := theme.stateStyles["closed"]; ok {
			return style, true
		}
		return lipgloss.NewStyle().Foreground(theme.closedColor), true
	case "merged", "completed", "knot", "spindle", "organization", "reader", "identity":
		if style, ok := theme.stateStyles["merged"]; ok {
			return style, true
		}
		return lipgloss.NewStyle().Foreground(theme.MergedColor), true
	case "draft", "unattested", "private", "account":
		if style, ok := theme.stateStyles["draft"]; ok {
			return style, true
		}
		return lipgloss.NewStyle().Foreground(theme.DraftColor), true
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

func (theme UITheme) workflowStatusStyle(status string) (lipgloss.Style, bool) {
	if !theme.Caps.ColorEnabled {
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
		return lipgloss.NewStyle().Foreground(theme.OpenColor), true
	case "failed", "timeout":
		return lipgloss.NewStyle().Foreground(theme.closedColor), true
	case "running":
		return lipgloss.NewStyle().Foreground(theme.runningColor), true
	case "pending", "blocked":
		return lipgloss.NewStyle().Foreground(theme.DraftColor), true
	default:
		return lipgloss.Style{}, false
	}
}

func (theme UITheme) renderStateIndicator(state string) string {
	text := StateLabelWithSymbol(state)
	if !theme.Caps.ColorEnabled {
		return text
	}
	if style, ok := theme.stateStyle(state); ok {
		return style.Render(text)
	}
	return theme.Muted.Render(text)
}

func StateLabelWithSymbol(state string) string {
	symbol := stateSymbol(state)
	if symbol == "" {
		return state
	}
	return symbol + " " + state
}

func (theme UITheme) renderStatePill(state string) string {
	return theme.RenderPill(StateLabelWithSymbol(state), theme.StateColor(state))
}

func (theme UITheme) RenderPill(text string, bg color.Color) string {
	if text == "" {
		return ""
	}
	if !theme.Caps.ColorEnabled {
		return text
	}
	if bg == nil {
		bg = theme.badgeFallback
	}
	fg := theme.contrastForeground(bg)
	return lipgloss.NewStyle().Background(bg).Foreground(fg).Bold(true).Padding(0, 1).Render(text)
}

func (theme UITheme) RenderRefPill(ref string) string {
	if ref == "" {
		return ""
	}
	return theme.RenderPill(ref, theme.AccentColor)
}

func (theme UITheme) RenderAccentBar(accent color.Color) string {
	if !theme.Caps.ColorEnabled {
		return "┃"
	}
	if accent == nil {
		accent = theme.AccentColor
	}
	return lipgloss.NewStyle().Foreground(accent).Render("┃")
}

// RenderHeaderBar renders a compact left-accent-bar context header for list and
// browse views, matching detailDocument's thick left border aesthetic.
func (theme UITheme) RenderHeaderBar(title, badge string, meta []string, maxWidth int) string {
	contentWidth := 0
	if maxWidth > 0 {
		contentWidth = max(1, maxWidth-2)
	}

	primary := formatHeaderBarPrimary(title, badge, contentWidth)
	metaLine := theme.formatHeaderBarMeta(meta)
	body := joinHeaderBarSections(primary, metaLine, theme.Subtle.Render(" · "), contentWidth)
	if body == "" {
		return ""
	}
	if contentWidth > 0 {
		body = wrapTextHard(body, contentWidth)
	}

	blockStyle := lipgloss.NewStyle().
		Border(lipgloss.ThickBorder(), false, false, false, true).
		PaddingLeft(1)
	if theme.Caps.ColorEnabled {
		blockStyle = blockStyle.BorderForeground(theme.AccentColor)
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

func (theme UITheme) formatHeaderBarMeta(meta []string) string {
	var metaStyled []string
	for _, part := range meta {
		if strings.TrimSpace(part) == "" {
			continue
		}
		if strings.Contains(part, "\x1b[") {
			metaStyled = append(metaStyled, part)
		} else {
			metaStyled = append(metaStyled, theme.Muted.Render(part))
		}
	}
	return strings.Join(metaStyled, theme.Subtle.Render(" · "))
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

func (theme UITheme) RenderSummaryFooter(parts ...string) string {
	var clean []string
	for _, part := range parts {
		if strings.TrimSpace(part) == "" {
			continue
		}
		if strings.Contains(part, "\x1b[") {
			clean = append(clean, part)
		} else {
			clean = append(clean, theme.Title.Render(part))
		}
	}
	if len(clean) == 0 {
		return ""
	}
	sep := " · "
	if theme.Caps.ColorEnabled {
		sep = theme.Subtle.Render(sep)
	}
	if theme.Caps.Width <= 0 {
		return "\n" + strings.Join(clean, sep) + "\n"
	}
	return "\n" + strings.Join(wrapFooterParts(clean, sep, theme.Caps.Width), "\n") + "\n"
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

func labelDisplayName(label backend.Label) string {
	if label.Name != "" {
		return SanitizeTerminalText(label.Name)
	}
	return SanitizeTerminalText(label.URI)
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

// SanitizeTerminalText strips ANSI escapes and control runes and collapses
// newlines/tabs to spaces so untrusted remote strings render safely on one line.
func SanitizeTerminalText(text string) string {
	return sanitizeSingleLine(TerminalCommentText(ansi.Strip(text)))
}

// padCellLeft pads cell on the left with spaces to reach width display cells.
func padCellLeft(cell string, width int) string {
	cellWidth := lipgloss.Width(cell)
	if cellWidth >= width {
		return cell
	}
	return strings.Repeat(" ", width-cellWidth) + cell
}

// FormatByteSize formats a byte count as a compact human-readable string.
func FormatByteSize(size int64) string {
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

// RelativeTime formats an RFC3339 timestamp as a compact relative age
// (e.g. "2d ago", "5mo ago"), falling back to a sanitized string when unparseable.
func RelativeTime(timestamp string) string {
	if strings.TrimSpace(timestamp) == "" {
		return ""
	}
	parsed, err := time.Parse(time.RFC3339Nano, timestamp)
	if err != nil {
		parsed, err = time.Parse(time.RFC3339, timestamp)
		if err != nil {
			return SanitizeTerminalText(timestamp)
		}
	}
	diff := NowFunc().Sub(parsed)
	if diff < -time.Minute {
		return SanitizeTerminalText(ShortDate(timestamp))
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

// TruncateDisplayWidth truncates plain text on grapheme cluster boundaries
// using lipgloss.Width so the returned string never exceeds maxWidth cells.
func TruncateDisplayWidth(text string, maxWidth int) string {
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

func (theme UITheme) RenderLabelBadge(label backend.Label, maxWidth int) string {
	name := labelDisplayName(label)
	if !theme.Caps.ColorEnabled {
		if maxWidth > 0 {
			return TruncateDisplayWidth(name, maxWidth)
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
			text := TruncateDisplayWidth(name, maxWidth)
			return lipgloss.NewStyle().Background(bg).Foreground(fg).Render(text)
		}
		name = TruncateDisplayWidth(name, maxWidth-2)
	}
	return lipgloss.NewStyle().Background(bg).Foreground(fg).Padding(0, 1).Render(name)
}

func (theme UITheme) renderLabelBadges(labels []backend.Label, maxWidth int) string {
	if len(labels) == 0 {
		return ""
	}
	if !theme.Caps.ColorEnabled {
		return renderPlainLabelNames(labels, maxWidth)
	}
	if maxWidth <= 0 {
		return theme.renderAllLabelBadges(labels)
	}

	var parts []string
	used := 0
	for i, label := range labels {
		remainingCount := len(labels) - i - 1
		badge := theme.RenderLabelBadge(label, 0)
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

func renderPlainLabelNames(labels []backend.Label, maxWidth int) string {
	joined := LabelNames(labels)
	if maxWidth > 0 {
		return TruncateDisplayWidth(joined, maxWidth)
	}
	return joined
}

func (theme UITheme) renderAllLabelBadges(labels []backend.Label) string {
	rendered := make([]string, 0, len(labels))
	for _, label := range labels {
		rendered = append(rendered, theme.RenderLabelBadge(label, 0))
	}
	return strings.Join(rendered, " ")
}

func (theme UITheme) overflowReserveWidth(remainingCount int) int {
	if remainingCount <= 0 {
		return 0
	}
	return 1 + lipgloss.Width(theme.renderOverflowBadge(remainingCount))
}

func (theme UITheme) badgeFitsInBudget(rest []backend.Label, used, sepWidth, badgeWidth, remainingCount, overflowReserve, maxWidth int) bool {
	if used+sepWidth+badgeWidth > maxWidth {
		return false
	}
	return remainingCount == 0 ||
		used+sepWidth+badgeWidth+overflowReserve <= maxWidth ||
		theme.badgesFit(rest, maxWidth-used-sepWidth)
}

func (theme UITheme) renderFirstTruncatedBadge(label backend.Label, remainingCount, maxWidth, overflowReserve int) []string {
	budget := maxWidth
	if remainingCount > 0 && maxWidth >= overflowReserve+1 {
		budget = maxWidth - overflowReserve
	}
	first := theme.RenderLabelBadge(label, budget)
	parts := []string{first}
	if remainingCount > 0 {
		parts = theme.appendOverflowBadge(parts, lipgloss.Width(first), remainingCount, maxWidth)
	}
	return parts
}

func (theme UITheme) appendOverflowBadge(parts []string, used, count, maxWidth int) []string {
	overflow := theme.renderOverflowBadge(count)
	if used+1+lipgloss.Width(overflow) <= maxWidth {
		return append(parts, overflow)
	}
	return parts
}

func (theme UITheme) badgesFit(labels []backend.Label, budget int) bool {
	total := 0
	for i, label := range labels {
		if i > 0 {
			total++
		}
		total += lipgloss.Width(theme.RenderLabelBadge(label, 0))
		if total > budget {
			return false
		}
	}
	return true
}

func (theme UITheme) renderOverflowBadge(count int) string {
	text := fmt.Sprintf("+%d", count)
	if !theme.Caps.ColorEnabled {
		return text
	}
	fg := theme.contrastForeground(theme.badgeFallback)
	return lipgloss.NewStyle().Background(theme.badgeFallback).Foreground(fg).Padding(0, 1).Render(text)
}

// renderWrappedLabelBadges wraps label badges across lines when a repository
// or ticket carries many labels in a detail view, including under NO_COLOR.
func (theme UITheme) renderWrappedLabelBadges(labels []backend.Label, maxWidth int, continuationIndent string) string {
	if len(labels) == 0 {
		return ""
	}
	if !theme.Caps.ColorEnabled {
		joined := LabelNames(labels)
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
		badge := theme.RenderLabelBadge(label, maxWidth)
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

func (theme UITheme) RenderRule(width int) string {
	if width <= 0 {
		width = DefaultTerminalWidth
	}
	line := strings.Repeat("─", width)
	if !theme.Caps.ColorEnabled {
		return line
	}
	return theme.rule.Render(line)
}

func (theme UITheme) contrastForeground(bg color.Color) color.Color {
	if theme.wcagContrast {
		return base16.BestContrastColor(bg, theme.badgeDarkText, theme.badgeLightText)
	}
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

const (
	KittyPlaceholderRune = '\U0010EEEE'
	kittyDiacritic0      = '\u0305'
	kittyDiacritic1      = '\u030D'
	kittyChunkSize       = 4096
)

// supportsKittyGraphics reports whether the current terminal advertises support
// for the Kitty graphics protocol with Unicode placeholders (U=1).
func supportsKittyGraphics() bool {
	if tmux, ok := LookupEnv("TMUX"); ok && tmux != "" {
		return false
	}
	if termName, ok := LookupEnv("TERM"); ok {
		switch strings.TrimSpace(termName) {
		case "xterm-kitty", "xterm-ghostty":
			return true
		}
	}
	if prog, ok := LookupEnv("TERM_PROGRAM"); ok {
		switch strings.TrimSpace(prog) {
		case "ghostty", "rex":
			return true
		}
	}
	return false
}

// Static Kitty placements predate animation support in Ghostty. An unknown
// version still gets a poster, including over SSH where version info may be lost.
func animateReadmeGIFs() bool {
	mode := GetTerminalConfig().Graphics
	if mode != GraphicsAuto {
		return mode == graphicsKitty
	}
	term, _ := LookupEnv("TERM")
	if term == "xterm-kitty" {
		return true
	}
	program, _ := LookupEnv("TERM_PROGRAM")
	isGhostty := program == "ghostty" || (term == "xterm-ghostty" && program == "")
	if !isGhostty {
		return false
	}
	version, _ := LookupEnv("TERM_PROGRAM_VERSION")
	major, rest, _ := strings.Cut(version, ".")
	minor, _, _ := strings.Cut(rest, ".")
	majorNum, majorErr := strconv.Atoi(major)
	minorNum, minorErr := strconv.Atoi(minor)
	return majorErr == nil && minorErr == nil && (majorNum > 1 || majorNum == 1 && minorNum >= 4)
}

// kittyImageID deterministically maps key to a 24-bit non-zero Kitty image ID
// so it can be encoded as an RGB foreground color on Unicode placeholder cells.
func kittyImageID(key string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	id := h.Sum32() & 0x00ffffff
	if id == 0 {
		return 1
	}
	return id
}

// kittyPlaceholder returns a 2-column, 1-row Kitty Unicode placeholder whose
// 24-bit RGB foreground color encodes id.
func kittyPlaceholder(id uint32) string {
	r := (id >> 16) & 0xff
	g := (id >> 8) & 0xff
	b := id & 0xff
	return fmt.Sprintf(
		"\x1b[38;2;%d;%d;%dm%c%c%c%c%c%c\x1b[39m",
		r, g, b,
		KittyPlaceholderRune, kittyDiacritic0, kittyDiacritic0,
		KittyPlaceholderRune, kittyDiacritic0, kittyDiacritic1,
	)
}

// kittyTransmit formats the chunked Kitty APC graphics transmission sequences
// for a PNG avatar bound to a 2x1 virtual Unicode placeholder.
func kittyTransmit(id uint32, png []byte) string {
	encoded := base64.StdEncoding.EncodeToString(png)
	var out strings.Builder
	for offset := 0; offset < len(encoded); offset += kittyChunkSize {
		end := min(offset+kittyChunkSize, len(encoded))
		more := 0
		if end < len(encoded) {
			more = 1
		}
		if offset == 0 {
			fmt.Fprintf(&out, "\x1b_Ga=T,U=1,f=100,i=%d,c=2,r=1,q=2,m=%d;%s\x1b\\", id, more, encoded[offset:end])
		} else {
			fmt.Fprintf(&out, "\x1b_Gm=%d;%s\x1b\\", more, encoded[offset:end])
		}
	}
	return out.String()
}

type AvatarFetcher interface {
	ActorAvatars(context.Context, []string) map[string][]byte
}

type AvatarSet struct {
	ids   map[string]uint32
	pngs  map[string][]byte
	order []string
}

// RenderWithAvatars measures the text layout before bypassing the default pager.
// Only the rendering callback can run twice. Keep warnings and requests outside it.
func RenderWithAvatars(ctx context.Context, writer io.Writer, fetcher AvatarFetcher, dids []string, render func(*AvatarSet)) {
	target := writer
	if buf, ok := writer.(*terminalBuffer); ok && buf.implicitPager && len(dids) > 0 && fetcher != nil && DetectTerminalCaps(buf.target).graphicsEnabled {
		start := buf.Len()
		render(nil)
		if !buf.fits() && !buf.directGraphics {
			return
		}
		buf.directGraphics = true
		buf.Truncate(start)
		target = buf.target
	}
	avatars := LoadAvatarsForWriter(ctx, fetcher, target, dids)
	avatars.Transmit(writer)
	render(avatars)
}

func LoadAvatarsForWriter(ctx context.Context, fetcher AvatarFetcher, writer io.Writer, dids []string) *AvatarSet {
	if fetcher == nil || len(dids) == 0 {
		return nil
	}
	if !DetectTerminalCaps(writer).graphicsEnabled {
		return nil
	}
	loaded := fetcher.ActorAvatars(ctx, dids)
	if len(loaded) == 0 {
		return nil
	}
	order := make([]string, 0, len(loaded))
	for did, png := range loaded {
		if len(png) > 0 {
			order = append(order, did)
		}
	}
	if len(order) == 0 {
		return nil
	}
	slices.Sort(order)
	ids := make(map[string]uint32, len(order))
	for _, did := range order {
		ids[did] = kittyImageID(did)
	}
	return &AvatarSet{ids: ids, pngs: loaded, order: order}
}

func (a *AvatarSet) Transmit(writer io.Writer) {
	if a == nil {
		return
	}
	for _, did := range a.order {
		_, _ = fmt.Fprint(writer, kittyTransmit(a.ids[did], a.pngs[did]))
	}
}

func (a *AvatarSet) Has(did string) bool {
	if a == nil {
		return false
	}
	_, ok := a.ids[did]
	return ok
}

func (a *AvatarSet) Placeholder(did string) string {
	if a == nil {
		return ""
	}
	id, ok := a.ids[did]
	if !ok {
		return ""
	}
	return kittyPlaceholder(id)
}

func (a *AvatarSet) Prefix(did, styled string) string {
	ph := a.Placeholder(did)
	if ph == "" {
		return styled
	}
	if styled == "" {
		return ph
	}
	return ph + " " + styled
}

// TransientOutput writes output that is only useful until a step finishes,
// such as the OAuth login URL, and counts the terminal rows it takes so Erase
// can remove it once the step succeeds.
type TransientOutput struct {
	mu     sync.Mutex
	out    io.Writer
	Theme  UITheme
	width  int
	height int
	rows   int
	column int
	state  byte
}

func NewTransientOutput(out io.Writer) *TransientOutput {
	theme := ThemeFor(out)
	return &TransientOutput{
		out:    out,
		Theme:  theme,
		width:  theme.Caps.Width,
		height: terminalHeight(out),
	}
}

func (t *TransientOutput) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.count(p)
	if err := WriteStyledWithCaps(t.out, t.Theme.Caps, string(p)); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Tee returns a writer for w whose output also counts toward the erased rows
// when w is the same terminal as t, such as stderr beside stdout.
func (t *TransientOutput) Tee(w io.Writer) io.Writer {
	fileA, okA := t.out.(*os.File)
	fileB, okB := w.(*os.File)
	if !okA || !okB || !sameTerminalFiles(fileA, fileB) {
		return w
	}
	return transientTee{t: t, w: w}
}

// CountEcho wraps input so lines the terminal echoes while the user types
// them count toward the erased rows.
func (t *TransientOutput) CountEcho(input io.Reader) io.Reader {
	fileA, okA := t.out.(*os.File)
	fileB, okB := input.(*os.File)
	if !okA || !okB || !sameTerminalFiles(fileA, fileB) {
		return input
	}
	return io.TeeReader(input, transientTee{t: t, w: io.Discard})
}

// Erase clears everything written so far. It leaves the output alone when
// part of it has scrolled out of view or the terminal was resized, since the
// rows can no longer be found reliably.
func (t *TransientOutput) Erase() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.width == 0 || t.rows >= t.height || TerminalWidth(t.out) != t.width || !allowsCursorMovement() {
		return
	}
	sequence := "\r"
	if t.rows > 0 {
		sequence += ansi.CursorUp(t.rows)
	}
	_, _ = io.WriteString(t.out, sequence+ansi.EraseScreenBelow)
	t.rows, t.column = 0, 0
}

func (t *TransientOutput) occupiedRows() int {
	if t.column > 0 {
		return t.rows + 1
	}
	return t.rows
}

// count advances the tracked cursor position over p, wrapping at the
// terminal width the way the terminal does.
func (t *TransientOutput) count(p []byte) {
	for len(p) > 0 {
		sequence, width, n, state := ansi.DecodeSequence(p, t.state, nil)
		p, t.state = p[n:], state
		switch {
		case len(sequence) == 1 && sequence[0] == '\n':
			t.rows++
			t.column = 0
		case len(sequence) == 1 && sequence[0] == '\r':
			t.column = 0
		case width > 0:
			if t.width > 0 && t.column+width > t.width {
				t.rows++
				t.column = 0
			}
			t.column += width
		}
	}
}

type transientTee struct {
	t *TransientOutput
	w io.Writer
}

func (tee transientTee) Write(p []byte) (int, error) {
	tee.t.mu.Lock()
	defer tee.t.mu.Unlock()
	tee.t.count(p)
	return tee.w.Write(p)
}

// sameTerminalFiles reports whether fileA and fileB are the same terminal
// device, as when stdout and stderr both go to the user's terminal.
func sameTerminalFiles(fileA, fileB *os.File) bool {
	if !IsTerminal(fileA) || !IsTerminal(fileB) {
		return false
	}
	infoA, errA := fileA.Stat()
	infoB, errB := fileB.Stat()
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

func allowsCursorMovement() bool {
	termName, _ := LookupEnv("TERM")
	return termName != "dumb"
}
