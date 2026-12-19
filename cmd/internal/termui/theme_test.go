package termui

import (
	"bytes"
	"image/color"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/internal/base16"
	"github.com/alyraffauf/tg/internal/template"
)

func TestParseHexColor(t *testing.T) {
	tests := []struct {
		raw  string
		want color.RGBA
		ok   bool
	}{
		{raw: "#8B5CF6", want: color.RGBA{R: 0x8b, G: 0x5c, B: 0xf6, A: 0xff}, ok: true},
		{raw: "06b6d4", want: color.RGBA{R: 0x06, G: 0xb6, B: 0xd4, A: 0xff}, ok: true},
		{raw: "#f0a", want: color.RGBA{R: 0xff, G: 0x00, B: 0xaa, A: 0xff}, ok: true},
		{raw: "  #10B981  ", want: color.RGBA{R: 0x10, G: 0xb9, B: 0x81, A: 0xff}, ok: true},
		{raw: "", ok: false},
		{raw: "#12345", ok: false},
		{raw: "#gggggg", ok: false},
	}

	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			got, ok := parseHexColor(tt.raw)
			if ok != tt.ok || got != tt.want {
				t.Fatalf("parseHexColor(%q) = (%v, %v), want (%v, %v)", tt.raw, got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestContrastForeground(t *testing.T) {
	theme := NewTheme(TerminalCaps{Interactive: true, ColorEnabled: true, DarkBackground: true})

	lightBackgrounds := []string{"#F59E0B", "#06B6D4", "#10B981", "#FFFFFF", "#FACC15"}
	for _, hex := range lightBackgrounds {
		bg, ok := parseHexColor(hex)
		if !ok {
			t.Fatalf("failed to parse %s", hex)
		}
		if got := theme.contrastForeground(bg); got != theme.badgeDarkText {
			t.Errorf("contrastForeground(%s) = %v, want dark text", hex, got)
		}
	}

	darkBackgrounds := []string{"#8B5CF6", "#EF4444", "#3B82F6", "#64748B", "#000000"}
	for _, hex := range darkBackgrounds {
		bg, ok := parseHexColor(hex)
		if !ok {
			t.Fatalf("failed to parse %s", hex)
		}
		if got := theme.contrastForeground(bg); got != theme.badgeLightText {
			t.Errorf("contrastForeground(%s) = %v, want light text", hex, got)
		}
	}
}

func TestLightAndDarkThemesDiffer(t *testing.T) {
	dark := NewTheme(TerminalCaps{Interactive: true, ColorEnabled: true, DarkBackground: true})
	light := NewTheme(TerminalCaps{Interactive: true, ColorEnabled: true, DarkBackground: false})

	if dark.renderStateIndicator("open") == light.renderStateIndicator("open") {
		t.Fatal("dark and light state indicator styles should adapt to terminal background")
	}
	if dark.Identifier.Render("42") == light.Identifier.Render("42") {
		t.Fatal("dark and light identifier styles should adapt to terminal background")
	}
}

func TestRenderLabelBadgesRespectsBudgetAndFallbacks(t *testing.T) {
	theme := NewTheme(TerminalCaps{Interactive: true, ColorEnabled: true, DarkBackground: true})

	labels := []backend.Label{
		{Name: "good-first-issue", Color: "#8B5CF6"},
		{Name: "area:appview", Color: "#F59E0B"},
		{Name: "enhancement", Color: "#06B6D4"},
		{URI: "at://did:plc:repo/org.tangled.label.definition/deleted"},
	}

	t.Run("unbounded renders all badges including URI fallback", func(t *testing.T) {
		rendered := theme.renderLabelBadges(labels, 0)
		for _, want := range []string{"good-first-issue", "area:appview", "enhancement", "at://did:plc:repo/org.tangled.label.definition/deleted"} {
			if !strings.Contains(rendered, want) {
				t.Errorf("badges missing %q:\n%s", want, rendered)
			}
		}
	})

	t.Run("constrained budget fits strictly and shows overflow", func(t *testing.T) {
		const budget = 24
		rendered := theme.renderLabelBadges(labels, budget)
		if got := lipgloss.Width(rendered); got > budget {
			t.Fatalf("badge width = %d, want <= %d: %q", got, budget, rendered)
		}
		if !strings.Contains(rendered, "+3") {
			t.Fatalf("expected +3 overflow indicator, got %q", rendered)
		}
	})

	t.Run("single long URI label truncates within budget", func(t *testing.T) {
		const budget = 18
		rendered := theme.renderLabelBadges([]backend.Label{{URI: "at://did:plc:repo/org.tangled.label.definition/very-long-deleted-label"}}, budget)
		if got := lipgloss.Width(rendered); got > budget {
			t.Fatalf("badge width = %d, want <= %d: %q", got, budget, rendered)
		}
		if !strings.Contains(rendered, "…") {
			t.Fatalf("expected ellipsis truncation, got %q", rendered)
		}
	})

	t.Run("missing color falls back to neutral badge", func(t *testing.T) {
		rendered := theme.RenderLabelBadge(backend.Label{Name: "triage"}, 0)
		if !strings.Contains(rendered, "\x1b[") || !strings.Contains(rendered, "triage") {
			t.Fatalf("unexpected fallback badge: %q", rendered)
		}
	})

	t.Run("exact fit includes overflow badge", func(t *testing.T) {
		twoLong := []backend.Label{
			{Name: "very-long-first-label", Color: "#8B5CF6"},
			{Name: "very-long-second-label", Color: "#F59E0B"},
		}
		const budget = 8
		rendered := theme.renderLabelBadges(twoLong, budget)
		if got := lipgloss.Width(rendered); got > budget {
			t.Fatalf("badge width = %d, want <= %d: %q", got, budget, rendered)
		}
		if !strings.Contains(rendered, "+1") {
			t.Fatalf("expected +1 overflow badge at exact-fit budget %d, got %q", budget, rendered)
		}
	})
}

func TestTruncateDisplayWidthGraphemesAndTabs(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		maxWidth int
	}{
		{name: "keycap emoji grapheme", input: "1️⃣ab", maxWidth: 2},
		{name: "tab normalized before truncation", input: "aaaa\tb", maxWidth: 5},
		{name: "newline normalized", input: "first\nsecond", maxWidth: 8},
		{name: "wide CJK characters", input: "日本語テスト", maxWidth: 5},
		{name: "single cell budget", input: "abcdef", maxWidth: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := TruncateDisplayWidth(tt.input, tt.maxWidth)
			if strings.ContainsAny(got, "\t\r\n") {
				t.Errorf("truncateDisplayWidth(%q, %d) kept control whitespace: %q", tt.input, tt.maxWidth, got)
			}
			if w := lipgloss.Width(got); w > tt.maxWidth {
				t.Errorf("truncateDisplayWidth(%q, %d) = %q (width %d > %d)", tt.input, tt.maxWidth, got, w, tt.maxWidth)
			}
		})
	}
}

func TestSupportsKittyGraphicsDetection(t *testing.T) {
	origLookup := LookupEnv
	t.Cleanup(func() { LookupEnv = origLookup })

	tests := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{name: "xterm-kitty", env: map[string]string{"TERM": "xterm-kitty"}, want: true},
		{name: "xterm-ghostty", env: map[string]string{"TERM": "xterm-ghostty"}, want: true},
		{name: "TERM_PROGRAM=ghostty", env: map[string]string{"TERM": "xterm-256color", "TERM_PROGRAM": "ghostty"}, want: true},
		{name: "TERM_PROGRAM=rex", env: map[string]string{"TERM_PROGRAM": "rex"}, want: true},
		{name: "plain xterm-256color", env: map[string]string{"TERM": "xterm-256color"}, want: false},
		{name: "KITTY_WINDOW_ID alone is not enough", env: map[string]string{"KITTY_WINDOW_ID": "1"}, want: false},
		{name: "TMUX disables auto detection", env: map[string]string{"TERM": "xterm-kitty", "TMUX": "/tmp/tmux-1000/default,1,0"}, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			LookupEnv = func(key string) (string, bool) {
				v, ok := tt.env[key]
				return v, ok
			}
			if got := supportsKittyGraphics(); got != tt.want {
				t.Fatalf("supportsKittyGraphics() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestResolveCapsGraphicsModes(t *testing.T) {
	origLookup := LookupEnv
	t.Cleanup(func() { LookupEnv = origLookup })
	LookupEnv = func(key string) (string, bool) {
		if key == "TERM" {
			return "xterm-256color", true
		}
		return "", false
	}

	capable := TerminalCaps{Interactive: true, ColorEnabled: true, profile: colorprofile.TrueColor, hasProfile: true}
	if resolveCapsGraphics(GraphicsNone, capable) {
		t.Error("graphics=none should disable graphics")
	}
	if resolveCapsGraphics(GraphicsAuto, capable) {
		t.Error("graphics=auto on xterm-256color should disable graphics")
	}
	if !resolveCapsGraphics(graphicsKitty, capable) {
		t.Error("graphics=kitty on capable TTY should enable graphics")
	}
	if resolveCapsGraphics(graphicsKitty, TerminalCaps{Interactive: false, ColorEnabled: true}) {
		t.Error("graphics=kitty on non-TTY pipe should stay disabled")
	}
	if resolveCapsGraphics(graphicsKitty, TerminalCaps{Interactive: true, ColorEnabled: false}) {
		t.Error("graphics=kitty without color should stay disabled")
	}
	if resolveCapsGraphics(graphicsKitty, TerminalCaps{Interactive: true, ColorEnabled: true, profile: colorprofile.ANSI256, hasProfile: true}) {
		t.Error("graphics=kitty without TrueColor profile should stay disabled")
	}
}

func TestKittyImageIDPlaceholderAndTransmit(t *testing.T) {
	idA := kittyImageID("did:plc:alice")
	idB := kittyImageID("did:plc:bob")
	if idA == 0 || idA > 0x00ffffff {
		t.Fatalf("kittyImageID out of 24-bit range: %#x", idA)
	}
	if idA == idB {
		t.Fatalf("distinct DIDs produced identical image IDs: %d", idA)
	}

	placeholder := kittyPlaceholder(0x0a0b0c)
	if w := lipgloss.Width(placeholder); w != 2 {
		t.Fatalf("lipgloss.Width(placeholder) = %d, want 2", w)
	}
	wantPrefix := "\x1b[38;2;10;11;12m\U0010EEEE\u0305\u0305\U0010EEEE\u0305\u030D\x1b[39m"
	if placeholder != wantPrefix {
		t.Fatalf("kittyPlaceholder = %q, want %q", placeholder, wantPrefix)
	}

	sent := kittyTransmit(7, make([]byte, 5000))
	if !strings.HasPrefix(sent, "\x1b_Ga=T,U=1,f=100,i=7,c=2,r=1,q=2,m=1;") {
		t.Fatalf("unexpected first chunk header: %q", sent[:min(80, len(sent))])
	}
	if count := strings.Count(sent, "\x1b_G"); count != 2 {
		t.Fatalf("chunk count = %d, want 2", count)
	}
	if !strings.Contains(sent, "\x1b_Gm=0;") {
		t.Fatalf("missing final chunk m=0 in %q", sent)
	}
}

func fakeTerminal(t *testing.T, width, height int) {
	t.Helper()
	origTerm, origWidth, origHeight, origLookup := IsTerminal, TerminalWidth, terminalHeight, LookupEnv
	t.Cleanup(func() {
		IsTerminal, TerminalWidth, terminalHeight, LookupEnv = origTerm, origWidth, origHeight, origLookup
	})
	IsTerminal = func(io.Writer) bool { return true }
	TerminalWidth = func(io.Writer) int { return width }
	terminalHeight = func(io.Writer) int { return height }
	LookupEnv = func(name string) (string, bool) {
		if name == "TERM" {
			return "xterm-256color", true
		}
		return "", false
	}
}

func TestTransientOutputCountsRows(t *testing.T) {
	link := ansi.SetHyperlink("https://example.com") + "\x1b[38;2;1;2;3mlink\x1b[m" + ansi.ResetHyperlink()
	tests := []struct {
		name   string
		writes []string
		rows   int
	}{
		{"short line", []string{"abc\n"}, 1},
		{"exactly full line", []string{"0123456789\n"}, 1},
		{"wrapped line", []string{"01234567890\n"}, 2},
		{"escape sequences take no columns", []string{"012345" + link + "\n"}, 1},
		{"wide character wraps whole", []string{"012345678日\n"}, 2},
		{"split across writes", []string{"01234", "567890", "\n"}, 2},
		{"unfinished line", []string{"a\nb"}, 1},
		{"carriage return", []string{"0123456789\r0\n"}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fakeTerminal(t, 10, 24)
			out := NewTransientOutput(&bytes.Buffer{})
			for _, write := range tt.writes {
				_, _ = io.WriteString(out, write)
			}
			if out.rows != tt.rows {
				t.Fatalf("rows = %d, want %d", out.rows, tt.rows)
			}
		})
	}
}

func TestTransientOutputErase(t *testing.T) {
	t.Run("moves up and clears below", func(t *testing.T) {
		fakeTerminal(t, 10, 24)
		var buffer bytes.Buffer
		out := NewTransientOutput(&buffer)
		_, _ = io.WriteString(out, "first\nsecond line wraps\n")
		out.Erase()
		if want := "\r" + ansi.CursorUp(3) + ansi.EraseScreenBelow; !strings.HasSuffix(buffer.String(), want) {
			t.Fatalf("output %q does not end with %q", buffer.String(), want)
		}
	})

	t.Run("single partial line", func(t *testing.T) {
		fakeTerminal(t, 80, 24)
		var buffer bytes.Buffer
		out := NewTransientOutput(&buffer)
		_, _ = io.WriteString(out, "Callback URL: ")
		out.Erase()
		if want := "Callback URL: \r" + ansi.EraseScreenBelow; buffer.String() != want {
			t.Fatalf("output = %q, want %q", buffer.String(), want)
		}
	})

	skips := []struct {
		name  string
		setup func(t *testing.T)
	}{
		{"not a terminal", func(t *testing.T) {
			t.Helper()
			fakeTerminal(t, 10, 24)
			IsTerminal = func(io.Writer) bool { return false }
		}},
		{"scrolled out of view", func(t *testing.T) {
			t.Helper()
			fakeTerminal(t, 10, 2)
		}},
		{"dumb terminal", func(t *testing.T) {
			t.Helper()
			fakeTerminal(t, 10, 24)
			LookupEnv = func(name string) (string, bool) { return "dumb", name == "TERM" }
		}},
	}
	for _, tt := range skips {
		t.Run(tt.name, func(t *testing.T) {
			tt.setup(t)
			var buffer bytes.Buffer
			out := NewTransientOutput(&buffer)
			_, _ = io.WriteString(out, "one\ntwo\n")
			before := buffer.String()
			out.Erase()
			if buffer.String() != before {
				t.Fatalf("Erase wrote %q", strings.TrimPrefix(buffer.String(), before))
			}
		})
	}

	t.Run("resized terminal", func(t *testing.T) {
		fakeTerminal(t, 10, 24)
		var buffer bytes.Buffer
		out := NewTransientOutput(&buffer)
		_, _ = io.WriteString(out, "one\n")
		TerminalWidth = func(io.Writer) int { return 80 }
		before := buffer.String()
		out.Erase()
		if buffer.String() != before {
			t.Fatalf("Erase wrote %q after resize", strings.TrimPrefix(buffer.String(), before))
		}
	})
}

const sampleInlineBase16TOML = `[base16]
name = "Inline Scheme"
author = "Bob"
base00 = "#1e1e2e"
base01 = "#181825"
base02 = "#313244"
base03 = "#45475a"
base04 = "#585b70"
base05 = "#cdd6f4"
base06 = "#f5e0dc"
base07 = "#b4befe"
base08 = "#f38ba8"
base09 = "#fab387"
base0A = "#f9e2af"
base0B = "#a6e3a1"
base0C = "#94e2d5"
base0D = "#89b4fa"
base0E = "#cba6f7"
base0F = "#f2cdcd"
`

const sampleLocalThemeYAML = `system: "base16"
name: "Custom Dark"
author: "Alice"
variant: "dark"
palette:
  base00: "#101112"
  base01: "#1a1b1c"
  base02: "#2a2b2c"
  base03: "#4a4b4c"
  base04: "#8a8b8c"
  base05: "#dadbdc"
  base06: "#eaebec"
  base07: "#fafbfc"
  base08: "#e06c75"
  base09: "#d19a66"
  base0A: "#e5c07b"
  base0B: "#98c379"
  base0C: "#56b6c2"
  base0D: "#61afef"
  base0E: "#c678dd"
  base0F: "#be5046"
`

func TestLoadConfigBase16ThemePrecedenceAndColorTokens(t *testing.T) {
	workDir := t.TempDir()
	schemeFile := filepath.Join(workDir, "local-theme.yaml")
	if err := os.WriteFile(schemeFile, []byte(sampleLocalThemeYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("inline [base16] activates automatically when ui.theme is unset", func(t *testing.T) {
		got, err := loadConfigWithTestEnv(t, sampleInlineBase16TOML+`
[colors]
heading = { fg = "base0E", bold = true }
`, nil, FlagSettings{})
		if err != nil {
			t.Fatalf("loadConfig error = %v", err)
		}
		if got.UI.Base16 == nil || got.UI.Theme != ThemeBase16 {
			t.Fatalf("expected UI.Base16 to auto-activate with theme=%q, got theme=%q base16=%v", ThemeBase16, got.UI.Theme, got.UI.Base16)
		}
		if got.UI.Base16.Hex(0x0D) != "#89b4fa" {
			t.Fatalf("base0D = %q, want #89b4fa", got.UI.Base16.Hex(0x0D))
		}
		wantHeading := color.RGBA{R: 0xcb, G: 0xa6, B: 0xf7, A: 0xff}
		if got.UI.Colors["heading"].Fg.Color != wantHeading {
			t.Fatalf("heading fg = %v, want %v (base0E)", got.UI.Colors["heading"].Fg.Color, wantHeading)
		}
		if got.Templates.Base16 == nil || got.Templates.Colors["heading"].FG != "#cba6f7" {
			t.Fatalf("template colors did not resolve base0E: %+v", got.Templates.Colors["heading"])
		}
	})

	t.Run("explicit --theme default bypasses inline [base16]", func(t *testing.T) {
		got, err := loadConfigWithTestEnv(t, sampleInlineBase16TOML, nil, FlagSettings{Theme: "default", ThemeSet: true})
		if err != nil {
			t.Fatalf("loadConfig error = %v", err)
		}
		if got.UI.Base16 != nil || got.UI.Theme != ThemeDefault {
			t.Fatalf("expected default theme with nil Base16, got theme=%q base16=%v", got.UI.Theme, got.UI.Base16)
		}
	})

	t.Run("env and flag precedence over config file", func(t *testing.T) {
		cfg := "[ui]\ntheme = \"nord\"\n"
		got, err := loadConfigWithTestEnv(t, cfg, map[string]string{
			"TG_UI_THEME": "dracula",
			"TG_THEME":    "gruvbox-dark-hard",
		}, FlagSettings{})
		if err != nil {
			t.Fatalf("loadConfig error = %v", err)
		}
		if got.UI.Theme != "gruvbox-dark-hard" || got.UI.Base16 == nil || got.UI.Base16.Hex(0x08) != "#fb4934" {
			t.Fatalf("unexpected theme from TG_THEME: theme=%q base16=%+v", got.UI.Theme, got.UI.Base16)
		}

		gotFlag, err := loadConfigWithTestEnv(t, cfg, map[string]string{"TG_THEME": "dracula"}, FlagSettings{
			WorkingDirectory: workDir,
			Theme:            "./local-theme.yaml",
			ThemeSet:         true,
		})
		if err != nil {
			t.Fatalf("loadConfig --theme path error = %v", err)
		}
		if gotFlag.UI.Base16 == nil || gotFlag.UI.Base16.Name != "Custom Dark" {
			t.Fatalf("unexpected theme from file path: %+v", gotFlag.UI.Base16)
		}
	})

	t.Run("validation errors and JSON deferral", func(t *testing.T) {
		if _, err := loadConfigWithTestEnv(t, "[ui]\ntheme = \"nonexistent-theme\"\n", nil, FlagSettings{}); err == nil || !strings.Contains(err.Error(), "unknown ui.theme") {
			t.Fatalf("expected unknown ui.theme error, got %v", err)
		}
		if _, err := loadConfigWithTestEnv(t, "[ui]\ntheme = \"base16\"\n", nil, FlagSettings{}); err == nil || !strings.Contains(err.Error(), "requires a [base16]") {
			t.Fatalf("expected missing [base16] error, got %v", err)
		}
		if _, err := loadConfigWithTestEnv(t, "[colors]\nheading = \"base0D\"\n", nil, FlagSettings{}); err == nil || !strings.Contains(err.Error(), "requires a base16 theme") {
			t.Fatalf("expected base0D requires base16 theme error, got %v", err)
		}
		if _, err := loadConfigWithTestEnv(t, "[ui]\ntheme = \"nonexistent-theme\"\n", nil, FlagSettings{JSONOutput: true}); err != nil {
			t.Fatalf("--json should defer theme errors, got %v", err)
		}
		if _, err := loadConfigWithTestEnv(t, "[ui]\ntheme = 42\n", nil, FlagSettings{JSONOutput: true}); err != nil {
			t.Fatalf("--json should defer non-string ui.theme errors, got %v", err)
		}
		if _, err := loadConfigWithTestEnv(t, "[ui]\ntheme = 42\n", nil, FlagSettings{MarkdownOutput: true}); err != nil {
			t.Fatalf("--markdown should defer non-string ui.theme errors, got %v", err)
		}
	})

	t.Run("nested [base16.palette], case-insensitive slot overrides, and scalar base16 bypass", func(t *testing.T) {
		nestedPaletteCfg := `[base16]
name = "Nested Palette"
[base16.palette]
base00 = "#1e1e2e"
base01 = "#181825"
base02 = "#313244"
base03 = "#45475a"
base04 = "#585b70"
base05 = "#cdd6f4"
base06 = "#f5e0dc"
base07 = "#b4befe"
base08 = "#f38ba8"
base09 = "#fab387"
base0a = "#f9e2af"
base0b = "#a6e3a1"
base0c = "#94e2d5"
base0d = "#111111"
base0e = "#cba6f7"
base0f = "#f2cdcd"
`
		got, err := loadConfigWithTestEnv(t, nestedPaletteCfg, nil, FlagSettings{
			ConfigOverrides: []string{`base16.palette.base0D="#abcdef"`},
		})
		if err != nil {
			t.Fatalf("nested [base16.palette] loadConfig error = %v", err)
		}
		if got.UI.Base16 == nil || got.UI.Base16.Hex(0x0D) != "#abcdef" {
			t.Fatalf("base0D override = %+v, want #abcdef", got.UI.Base16)
		}

		// Flat --config-set overrides nested [base16.palette] slot, and nested --config-set overrides flat [base16] slot.
		gotCross, err := loadConfigWithTestEnv(t, nestedPaletteCfg, nil, FlagSettings{
			ConfigOverrides: []string{`base16.base0D="#abcdef"`},
		})
		if err != nil {
			t.Fatalf("flat override over nested [base16.palette] error = %v", err)
		}
		if gotCross.UI.Base16 == nil || gotCross.UI.Base16.Hex(0x0D) != "#abcdef" {
			t.Fatalf("cross-layout base0D override = %+v, want #abcdef", gotCross.UI.Base16)
		}

		// Lowercase base0d in primary config overridden by uppercase base0D in --config-set.
		flatLower := strings.Replace(sampleInlineBase16TOML, `base0D = "#89b4fa"`, `base0d = "#111111"`, 1)
		gotFlat, err := loadConfigWithTestEnv(t, flatLower, nil, FlagSettings{
			ConfigOverrides: []string{`base16.base0D="#abcdef"`},
		})
		if err != nil {
			t.Fatalf("case-insensitive override error = %v", err)
		}
		if gotFlat.UI.Base16 == nil || gotFlat.UI.Base16.Hex(0x0D) != "#abcdef" {
			t.Fatalf("flat base0D override = %+v, want #abcdef", gotFlat.UI.Base16)
		}

		gotNestedOverFlat, err := loadConfigWithTestEnv(t, flatLower, nil, FlagSettings{
			ConfigOverrides: []string{`base16.palette.base0D="#123456"`},
		})
		if err != nil {
			t.Fatalf("nested override over flat [base16] error = %v", err)
		}
		if gotNestedOverFlat.UI.Base16 == nil || gotNestedOverFlat.UI.Base16.Hex(0x0D) != "#123456" {
			t.Fatalf("nested over flat base0D override = %+v, want #123456", gotNestedOverFlat.UI.Base16)
		}

		// Whole-table base16.palette override (including whitespace-padded quoted keys) followed by flat base16.base0D override honors strict order.
		gotWholeThenFlat, err := loadConfigWithTestEnv(t, sampleInlineBase16TOML, nil, FlagSettings{
			ConfigOverrides: []string{`base16.palette={"base0D "="#111111"}`, `base16.base0D="#222222"`},
		})
		if err != nil {
			t.Fatalf("whole-table then flat override error = %v", err)
		}
		if gotWholeThenFlat.UI.Base16 == nil || gotWholeThenFlat.UI.Base16.Hex(0x0D) != "#222222" {
			t.Fatalf("whole-table then flat base0D = %+v, want #222222", gotWholeThenFlat.UI.Base16)
		}

		// Whitespace-padded quoted slot key in primary config is overridden by a later layer.
		quotedFlat := strings.Replace(sampleInlineBase16TOML, `base0D = "#89b4fa"`, `"base0D " = "#111111"`, 1)
		gotQuotedOverride, err := loadConfigWithTestEnv(t, quotedFlat, nil, FlagSettings{
			ConfigOverrides: []string{`base16.base0D="#333333"`},
		})
		if err != nil {
			t.Fatalf("quoted slot key override error = %v", err)
		}
		if gotQuotedOverride.UI.Base16 == nil || gotQuotedOverride.UI.Base16.Hex(0x0D) != "#333333" {
			t.Fatalf("quoted slot key base0D = %+v, want #333333", gotQuotedOverride.UI.Base16)
		}

		// Lower-priority `palette = false` is cleared by a higher-priority file with a valid [base16.palette].
		validOverrideFile := filepath.Join(workDir, "valid-nested-palette.toml")
		if writeErr := os.WriteFile(validOverrideFile, []byte(nestedPaletteCfg), 0o600); writeErr != nil {
			t.Fatal(writeErr)
		}
		gotClearedPalette, err := loadConfigWithTestEnv(t, "[base16]\npalette = false\n", nil, FlagSettings{
			ConfigFiles: []string{validOverrideFile},
		})
		if err != nil {
			t.Fatalf("higher-priority [base16.palette] over palette=false error = %v", err)
		}
		if gotClearedPalette.UI.Base16 == nil || gotClearedPalette.UI.Base16.Hex(0x0D) != "#111111" {
			t.Fatalf("cleared palette base0D = %+v, want #111111", gotClearedPalette.UI.Base16)
		}

		// Scalar base16 = false does not block an explicit --theme nord.
		gotNord, err := loadConfigWithTestEnv(t, "base16 = false\n", nil, FlagSettings{Theme: "nord", ThemeSet: true})
		if err != nil {
			t.Fatalf("base16=false with --theme nord error = %v", err)
		}
		if gotNord.UI.Theme != "nord" || gotNord.UI.Base16 == nil || gotNord.UI.Base16.Slug != "nord" {
			t.Fatalf("unexpected nord config: %+v", gotNord.UI)
		}
	})

	t.Run("LoadTemplateConfig honors TG_UI_THEME and TG_THEME and overrides invalid file ui.theme", func(t *testing.T) {
		cfgPath := filepath.Join(workDir, "tpl-colors.toml")
		if err := os.WriteFile(cfgPath, []byte("[ui]\ntheme = 42\n[colors]\nheading = \"base0D\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("TG_UI_THEME", "dracula")
		t.Setenv("TG_THEME", "nord")
		tplCfg, err := LoadTemplateConfig(cfgPath)
		if err != nil {
			t.Fatalf("LoadTemplateConfig error = %v", err)
		}
		if tplCfg.Base16 == nil || tplCfg.Base16.Slug != "nord" || tplCfg.Colors["heading"].FG != "#81a1c1" {
			t.Fatalf("LoadTemplateConfig = %+v, want nord base0D (#81a1c1)", tplCfg)
		}
	})
}

func TestBase16ThemeAppliedToUIThemeMarkdownAndTemplates(t *testing.T) {
	mocha, ok := base16.LookupPreset("catppuccin-mocha")
	if !ok {
		t.Fatal("missing built-in catppuccin-mocha preset")
	}
	latte, ok := base16.LookupPreset("catppuccin-latte")
	if !ok {
		t.Fatal("missing built-in catppuccin-latte preset")
	}

	caps := TerminalCaps{Interactive: true, ColorEnabled: true, DarkBackground: true, Width: 80}
	prev := SetTerminalConfig(DefaultTerminalConfig())
	t.Cleanup(func() { SetTerminalConfig(prev) })

	defaultTheme := NewTheme(caps)

	SetTerminalConfig(TerminalConfig{
		Color:  ColorAlways,
		Theme:  mocha.Slug,
		Base16: &mocha,
	})
	mochaTheme := NewTheme(caps)

	if mochaTheme.AccentColor != mocha.Color(0x0D) {
		t.Errorf("AccentColor = %v, want %v", mochaTheme.AccentColor, mocha.Color(0x0D))
	}
	if mochaTheme.OpenColor != mocha.Color(0x0B) {
		t.Errorf("OpenColor = %v, want %v", mochaTheme.OpenColor, mocha.Color(0x0B))
	}
	if mochaTheme.closedColor != mocha.Color(0x08) {
		t.Errorf("closedColor = %v, want %v", mochaTheme.closedColor, mocha.Color(0x08))
	}
	if mochaTheme.MergedColor != mocha.Color(0x0E) {
		t.Errorf("MergedColor = %v, want %v", mochaTheme.MergedColor, mocha.Color(0x0E))
	}
	if mochaTheme.DraftColor != mocha.Color(0x0A) {
		t.Errorf("DraftColor = %v, want %v", mochaTheme.DraftColor, mocha.Color(0x0A))
	}
	if mochaTheme.Identifier.Render("#42") == defaultTheme.Identifier.Render("#42") {
		t.Error("Base16 identifier styling did not differ from default theme")
	}
	if mochaTheme.WorkflowColor("build") == defaultTheme.WorkflowColor("build") {
		t.Error("Base16 workflow color did not differ from default ANSI workflow color")
	}

	var mdBuf bytes.Buffer
	RenderMarkdownWithCaps(&mdBuf, "# Heading\n\nSome `inline` code and [link](https://tangled.org).\n\n```go\nfunc main() {}\n```\n", caps)
	if !strings.Contains(mdBuf.String(), "\x1b[") || !strings.Contains(mdBuf.String(), "Heading") {
		t.Fatalf("unexpected Base16 rendered markdown: %q", mdBuf.String())
	}

	SetTerminalConfig(TerminalConfig{
		Color:  ColorAlways,
		Theme:  latte.Slug,
		Base16: &latte,
	})
	latteTheme := NewTheme(caps)
	if latteTheme.AccentColor != latte.Color(0x0D) {
		t.Errorf("latte AccentColor = %v, want %v", latteTheme.AccentColor, latte.Color(0x0D))
	}
	if latteTheme.Heading.Render("Title") == mochaTheme.Heading.Render("Title") {
		t.Error("latte and mocha headings should differ")
	}

	pal := buildTemplatePalette(map[string]template.StyleSpec{
		"heading": {FG: mocha.Hex(0x0E)},
	}, &mocha)
	doc := template.TextStyled("open").Labelled([]string{"state", "open"}).
		AppendString(" ").
		Append(template.TextStyled("title").Labelled([]string{"heading"}))
	rendered := template.Render(doc, pal, template.RenderOptions{Color: true})
	if !strings.Contains(rendered, "38;2;166;227;161") {
		t.Errorf("expected base0B RGB in template output, got %q", rendered)
	}
	if !strings.Contains(rendered, "38;2;203;166;247") {
		t.Errorf("expected [colors] override RGB in template output, got %q", rendered)
	}
}

func TestReadmeAnimationPolicy(t *testing.T) {
	fakeTerminal(t, 80, 30)
	for _, tc := range []struct {
		mode            graphicsMode
		term            string
		images, animate bool
	}{
		{GraphicsAuto, "xterm-kitty", true, true},
		{GraphicsAuto, "xterm-ghostty", true, false},
		{GraphicsAuto, "xterm-256color", false, false},
		{graphicsKitty, "xterm-256color", true, true},
		{graphicsStatic, "xterm-kitty", true, false},
		{graphicsStatic, "xterm-256color", false, false},
		{GraphicsNone, "xterm-kitty", false, false},
	} {
		t.Run(string(tc.mode)+"/"+tc.term, func(t *testing.T) {
			LookupEnv = func(key string) (string, bool) {
				if key == "TERM" {
					return tc.term, true
				}
				return "", false
			}
			cfg := DefaultTerminalConfig()
			cfg.Graphics = tc.mode
			old := SetTerminalConfig(cfg)
			t.Cleanup(func() { SetTerminalConfig(old) })
			caps := DetectTerminalCaps(io.Discard)
			if caps.graphicsEnabled != tc.images || animateReadmeGIFs() != tc.animate {
				t.Fatalf("images=%v, animation=%v", caps.graphicsEnabled, animateReadmeGIFs())
			}
		})
	}
}

func TestGhosttyReadmeAnimation(t *testing.T) {
	fakeTerminal(t, 80, 30)
	old := SetTerminalConfig(DefaultTerminalConfig())
	t.Cleanup(func() { SetTerminalConfig(old) })
	for _, tc := range []struct {
		term, program, version string
		animate                bool
	}{
		{"xterm-ghostty", "ghostty", "1.3.9", false},
		{"xterm-ghostty", "ghostty", "1.4.0", true},
		{"xterm-256color", "ghostty", "1.10.0", true},
		{"xterm-ghostty", "", "1.4.1", true},
		{"xterm-ghostty", "ghostty", "unknown", false},
		{"xterm-ghostty", "other", "2.0.0", false},
	} {
		env := map[string]string{"TERM": tc.term, "TERM_PROGRAM": tc.program, "TERM_PROGRAM_VERSION": tc.version}
		LookupEnv = func(key string) (string, bool) { v, ok := env[key]; return v, ok }
		if !DetectTerminalCaps(io.Discard).graphicsEnabled || animateReadmeGIFs() != tc.animate {
			t.Errorf("expected images with animation=%v for %v", tc.animate, env)
		}
	}
}

func TestThemeListTerminal(t *testing.T) {
	fakeTerminal(t, 80, 24)
	prev := SetTerminalConfig(DefaultTerminalConfig())
	t.Cleanup(func() { SetTerminalConfig(prev) })
	nord, _ := base16.LookupPreset("nord")
	dracula, _ := base16.LookupPreset("dracula")
	result := &backend.ThemeListResult{
		ActiveTheme: "NORD", ThemesDir: "/tmp/themes",
		Items: []backend.ThemeInfo{
			{Slug: "default", Variant: "adaptive", Source: "built-in"},
			{Slug: "base16", Variant: "dark", Source: "config", Palette: nord.HexSlice()},
			{Slug: "雪", Variant: "light", Source: "user", Path: "/tmp/themes/雪.yml", Palette: nord.HexSlice()},
			{Slug: "nord", Variant: "dark", Source: "user (overrides built-in)", Path: "/tmp/themes/nord.yml", Palette: dracula.HexSlice()},
		},
	}
	var out strings.Builder
	renderThemeListHuman(&out, result)
	lines := strings.Split(ansi.Strip(out.String()), "\n")
	want := []string{
		"",
		"  THEME           VARIANT   PREVIEW",
		strings.Repeat("─", 47),
		"  default         adaptive  —",
		"  base16  inline  dark      ■ ■ ■ ■ ■ ■ ■ ■ ■ ■",
		"  雪  user        light     ■ ■ ■ ■ ■ ■ ■ ■ ■ ■",
		"✓ nord  override  dark      ■ ■ ■ ■ ■ ■ ■ ■ ■ ■",
		"",
		"Themes dir: /tmp/themes",
		"",
	}
	if !slices.Equal(lines, want) {
		t.Fatalf("unexpected table:\n%s", strings.Join(lines, "\n"))
	}
	raw := strings.Split(out.String(), "\n")
	for _, tc := range []struct {
		line    int
		palette base16.Palette
	}{{5, nord}, {6, dracula}} {
		for _, slot := range []int{0x08, 0x05, 0x00} {
			sample := lipgloss.NewStyle().Foreground(tc.palette.Color(slot)).Render("■")
			if !strings.Contains(raw[tc.line], sample) {
				t.Errorf("missing base%02X in %q", slot, raw[tc.line])
			}
		}
	}
}

func TestThemeListNarrow(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	const slug = "tokyo-night-terminal-light"
	result := buildThemeListResult(Settings{UI: TerminalConfig{Theme: slug}})
	for _, tc := range []struct {
		width, samples int
	}{{28, 0}, {32, 0}, {38, 0}, {46, 0}, {47, 4}, {58, 4}, {59, 10}, {120, 10}} {
		theme := NewTheme(TerminalCaps{Width: tc.width, ColorEnabled: true})
		got := ansi.Strip(formatThemeTable(result, theme))
		if !strings.Contains(got, "✓ "+slug) || strings.Count(got, "✓") != 1 || strings.Contains(got, "…") {
			t.Errorf("width %d lost selection or slug:\n%s", tc.width, got)
		}
		if strings.Count(got, "■") != tc.samples*(len(result.Items)-1) || strings.Contains(got, "PREVIEW") != (tc.samples > 0) {
			t.Errorf("width %d: wrong previews:\n%s", tc.width, got)
		}
		for line := range strings.Lines(got) {
			if lipgloss.Width(line) > tc.width {
				t.Errorf("line exceeds %d cells: %q", tc.width, line)
			}
		}
	}
}

func TestThemeListNoColor(t *testing.T) {
	fakeTerminal(t, 80, 24)
	t.Setenv("NO_COLOR", "1")
	LookupEnv = os.LookupEnv
	prev := SetTerminalConfig(DefaultTerminalConfig())
	t.Cleanup(func() { SetTerminalConfig(prev) })
	result := &backend.ThemeListResult{
		ActiveTheme: "default", ThemesDir: "/tmp/themes",
		Items: []backend.ThemeInfo{
			{Slug: "default", Variant: "adaptive", Name: "Default (adaptive light/dark)", Source: "built-in"},
			{Slug: "snow\x1b[31mfall", Variant: "light", Name: "Snow\nFall", Source: "config"},
		},
	}
	var out strings.Builder
	renderThemeListHuman(&out, result)
	got := out.String()
	for _, want := range []string{"NAME", "✓ default", "  snowfall", "Snow Fall", "adaptive"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	for _, unwanted := range []string{"\x1b", "■", "built-in", "Themes dir", "PREVIEW"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("unexpected %q in %q", unwanted, got)
		}
	}
}
