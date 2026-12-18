package cli

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/alyraffauf/tg/internal/app"
)

func TestLoadConfigTerminalUIPrecedence(t *testing.T) {
	tests := []struct {
		name           string
		cfg            string
		env            map[string]string
		flags          flagSettings
		wantColor      colorMode
		wantHyperlinks hyperlinksMode
		wantGraphics   graphicsMode
	}{
		{
			name:           "defaults",
			wantColor:      colorAuto,
			wantHyperlinks: hyperlinksAuto,
			wantGraphics:   graphicsAuto,
		},
		{
			name: "config file [ui] section",
			cfg: `[ui]
color = "always"
hyperlinks = "never"
graphics = "kitty"
`,
			wantColor:      colorAlways,
			wantHyperlinks: hyperlinksNever,
			wantGraphics:   graphicsKitty,
		},
		{
			name: "TG_UI_* env overrides config file",
			cfg: `[ui]
color = "always"
hyperlinks = "always"
graphics = "kitty"
`,
			env: map[string]string{
				"TG_UI_COLOR":      "never",
				"TG_UI_HYPERLINKS": "never",
				"TG_UI_GRAPHICS":   "none",
			},
			wantColor:      colorNever,
			wantHyperlinks: hyperlinksNever,
			wantGraphics:   graphicsNone,
		},
		{
			name: "short TG_* env overrides TG_UI_* and config file",
			cfg: `[ui]
color = "never"
hyperlinks = "never"
graphics = "none"
`,
			env: map[string]string{
				"TG_UI_COLOR":      "never",
				"TG_COLOR":         "always",
				"TG_UI_HYPERLINKS": "never",
				"TG_HYPERLINKS":    "always",
				"TG_UI_GRAPHICS":   "none",
				"TG_GRAPHICS":      "kitty",
			},
			wantColor:      colorAlways,
			wantHyperlinks: hyperlinksAlways,
			wantGraphics:   graphicsKitty,
		},
		{
			name: "flags override env and config",
			cfg: `[ui]
color = "always"
hyperlinks = "always"
graphics = "kitty"
`,
			env: map[string]string{
				"TG_COLOR":      "always",
				"TG_HYPERLINKS": "always",
				"TG_GRAPHICS":   "kitty",
			},
			flags: flagSettings{
				Color: "never", ColorSet: true,
				Hyperlinks: "never", HyperlinksSet: true,
				Graphics: "none", GraphicsSet: true,
			},
			wantColor:      colorNever,
			wantHyperlinks: hyperlinksNever,
			wantGraphics:   graphicsNone,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			xdg := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", xdg)
			for _, key := range []string{"TG_COLOR", "TG_UI_COLOR", "TG_HYPERLINKS", "TG_UI_HYPERLINKS", "TG_GRAPHICS", "TG_UI_GRAPHICS"} {
				t.Setenv(key, "")
			}
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			if tt.cfg != "" {
				dir := filepath.Join(xdg, "tg")
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(tt.cfg), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			got, err := loadConfig(tt.flags)
			if err != nil {
				t.Fatalf("loadConfig() error = %v", err)
			}
			if got.UI.Color != tt.wantColor {
				t.Errorf("UI.Color = %q, want %q", got.UI.Color, tt.wantColor)
			}
			if got.UI.Hyperlinks != tt.wantHyperlinks {
				t.Errorf("UI.Hyperlinks = %q, want %q", got.UI.Hyperlinks, tt.wantHyperlinks)
			}
			if got.UI.Graphics != tt.wantGraphics {
				t.Errorf("UI.Graphics = %q, want %q", got.UI.Graphics, tt.wantGraphics)
			}
		})
	}
}

