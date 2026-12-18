package termui

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alyraffauf/tg/cmd/internal/backend"
)

func TestConfigSearchDirs(t *testing.T) {
	xdg := t.TempDir()
	home := t.TempDir()

	tests := []struct {
		name string
		xdg  string
		want []string
	}{
		{
			name: "xdg config home set",
			xdg:  xdg,
			want: []string{filepath.Join(xdg, "tg")},
		},
		{
			name: "fall back to home",
			xdg:  "",
			want: []string{filepath.Join(home, ".config", "tg")},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", tt.xdg)
			t.Setenv("HOME", home)

			if got := configSearchDirs(); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestLoadConfigRequiresExplicitFiles(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.toml")
	for name, flags := range map[string]FlagSettings{
		"flag":        {ConfigPath: missing, ConfigSet: true},
		"environment": {},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "environment" {
				t.Setenv("TG_CONFIG", missing)
			} else {
				t.Setenv("TG_CONFIG", "")
			}
			if _, err := LoadConfig(flags); err == nil || !strings.Contains(err.Error(), "read config") {
				t.Fatalf("loadConfig() error = %v", err)
			}
		})
	}
}

func TestLoadConfigRejectsMalformedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("appview = ["), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(FlagSettings{ConfigPath: path, ConfigSet: true}); err == nil {
		t.Fatal("loadConfig() accepted malformed explicit config")
	}
}

func TestLoadConfigKnotPrecedence(t *testing.T) {
	tests := []struct {
		name     string
		config   string
		env      string
		wantKnot string
	}{
		{name: "unset enables discovery", wantKnot: ""},
		{name: "config", config: "config.example", wantKnot: "config.example"},
		{name: "environment over config", config: "config.example", env: "env.example", wantKnot: "env.example"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			xdg := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", xdg)
			t.Setenv("TG_KNOT", tt.env)
			if tt.config != "" {
				configDir := filepath.Join(xdg, "tg")
				if err := os.MkdirAll(configDir, 0o700); err != nil {
					t.Fatalf("create config directory: %v", err)
				}
				if err := os.WriteFile(filepath.Join(configDir, "config.toml"), []byte("knot = \""+tt.config+"\"\n"), 0o600); err != nil {
					t.Fatalf("write config: %v", err)
				}
			}

			got, err := LoadConfig(FlagSettings{})
			if err != nil {
				t.Fatalf("loadConfig() error = %v", err)
			}
			if got.Knot != tt.wantKnot {
				t.Fatalf("Knot = %q, want %q", got.Knot, tt.wantKnot)
			}
		})
	}
}

func TestLoadConfigSSHPortPrecedence(t *testing.T) {
	tests := []struct {
		name     string
		config   string
		env      string
		wantPort string
	}{
		{name: "default", wantPort: "22"},
		{name: "config", config: "ssh-port = 2200\n", wantPort: "2200"},
		{name: "environment over config", config: "ssh-port = 2200\n", env: "2222", wantPort: "2222"},
		{name: "malformed config is preserved", config: "ssh-port = true\n", wantPort: "true"},
		{name: "malformed environment is preserved", env: "not-a-port", wantPort: "not-a-port"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			xdg := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", xdg)
			t.Setenv("TG_SSH_PORT", tt.env)
			if tt.config != "" {
				configDir := filepath.Join(xdg, "tg")
				if err := os.MkdirAll(configDir, 0o700); err != nil {
					t.Fatalf("create config directory: %v", err)
				}
				if err := os.WriteFile(filepath.Join(configDir, "config.toml"), []byte(tt.config), 0o600); err != nil {
					t.Fatalf("write config: %v", err)
				}
			}

			got, err := LoadConfig(FlagSettings{})
			if err != nil {
				t.Fatalf("loadConfig() error = %v", err)
			}
			if got.SSHPort != tt.wantPort {
				t.Fatalf("SSH port = %q, want %q", got.SSHPort, tt.wantPort)
			}
		})
	}
}

func TestLoadConfigProtocolPrecedence(t *testing.T) {
	tests := []struct {
		name             string
		config           string
		environmentValue string
		expectedProtocol string
	}{
		{name: "default", expectedProtocol: "ssh"},
		{name: "config", config: "protocol = \"https\"\n", expectedProtocol: "https"},
		{name: "environment over config", config: "protocol = \"https\"\n", environmentValue: "ssh", expectedProtocol: "ssh"},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			xdgConfigHome := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", xdgConfigHome)
			t.Setenv("TG_PROTOCOL", testCase.environmentValue)
			if testCase.config != "" {
				configDirectory := filepath.Join(xdgConfigHome, "tg")
				if err := os.MkdirAll(configDirectory, 0o700); err != nil {
					t.Fatalf("create config directory: %v", err)
				}
				if err := os.WriteFile(filepath.Join(configDirectory, "config.toml"), []byte(testCase.config), 0o600); err != nil {
					t.Fatalf("write config: %v", err)
				}
			}

			resolved, err := LoadConfig(FlagSettings{})
			if err != nil {
				t.Fatalf("loadConfig() error = %v", err)
			}
			if resolved.Protocol != testCase.expectedProtocol {
				t.Fatalf("protocol = %q, want %q", resolved.Protocol, testCase.expectedProtocol)
			}
		})
	}
}

