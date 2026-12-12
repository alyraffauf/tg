package cli

import (
	"bytes"
	"errors"
	"image/color"
	"io"
	"os"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/alyraffauf/tg/internal/app"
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
	theme := newTheme(terminalCaps{interactive: true, colorEnabled: true, darkBackground: true})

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

func TestColorPolicyHonorsNoColorAndDumbTerm(t *testing.T) {
	origTerm := isTerminal
	origWidth := terminalWidth
	t.Cleanup(func() {
		isTerminal = origTerm
		terminalWidth = origWidth
	})
	isTerminal = func(io.Writer) bool { return true }
	terminalWidth = func(io.Writer) int { return 80 }

	t.Run("NO_COLOR suppresses ANSI escapes", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		t.Setenv("TERM", "xterm-256color")

		var errBuf bytes.Buffer
		renderError(&errBuf, errors.New("boom"))
		if strings.Contains(errBuf.String(), "\x1b[") {
			t.Fatalf("renderError emitted ANSI with NO_COLOR: %q", errBuf.String())
		}

		var authBuf bytes.Buffer
		renderAuthStatus(&authBuf, &app.AuthStatusResult{
			Authenticated: true,
			Status:        app.SessionStatusActive,
			Handle:        "aly.codes",
		})
		if strings.Contains(authBuf.String(), "\x1b[") {
			t.Fatalf("renderAuthStatus emitted ANSI with NO_COLOR: %q", authBuf.String())
		}

		var listBuf bytes.Buffer
		renderList(&listBuf, []app.Item{{
			Rkey:   "42",
			Title:  "Support light themes",
			State:  "open",
			Author: app.Author{Handle: "aly.codes"},
			Labels: []app.Label{{Name: "bug", Color: "#EF4444"}},
		}}, "empty")
		if strings.Contains(listBuf.String(), "\x1b[") {
			t.Fatalf("renderList emitted ANSI with NO_COLOR: %q", listBuf.String())
		}
		if !strings.Contains(listBuf.String(), "open") || !strings.Contains(listBuf.String(), "bug") {
			t.Fatalf("renderList dropped content under NO_COLOR:\n%s", listBuf.String())
		}
	})

	t.Run("empty NO_COLOR does not disable color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		t.Setenv("TERM", "xterm-256color")

		caps := detectTerminalCaps(&bytes.Buffer{})
		if !caps.colorEnabled {
			t.Fatal("empty NO_COLOR should leave colors enabled")
		}
	})

	t.Run("TERM=dumb disables color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		t.Setenv("TERM", "dumb")

		caps := detectTerminalCaps(&bytes.Buffer{})
		if caps.colorEnabled {
			t.Fatal("TERM=dumb should disable colors")
		}
	})
}

func TestLightAndDarkThemesDiffer(t *testing.T) {
	dark := newTheme(terminalCaps{interactive: true, colorEnabled: true, darkBackground: true})
	light := newTheme(terminalCaps{interactive: true, colorEnabled: true, darkBackground: false})

	if dark.renderStateIndicator("open") == light.renderStateIndicator("open") {
		t.Fatal("dark and light state indicator styles should adapt to terminal background")
	}
	if dark.identifier.Render("42") == light.identifier.Render("42") {
		t.Fatal("dark and light identifier styles should adapt to terminal background")
	}
}

func TestRenderLabelBadgesRespectsBudgetAndFallbacks(t *testing.T) {
	theme := newTheme(terminalCaps{interactive: true, colorEnabled: true, darkBackground: true})

	labels := []app.Label{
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
		rendered := theme.renderLabelBadges([]app.Label{{URI: "at://did:plc:repo/org.tangled.label.definition/very-long-deleted-label"}}, budget)
		if got := lipgloss.Width(rendered); got > budget {
			t.Fatalf("badge width = %d, want <= %d: %q", got, budget, rendered)
		}
		if !strings.Contains(rendered, "…") {
			t.Fatalf("expected ellipsis truncation, got %q", rendered)
		}
	})

	t.Run("missing color falls back to neutral badge", func(t *testing.T) {
		rendered := theme.renderLabelBadge(app.Label{Name: "triage"}, 0)
		if !strings.Contains(rendered, "\x1b[") || !strings.Contains(rendered, "triage") {
			t.Fatalf("unexpected fallback badge: %q", rendered)
		}
	})

	t.Run("exact fit includes overflow badge", func(t *testing.T) {
		twoLong := []app.Label{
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
			got := truncateDisplayWidth(tt.input, tt.maxWidth)
			if strings.ContainsAny(got, "\t\r\n") {
				t.Errorf("truncateDisplayWidth(%q, %d) kept control whitespace: %q", tt.input, tt.maxWidth, got)
			}
			if w := lipgloss.Width(got); w > tt.maxWidth {
				t.Errorf("truncateDisplayWidth(%q, %d) = %q (width %d > %d)", tt.input, tt.maxWidth, got, w, tt.maxWidth)
			}
		})
	}
}

func TestBackgroundProbeCachedAndSkippedForJSONAndWarnings(t *testing.T) {
	origTerm := isTerminal
	origProbe := hasDarkBackground
	origProfile := detectColorProfile
	t.Cleanup(func() {
		isTerminal = origTerm
		hasDarkBackground = origProbe
		detectColorProfile = origProfile
		resetTerminalCaches()
	})
	resetTerminalCaches()

	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("COLORFGBG", "")

	tmpFile, err := os.CreateTemp(t.TempDir(), "tty-sim")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tmpFile.Close() })

	isTerminal = func(w io.Writer) bool { return w == tmpFile || w == os.Stdin }
	detectColorProfile = func(*os.File) colorprofile.Profile { return colorprofile.TrueColor }

	probes := 0
	hasDarkBackground = func(_, _ *os.File) bool {
		probes++
		return true
	}

	// Empty warnings must never run the OSC 11 background probe.
	renderRecordWarnings(tmpFile, nil)
	renderWarnings(tmpFile, nil)
	if probes != 0 {
		t.Fatalf("expected 0 background probes for empty warnings, got %d", probes)
	}

	// Multi-row pipeline list should probe at most once across all rows.
	renderPipelineList(tmpFile, []app.Pipeline{
		{ID: "p1", Commit: "abcdef1234", Workflows: []app.PipelineWorkflow{{Status: "success"}}},
		{ID: "p2", Commit: "1234abcdef", Workflows: []app.PipelineWorkflow{{Status: "failed"}}},
		{ID: "p3", Commit: "9999abcdef", Workflows: []app.PipelineWorkflow{{Status: "running"}}},
	})
	if probes != 1 {
		t.Fatalf("expected 1 cached background probe across multi-row pipeline list, got %d", probes)
	}

	// COLORFGBG bypasses probing completely.
	resetTerminalCaches()
	probes = 0
	t.Setenv("COLORFGBG", "0;15")
	caps := detectTerminalCaps(tmpFile)
	if probes != 0 {
		t.Fatalf("expected 0 probes when COLORFGBG is set, got %d", probes)
	}
	if caps.darkBackground {
		t.Fatal("COLORFGBG=0;15 should detect light background")
	}
}

func resetTerminalCaches() {
	terminalCacheMu.Lock()
	defer terminalCacheMu.Unlock()
	clear(darkBackgroundCache)
	clear(colorProfileCache)
}