func TestLoadConfigRejectsInvalidTerminalUISettings(t *testing.T) {
	tests := []struct {
		name    string
		cfg     string
		flags   flagSettings
		wantErr string
	}{
		{
			name:    "invalid ui.color",
			cfg:     "[ui]\ncolor = \"sometimes\"\n",
			wantErr: "ui.color",
		},
		{
			name:    "invalid ui.hyperlinks",
			cfg:     "[ui]\nhyperlinks = \"maybe\"\n",
			wantErr: "ui.hyperlinks",
		},
		{
			name:    "invalid ui.graphics",
			cfg:     "[ui]\ngraphics = \"sixel\"\n",
			wantErr: "ui.graphics",
		},
		{
			name:    "invalid --color flag",
			flags:   flagSettings{Color: "neon", ColorSet: true},
			wantErr: "ui.color",
		},
		{
			name:    "non-table colors section",
			cfg:     "colors = \"red\"\n",
			wantErr: "colors",
		},
		{
			name:    "empty style key",
			cfg:     "[colors]\n\"\" = \"red\"\n",
			wantErr: "key must not be empty",
		},
		{
			name:    "invalid color on custom template label key",
			cfg:     "[colors]\ncustom_tag = \"chartreuse\"\n",
			wantErr: "not a valid color",
		},
		{
			name:    "invalid color name",
			cfg:     "[colors]\nheading = \"chartreuse\"\n",
			wantErr: "not a valid color",
		},
		{
			name:    "out of range ansi-color",
			cfg:     "[colors]\nheading = \"ansi-color-256\"\n",
			wantErr: "not a valid color",
		},
		{
			name:    "unknown style table attribute",
			cfg:     "[colors]\nheading = { blink = true }\n",
			wantErr: "unknown style attribute",
		},
		{
			name:    "non-bool bold attribute",
			cfg:     "[colors]\nheading = { bold = \"yes\" }\n",
			wantErr: "expected a boolean",
		},
		{
			name:    "non-string fg attribute",
			cfg:     "[colors]\nheading = { fg = 42 }\n",
			wantErr: "expected a color string",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			xdg := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", xdg)
			for _, key := range []string{"TG_COLOR", "TG_UI_COLOR", "TG_HYPERLINKS", "TG_UI_HYPERLINKS", "TG_GRAPHICS", "TG_UI_GRAPHICS"} {
				t.Setenv(key, "")
			}
			if tt.cfg != "" {
				dir := filepath.Join(xdg, "tg")
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(tt.cfg), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			if _, err := loadConfig(tt.flags); err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("loadConfig() error = %v, want substring %q", err, tt.wantErr)
			}
		})
	}
}

func TestParseConfigColorFormats(t *testing.T) {
	valid := []string{
		"default",
		"#f0a",
		"#3FB950",
		"ansi-color-0",
		"ansi-color-42",
		"ansi-color-255",
		"black",
		"red",
		"green",
		"yellow",
		"blue",
		"magenta",
		"cyan",
		"white",
		"bright black",
		"bright red",
		"bright green",
		"bright yellow",
		"bright blue",
		"bright magenta",
		"bright cyan",
		"bright white",
	}
	for _, raw := range valid {
		parsed, err := parseConfigColor(raw)
		if err != nil {
			t.Errorf("parseConfigColor(%q) unexpected error: %v", raw, err)
		}
		if !parsed.set {
			t.Errorf("parseConfigColor(%q) did not mark color as set", raw)
		}
	}

	invalid := []string{"", "ansi-color--1", "ansi-color-256", "ansi-color-abc", "#12345", "#zzzzzz", "purple", "bright purple"}
	for _, raw := range invalid {
		if _, err := parseConfigColor(raw); err == nil {
			t.Errorf("parseConfigColor(%q) succeeded, want error", raw)
		}
	}
}