func TestLoadConfigRequestTimeoutPrecedence(t *testing.T) {
	tests := []struct {
		name  string
		cfg   string
		env   string
		flags FlagSettings
		want  time.Duration
	}{
		{name: "default", want: backend.DefaultRequestTimeout},
		{name: "config", cfg: "request-timeout = \"1m30s\"\n", want: 90 * time.Second},
		{name: "environment over config", cfg: "request-timeout = \"1m30s\"\n", env: "2m", want: 2 * time.Minute},
		{
			name:  "flag over environment and config",
			cfg:   "request-timeout = \"1m30s\"\n",
			env:   "2m",
			flags: FlagSettings{RequestTimeout: 45 * time.Second, RequestTimeoutSet: true},
			want:  45 * time.Second,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			xdg := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", xdg)
			t.Setenv("TG_REQUEST_TIMEOUT", tt.env)
			if tt.cfg != "" {
				configDir := filepath.Join(xdg, "tg")
				if err := os.MkdirAll(configDir, 0o700); err != nil {
					t.Fatalf("create config directory: %v", err)
				}
				if err := os.WriteFile(filepath.Join(configDir, "config.toml"), []byte(tt.cfg), 0o600); err != nil {
					t.Fatalf("write config: %v", err)
				}
			}

			got, err := LoadConfig(tt.flags)
			if err != nil {
				t.Fatalf("loadConfig() error = %v", err)
			}
			if got.RequestTimeout != tt.want {
				t.Fatalf("RequestTimeout = %v, want %v", got.RequestTimeout, tt.want)
			}
		})
	}
}

func TestLoadConfigRejectsInvalidRequestTimeout(t *testing.T) {
	tests := []struct {
		name  string
		cfg   string
		env   string
		flags FlagSettings
	}{
		{name: "malformed config string", cfg: "request-timeout = \"slow\"\n"},
		{name: "non-string config value", cfg: "request-timeout = 60\n"},
		{name: "zero config duration", cfg: "request-timeout = \"0s\"\n"},
		{name: "negative config duration", cfg: "request-timeout = \"-5s\"\n"},
		{name: "invalid environment value", env: "not-a-duration"},
		{name: "zero flag duration", flags: FlagSettings{RequestTimeout: 0, RequestTimeoutSet: true}},
		{name: "negative flag duration", flags: FlagSettings{RequestTimeout: -time.Second, RequestTimeoutSet: true}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			xdg := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", xdg)
			t.Setenv("TG_REQUEST_TIMEOUT", tt.env)
			if tt.cfg != "" {
				configDir := filepath.Join(xdg, "tg")
				if err := os.MkdirAll(configDir, 0o700); err != nil {
					t.Fatalf("create config directory: %v", err)
				}
				if err := os.WriteFile(filepath.Join(configDir, "config.toml"), []byte(tt.cfg), 0o600); err != nil {
					t.Fatalf("write config: %v", err)
				}
			}

			if _, err := LoadConfig(tt.flags); err == nil || !strings.Contains(err.Error(), "request-timeout") {
				t.Fatalf("loadConfig() error = %v, want request-timeout error", err)
			}
		})
	}
}

