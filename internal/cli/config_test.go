package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alyraffauf/tg/internal/app"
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
	for name, flags := range map[string]flagSettings{
		"flag":        {ConfigPath: missing, ConfigSet: true},
		"environment": {},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "environment" {
				t.Setenv("TG_CONFIG", missing)
			} else {
				t.Setenv("TG_CONFIG", "")
			}
			if _, err := loadConfig(flags); err == nil || !strings.Contains(err.Error(), "read config") {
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
	if _, err := loadConfig(flagSettings{ConfigPath: path, ConfigSet: true}); err == nil {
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

			got, err := loadConfig(flagSettings{})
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

			got, err := loadConfig(flagSettings{})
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

			resolved, err := loadConfig(flagSettings{})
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
		flags flagSettings
		want  time.Duration
	}{
		{name: "default", want: app.DefaultRequestTimeout},
		{name: "config", cfg: "request-timeout = \"1m30s\"\n", want: 90 * time.Second},
		{name: "environment over config", cfg: "request-timeout = \"1m30s\"\n", env: "2m", want: 2 * time.Minute},
		{
			name:  "flag over environment and config",
			cfg:   "request-timeout = \"1m30s\"\n",
			env:   "2m",
			flags: flagSettings{RequestTimeout: 45 * time.Second, RequestTimeoutSet: true},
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

			got, err := loadConfig(tt.flags)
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
		flags flagSettings
	}{
		{name: "malformed config string", cfg: "request-timeout = \"slow\"\n"},
		{name: "non-string config value", cfg: "request-timeout = 60\n"},
		{name: "zero config duration", cfg: "request-timeout = \"0s\"\n"},
		{name: "negative config duration", cfg: "request-timeout = \"-5s\"\n"},
		{name: "invalid environment value", env: "not-a-duration"},
		{name: "zero flag duration", flags: flagSettings{RequestTimeout: 0, RequestTimeoutSet: true}},
		{name: "negative flag duration", flags: flagSettings{RequestTimeout: -time.Second, RequestTimeoutSet: true}},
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

			if _, err := loadConfig(tt.flags); err == nil || !strings.Contains(err.Error(), "request-timeout") {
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
		flags  flagSettings
		want   string
	}{
		{name: "default", want: app.DefaultJetstream},
		{name: "config", cfg: "jetstream = \"wss://cfg.example\"\n", want: "wss://cfg.example"},
		{name: "env over config", cfg: "jetstream = \"wss://cfg.example\"\n", env: "wss://env.example", envSet: true, want: "wss://env.example"},
		{name: "empty env disables config", cfg: "jetstream = \"wss://cfg.example\"\n", env: "", envSet: true, want: ""},
		{name: "flag disables", cfg: "jetstream = \"wss://cfg.example\"\n", env: "wss://env.example", envSet: true, flags: flagSettings{Jetstream: "", JetstreamSet: true}, want: ""},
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
			got, err := loadConfig(tt.flags)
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
		flags flagSettings
		want  string
	}{
		{name: "default", want: app.DefaultWebURL},
		{name: "config", cfg: "web-url = \"https://cfg.example\"\n", want: "https://cfg.example"},
		{name: "environment over config", cfg: "web-url = \"https://cfg.example\"\n", env: "https://env.example", want: "https://env.example"},
		{
			name:  "flag over environment and config",
			cfg:   "web-url = \"https://cfg.example\"\n",
			env:   "https://env.example",
			flags: flagSettings{WebURL: "https://flag.example", WebURLSet: true},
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

			got, err := loadConfig(tt.flags)
			if err != nil {
				t.Fatalf("loadConfig() error = %v", err)
			}
			if got.WebURL != tt.want {
				t.Fatalf("WebURL = %q, want %q", got.WebURL, tt.want)
			}
		})
	}
}