func TestColorOverridesAppliedToTheme(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	dir := filepath.Join(xdg, "tg")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgContent := `[colors]
heading = { fg = "#ff00aa", bold = true, underline = true }
id = "cyan"
punct = { dim = true }
"state open" = { fg = "ansi-color-42", italic = true }
"status running" = { fg = "bright magenta", reverse = true }
"error heading" = { fg = "red", bg = "default", strikethrough = true }
"json key" = "yellow"
"diff added" = "bright green"
`
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(cfgContent), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadConfig(flagSettings{})
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}

	caps := terminalCaps{interactive: true, colorEnabled: true, darkBackground: true}
	prev := setTerminalConfig(defaultTerminalConfig())
	t.Cleanup(func() { setTerminalConfig(prev) })
	defaultTheme := newTheme(caps)

	setTerminalConfig(loaded.UI)
	customTheme := newTheme(caps)

	if customTheme.heading.Render("Title") == defaultTheme.heading.Render("Title") {
		t.Error("heading style override did not change rendered output")
	}
	if customTheme.identifier.Render("#42") == defaultTheme.identifier.Render("#42") {
		t.Error("id/identifier override did not change rendered output")
	}
	if customTheme.renderStateIndicator("open") == defaultTheme.renderStateIndicator("open") {
		t.Error("state open override did not change state indicator")
	}
	runStyle, ok := customTheme.workflowStatusStyle("running")
	if !ok {
		t.Fatal("missing workflowStatusStyle for running")
	}
	defaultRunStyle, _ := defaultTheme.workflowStatusStyle("running")
	if runStyle.Render("running") == defaultRunStyle.Render("running") {
		t.Error("status running override did not change rendered output")
	}
	if customTheme.error.Render("Error:") == defaultTheme.error.Render("Error:") {
		t.Error("error heading override did not change rendered output")
	}
	if customTheme.jsonKey.Render(`"k"`) == defaultTheme.jsonKey.Render(`"k"`) {
		t.Error("json key override did not change rendered output")
	}
	if customTheme.diffAdded.Render("+line") == defaultTheme.diffAdded.Render("+line") {
		t.Error("diff added override did not change rendered output")
	}
}

func TestColorModeAlwaysAndNeverPolicies(t *testing.T) {
	origTerm := isTerminal
	origWidth := terminalWidth
	origProfile := detectColorProfile
	prev := getTerminalConfig()
	t.Cleanup(func() {
		isTerminal = origTerm
		terminalWidth = origWidth
		detectColorProfile = origProfile
		setTerminalConfig(prev)
		resetTerminalCaches()
	})
	terminalWidth = func(io.Writer) int { return 80 }

	t.Run("color always forces ANSI on piped output and overrides NO_COLOR", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return false }
		t.Setenv("NO_COLOR", "1")
		t.Setenv("TERM", "dumb")
		setTerminalConfig(terminalConfig{Color: colorAlways})

		var errBuf bytes.Buffer
		renderError(&errBuf, errors.New("failed"))
		if !strings.Contains(errBuf.String(), "\x1b[") {
			t.Fatalf("color=always renderError missing ANSI: %q", errBuf.String())
		}

		var jsonBuf bytes.Buffer
		if err := renderJSON(&jsonBuf, map[string]string{"k": "v"}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(jsonBuf.String(), "\x1b[") {
			t.Fatalf("color=always renderJSON missing ANSI: %q", jsonBuf.String())
		}

		var listBuf bytes.Buffer
		renderList(&listBuf, []app.Item{{Rkey: "1", Title: "Hello", State: "open"}}, "No items.")
		if !strings.Contains(listBuf.String(), "\x1b[") {
			t.Fatalf("color=always renderList missing ANSI: %q", listBuf.String())
		}

		// File-backed pipe with NoTTY colorprofile must still emit ANSI under color=always.
		resetTerminalCaches()
		detectColorProfile = func(*os.File) colorprofile.Profile { return colorprofile.NoTTY }
		tmpFile, err := os.CreateTemp(t.TempDir(), "pipe-sim")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tmpFile.Close() })
		renderError(tmpFile, errors.New("piped"))
		raw, err := os.ReadFile(tmpFile.Name())
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), "\x1b[") {
			t.Fatalf("color=always on file pipe was stripped of ANSI: %q", string(raw))
		}
	})

	t.Run("color never suppresses ANSI even on TTY", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return true }
		t.Setenv("NO_COLOR", "")
		t.Setenv("TERM", "xterm-256color")
		setTerminalConfig(terminalConfig{Color: colorNever})

		var errBuf bytes.Buffer
		renderError(&errBuf, errors.New("failed"))
		if strings.Contains(errBuf.String(), "\x1b[") {
			t.Fatalf("color=never renderError emitted ANSI: %q", errBuf.String())
		}

		var jsonBuf bytes.Buffer
		if err := renderJSON(&jsonBuf, map[string]string{"k": "v"}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(jsonBuf.String(), "\x1b[") {
			t.Fatalf("color=never renderJSON emitted ANSI: %q", jsonBuf.String())
		}
	})
}