func TestLoadConfigJetstreamPrecedence(t *testing.T) {
	tests := []struct {
		name   string
		cfg    string
		env    string
		envSet bool
		flags  FlagSettings
		want   string
	}{
		{name: "default", want: backend.DefaultJetstream},
		{name: "config", cfg: "jetstream = \"wss://cfg.example\"\n", want: "wss://cfg.example"},
		{name: "env over config", cfg: "jetstream = \"wss://cfg.example\"\n", env: "wss://env.example", envSet: true, want: "wss://env.example"},
		{name: "empty env disables config", cfg: "jetstream = \"wss://cfg.example\"\n", env: "", envSet: true, want: ""},
		{name: "flag disables", cfg: "jetstream = \"wss://cfg.example\"\n", env: "wss://env.example", envSet: true, flags: FlagSettings{Jetstream: "", JetstreamSet: true}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			xdg := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", xdg)
			if tt.envSet {
				t.Setenv("TG_JETSTREAM", tt.env)
			} else {
				t.Setenv("TG_JETSTREAM", "")
				if err := os.Unsetenv("TG_JETSTREAM"); err != nil {
					t.Fatal(err)
				}
			}
			if tt.cfg != "" {
				configDir := filepath.Join(xdg, "tg")
				if err := os.MkdirAll(configDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(configDir, "config.toml"), []byte(tt.cfg), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := LoadConfig(tt.flags)
			if err != nil {
				t.Fatalf("loadConfig() error = %v", err)
			}
			if got.Jetstream != tt.want {
				t.Fatalf("Jetstream = %q, want %q", got.Jetstream, tt.want)
			}
		})
	}
}

func TestLoadConfigWebURLPrecedence(t *testing.T) {
	tests := []struct {
		name  string
		cfg   string
		env   string
		flags FlagSettings
		want  string
	}{
		{name: "default", want: backend.DefaultWebURL},
		{name: "config", cfg: "web-url = \"https://cfg.example\"\n", want: "https://cfg.example"},
		{name: "environment over config", cfg: "web-url = \"https://cfg.example\"\n", env: "https://env.example", want: "https://env.example"},
		{
			name:  "flag over environment and config",
			cfg:   "web-url = \"https://cfg.example\"\n",
			env:   "https://env.example",
			flags: FlagSettings{WebURL: "https://flag.example", WebURLSet: true},
			want:  "https://flag.example",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			xdg := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", xdg)
			t.Setenv("TG_WEB_URL", tt.env)
			if tt.cfg != "" {
				configDir := filepath.Join(xdg, "tg")
				if err := os.MkdirAll(configDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(configDir, "config.toml"), []byte(tt.cfg), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			got, err := LoadConfig(tt.flags)
			if err != nil {
				t.Fatalf("loadConfig() error = %v", err)
			}
			if got.WebURL != tt.want {
				t.Fatalf("WebURL = %q, want %q", got.WebURL, tt.want)
			}
		})
	}
}

func TestLoadConfigLayeredPrecedence(t *testing.T) {
	dir := t.TempDir()
	xdg := filepath.Join(dir, "xdg")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("TG_CONFIG", "")
	t.Setenv("TG_APPVIEW", "https://env.example")
	t.Setenv("TG_PROTOCOL", "https")
	t.Setenv("TG_KNOT", "env.knot")
	t.Setenv("TG_JETSTREAM", "")

	primaryPath := filepath.Join(dir, "primary.toml")
	envFileOne := filepath.Join(dir, "env1.toml")
	envFileTwo := filepath.Join(dir, "env2.toml")
	flagFileOne := filepath.Join(dir, "flag1.toml")
	flagFileTwo := filepath.Join(dir, "flag2.toml")

	writeTestFile(t, primaryPath, strings.Join([]string{
		`appview = "https://primary.example"`,
		`account = "primary.user"`,
		`knot = "primary.knot"`,
		`ssh-port = 2200`,
		`protocol = "ssh"`,
		`via = "bobbin"`,
		`request-timeout = "40s"`,
		`[ui]`,
		`color = "always"`,
		`pager = "less -FRX"`,
		`[templates.default]`,
		`ticket_list = "primary"`,
		`ticket_view = "keep"`,
		"",
	}, "\n"))
	writeTestFile(t, envFileOne, strings.Join([]string{
		`appview = "https://envfile1.example"`,
		`knot = "envfile1.knot"`,
		`jetstream = "wss://envfile1.example"`,
		`[ui]`,
		`color = "auto"`,
		"",
	}, "\n"))
	writeTestFile(t, envFileTwo, strings.Join([]string{
		`knot = "envfile2.knot"`,
		`ssh-port = 2202`,
		"",
	}, "\n"))
	writeTestFile(t, flagFileOne, strings.Join([]string{
		`appview = "https://flagfile1.example"`,
		`ssh-port = 2210`,
		`[templates.default]`,
		`ticket_list = "flagfile1"`,
		"",
	}, "\n"))
	writeTestFile(t, flagFileTwo, strings.Join([]string{
		`ssh-port = 2222`,
		`via = "knot"`,
		"",
	}, "\n"))

	// Include an empty path segment to verify SplitConfigFileList ignores it cleanly.
	t.Setenv("TG_CONFIG_FILES", strings.Join([]string{"", envFileOne, "", envFileTwo, ""}, string(os.PathListSeparator)))
	t.Setenv("TG_CONFIG_ITEMS", strings.Join([]string{
		"",
		"  ",
		"appview=https://envitem.example",
		"act-as=envitem.org",
		`ui.color=never`,
		"request-timeout=50s",
		"",
	}, "\r\n"))

	got, err := LoadConfig(FlagSettings{
		ConfigPath:  primaryPath,
		ConfigSet:   true,
		ConfigFiles: []string{flagFileOne, flagFileTwo},
		ConfigOverrides: []string{
			"appview=https://override.example",
			"request-timeout=1m15s",
			"anonymous=true",
			"templates.mine.ticket_list=row(id, title)",
			`colors."state open"=blue`,
		},
		Appview:    "https://flag.example",
		AppviewSet: true,
	})
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}

	// Dedicated CLI flag beats --config-set, TG_CONFIG_ITEMS, --config-file, TG_CONFIG_FILES, TG_*, and primary config.
	if got.Appview != "https://flag.example" {
		t.Fatalf("Appview = %q, want https://flag.example", got.Appview)
	}
	// Primary config kept when nothing higher overrides it.
	if got.Account != "primary.user" {
		t.Fatalf("Account = %q, want primary.user", got.Account)
	}
	// TG_* env beats primary config when no higher layer sets it.
	if got.Protocol != "https" {
		t.Fatalf("Protocol = %q, want https", got.Protocol)
	}
	// Later TG_CONFIG_FILES beats earlier TG_CONFIG_FILES and TG_* env (including empty TG_JETSTREAM).
	if got.Knot != "envfile2.knot" {
		t.Fatalf("Knot = %q, want envfile2.knot", got.Knot)
	}
	if got.Jetstream != "wss://envfile1.example" {
		t.Fatalf("Jetstream = %q, want wss://envfile1.example", got.Jetstream)
	}
	// Later --config-file beats earlier --config-file and TG_CONFIG_FILES.
	if got.SSHPort != "2222" {
		t.Fatalf("SSHPort = %q, want 2222", got.SSHPort)
	}
	if got.Via != "knot" {
		t.Fatalf("Via = %q, want knot", got.Via)
	}
	// TG_CONFIG_ITEMS beats config files, and --config-set beats TG_CONFIG_ITEMS.
	if got.ActAs != "envitem.org" {
		t.Fatalf("ActAs = %q, want envitem.org", got.ActAs)
	}
	if got.RequestTimeout != 75*time.Second {
		t.Fatalf("RequestTimeout = %v, want 1m15s", got.RequestTimeout)
	}
	if !got.Anonymous || got.ReadAuth != "none" {
		t.Fatalf("Anonymous=%v ReadAuth=%q, want true / none", got.Anonymous, got.ReadAuth)
	}

	// Nested tables recursively merge across layers while preserving untouched sibling keys.
	ui, ok := asConfigTable(got.Values["ui"])
	if !ok {
		t.Fatalf("ui table missing: %#v", got.Values["ui"])
	}
	if ui["color"] != "never" || ui["pager"] != "less -FRX" {
		t.Fatalf("ui table = %#v, want color=never pager=less -FRX", ui)
	}
	templates, ok := asConfigTable(got.Values["templates"])
	if !ok {
		t.Fatalf("templates table missing: %#v", got.Values["templates"])
	}
	defaultTpl, ok := asConfigTable(templates["default"])
	if !ok || defaultTpl["ticket_list"] != "flagfile1" || defaultTpl["ticket_view"] != "keep" {
		t.Fatalf("templates.default = %#v", templates["default"])
	}
	mineTpl, ok := asConfigTable(templates["mine"])
	if !ok || mineTpl["ticket_list"] != "row(id, title)" {
		t.Fatalf("templates.mine = %#v", templates["mine"])
	}
	colors, ok := asConfigTable(got.Values["colors"])
	if !ok || colors["state open"] != "blue" {
		t.Fatalf("colors = %#v", got.Values["colors"])
	}
}

func TestLoadConfigOverrideClearsAnonymousAndJetstream(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("TG_CONFIG", "")
	t.Setenv("TG_CONFIG_FILES", "")
	t.Setenv("TG_CONFIG_ITEMS", "")
	t.Setenv("TG_ANONYMOUS", "1")
	t.Setenv("TG_JETSTREAM", "wss://env.example")

	got, err := LoadConfig(FlagSettings{
		ConfigOverrides: []string{
			"anonymous=false",
			"read-auth=signed",
			"jetstream=",
		},
	})
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}
	if got.Anonymous {
		t.Fatal("Anonymous = true, want false")
	}
	if got.ReadAuth != "signed" {
		t.Fatalf("ReadAuth = %q, want signed", got.ReadAuth)
	}
	if got.Jetstream != "" {
		t.Fatalf("Jetstream = %q, want empty", got.Jetstream)
	}
}

