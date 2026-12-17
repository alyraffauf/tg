package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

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
	spec := programSpec{Name: "less", Args: []string{"-R", "--prompt=a b", "it's"}}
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
		flags     flagSettings
		wantPager pagerConfig
		wantDiff  pagerConfig
	}{
		{
			name:      "default",
			wantPager: defaultPagerConfig(),
			wantDiff:  defaultPagerConfig(),
		},
		{
			name:      "PAGER overrides default",
			env:       map[string]string{"PAGER": "more -s"},
			wantPager: pagerConfig{Program: programSpec{Name: "more", Args: []string{"-s"}}},
			wantDiff:  pagerConfig{Program: programSpec{Name: "more", Args: []string{"-s"}}},
		},
		{
			name:      "empty PAGER disables",
			env:       map[string]string{"PAGER": ""},
			wantPager: disabledPagerConfig(),
			wantDiff:  disabledPagerConfig(),
		},
		{
			name:      "PAGER cat disables",
			env:       map[string]string{"PAGER": "cat"},
			wantPager: disabledPagerConfig(),
			wantDiff:  disabledPagerConfig(),
		},
		{
			name:      "config overrides PAGER",
			cfg:       "pager = [\"bat\", \"--paging=always\"]\n",
			env:       map[string]string{"PAGER": "more"},
			wantPager: pagerConfig{Program: programSpec{Name: "bat", Args: []string{"--paging=always"}}},
			wantDiff:  pagerConfig{Program: programSpec{Name: "bat", Args: []string{"--paging=always"}}},
		},
		{
			name:      "ui table fallback works",
			cfg:       "[ui]\npager = \"less -R\"\ndiff-pager = \"delta --side-by-side\"\n",
			wantPager: pagerConfig{Program: programSpec{Name: "less", Args: []string{"-R"}}},
			wantDiff:  pagerConfig{Program: programSpec{Name: "delta", Args: []string{"--side-by-side"}}},
		},
		{
			name:      "flat key overrides ui table",
			cfg:       "pager = \"more\"\n[ui]\npager = \"bat\"\n",
			wantPager: pagerConfig{Program: programSpec{Name: "more", Args: []string{}}},
			wantDiff:  pagerConfig{Program: programSpec{Name: "more", Args: []string{}}},
		},
		{
			name:      "config false disables pager while explicit diff-pager stays enabled",
			cfg:       "pager = false\ndiff-pager = \"delta\"\n",
			wantPager: disabledPagerConfig(),
			wantDiff:  pagerConfig{Program: programSpec{Name: "delta", Args: []string{}}},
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
			wantPager: pagerConfig{Program: programSpec{Name: "less", Args: []string{"-R", "--prompt=a b"}}},
			wantDiff:  pagerConfig{Program: programSpec{Name: "less", Args: []string{"-R", "--prompt=a b"}}},
		},
		{
			name:      "empty TG_PAGER disables config pager",
			cfg:       "pager = \"more\"\n",
			env:       map[string]string{"TG_PAGER": ""},
			wantPager: disabledPagerConfig(),
			wantDiff:  disabledPagerConfig(),
		},
		{
			name:      "TG_DIFF_PAGER false disables only diff pager",
			cfg:       "pager = \"more\"\ndiff-pager = \"delta\"\n",
			env:       map[string]string{"TG_DIFF_PAGER": "false"},
			wantPager: pagerConfig{Program: programSpec{Name: "more", Args: []string{}}},
			wantDiff:  disabledPagerConfig(),
		},
		{
			name:      "flag overrides TG_PAGER and TG_DIFF_PAGER",
			env:       map[string]string{"TG_PAGER": "more", "TG_DIFF_PAGER": "bat"},
			flags:     flagSettings{Pager: "less -R", PagerSet: true, DiffPager: "delta", DiffPagerSet: true},
			wantPager: pagerConfig{Program: programSpec{Name: "less", Args: []string{"-R"}}},
			wantDiff:  pagerConfig{Program: programSpec{Name: "delta", Args: []string{}}},
		},
		{
			name:      "no-pager disables both pager and diff-pager",
			cfg:       "pager = \"more\"\ndiff-pager = \"delta\"\n",
			env:       map[string]string{"TG_PAGER": "bat", "TG_DIFF_PAGER": "delta"},
			flags:     flagSettings{Pager: "less", PagerSet: true, DiffPager: "delta", DiffPagerSet: true, NoPager: true, NoPagerSet: true},
			wantPager: disabledPagerConfig(),
			wantDiff:  disabledPagerConfig(),
		},
		{
			name:      "no-pager bypasses invalid pager and diff-pager settings",
			cfg:       "pager = 42\ndiff-pager = \"delta 'broken\"\n",
			env:       map[string]string{"PAGER": "less 'broken", "TG_PAGER": "bat 'broken", "TG_DIFF_PAGER": "delta 'broken"},
			flags:     flagSettings{NoPager: true, NoPagerSet: true},
			wantPager: disabledPagerConfig(),
			wantDiff:  disabledPagerConfig(),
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
		flags        flagSettings
		wantEditor   programSpec
		wantExplicit bool
	}{
		{
			name:         "unset uses platform default",
			wantEditor:   programSpec{},
			wantExplicit: false,
		},
		{
			name:         "EDITOR env",
			env:          map[string]string{"EDITOR": "vi"},
			wantEditor:   programSpec{Name: "vi", Args: []string{}},
			wantExplicit: true,
		},
		{
			name:         "VISUAL overrides EDITOR",
			env:          map[string]string{"EDITOR": "vi", "VISUAL": "hx"},
			wantEditor:   programSpec{Name: "hx", Args: []string{}},
			wantExplicit: true,
		},
		{
			name:         "empty VISUAL falls back to EDITOR",
			env:          map[string]string{"EDITOR": "vi", "VISUAL": ""},
			wantEditor:   programSpec{Name: "vi", Args: []string{}},
			wantExplicit: true,
		},
		{
			name:         "config overrides VISUAL",
			cfg:          "editor = [\"code\", \"--wait\"]\n",
			env:          map[string]string{"VISUAL": "hx"},
			wantEditor:   programSpec{Name: "code", Args: []string{"--wait"}},
			wantExplicit: true,
		},
		{
			name:         "ui.editor fallback works",
			cfg:          "[ui]\neditor = \"nvim -u NONE\"\n",
			wantEditor:   programSpec{Name: "nvim", Args: []string{"-u", "NONE"}},
			wantExplicit: true,
		},
		{
			name:         "TG_EDITOR overrides config and invalid VISUAL",
			cfg:          "editor = \"code --wait\"\n",
			env:          map[string]string{"VISUAL": "vim 'broken", "TG_EDITOR": "kak"},
			wantEditor:   programSpec{Name: "kak", Args: []string{}},
			wantExplicit: true,
		},
		{
			name:         "flag overrides TG_EDITOR",
			env:          map[string]string{"TG_EDITOR": "kak"},
			flags:        flagSettings{Editor: "code --wait --new-window", EditorSet: true},
			wantEditor:   programSpec{Name: "code", Args: []string{"--wait", "--new-window"}},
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
		flags flagSettings
		want  interactiveMode
	}{
		{name: "default", want: interactiveAuto},
		{name: "config never", cfg: "interactive = \"never\"\n", want: interactiveNever},
		{name: "ui.interactive fallback", cfg: "[ui]\ninteractive = \"always\"\n", want: interactiveAlways},
		{name: "TG_INTERACTIVE overrides config", cfg: "interactive = \"always\"\n", env: map[string]string{"TG_INTERACTIVE": "never"}, want: interactiveNever},
		{name: "flag interactive overrides env", env: map[string]string{"TG_INTERACTIVE": "never"}, flags: flagSettings{Interactive: "always", InteractiveSet: true}, want: interactiveAlways},
		{name: "non-interactive overrides env always", env: map[string]string{"TG_INTERACTIVE": "always"}, flags: flagSettings{NonInteractive: true, NonInteractiveSet: true}, want: interactiveNever},
		{name: "compatible interactive=never and non-interactive", flags: flagSettings{Interactive: "never", InteractiveSet: true, NonInteractive: true, NonInteractiveSet: true}, want: interactiveNever},
		{name: "non-interactive bypasses invalid config and env interactive", cfg: "interactive = false\n", env: map[string]string{"TG_INTERACTIVE": "bogus"}, flags: flagSettings{NonInteractive: true, NonInteractiveSet: true}, want: interactiveNever},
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
		flags   flagSettings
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
		{name: "editor empty flag", flags: flagSettings{Editor: "", EditorSet: true}, wantErr: "invalid editor"},
		{name: "interactive invalid config string", cfg: "interactive = \"yes\"\n", wantErr: "invalid interactive mode"},
		{name: "interactive non-string config", cfg: "interactive = false\n", wantErr: "invalid interactive mode"},
		{name: "interactive invalid env", env: map[string]string{"TG_INTERACTIVE": "sometimes"}, wantErr: "invalid interactive mode"},
		{name: "interactive empty flag", flags: flagSettings{Interactive: "", InteractiveSet: true}, wantErr: "invalid interactive mode"},
		{name: "conflicting interactive and non-interactive flags", flags: flagSettings{Interactive: "always", InteractiveSet: true, NonInteractive: true, NonInteractiveSet: true}, wantErr: "cannot be used together"},
		{name: "invalid explicit interactive flag with non-interactive", flags: flagSettings{Interactive: "bogus", InteractiveSet: true, NonInteractive: true, NonInteractiveSet: true}, wantErr: "invalid interactive mode"},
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
		flagSettings{
			ConfigFiles:     []string{overlay},
			ConfigOverrides: []string{`ui.pager=["less", "-S"]`, "diff-pager=false", "interactive=never"},
		},
	)
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}
	wantPager := pagerConfig{Program: programSpec{Name: "less", Args: []string{"-S"}}}
	if !reflect.DeepEqual(got.UISettings.Pager, wantPager) {
		t.Fatalf("Pager = %#v, want %#v", got.UISettings.Pager, wantPager)
	}
	if !reflect.DeepEqual(got.UISettings.DiffPager, disabledPagerConfig()) {
		t.Fatalf("DiffPager = %#v, want disabled", got.UISettings.DiffPager)
	}
	wantEditor := programSpec{Name: "hx", Args: []string{}}
	if !reflect.DeepEqual(got.UISettings.Editor, wantEditor) || !got.UISettings.EditorExplicit {
		t.Fatalf("Editor = %#v (explicit=%v), want %#v", got.UISettings.Editor, got.UISettings.EditorExplicit, wantEditor)
	}
	if got.UISettings.Interactive != interactiveNever {
		t.Fatalf("Interactive = %q, want %q", got.UISettings.Interactive, interactiveNever)
	}
}

func loadConfigWithTestEnv(t *testing.T, cfg string, env map[string]string, flags flagSettings) (settings, error) {
	t.Helper()
	origLookup := lookupEnv
	t.Cleanup(func() { lookupEnv = origLookup })

	lookupEnv = func(name string) (string, bool) {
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
	return loadConfig(flags)
}