func TestHyperlinksModePoliciesAndValidation(t *testing.T) {
	origTerm := isTerminal
	prev := getTerminalConfig()
	t.Cleanup(func() {
		isTerminal = origTerm
		setTerminalConfig(prev)
	})

	const testURL = "https://tangled.org/aly.gg/tg"

	t.Run("hyperlinks always emits OSC 8 on pipe without SGR when color is never", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return false }
		setTerminalConfig(terminalConfig{Color: colorNever, Hyperlinks: hyperlinksAlways})

		theme := themeFor(&bytes.Buffer{})
		got := renderHyperlink(theme, testURL)
		if !strings.Contains(got, ansi.SetHyperlink(testURL)) {
			t.Fatalf("hyperlinks=always missing OSC 8 escape: %q", got)
		}
		if strings.Contains(got, "\x1b[") {
			t.Fatalf("color=never hyperlinks=always emitted SGR color escape: %q", got)
		}
		if ansi.Strip(got) != testURL {
			t.Fatalf("stripped hyperlink = %q, want %q", ansi.Strip(got), testURL)
		}
	})

	t.Run("hyperlinks never suppresses OSC 8 even on color TTY", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return true }
		t.Setenv("NO_COLOR", "")
		t.Setenv("TERM", "xterm-256color")
		setTerminalConfig(terminalConfig{Color: colorAuto, Hyperlinks: hyperlinksNever})

		theme := themeFor(&bytes.Buffer{})
		got := renderHyperlink(theme, testURL)
		if strings.Contains(got, "\x1b]8;") {
			t.Fatalf("hyperlinks=never emitted OSC 8 escape: %q", got)
		}
		if !strings.Contains(got, "\x1b[") {
			t.Fatalf("expected color styling to remain enabled when hyperlinks=never: %q", got)
		}
	})

	t.Run("non-http or control-char URLs are never wrapped in OSC 8", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return true }
		setTerminalConfig(terminalConfig{Color: colorNever, Hyperlinks: hyperlinksAlways})
		theme := themeFor(&bytes.Buffer{})
		for _, bad := range []string{"javascript:alert(1)", "file:///etc/passwd", "https://example.com/\x07bad"} {
			if got := renderHyperlink(theme, bad); strings.Contains(got, "\x1b]8;") {
				t.Errorf("renderHyperlink(%q) emitted OSC 8 escape: %q", bad, got)
			}
		}
	})

	t.Run("piped actor and repo views preserve OSC 8 links under hyperlinks=always color=never", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return false }
		setTerminalConfig(terminalConfig{Color: colorNever, Hyperlinks: hyperlinksAlways})

		var actorBuf bytes.Buffer
		renderActorProfile(&actorBuf, &app.ActorProfileResult{
			DID:        "did:plc:alice",
			Handle:     "alice.example",
			HasProfile: true,
			Links:      []string{"https://alice.example"},
		})
		if !strings.Contains(actorBuf.String(), ansi.SetHyperlink("https://alice.example")) {
			t.Fatalf("piped actor profile missing OSC 8 link under hyperlinks=always:\n%q", actorBuf.String())
		}
		if strings.Contains(actorBuf.String(), "\x1b[") {
			t.Fatalf("piped actor profile emitted SGR escape under color=never:\n%q", actorBuf.String())
		}
		if !strings.Contains(actorBuf.String(), "DID:") {
			t.Fatalf("piped actor profile should keep plain key/value layout:\n%s", actorBuf.String())
		}

		var repoBuf bytes.Buffer
		renderRepoViewDetail(&repoBuf, &app.RepoItem{
			Name:    "tg",
			Author:  "aly.gg",
			Website: "https://tg.aly.codes",
			Source:  &app.RepoSource{Kind: "external", URL: "https://example.com/upstream"},
		}, "")
		if !strings.Contains(repoBuf.String(), ansi.SetHyperlink("https://tg.aly.codes")) {
			t.Fatalf("piped repo view missing website OSC 8 link under hyperlinks=always:\n%q", repoBuf.String())
		}
		if !strings.Contains(repoBuf.String(), ansi.SetHyperlink("https://example.com/upstream")) {
			t.Fatalf("piped repo view missing source URL OSC 8 link under hyperlinks=always:\n%q", repoBuf.String())
		}
		if strings.Contains(repoBuf.String(), "\x1b[") {
			t.Fatalf("piped repo view emitted SGR escape under color=never:\n%q", repoBuf.String())
		}
		if !strings.Contains(repoBuf.String(), "Name:") {
			t.Fatalf("piped repo view should keep plain key/value layout:\n%s", repoBuf.String())
		}
	})

	t.Run("repo view hyperlinks website when enabled", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return true }
		t.Setenv("NO_COLOR", "")
		t.Setenv("TERM", "xterm-256color")
		setTerminalConfig(terminalConfig{Color: colorAuto, Hyperlinks: hyperlinksAuto})

		var buf bytes.Buffer
		renderRepoViewDetail(&buf, &app.RepoItem{
			Name:    "tg",
			Author:  "aly.gg",
			Website: "https://tg.aly.codes",
		}, "")
		if !strings.Contains(buf.String(), ansi.SetHyperlink("https://tg.aly.codes")) {
			t.Fatalf("repo view website missing OSC 8 hyperlink:\n%q", buf.String())
		}
	})
}