func TestLoadConfigAllowsExistingConfigPathContainingEquals(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TG_CONFIG", "")
	t.Setenv("TG_CONFIG_FILES", "")
	t.Setenv("TG_CONFIG_ITEMS", "")

	path := filepath.Join(dir, "env=prod.toml")
	writeTestFile(t, path, "appview = \"https://prod.example\"\nprotocol = \"https\"\n")

	got, err := LoadConfig(FlagSettings{ConfigPath: path, ConfigSet: true})
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}
	if got.Appview != "https://prod.example" || got.Protocol != "https" {
		t.Fatalf("got = %+v", got)
	}
}

func TestParseConfigOverride(t *testing.T) {
	tests := []struct {
		name     string
		item     string
		wantPath []string
		wantVal  any
		wantErr  bool
	}{
		{
			name:     "bare string URL with query equals",
			item:     "appview=https://alt.example?a=1&b=2",
			wantPath: []string{"appview"},
			wantVal:  "https://alt.example?a=1&b=2",
		},
		{
			name:     "quoted TOML string with spaces around equals",
			item:     `appview = "https://alt.example"`,
			wantPath: []string{"appview"},
			wantVal:  "https://alt.example",
		},
		{
			name:     "TOML boolean",
			item:     "anonymous=false",
			wantPath: []string{"anonymous"},
			wantVal:  false,
		},
		{
			name:     "TOML integer",
			item:     "ssh-port=2222",
			wantPath: []string{"ssh-port"},
			wantVal:  int64(2222),
		},
		{
			name:     "empty value",
			item:     "jetstream=",
			wantPath: []string{"jetstream"},
			wantVal:  "",
		},
		{
			name:     "duration bare string",
			item:     "request-timeout=90s",
			wantPath: []string{"request-timeout"},
			wantVal:  "90s",
		},
		{
			name:     "quoted key with space",
			item:     `colors."state open"=blue`,
			wantPath: []string{"colors", "state open"},
			wantVal:  "blue",
		},
		{
			name:     "quoted key containing equals",
			item:     `"a=b"=value`,
			wantPath: []string{"a=b"},
			wantVal:  "value",
		},
		{
			name:     "quoted key containing dot stays single segment",
			item:     `"a.b".c=ok`,
			wantPath: []string{"a.b", "c"},
			wantVal:  "ok",
		},
		{
			name:     "expression starting with single quote falls back to bare string",
			item:     "templates.x.id='#' ++ self",
			wantPath: []string{"templates", "x", "id"},
			wantVal:  "'#' ++ self",
		},
		{
			name:     "TOML array",
			item:     `extra.tags=["a", "b"]`,
			wantPath: []string{"extra", "tags"},
			wantVal:  []any{"a", "b"},
		},
		{
			name:     "multiline value cannot inject extra keys",
			item:     "note=1\nother = 2",
			wantPath: []string{"note"},
			wantVal:  "1\nother = 2",
		},
		{
			name:     "multiline bare value with comment line stays literal string",
			item:     "note=true\n# heading",
			wantPath: []string{"note"},
			wantVal:  "true\n# heading",
		},
		{name: "missing equals", item: "nonsense", wantErr: true},
		{name: "empty key", item: "=value", wantErr: true},
		{name: "invalid dotted key", item: "a..b=value", wantErr: true},
		{name: "comment in key", item: "a #=1", wantErr: true},
		{name: "newline in key", item: "a\nb=1", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotPath, gotVal, err := parseConfigOverride(tt.item)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseConfigOverride(%q) = (%v, %#v, nil), want error", tt.item, gotPath, gotVal)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseConfigOverride(%q) error = %v", tt.item, err)
			}
			if !reflect.DeepEqual(gotPath, tt.wantPath) {
				t.Fatalf("path = %#v, want %#v", gotPath, tt.wantPath)
			}
			if !reflect.DeepEqual(gotVal, tt.wantVal) {
				t.Fatalf("value = %#v (%T), want %#v (%T)", gotVal, gotVal, tt.wantVal, tt.wantVal)
			}
		})
	}
}

