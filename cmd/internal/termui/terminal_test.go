package termui

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLoadConfigTerminalUIPrecedence(t *testing.T) {
	tests := []struct {
		name           string
		cfg            string
		env            map[string]string
		flags          FlagSettings
		wantColor      colorMode
		wantHyperlinks hyperlinksMode
		wantGraphics   graphicsMode
	}{
		{
			name:           "defaults",
			wantColor:      ColorAuto,
			wantHyperlinks: HyperlinksAuto,
			wantGraphics:   GraphicsAuto,
		},
		{
			name:      "static graphics keep images without animation",
			env:       map[string]string{"TG_GRAPHICS": "static"},
			wantColor: ColorAuto, wantHyperlinks: HyperlinksAuto, wantGraphics: graphicsStatic,
		},
		{
			name: "config file [ui] section",
			cfg: `[ui]
color = "always"
hyperlinks = "never"
graphics = "kitty"
`,
			wantColor:      ColorAlways,
			wantHyperlinks: HyperlinksNever,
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
			wantColor:      ColorNever,
			wantHyperlinks: HyperlinksNever,
			wantGraphics:   GraphicsNone,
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
			wantColor:      ColorAlways,
			wantHyperlinks: HyperlinksAlways,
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
			flags: FlagSettings{
				Color: "never", ColorSet: true,
				Hyperlinks: "never", HyperlinksSet: true,
				Graphics: "none", GraphicsSet: true,
			},
			wantColor:      ColorNever,
			wantHyperlinks: HyperlinksNever,
			wantGraphics:   GraphicsNone,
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

			got, err := LoadConfig(tt.flags)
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
		flags   FlagSettings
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
			flags:   FlagSettings{Color: "neon", ColorSet: true},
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

			if _, err := LoadConfig(tt.flags); err == nil || !strings.Contains(err.Error(), tt.wantErr) {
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
		if !parsed.Set {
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
	loaded, err := LoadConfig(FlagSettings{})
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}

	caps := TerminalCaps{Interactive: true, ColorEnabled: true, DarkBackground: true}
	prev := SetTerminalConfig(DefaultTerminalConfig())
	t.Cleanup(func() { SetTerminalConfig(prev) })
	defaultTheme := NewTheme(caps)

	SetTerminalConfig(loaded.UI)
	customTheme := NewTheme(caps)

	if customTheme.Heading.Render("Title") == defaultTheme.Heading.Render("Title") {
		t.Error("heading style override did not change rendered output")
	}
	if customTheme.Identifier.Render("#42") == defaultTheme.Identifier.Render("#42") {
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
	if customTheme.DiffAdded.Render("+line") == defaultTheme.DiffAdded.Render("+line") {
		t.Error("diff added override did not change rendered output")
	}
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
	loaded, err := LoadConfig(FlagSettings{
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
	if loaded.UI.Color != ColorAlways {
		t.Errorf("layered ui.color = %q, want %q", loaded.UI.Color, ColorAlways)
	}
	if loaded.UI.Hyperlinks != HyperlinksAlways {
		t.Errorf("layered ui.hyperlinks = %q, want %q", loaded.UI.Hyperlinks, HyperlinksAlways)
	}
	if loaded.UI.Graphics != graphicsKitty {
		t.Errorf("layered ui.graphics = %q, want %q", loaded.UI.Graphics, graphicsKitty)
	}
	headingSpec, ok := loaded.UI.Colors["heading"]
	if !ok || !headingSpec.Fg.Set || headingSpec.bold == nil || !*headingSpec.bold || headingSpec.italic == nil || !*headingSpec.italic {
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
	overridden, err := LoadConfig(FlagSettings{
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
	if overridden.UI.Color != ColorNever || overridden.UI.Hyperlinks != HyperlinksNever || overridden.UI.Graphics != GraphicsNone {
		t.Fatalf("dedicated flags should beat layered config and --config-set: got %+v", overridden.UI)
	}
}

func TestSplitCommandLine(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    []string
		wantErr string
	}{
		{name: "empty", input: "", want: nil},
		{name: "whitespace only", input: "   \t\n ", want: nil},
		{name: "simple", input: "less -FRX", want: []string{"less", "-FRX"}},
		{name: "single quotes", input: "less -R --prompt='a b'", want: []string{"less", "-R", "--prompt=a b"}},
		{name: "double quotes with escapes", input: `code --wait --title "a \"b\" \\ c"`, want: []string{"code", "--wait", "--title", `a "b" \ c`}},
		{name: "double quotes preserve other backslashes", input: `prog "\n\t"`, want: []string{"prog", `\n\t`}},
		{name: "escaped space outside quotes", input: `my\ editor --wait`, want: []string{"my editor", "--wait"}},
		{name: "empty quoted arg", input: `less --prompt=''`, want: []string{"less", "--prompt="}},
		{name: "unclosed single quote", input: "less 'open", wantErr: "unclosed single quote"},
		{name: "unclosed double quote", input: `less "open`, wantErr: "unclosed double quote"},
		{name: "trailing backslash", input: `less \`, wantErr: "trailing backslash"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := splitCommandLine(tt.input)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("splitCommandLine(%q) error = %v, want containing %q", tt.input, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("splitCommandLine(%q) error = %v", tt.input, err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("splitCommandLine(%q) = %#v, want %#v", tt.input, got, tt.want)
			}
		})
	}
}

func TestProgramSpecString(t *testing.T) {
	spec := ProgramSpec{Name: "less", Args: []string{"-R", "--prompt=a b", "it's"}}
	got := spec.String()
	want := "less -R '--prompt=a b' 'it'\\''s'"
	if got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
	roundTrip, err := splitCommandLine(got)
	if err != nil {
		t.Fatalf("splitCommandLine(%q) error = %v", got, err)
	}
	wantWords := []string{"less", "-R", "--prompt=a b", "it's"}
	if !reflect.DeepEqual(roundTrip, wantWords) {
		t.Fatalf("roundTrip = %#v, want %#v", roundTrip, wantWords)
	}
}

func TestLoadConfigPagerPrecedence(t *testing.T) {
	tests := []struct {
		name      string
		cfg       string
		env       map[string]string
		flags     FlagSettings
		wantPager PagerConfig
		wantDiff  PagerConfig
	}{
		{
			name:      "default",
			wantPager: defaultPagerConfig(),
			wantDiff:  defaultPagerConfig(),
		},
		{
			name:      "PAGER overrides default",
			env:       map[string]string{"PAGER": "more -s"},
			wantPager: PagerConfig{Program: ProgramSpec{Name: "more", Args: []string{"-s"}}},
			wantDiff:  PagerConfig{Program: ProgramSpec{Name: "more", Args: []string{"-s"}}},
		},
		{
			name:      "empty PAGER disables",
			env:       map[string]string{"PAGER": ""},
			wantPager: DisabledPagerConfig(),
			wantDiff:  DisabledPagerConfig(),
		},
		{
			name:      "PAGER cat disables",
			env:       map[string]string{"PAGER": "cat"},
			wantPager: DisabledPagerConfig(),
			wantDiff:  DisabledPagerConfig(),
		},
		{
			name:      "config overrides PAGER",
			cfg:       "pager = [\"bat\", \"--paging=always\"]\n",
			env:       map[string]string{"PAGER": "more"},
			wantPager: PagerConfig{Program: ProgramSpec{Name: "bat", Args: []string{"--paging=always"}}},
			wantDiff:  PagerConfig{Program: ProgramSpec{Name: "bat", Args: []string{"--paging=always"}}},
		},
		{
			name:      "ui table fallback works",
			cfg:       "[ui]\npager = \"less -R\"\ndiff-pager = \"delta --side-by-side\"\n",
			wantPager: PagerConfig{Program: ProgramSpec{Name: "less", Args: []string{"-R"}}},
			wantDiff:  PagerConfig{Program: ProgramSpec{Name: "delta", Args: []string{"--side-by-side"}}},
		},
		{
			name:      "flat key overrides ui table",
			cfg:       "pager = \"more\"\n[ui]\npager = \"bat\"\n",
			wantPager: PagerConfig{Program: ProgramSpec{Name: "more", Args: []string{}}},
			wantDiff:  PagerConfig{Program: ProgramSpec{Name: "more", Args: []string{}}},
		},
		{
			name:      "config false disables pager while explicit diff-pager stays enabled",
			cfg:       "pager = false\ndiff-pager = \"delta\"\n",
			wantPager: DisabledPagerConfig(),
			wantDiff:  PagerConfig{Program: ProgramSpec{Name: "delta", Args: []string{}}},
		},
		{
			name:      "config true uses default pager",
			cfg:       "pager = true\n",
			env:       map[string]string{"PAGER": "more"},
			wantPager: defaultPagerConfig(),
			wantDiff:  defaultPagerConfig(),
		},
		{
			name:      "TG_PAGER overrides config",
			cfg:       "pager = \"more\"\n",
			env:       map[string]string{"TG_PAGER": "less -R --prompt='a b'"},
			wantPager: PagerConfig{Program: ProgramSpec{Name: "less", Args: []string{"-R", "--prompt=a b"}}},
			wantDiff:  PagerConfig{Program: ProgramSpec{Name: "less", Args: []string{"-R", "--prompt=a b"}}},
		},
		{
			name:      "empty TG_PAGER disables config pager",
			cfg:       "pager = \"more\"\n",
			env:       map[string]string{"TG_PAGER": ""},
			wantPager: DisabledPagerConfig(),
			wantDiff:  DisabledPagerConfig(),
		},
		{
			name:      "TG_DIFF_PAGER false disables only diff pager",
			cfg:       "pager = \"more\"\ndiff-pager = \"delta\"\n",
			env:       map[string]string{"TG_DIFF_PAGER": "false"},
			wantPager: PagerConfig{Program: ProgramSpec{Name: "more", Args: []string{}}},
			wantDiff:  DisabledPagerConfig(),
		},
		{
			name:      "flag overrides TG_PAGER and TG_DIFF_PAGER",
			env:       map[string]string{"TG_PAGER": "more", "TG_DIFF_PAGER": "bat"},
			flags:     FlagSettings{Pager: "less -R", PagerSet: true, DiffPager: "delta", DiffPagerSet: true},
			wantPager: PagerConfig{Program: ProgramSpec{Name: "less", Args: []string{"-R"}}},
			wantDiff:  PagerConfig{Program: ProgramSpec{Name: "delta", Args: []string{}}},
		},
		{
			name:      "no-pager disables both pager and diff-pager",
			cfg:       "pager = \"more\"\ndiff-pager = \"delta\"\n",
			env:       map[string]string{"TG_PAGER": "bat", "TG_DIFF_PAGER": "delta"},
			flags:     FlagSettings{Pager: "less", PagerSet: true, DiffPager: "delta", DiffPagerSet: true, NoPager: true, NoPagerSet: true},
			wantPager: DisabledPagerConfig(),
			wantDiff:  DisabledPagerConfig(),
		},
		{
			name:      "no-pager bypasses invalid pager and diff-pager settings",
			cfg:       "pager = 42\ndiff-pager = \"delta 'broken\"\n",
			env:       map[string]string{"PAGER": "less 'broken", "TG_PAGER": "bat 'broken", "TG_DIFF_PAGER": "delta 'broken"},
			flags:     FlagSettings{NoPager: true, NoPagerSet: true},
			wantPager: DisabledPagerConfig(),
			wantDiff:  DisabledPagerConfig(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := loadConfigWithTestEnv(t, tt.cfg, tt.env, tt.flags)
			if err != nil {
				t.Fatalf("loadConfig() error = %v", err)
			}
			if !reflect.DeepEqual(got.UISettings.Pager, tt.wantPager) {
				t.Fatalf("Pager = %#v, want %#v", got.UISettings.Pager, tt.wantPager)
			}
			if !reflect.DeepEqual(got.UISettings.DiffPager, tt.wantDiff) {
				t.Fatalf("DiffPager = %#v, want %#v", got.UISettings.DiffPager, tt.wantDiff)
			}
		})
	}
}

func TestLoadConfigEditorPrecedence(t *testing.T) {
	tests := []struct {
		name         string
		cfg          string
		env          map[string]string
		flags        FlagSettings
		wantEditor   ProgramSpec
		wantExplicit bool
	}{
		{
			name:         "unset uses platform default",
			wantEditor:   ProgramSpec{},
			wantExplicit: false,
		},
		{
			name:         "EDITOR env",
			env:          map[string]string{"EDITOR": "vi"},
			wantEditor:   ProgramSpec{Name: "vi", Args: []string{}},
			wantExplicit: true,
		},
		{
			name:         "VISUAL overrides EDITOR",
			env:          map[string]string{"EDITOR": "vi", "VISUAL": "hx"},
			wantEditor:   ProgramSpec{Name: "hx", Args: []string{}},
			wantExplicit: true,
		},
		{
			name:         "empty VISUAL falls back to EDITOR",
			env:          map[string]string{"EDITOR": "vi", "VISUAL": ""},
			wantEditor:   ProgramSpec{Name: "vi", Args: []string{}},
			wantExplicit: true,
		},
		{
			name:         "config overrides VISUAL",
			cfg:          "editor = [\"code\", \"--wait\"]\n",
			env:          map[string]string{"VISUAL": "hx"},
			wantEditor:   ProgramSpec{Name: "code", Args: []string{"--wait"}},
			wantExplicit: true,
		},
		{
			name:         "ui.editor fallback works",
			cfg:          "[ui]\neditor = \"nvim -u NONE\"\n",
			wantEditor:   ProgramSpec{Name: "nvim", Args: []string{"-u", "NONE"}},
			wantExplicit: true,
		},
		{
			name:         "TG_EDITOR overrides config and invalid VISUAL",
			cfg:          "editor = \"code --wait\"\n",
			env:          map[string]string{"VISUAL": "vim 'broken", "TG_EDITOR": "kak"},
			wantEditor:   ProgramSpec{Name: "kak", Args: []string{}},
			wantExplicit: true,
		},
		{
			name:         "flag overrides TG_EDITOR",
			env:          map[string]string{"TG_EDITOR": "kak"},
			flags:        FlagSettings{Editor: "code --wait --new-window", EditorSet: true},
			wantEditor:   ProgramSpec{Name: "code", Args: []string{"--wait", "--new-window"}},
			wantExplicit: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := loadConfigWithTestEnv(t, tt.cfg, tt.env, tt.flags)
			if err != nil {
				t.Fatalf("loadConfig() error = %v", err)
			}
			if !reflect.DeepEqual(got.UISettings.Editor, tt.wantEditor) {
				t.Fatalf("Editor = %#v, want %#v", got.UISettings.Editor, tt.wantEditor)
			}
			if got.UISettings.EditorExplicit != tt.wantExplicit {
				t.Fatalf("EditorExplicit = %v, want %v", got.UISettings.EditorExplicit, tt.wantExplicit)
			}
		})
	}
}

func TestLoadConfigInteractivePrecedence(t *testing.T) {
	tests := []struct {
		name  string
		cfg   string
		env   map[string]string
		flags FlagSettings
		want  interactiveMode
	}{
		{name: "default", want: InteractiveAuto},
		{name: "config never", cfg: "interactive = \"never\"\n", want: InteractiveNever},
		{name: "ui.interactive fallback", cfg: "[ui]\ninteractive = \"always\"\n", want: InteractiveAlways},
		{name: "TG_INTERACTIVE overrides config", cfg: "interactive = \"always\"\n", env: map[string]string{"TG_INTERACTIVE": "never"}, want: InteractiveNever},
		{name: "flag interactive overrides env", env: map[string]string{"TG_INTERACTIVE": "never"}, flags: FlagSettings{Interactive: "always", InteractiveSet: true}, want: InteractiveAlways},
		{name: "non-interactive overrides env always", env: map[string]string{"TG_INTERACTIVE": "always"}, flags: FlagSettings{NonInteractive: true, NonInteractiveSet: true}, want: InteractiveNever},
		{name: "compatible interactive=never and non-interactive", flags: FlagSettings{Interactive: "never", InteractiveSet: true, NonInteractive: true, NonInteractiveSet: true}, want: InteractiveNever},
		{name: "non-interactive bypasses invalid config and env interactive", cfg: "interactive = false\n", env: map[string]string{"TG_INTERACTIVE": "bogus"}, flags: FlagSettings{NonInteractive: true, NonInteractiveSet: true}, want: InteractiveNever},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := loadConfigWithTestEnv(t, tt.cfg, tt.env, tt.flags)
			if err != nil {
				t.Fatalf("loadConfig() error = %v", err)
			}
			if got.UISettings.Interactive != tt.want {
				t.Fatalf("Interactive = %q, want %q", got.UISettings.Interactive, tt.want)
			}
		})
	}
}

func TestLoadConfigRejectsInvalidUISettings(t *testing.T) {
	tests := []struct {
		name    string
		cfg     string
		env     map[string]string
		flags   FlagSettings
		wantErr string
	}{
		{name: "pager integer", cfg: "pager = 42\n", wantErr: "invalid pager"},
		{name: "pager unclosed quote", cfg: "pager = \"less 'open\"\n", wantErr: "invalid pager"},
		{name: "pager empty first element", cfg: "pager = [\"\"]\n", wantErr: "invalid pager"},
		{name: "pager non-string element", cfg: "pager = [\"less\", 1]\n", wantErr: "invalid pager"},
		{name: "diff-pager unclosed quote", env: map[string]string{"TG_DIFF_PAGER": "delta 'open"}, wantErr: "invalid diff-pager"},
		{name: "editor empty string in config", cfg: "editor = \"\"\n", wantErr: "invalid editor"},
		{name: "editor empty array in config", cfg: "editor = []\n", wantErr: "invalid editor"},
		{name: "editor boolean in config", cfg: "editor = false\n", wantErr: "invalid editor"},
		{name: "editor unclosed quote in env", env: map[string]string{"TG_EDITOR": "vim 'open"}, wantErr: "invalid editor"},
		{name: "editor empty flag", flags: FlagSettings{Editor: "", EditorSet: true}, wantErr: "invalid editor"},
		{name: "interactive invalid config string", cfg: "interactive = \"yes\"\n", wantErr: "invalid interactive mode"},
		{name: "interactive non-string config", cfg: "interactive = false\n", wantErr: "invalid interactive mode"},
		{name: "interactive invalid env", env: map[string]string{"TG_INTERACTIVE": "sometimes"}, wantErr: "invalid interactive mode"},
		{name: "interactive empty flag", flags: FlagSettings{Interactive: "", InteractiveSet: true}, wantErr: "invalid interactive mode"},
		{name: "conflicting interactive and non-interactive flags", flags: FlagSettings{Interactive: "always", InteractiveSet: true, NonInteractive: true, NonInteractiveSet: true}, wantErr: "cannot be used together"},
		{name: "invalid explicit interactive flag with non-interactive", flags: FlagSettings{Interactive: "bogus", InteractiveSet: true, NonInteractive: true, NonInteractiveSet: true}, wantErr: "invalid interactive mode"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := loadConfigWithTestEnv(t, tt.cfg, tt.env, tt.flags); err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("loadConfig() error = %v, want containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestLoadConfigUILayeredOverrides(t *testing.T) {
	dir := t.TempDir()
	overlay := filepath.Join(dir, "overlay.toml")
	if err := os.WriteFile(overlay, []byte("[ui]\npager = \"more\"\neditor = [\"hx\"]\ninteractive = \"always\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := loadConfigWithTestEnv(t,
		"pager = \"less -R\"\ndiff-pager = \"delta\"\neditor = \"vim\"\ninteractive = \"auto\"\n",
		map[string]string{"TG_PAGER": "bat", "TG_EDITOR": "nano", "TG_INTERACTIVE": "auto"},
		FlagSettings{
			ConfigFiles:     []string{overlay},
			ConfigOverrides: []string{`ui.pager=["less", "-S"]`, "diff-pager=false", "interactive=never"},
		},
	)
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}
	wantPager := PagerConfig{Program: ProgramSpec{Name: "less", Args: []string{"-S"}}}
	if !reflect.DeepEqual(got.UISettings.Pager, wantPager) {
		t.Fatalf("Pager = %#v, want %#v", got.UISettings.Pager, wantPager)
	}
	if !reflect.DeepEqual(got.UISettings.DiffPager, DisabledPagerConfig()) {
		t.Fatalf("DiffPager = %#v, want disabled", got.UISettings.DiffPager)
	}
	wantEditor := ProgramSpec{Name: "hx", Args: []string{}}
	if !reflect.DeepEqual(got.UISettings.Editor, wantEditor) || !got.UISettings.EditorExplicit {
		t.Fatalf("Editor = %#v (explicit=%v), want %#v", got.UISettings.Editor, got.UISettings.EditorExplicit, wantEditor)
	}
	if got.UISettings.Interactive != InteractiveNever {
		t.Fatalf("Interactive = %q, want %q", got.UISettings.Interactive, InteractiveNever)
	}
}

func loadConfigWithTestEnv(t *testing.T, cfg string, env map[string]string, flags FlagSettings) (Settings, error) {
	t.Helper()
	origLookup := LookupEnv
	t.Cleanup(func() { LookupEnv = origLookup })

	LookupEnv = func(name string) (string, bool) {
		val, ok := env[name]
		return val, ok
	}

	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("TG_CONFIG", "")
	t.Setenv("TG_CONFIG_FILES", "")
	t.Setenv("TG_CONFIG_ITEMS", "")
	if cfg != "" {
		dir := filepath.Join(xdg, "tg")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return LoadConfig(flags)
}