func TestRenderPatchDiffColorizationPreservesBytes(t *testing.T) {
	origTerm := isTerminal
	prev := getTerminalConfig()
	t.Cleanup(func() {
		isTerminal = origTerm
		setTerminalConfig(prev)
	})

	patch := "diff --git a/a.txt b/a.txt\r\n--- a/a.txt\n+++ b/a.txt\n@@ -1,2 +1,2 @@\n-old\n+new\n context"

	t.Run("piped default writes exact raw bytes", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return false }
		setTerminalConfig(defaultTerminalConfig())
		var buf bytes.Buffer
		if err := renderPatchDiff(&buf, []byte(patch)); err != nil {
			t.Fatal(err)
		}
		if buf.String() != patch {
			t.Fatalf("piped diff altered bytes:\ngot:  %q\nwant: %q", buf.String(), patch)
		}
	})

	t.Run("color always highlights diff lines and strips back identically", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return false }
		setTerminalConfig(terminalConfig{Color: colorAlways})
		var buf bytes.Buffer
		if err := renderPatchDiff(&buf, []byte(patch)); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(buf.String(), "\x1b[") {
			t.Fatalf("colorized diff missing ANSI escapes: %q", buf.String())
		}
		if stripped := ansi.Strip(buf.String()); stripped != patch {
			t.Fatalf("stripped colorized diff differs from raw patch:\ngot:  %q\nwant: %q", stripped, patch)
		}
	})

	t.Run("hunk content starting with +++ or --- uses added/removed styles, not header style", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return false }
		setTerminalConfig(terminalConfig{
			Color: colorAlways,
			Colors: map[string]styleSpec{
				"diff header":  {fg: styleColor{set: true, color: namedANSIColors["yellow"]}},
				"diff added":   {fg: styleColor{set: true, color: namedANSIColors["green"]}},
				"diff removed": {fg: styleColor{set: true, color: namedANSIColors["red"]}},
			},
		})
		hunkPatch := "diff --git a/doc.md b/doc.md\n--- a/doc.md\n+++ b/doc.md\n@@ -1,2 +1,2 @@\n--- old rule\n+++ new rule\n keep\n"
		var buf bytes.Buffer
		if err := renderPatchDiff(&buf, []byte(hunkPatch)); err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
		if len(lines) != 7 {
			t.Fatalf("expected 7 lines, got %d: %q", len(lines), buf.String())
		}
		theme := newTheme(detectTerminalCaps(&buf))
		if lines[1] != theme.diffHeader.Render("--- a/doc.md") {
			t.Errorf("file header --- styled as %q, want %q", lines[1], theme.diffHeader.Render("--- a/doc.md"))
		}
		if lines[2] != theme.diffHeader.Render("+++ b/doc.md") {
			t.Errorf("file header +++ styled as %q, want %q", lines[2], theme.diffHeader.Render("+++ b/doc.md"))
		}
		if lines[4] != theme.diffRemoved.Render("--- old rule") {
			t.Errorf("hunk removed line --- styled as %q, want %q", lines[4], theme.diffRemoved.Render("--- old rule"))
		}
		if lines[5] != theme.diffAdded.Render("+++ new rule") {
			t.Errorf("hunk added line +++ styled as %q, want %q", lines[5], theme.diffAdded.Render("+++ new rule"))
		}
		if stripped := ansi.Strip(buf.String()); stripped != hunkPatch {
			t.Fatalf("stripped diff mismatch:\ngot:  %q\nwant: %q", stripped, hunkPatch)
		}
	})

	t.Run("tabbed diff lines preserve literal tabs with default and overridden styles", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return false }
		tabPatch := "diff --git a/main.go b/main.go\n" +
			"--- a/main.go\t2026-01-01 00:00:00 +0000\n" +
			"+++ b/main.go\t2026-01-01 00:00:01 +0000\n" +
			"@@ -1,3 +1,3 @@\tfunc main()\n" +
			"-\t\"fmt\"\n" +
			"+\t\"errors\"\n" +
			" \t\"io\"\n"
		for _, tc := range []struct {
			name string
			cfg  terminalConfig
		}{
			{
				name: "default diff styles",
				cfg:  terminalConfig{Color: colorAlways},
			},
			{
				name: "overridden diff styles",
				cfg: terminalConfig{
					Color: colorAlways,
					Colors: map[string]styleSpec{
						"diff header":  {fg: styleColor{set: true, color: namedANSIColors["yellow"]}},
						"diff hunk":    {fg: styleColor{set: true, color: namedANSIColors["cyan"]}},
						"diff added":   {fg: styleColor{set: true, color: namedANSIColors["green"]}},
						"diff removed": {fg: styleColor{set: true, color: namedANSIColors["red"]}},
					},
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				setTerminalConfig(tc.cfg)
				var buf bytes.Buffer
				if err := renderPatchDiff(&buf, []byte(tabPatch)); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(buf.String(), "\x1b[") {
					t.Fatalf("colorized tabbed diff missing ANSI escapes: %q", buf.String())
				}
				if stripped := ansi.Strip(buf.String()); stripped != tabPatch {
					t.Fatalf("stripped colorized tabbed diff differs from raw patch:\ngot:  %q\nwant: %q", stripped, tabPatch)
				}
				if gotTabs, wantTabs := strings.Count(buf.String(), "\t"), strings.Count(tabPatch, "\t"); gotTabs != wantTabs {
					t.Fatalf("tab count changed: got %d, want %d\noutput: %q", gotTabs, wantTabs, buf.String())
				}
			})
		}
	})
}