func TestParseConfigKeyPathRejectsCommentInjection(t *testing.T) {
	for _, bad := range []string{"", "a = 0 #", "a\nb", "a..b", "a #"} {
		if path, ok := parseConfigKeyPath(bad); ok {
			t.Fatalf("parseConfigKeyPath(%q) = (%v, true), want false", bad, path)
		}
	}
}

func TestLoadConfigRejectsInvalidLayeredSources(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.toml")
	malformed := filepath.Join(dir, "bad.toml")
	writeTestFile(t, malformed, "appview = [\n")

	tests := []struct {
		name      string
		envFiles  string
		envItems  string
		flags     FlagSettings
		wantError string
	}{
		{
			name:      "empty primary config flag",
			flags:     FlagSettings{ConfigPath: "", ConfigSet: true},
			wantError: "read config",
		},
		{
			name:      "empty config-file flag",
			flags:     FlagSettings{ConfigFiles: []string{""}},
			wantError: "--config-file",
		},
		{
			name:      "missing config-file flag",
			flags:     FlagSettings{ConfigFiles: []string{missing}},
			wantError: "--config-file",
		},
		{
			name:      "malformed config-file flag",
			flags:     FlagSettings{ConfigFiles: []string{malformed}},
			wantError: "--config-file",
		},
		{
			name:      "missing TG_CONFIG_FILES entry",
			envFiles:  missing,
			wantError: "TG_CONFIG_FILES",
		},
		{
			name:      "malformed TG_CONFIG_FILES entry",
			envFiles:  malformed,
			wantError: "TG_CONFIG_FILES",
		},
		{
			name:      "malformed config-set override",
			flags:     FlagSettings{ConfigOverrides: []string{"badoverride"}},
			wantError: "--config-set",
		},
		{
			name:      "malformed TG_CONFIG_ITEMS entry",
			envItems:  "not-an-assignment",
			wantError: "TG_CONFIG_ITEMS",
		},
		{
			name:      "non-string appview override",
			flags:     FlagSettings{ConfigOverrides: []string{"appview.host=https://alt.example"}},
			wantError: "invalid appview",
		},
		{
			name:      "composite anonymous override",
			flags:     FlagSettings{ConfigOverrides: []string{"anonymous=[true]"}},
			wantError: "invalid anonymous",
		},
		{
			name:      "non-scalar ssh-port override",
			flags:     FlagSettings{ConfigOverrides: []string{"ssh-port=[22]"}},
			wantError: "invalid ssh-port",
		},
		{
			name:      "invalid request-timeout override",
			flags:     FlagSettings{ConfigOverrides: []string{"request-timeout=0s"}},
			wantError: "invalid request-timeout",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("TG_CONFIG", "")
			t.Setenv("TG_CONFIG_FILES", tt.envFiles)
			t.Setenv("TG_CONFIG_ITEMS", tt.envItems)

			_, err := LoadConfig(tt.flags)
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("loadConfig() error = %v, want substring %q", err, tt.wantError)
			}
		})
	}
}

func TestLoadConfigPreservesLegacyViperCompatibility(t *testing.T) {
	t.Run("case-insensitive known keys across layers", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		t.Setenv("TG_CONFIG", "")
		t.Setenv("TG_CONFIG_FILES", "")
		t.Setenv("TG_CONFIG_ITEMS", "")

		primary := filepath.Join(dir, "config.toml")
		writeTestFile(t, primary, "APPVIEW = \"https://mirror.example\"\nREAD-AUTH = \"none\"\n")

		got, err := LoadConfig(FlagSettings{
			ConfigPath:      primary,
			ConfigSet:       true,
			ConfigOverrides: []string{"APPVIEW=https://override.example"},
		})
		if err != nil {
			t.Fatalf("loadConfig() error = %v", err)
		}
		if got.Appview != "https://override.example" || got.ReadAuth != "none" {
			t.Fatalf("got = %+v", got)
		}
	})

	t.Run("extensionless config fallback and config.toml precedence", func(t *testing.T) {
		xdg := t.TempDir()
		configDir := filepath.Join(xdg, "tg")
		if err := os.MkdirAll(configDir, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("XDG_CONFIG_HOME", xdg)
		t.Setenv("TG_CONFIG", "")
		t.Setenv("TG_CONFIG_FILES", "")
		t.Setenv("TG_CONFIG_ITEMS", "")

		writeTestFile(t, filepath.Join(configDir, "config"), "knot = \"extensionless.knot\"\n")
		got, err := LoadConfig(FlagSettings{})
		if err != nil {
			t.Fatalf("loadConfig(extensionless) error = %v", err)
		}
		if got.Knot != "extensionless.knot" {
			t.Fatalf("Knot = %q, want extensionless.knot", got.Knot)
		}

		writeTestFile(t, filepath.Join(configDir, "config.toml"), "knot = \"toml.knot\"\n")
		got, err = LoadConfig(FlagSettings{})
		if err != nil {
			t.Fatalf("loadConfig(config.toml) error = %v", err)
		}
		if got.Knot != "toml.knot" {
			t.Fatalf("Knot = %q, want toml.knot", got.Knot)
		}
	})

	t.Run("legacy anonymous and ssh-port scalar coercions", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		t.Setenv("TG_CONFIG", "")
		t.Setenv("TG_CONFIG_FILES", "")
		t.Setenv("TG_CONFIG_ITEMS", "")
		t.Setenv("TG_ANONYMOUS", "")

		primary := filepath.Join(dir, "config.toml")
		writeTestFile(t, primary, "anonymous = 1\nssh-port = 22.0\n")
		got, err := LoadConfig(FlagSettings{ConfigPath: primary, ConfigSet: true})
		if err != nil {
			t.Fatalf("loadConfig(anonymous=1) error = %v", err)
		}
		if !got.Anonymous || got.ReadAuth != "none" || got.SSHPort != "22" {
			t.Fatalf("got = %+v", got)
		}

		writeTestFile(t, primary, "anonymous = 0\n")
		got, err = LoadConfig(FlagSettings{ConfigPath: primary, ConfigSet: true})
		if err != nil {
			t.Fatalf("loadConfig(anonymous=0) error = %v", err)
		}
		if got.Anonymous || got.ReadAuth != "viewer" {
			t.Fatalf("got = %+v", got)
		}

		t.Setenv("TG_ANONYMOUS", "unrecognized")
		got, err = LoadConfig(FlagSettings{})
		if err != nil {
			t.Fatalf("loadConfig(TG_ANONYMOUS=unrecognized) error = %v", err)
		}
		if got.Anonymous {
			t.Fatalf("Anonymous = true, want false")
		}
	})
}

func writeTestFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestLoadConfigAccountExplicitAcrossLayers(t *testing.T) {
	dir := t.TempDir()
	primary := filepath.Join(dir, "primary.toml")
	overlayNoAccount := filepath.Join(dir, "overlay-no-account.toml")
	overlayAccount := filepath.Join(dir, "overlay-account.toml")
	writeTestFile(t, primary, "account = \"primary.user\"\n")
	writeTestFile(t, overlayNoAccount, "protocol = \"https\"\n")
	writeTestFile(t, overlayAccount, "account = \"overlay.user\"\n")

	tests := []struct {
		name         string
		envAccount   string
		envItems     string
		flags        FlagSettings
		wantAccount  string
		wantExplicit bool
	}{
		{
			name:         "primary config does not override checkout pin",
			flags:        FlagSettings{ConfigPath: primary, ConfigSet: true},
			wantAccount:  "primary.user",
			wantExplicit: false,
		},
		{
			name:         "unrelated overlay and override preserve non-explicit account",
			flags:        FlagSettings{ConfigPath: primary, ConfigSet: true, ConfigFiles: []string{overlayNoAccount}, ConfigOverrides: []string{"protocol=ssh"}},
			wantAccount:  "primary.user",
			wantExplicit: false,
		},
		{
			name:         "whitespace TG_ACCOUNT is ignored",
			envAccount:   "   ",
			flags:        FlagSettings{ConfigPath: primary, ConfigSet: true},
			wantAccount:  "primary.user",
			wantExplicit: false,
		},
		{
			name:         "TG_ACCOUNT marks account explicit",
			envAccount:   "env.user",
			flags:        FlagSettings{ConfigPath: primary, ConfigSet: true},
			wantAccount:  "env.user",
			wantExplicit: true,
		},
		{
			name:         "config-file account marks account explicit",
			flags:        FlagSettings{ConfigPath: primary, ConfigSet: true, ConfigFiles: []string{overlayAccount}},
			wantAccount:  "overlay.user",
			wantExplicit: true,
		},
		{
			name:         "TG_CONFIG_ITEMS account marks account explicit",
			envItems:     "account=item.user\n",
			flags:        FlagSettings{ConfigPath: primary, ConfigSet: true},
			wantAccount:  "item.user",
			wantExplicit: true,
		},
		{
			name:         "config-set account marks account explicit",
			flags:        FlagSettings{ConfigPath: primary, ConfigSet: true, ConfigOverrides: []string{"account=override.user"}},
			wantAccount:  "override.user",
			wantExplicit: true,
		},
		{
			name:         "flag account marks account explicit",
			flags:        FlagSettings{ConfigPath: primary, ConfigSet: true, Account: "flag.user", AccountSet: true},
			wantAccount:  "flag.user",
			wantExplicit: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("TG_CONFIG", "")
			t.Setenv("TG_CONFIG_FILES", "")
			t.Setenv("TG_CONFIG_ITEMS", tt.envItems)
			t.Setenv("TG_ACCOUNT", tt.envAccount)

			got, err := LoadConfig(tt.flags)
			if err != nil {
				t.Fatalf("loadConfig() error = %v", err)
			}
			if got.Account != tt.wantAccount || got.AccountExplicit != tt.wantExplicit {
				t.Fatalf("Account=%q AccountExplicit=%v, want %q / %v", got.Account, got.AccountExplicit, tt.wantAccount, tt.wantExplicit)
			}
		})
	}
}