func TestLoadConfigLayeredUIOverrides(t *testing.T) {
	dir := t.TempDir()
	primary := filepath.Join(dir, "primary.toml")
	layer := filepath.Join(dir, "layer.toml")
	if err := os.WriteFile(primary, []byte(`
[ui]
color = "never"
hyperlinks = "never"
graphics = "none"

[colors]
heading = { fg = "#F0F6FC", bold = true }
identifier = "cyan"
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(layer, []byte(`
[ui]
color = "always"
graphics = "kitty"

[colors]
heading = { fg = "red" }
"state open" = "green"
`), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("TG_COLOR", "auto")
	t.Setenv("TG_UI_COLOR", "")
	t.Setenv("TG_HYPERLINKS", "auto")
	t.Setenv("TG_UI_HYPERLINKS", "")
	t.Setenv("TG_GRAPHICS", "auto")
	t.Setenv("TG_UI_GRAPHICS", "")
	t.Setenv("TG_CONFIG_FILES", "")
	t.Setenv("TG_CONFIG_ITEMS", "")

	// Layered config file beats TG_* env vars; --config-set beats --config-file;
	// [colors] tables merge recursively across primary, --config-file, and --config-set.
	loaded, err := loadConfig(flagSettings{
		ConfigPath:  primary,
		ConfigSet:   true,
		ConfigFiles: []string{layer},
		ConfigOverrides: []string{
			"ui.hyperlinks=always",
			"colors.heading.italic=true",
		},
	})
	if err != nil {
		t.Fatalf("loadConfig layered error: %v", err)
	}
	if loaded.UI.Color != colorAlways {
		t.Errorf("layered ui.color = %q, want %q", loaded.UI.Color, colorAlways)
	}
	if loaded.UI.Hyperlinks != hyperlinksAlways {
		t.Errorf("layered ui.hyperlinks = %q, want %q", loaded.UI.Hyperlinks, hyperlinksAlways)
	}
	if loaded.UI.Graphics != graphicsKitty {
		t.Errorf("layered ui.graphics = %q, want %q", loaded.UI.Graphics, graphicsKitty)
	}
	headingSpec, ok := loaded.UI.Colors["heading"]
	if !ok || !headingSpec.fg.set || headingSpec.bold == nil || !*headingSpec.bold || headingSpec.italic == nil || !*headingSpec.italic {
		t.Fatalf("expected merged colors.heading (fg=red, bold=true, italic=true), got %+v", headingSpec)
	}
	if _, ok := loaded.UI.Colors["identifier"]; !ok {
		t.Error("expected primary colors.identifier to survive layered merge")
	}
	if _, ok := loaded.UI.Colors["state open"]; !ok {
		t.Error("expected layered colors.\"state open\" to be merged")
	}

	// Dedicated CLI flags (--color, --hyperlinks, --graphics) take precedence
	// over both --config-file and --config-set (matching MCP runner safeguards).
	overridden, err := loadConfig(flagSettings{
		ConfigPath:  primary,
		ConfigSet:   true,
		ConfigFiles: []string{layer},
		ConfigOverrides: []string{
			"ui.color=always",
			"ui.hyperlinks=always",
			"ui.graphics=kitty",
		},
		Color:         "never",
		ColorSet:      true,
		Hyperlinks:    "never",
		HyperlinksSet: true,
		Graphics:      "none",
		GraphicsSet:   true,
	})
	if err != nil {
		t.Fatalf("loadConfig dedicated flags error: %v", err)
	}
	if overridden.UI.Color != colorNever || overridden.UI.Hyperlinks != hyperlinksNever || overridden.UI.Graphics != graphicsNone {
		t.Fatalf("dedicated flags should beat layered config and --config-set: got %+v", overridden.UI)
	}
}

func TestGlobalTerminalFlagCompletions(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"__complete", "--color", ""}, "always"},
		{[]string{"__complete", "--hyperlinks", "n"}, "never"},
		{[]string{"__complete", "--graphics", "k"}, "kitty"},
	} {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith(tc.args, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith(%v) error = %v stderr=%q", tc.args, err, stderr.String())
		}
		if !strings.Contains(stdout.String(), tc.want) {
			t.Errorf("ExecuteWith(%v) stdout = %q, want %q", tc.args, stdout.String(), tc.want)
		}
	}
}