func TestLoadConfigWritePolicyPrecedence(t *testing.T) {
	tests := []struct {
		name  string
		cfg   string
		env   map[string]string
		flags FlagSettings
		want  backend.WritePolicy
	}{
		{
			name: "defaults",
			want: backend.DefaultWritePolicy(),
		},
		{
			name: "config with duration and rollback",
			cfg:  "[write]\nretries = 4\nbackoff = \"constant\"\nretry-delay = \"500ms\"\non-attest-failure = \"rollback\"\n",
			want: backend.WritePolicy{
				Attempts:        4,
				Backoff:         backend.BackoffConstant,
				RetryDelay:      500 * time.Millisecond,
				MaxBackoff:      backend.DefaultWriteMaxBackoff,
				MaxWait:         backend.DefaultWriteMaxWait,
				OnAttestFailure: backend.OnAttestFailureRollback,
			},
		},
		{
			name: "config accepts integer milliseconds for retry-delay",
			cfg:  "[write]\nretries = 2\nbackoff = \"none\"\nretry-delay = 250\non-attest-failure = \"keep\"\n",
			want: backend.WritePolicy{
				Attempts:        2,
				Backoff:         backend.BackoffNone,
				RetryDelay:      250 * time.Millisecond,
				MaxBackoff:      backend.DefaultWriteMaxBackoff,
				MaxWait:         backend.DefaultWriteMaxWait,
				OnAttestFailure: backend.OnAttestFailureKeep,
			},
		},
		{
			name: "environment overrides config",
			cfg:  "[write]\nretries = 2\nbackoff = \"constant\"\nretry-delay = \"100ms\"\non-attest-failure = \"defer\"\n",
			env: map[string]string{
				"TG_WRITE_RETRIES":           "5",
				"TG_WRITE_BACKOFF":           "exponential",
				"TG_WRITE_RETRY_DELAY":       "750",
				"TG_WRITE_ON_ATTEST_FAILURE": "rollback",
			},
			want: backend.WritePolicy{
				Attempts:        5,
				Backoff:         backend.BackoffExponential,
				RetryDelay:      750 * time.Millisecond,
				MaxBackoff:      backend.DefaultWriteMaxBackoff,
				MaxWait:         backend.DefaultWriteMaxWait,
				OnAttestFailure: backend.OnAttestFailureRollback,
			},
		},
		{
			name: "flags override environment and config",
			cfg:  "[write]\nretries = 2\nbackoff = \"constant\"\nretry-delay = \"100ms\"\non-attest-failure = \"defer\"\n",
			env: map[string]string{
				"TG_WRITE_RETRIES":           "5",
				"TG_WRITE_BACKOFF":           "exponential",
				"TG_WRITE_RETRY_DELAY":       "750ms",
				"TG_WRITE_ON_ATTEST_FAILURE": "rollback",
			},
			flags: FlagSettings{
				WriteRetries:       3,
				WriteRetriesSet:    true,
				WriteBackoff:       "none",
				WriteBackoffSet:    true,
				WriteRetryDelay:    0,
				WriteRetryDelaySet: true,
				OnAttestFailure:    "keep",
				OnAttestFailureSet: true,
			},
			want: backend.WritePolicy{
				Attempts:        3,
				Backoff:         backend.BackoffNone,
				RetryDelay:      0,
				MaxBackoff:      backend.DefaultWriteMaxBackoff,
				MaxWait:         backend.DefaultWriteMaxWait,
				OnAttestFailure: backend.OnAttestFailureKeep,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			xdg := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", xdg)
			t.Setenv("TG_CONFIG", "")
			t.Setenv("TG_CONFIG_FILES", "")
			t.Setenv("TG_CONFIG_ITEMS", "")
			for _, key := range []string{"TG_WRITE_RETRIES", "TG_WRITE_BACKOFF", "TG_WRITE_RETRY_DELAY", "TG_WRITE_ON_ATTEST_FAILURE"} {
				if val, ok := tt.env[key]; ok {
					t.Setenv(key, val)
				} else {
					t.Setenv(key, "")
					if err := os.Unsetenv(key); err != nil {
						t.Fatal(err)
					}
				}
			}
			if tt.cfg != "" {
				configDir := filepath.Join(xdg, "tg")
				if err := os.MkdirAll(configDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(configDir, "config.toml"), []byte(tt.cfg), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			got, err := LoadConfig(tt.flags)
			if err != nil {
				t.Fatalf("loadConfig() error = %v", err)
			}
			if got.Write != tt.want {
				t.Fatalf("Write = %+v, want %+v", got.Write, tt.want)
			}
		})
	}
}

func TestLoadConfigWritePolicyLayeredPrecedence(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TG_CONFIG", "")
	t.Setenv("TG_WRITE_RETRIES", "2")
	t.Setenv("TG_WRITE_BACKOFF", "constant")
	t.Setenv("TG_WRITE_RETRY_DELAY", "100ms")
	t.Setenv("TG_WRITE_ON_ATTEST_FAILURE", "keep")

	primary := filepath.Join(dir, "primary.toml")
	envFile := filepath.Join(dir, "env.toml")
	flagFile := filepath.Join(dir, "flag.toml")

	writeTestFile(t, primary, "[WRITE]\nRETRIES = 6\nbackoff = \"none\"\nretry-delay = \"50ms\"\non-attest-failure = \"defer\"\n")
	writeTestFile(t, envFile, "[write]\nretries = 3\nretry-delay = 200\n")
	writeTestFile(t, flagFile, "[write]\nbackoff = \"exponential\"\n")

	t.Setenv("TG_CONFIG_FILES", envFile)
	t.Setenv("TG_CONFIG_ITEMS", "write.retries=4\nwrite.on-attest-failure=rollback\n")

	got, err := LoadConfig(FlagSettings{
		ConfigPath:      primary,
		ConfigSet:       true,
		ConfigFiles:     []string{flagFile},
		ConfigOverrides: []string{"WRITE.RETRY-DELAY=400ms", "write.retries=5"},
		WriteRetries:    7,
		WriteRetriesSet: true,
	})
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}
	want := backend.WritePolicy{
		Attempts:        7,                          // dedicated flag beats --config-set
		Backoff:         backend.BackoffExponential, // --config-file beats TG_WRITE_BACKOFF
		RetryDelay:      400 * time.Millisecond,     // --config-set beats TG_CONFIG_FILES
		MaxBackoff:      backend.DefaultWriteMaxBackoff,
		MaxWait:         backend.DefaultWriteMaxWait,
		OnAttestFailure: backend.OnAttestFailureRollback, // TG_CONFIG_ITEMS beats TG_WRITE_ON_ATTEST_FAILURE
	}
	if got.Write != want {
		t.Fatalf("Write = %+v, want %+v", got.Write, want)
	}
}

func TestLoadConfigRejectsInvalidWritePolicy(t *testing.T) {
	tests := []struct {
		name  string
		cfg   string
		env   map[string]string
		flags FlagSettings
		want  string
	}{
		{name: "zero retries in config", cfg: "[write]\nretries = 0\n", want: "retries"},
		{name: "excessive retries in config", cfg: "[write]\nretries = 11\n", want: "retries"},
		{name: "malformed retries in env", env: map[string]string{"TG_WRITE_RETRIES": "many"}, want: "retries"},
		{name: "boolean retries in config", cfg: "[write]\nretries = true\n", want: "retries"},
		{name: "unknown backoff", cfg: "[write]\nbackoff = \"linear\"\n", want: "backoff"},
		{name: "empty backoff", cfg: "[write]\nbackoff = \"\"\n", want: "backoff"},
		{name: "negative retry-delay", cfg: "[write]\nretry-delay = \"-5ms\"\n", want: "retry-delay"},
		{name: "excessive retry-delay", cfg: "[write]\nretry-delay = \"1m\"\n", want: "retry-delay"},
		{name: "malformed retry-delay", env: map[string]string{"TG_WRITE_RETRY_DELAY": "slow"}, want: "retry-delay"},
		{name: "unknown on-attest-failure", cfg: "[write]\non-attest-failure = \"ignore\"\n", want: "on-attest-failure"},
		{name: "flag invalid retries", flags: FlagSettings{WriteRetries: 0, WriteRetriesSet: true}, want: "retries"},
		{name: "flag invalid on-attest-failure", flags: FlagSettings{OnAttestFailure: "drop", OnAttestFailureSet: true}, want: "on-attest-failure"},
		{name: "non-table write override", flags: FlagSettings{ConfigOverrides: []string{"write=invalid"}}, want: "write"},
		{name: "invalid write.retries config-set", flags: FlagSettings{ConfigOverrides: []string{"write.retries=12"}}, want: "retries"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			xdg := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", xdg)
			t.Setenv("TG_CONFIG", "")
			t.Setenv("TG_CONFIG_FILES", "")
			t.Setenv("TG_CONFIG_ITEMS", "")
			for _, key := range []string{"TG_WRITE_RETRIES", "TG_WRITE_BACKOFF", "TG_WRITE_RETRY_DELAY", "TG_WRITE_ON_ATTEST_FAILURE"} {
				if val, ok := tt.env[key]; ok {
					t.Setenv(key, val)
				} else {
					t.Setenv(key, "")
					if err := os.Unsetenv(key); err != nil {
						t.Fatal(err)
					}
				}
			}
			if tt.cfg != "" {
				configDir := filepath.Join(xdg, "tg")
				if err := os.MkdirAll(configDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(configDir, "config.toml"), []byte(tt.cfg), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			if _, err := LoadConfig(tt.flags); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("loadConfig() error = %v, want error mentioning %q", err, tt.want)
			}
		})
	}
}

func TestCheckoutConfigFollowsSymlinkBeforeParent(t *testing.T) {
	dir := t.TempDir()
	subdir := filepath.Join(dir, "checkout", "src")
	if err := os.MkdirAll(subdir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(subdir, filepath.Join(dir, "link")); err != nil {
		t.Skip(err)
	}
	writeTestFile(t, filepath.Join(dir, "settings.toml"), "account = 'other.example'\n")
	writeTestFile(t, filepath.Join(dir, "checkout", "settings.toml"), "account = 'checkout.example'\n")
	cfg, err := LoadConfig(FlagSettings{
		WorkingDirectory: filepath.Join(dir, "link"),
		ConfigFiles:      []string{"../settings.toml"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Account != "checkout.example" {
		t.Fatalf("got account %q, want checkout.example", cfg.Account)
	}
}
