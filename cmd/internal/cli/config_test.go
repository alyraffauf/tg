package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/commands"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

func clearTGEnv(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	for _, key := range []string{
		"PAGER",
		"VISUAL",
		"EDITOR",
		"TG_CONFIG",
		"TG_CONFIG_FILES",
		"TG_CONFIG_ITEMS",
		"TG_ACCOUNT",
		"TG_ACT_AS",
		"TG_ANONYMOUS",
		"TG_APPVIEW",
		"TG_DEBUG",
		"TG_DIFF_PAGER",
		"TG_EDITOR",
		"TG_FOSTER_KNOT",
		"TG_INTERACTIVE",
		"TG_JETSTREAM",
		"TG_KNOT",
		"TG_LOG",
		"TG_PAGER",
		"TG_PROTOCOL",
		"TG_QUIET",
		"TG_READ_AUTH",
		"TG_REQUEST_TIMEOUT",
		"TG_SSH_PORT",
		"TG_COLOR",
		"TG_UI_COLOR",
		"TG_HYPERLINKS",
		"TG_UI_HYPERLINKS",
		"TG_GRAPHICS",
		"TG_UI_GRAPHICS",
		"TG_TEMPLATE",
		"TG_UI_TEMPLATE",
		"TG_VERBOSE",
		"TG_VIA",
		"TG_WEB_URL",
		"TG_WRITE_BACKOFF",
		"TG_WRITE_ON_ATTEST_FAILURE",
		"TG_WRITE_RETRIES",
		"TG_WRITE_RETRY_DELAY",
	} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatalf("unset %s: %v", key, err)
		}
	}
}

func TestConfigListDefaultsAndOrigins(t *testing.T) {
	clearTGEnv(t)
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	wantConfigPath := filepath.Join(xdg, "tg", "config.toml")

	t.Run("no overrides hides defaults by default", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"config", "list"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith(config list) error = %v stderr=%q", err, stderr.String())
		}
		if !strings.Contains(stdout.String(), "--include-defaults") {
			t.Fatalf("stdout = %q, want hint about --include-defaults", stdout.String())
		}

		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"config", "list", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith(config list --json) error = %v stderr=%q", err, stderr.String())
		}
		var result backend.ConfigListResult
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("unmarshal json: %v\n%s", err, stdout.String())
		}
		if result.ConfigPath != wantConfigPath {
			t.Fatalf("ConfigPath = %q, want %q", result.ConfigPath, wantConfigPath)
		}
		if len(result.Items) != 0 {
			t.Fatalf("Items = %+v, want empty", result.Items)
		}
	})

	t.Run("include-defaults lists all known keys", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"config", "ls", "--include-defaults", "--show-origin", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith(config ls --include-defaults --json) error = %v stderr=%q", err, stderr.String())
		}
		var result backend.ConfigListResult
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("unmarshal json: %v\n%s", err, stdout.String())
		}
		if len(result.Items) != len(termui.ConfigKeys) {
			t.Fatalf("len(Items) = %d, want %d", len(result.Items), len(termui.ConfigKeys))
		}
		for i, item := range result.Items {
			if item.Key != termui.ConfigKeys[i] {
				t.Fatalf("Items[%d].Key = %q, want %q", i, item.Key, termui.ConfigKeys[i])
			}
			if !item.IsDefault || item.Source != backend.ConfigSourceDefault || item.Origin != "" {
				t.Fatalf("Items[%d] = %+v, want default origin", i, item)
			}
		}
	})

	t.Run("layered origins across config, env, and flags", func(t *testing.T) {
		clearTGEnv(t)
		xdgLayered := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", xdgLayered)
		t.Setenv("XDG_DATA_HOME", t.TempDir())

		configDir := filepath.Join(xdgLayered, "tg")
		if err := os.MkdirAll(configDir, 0o700); err != nil {
			t.Fatal(err)
		}
		configFile := filepath.Join(configDir, "config.toml")
		content := strings.Join([]string{
			`appview = "https://api.tangled.org"`,
			`knot = "knot.example"`,
			`ssh-port = 2200`,
			`protocol = "https"`,
			`via = "knot"`,
			`jetstream = "wss://cfg.example"`,
			`web-url = "https://cfg.example"`,
		}, "\n") + "\n"
		if err := os.WriteFile(configFile, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		t.Setenv("TG_PROTOCOL", "ssh")
		t.Setenv("TG_JETSTREAM", "")
		t.Setenv("TG_WEB_URL", "https://env.example")

		var stdout, stderr bytes.Buffer
		args := []string{"--via", "bobbin", "--anonymous", "config", "list", "--show-origin", "--json"}
		if err := ExecuteWith(args, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith() error = %v stderr=%q", err, stderr.String())
		}
		var result backend.ConfigListResult
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("unmarshal json: %v\n%s", err, stdout.String())
		}
		byKey := make(map[string]backend.ConfigSetting, len(result.Items))
		for _, item := range result.Items {
			byKey[item.Key] = item
		}

		want := map[string]backend.ConfigSetting{
			"anonymous": {Key: "anonymous", Value: "true", Default: "false", IsDefault: false, Source: backend.ConfigSourceFlag, Origin: "--anonymous"},
			"appview":   {Key: "appview", Value: termui.DefaultAppview, Default: termui.DefaultAppview, IsDefault: false, Source: backend.ConfigSourceConfig, Origin: configFile},
			"jetstream": {Key: "jetstream", Value: "", Default: backend.DefaultJetstream, IsDefault: false, Source: backend.ConfigSourceEnv, Origin: "TG_JETSTREAM"},
			"knot":      {Key: "knot", Value: "knot.example", Default: "", IsDefault: false, Source: backend.ConfigSourceConfig, Origin: configFile},
			"protocol":  {Key: "protocol", Value: "ssh", Default: "ssh", IsDefault: false, Source: backend.ConfigSourceEnv, Origin: "TG_PROTOCOL"},
			"read-auth": {Key: "read-auth", Value: "none", Default: "viewer", IsDefault: false, Source: backend.ConfigSourceFlag, Origin: "--anonymous"},
			"ssh-port":  {Key: "ssh-port", Value: "2200", Default: "22", IsDefault: false, Source: backend.ConfigSourceConfig, Origin: configFile},
			"via":       {Key: "via", Value: "bobbin", Default: "bobbin", IsDefault: false, Source: backend.ConfigSourceFlag, Origin: "--via"},
			"web-url":   {Key: "web-url", Value: "https://env.example", Default: backend.DefaultWebURL, IsDefault: false, Source: backend.ConfigSourceEnv, Origin: "TG_WEB_URL"},
		}
		if len(byKey) != len(want) {
			t.Fatalf("got keys %v, want %v", byKey, want)
		}
		for key, expected := range want {
			if got := byKey[key]; got != expected {
				t.Errorf("%s = %+v, want %+v", key, got, expected)
			}
		}

		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"--via", "bobbin", "--anonymous", "config", "list", "--show-origin"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("human config list error = %v stderr=%q", err, stderr.String())
		}
		humanOut := stdout.String()
		for _, expected := range []string{"KEY", "VALUE", "ORIGIN", "config:" + configFile, "env:TG_PROTOCOL", "flag:--anonymous", "flag:--via"} {
			if !strings.Contains(humanOut, expected) {
				t.Errorf("human output missing %q:\n%s", expected, humanOut)
			}
		}

		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"--via", "bobbin", "config", "list", "--show-origin", "--markdown"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("markdown config list error = %v stderr=%q", err, stderr.String())
		}
		mdOut := stdout.String()
		for _, expected := range []string{"| Key | Value | Origin |", "`via`", "`flag:--via`"} {
			if !strings.Contains(mdOut, expected) {
				t.Errorf("markdown output missing %q:\n%s", expected, mdOut)
			}
		}
	})

	t.Run("key filter", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"config", "list", "appview", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config list appview error = %v stderr=%q", err, stderr.String())
		}
		var emptyResult backend.ConfigListResult
		if err := json.Unmarshal(stdout.Bytes(), &emptyResult); err != nil {
			t.Fatal(err)
		}
		if len(emptyResult.Items) != 0 {
			t.Fatalf("expected 0 items for default key without --include-defaults, got %+v", emptyResult.Items)
		}

		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"config", "list", "--include-defaults", "appview", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config list --include-defaults appview error = %v stderr=%q", err, stderr.String())
		}
		var single backend.ConfigListResult
		if err := json.Unmarshal(stdout.Bytes(), &single); err != nil {
			t.Fatal(err)
		}
		if len(single.Items) != 1 || single.Items[0].Key != "appview" {
			t.Fatalf("single = %+v", single.Items)
		}

		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"config", "list", "nonexistent"}, nil, &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "unknown config key") {
			t.Fatalf("error = %v, want unknown config key", err)
		}
	})
}

func TestConfigGet(t *testing.T) {
	clearTGEnv(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	t.Run("human, json, and markdown for default and overridden keys", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"config", "get", "APPVIEW"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config get APPVIEW error = %v stderr=%q", err, stderr.String())
		}
		if got := stdout.String(); got != termui.DefaultAppview+"\n" {
			t.Fatalf("stdout = %q, want %q", got, termui.DefaultAppview+"\n")
		}

		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"--request-timeout", "45s", "config", "get", "request-timeout", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config get request-timeout --json error = %v stderr=%q", err, stderr.String())
		}
		var setting backend.ConfigSetting
		if err := json.Unmarshal(stdout.Bytes(), &setting); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		want := backend.ConfigSetting{
			Key:       "request-timeout",
			Value:     "45s",
			Default:   backend.DefaultRequestTimeout.String(),
			IsDefault: false,
			Source:    backend.ConfigSourceFlag,
			Origin:    "--request-timeout",
		}
		if setting != want {
			t.Fatalf("setting = %+v, want %+v", setting, want)
		}

		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"config", "get", "web-url", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config get web-url default error = %v stderr=%q", err, stderr.String())
		}
		var webDefault backend.ConfigSetting
		if err := json.Unmarshal(stdout.Bytes(), &webDefault); err != nil {
			t.Fatalf("unmarshal web-url default: %v", err)
		}
		wantWebDefault := backend.ConfigSetting{
			Key:       "web-url",
			Value:     backend.DefaultWebURL,
			Default:   backend.DefaultWebURL,
			IsDefault: true,
			Source:    backend.ConfigSourceDefault,
		}
		if webDefault != wantWebDefault {
			t.Fatalf("web-url default = %+v, want %+v", webDefault, wantWebDefault)
		}

		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"--web-url", "https://flag.example", "config", "get", "web-url", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config get web-url flag error = %v stderr=%q", err, stderr.String())
		}
		var webFlag backend.ConfigSetting
		if err := json.Unmarshal(stdout.Bytes(), &webFlag); err != nil {
			t.Fatalf("unmarshal web-url flag: %v", err)
		}
		wantWebFlag := backend.ConfigSetting{
			Key:       "web-url",
			Value:     "https://flag.example",
			Default:   backend.DefaultWebURL,
			IsDefault: false,
			Source:    backend.ConfigSourceFlag,
			Origin:    "--web-url",
		}
		if webFlag != wantWebFlag {
			t.Fatalf("web-url flag = %+v, want %+v", webFlag, wantWebFlag)
		}

		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"config", "get", "protocol", "--markdown"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config get protocol --markdown error = %v stderr=%q", err, stderr.String())
		}
		if got := stdout.String(); got != "`ssh`\n" {
			t.Fatalf("markdown stdout = %q, want %q", got, "`ssh`\n")
		}
	})

	t.Run("anonymous false flag restores default read-auth", func(t *testing.T) {
		clearTGEnv(t)
		xdg := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", xdg)
		t.Setenv("XDG_DATA_HOME", t.TempDir())
		configDir := filepath.Join(xdg, "tg")
		if err := os.MkdirAll(configDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(configDir, "config.toml"), []byte("anonymous = true\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"--anonymous=false", "config", "get", "read-auth", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("error = %v stderr=%q", err, stderr.String())
		}
		var setting backend.ConfigSetting
		if err := json.Unmarshal(stdout.Bytes(), &setting); err != nil {
			t.Fatal(err)
		}
		if setting.Value != "viewer" || !setting.IsDefault || setting.Source != backend.ConfigSourceDefault {
			t.Fatalf("read-auth = %+v, want default viewer", setting)
		}
	})

	t.Run("higher precedence read-auth flag overrides config anonymous", func(t *testing.T) {
		clearTGEnv(t)
		xdg := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", xdg)
		t.Setenv("XDG_DATA_HOME", t.TempDir())
		configDir := filepath.Join(xdg, "tg")
		if err := os.MkdirAll(configDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(configDir, "config.toml"), []byte("anonymous = true\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"--read-auth", "signed", "config", "get", "read-auth", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("error = %v stderr=%q", err, stderr.String())
		}
		var setting backend.ConfigSetting
		if err := json.Unmarshal(stdout.Bytes(), &setting); err != nil {
			t.Fatal(err)
		}
		want := backend.ConfigSetting{
			Key:       "read-auth",
			Value:     "signed",
			Default:   "viewer",
			IsDefault: false,
			Source:    backend.ConfigSourceFlag,
			Origin:    "--read-auth",
		}
		if setting != want {
			t.Fatalf("read-auth = %+v, want %+v", setting, want)
		}
	})

	t.Run("empty read-auth and via normalize to runtime defaults", func(t *testing.T) {
		clearTGEnv(t)
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		t.Setenv("XDG_DATA_HOME", t.TempDir())

		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"--read-auth=", "config", "get", "read-auth"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("read-auth error = %v stderr=%q", err, stderr.String())
		}
		if got := stdout.String(); got != "viewer\n" {
			t.Fatalf("read-auth stdout = %q, want viewer", got)
		}

		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"--via=", "config", "get", "via"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("via error = %v stderr=%q", err, stderr.String())
		}
		if got := stdout.String(); got != "bobbin\n" {
			t.Fatalf("via stdout = %q, want bobbin", got)
		}
	})

	t.Run("NewRoot directly honors inspection flags", func(t *testing.T) {
		clearTGEnv(t)
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		t.Setenv("XDG_DATA_HOME", t.TempDir())

		root := NewRoot(&app.Service{})
		var stdout, stderr bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		root.SetArgs([]string{"--appview", "https://direct.example", "config", "get", "appview", "--json"})
		if err := root.Execute(); err != nil {
			t.Fatalf("NewRoot Execute() error = %v stderr=%q", err, stderr.String())
		}
		var setting backend.ConfigSetting
		if err := json.Unmarshal(stdout.Bytes(), &setting); err != nil {
			t.Fatal(err)
		}
		if setting.Value != "https://direct.example" || setting.Source != backend.ConfigSourceFlag || setting.Origin != "--appview" {
			t.Fatalf("setting = %+v", setting)
		}
	})

	t.Run("unknown key fails", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"config", "get", "unknown"}, nil, &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "unknown config key") {
			t.Fatalf("error = %v, want unknown config key", err)
		}
	})
}

func TestConfigPath(t *testing.T) {
	clearTGEnv(t)
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	defaultPath := filepath.Join(xdg, "tg", "config.toml")

	t.Run("default missing file", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"config", "path"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config path error = %v stderr=%q", err, stderr.String())
		}
		if got := stdout.String(); got != defaultPath+"\n" {
			t.Fatalf("stdout = %q, want %q", got, defaultPath+"\n")
		}

		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"config", "path", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config path --json error = %v stderr=%q", err, stderr.String())
		}
		var result backend.ConfigPathResult
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		want := backend.ConfigPathResult{Path: defaultPath, Exists: false, Source: backend.ConfigSourceDefault}
		if result != want {
			t.Fatalf("result = %+v, want %+v", result, want)
		}
	})

	t.Run("default existing file", func(t *testing.T) {
		if err := os.MkdirAll(filepath.Dir(defaultPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(defaultPath, []byte("protocol = \"https\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"config", "path", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config path --json error = %v stderr=%q", err, stderr.String())
		}
		var result backend.ConfigPathResult
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		want := backend.ConfigPathResult{Path: defaultPath, Exists: true, Source: backend.ConfigSourceDefault}
		if result != want {
			t.Fatalf("result = %+v, want %+v", result, want)
		}
	})

	t.Run("env and flag overrides", func(t *testing.T) {
		envFile := filepath.Join(t.TempDir(), "env.toml")
		flagFile := filepath.Join(t.TempDir(), "flag.toml")
		if err := os.WriteFile(envFile, []byte(""), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(flagFile, []byte(""), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("TG_CONFIG", envFile)

		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"config", "path", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config path env error = %v stderr=%q", err, stderr.String())
		}
		var envResult backend.ConfigPathResult
		if err := json.Unmarshal(stdout.Bytes(), &envResult); err != nil {
			t.Fatal(err)
		}
		if envResult != (backend.ConfigPathResult{Path: envFile, Exists: true, Source: backend.ConfigSourceEnv, Origin: "TG_CONFIG"}) {
			t.Fatalf("envResult = %+v", envResult)
		}

		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"--config", flagFile, "config", "path", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config path flag error = %v stderr=%q", err, stderr.String())
		}
		var flagResult backend.ConfigPathResult
		if err := json.Unmarshal(stdout.Bytes(), &flagResult); err != nil {
			t.Fatal(err)
		}
		if flagResult != (backend.ConfigPathResult{Path: flagFile, Exists: true, Source: backend.ConfigSourceFlag, Origin: "--config"}) {
			t.Fatalf("flagResult = %+v", flagResult)
		}

		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"--config", flagFile, "config", "path", "--markdown"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config path markdown error = %v stderr=%q", err, stderr.String())
		}
		if got := stdout.String(); got != "`"+flagFile+"`\n" {
			t.Fatalf("markdown stdout = %q", got)
		}
	})

	t.Run("works when config file is missing or malformed and rejects empty flag", func(t *testing.T) {
		clearTGEnv(t)
		xdgBad := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", xdgBad)
		t.Setenv("XDG_DATA_HOME", t.TempDir())
		t.Setenv("TG_REQUEST_TIMEOUT", "not-a-duration")

		badPath := filepath.Join(xdgBad, "tg", "config.toml")
		if err := os.MkdirAll(filepath.Dir(badPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(badPath, []byte("appview = ["), 0o600); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"config", "path", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config path with malformed file error = %v stderr=%q", err, stderr.String())
		}
		var badResult backend.ConfigPathResult
		if err := json.Unmarshal(stdout.Bytes(), &badResult); err != nil {
			t.Fatal(err)
		}
		if badResult != (backend.ConfigPathResult{Path: badPath, Exists: true, Source: backend.ConfigSourceDefault}) {
			t.Fatalf("badResult = %+v", badResult)
		}

		missingPath := filepath.Join(t.TempDir(), "missing.toml")
		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"--config", missingPath, "config", "path", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config path with missing explicit file error = %v stderr=%q", err, stderr.String())
		}
		var missingResult backend.ConfigPathResult
		if err := json.Unmarshal(stdout.Bytes(), &missingResult); err != nil {
			t.Fatal(err)
		}
		if missingResult != (backend.ConfigPathResult{Path: missingPath, Exists: false, Source: backend.ConfigSourceFlag, Origin: "--config"}) {
			t.Fatalf("missingResult = %+v", missingResult)
		}

		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"--config=", "config", "path"}, nil, &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "must not be empty") {
			t.Fatalf("empty --config error = %v", err)
		}
	})
}

func TestAuthDirCommand(t *testing.T) {
	clearTGEnv(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dataHome := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dataHome)

	wantDir := filepath.Join(dataHome, "tg")
	wantCreds := filepath.Join(wantDir, "credentials.json")

	var stdout, stderr bytes.Buffer
	if err := ExecuteWith([]string{"auth", "dir"}, nil, &stdout, &stderr); err != nil {
		t.Fatalf("auth dir error = %v stderr=%q", err, stderr.String())
	}
	if got := stdout.String(); got != wantDir+"\n" {
		t.Fatalf("stdout = %q, want %q", got, wantDir+"\n")
	}

	stdout.Reset()
	stderr.Reset()
	if err := ExecuteWith([]string{"auth", "dir", "--json"}, nil, &stdout, &stderr); err != nil {
		t.Fatalf("auth dir --json error = %v stderr=%q", err, stderr.String())
	}
	var result backend.AuthDirResult
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if result.Path != wantDir || result.CredentialsFile != wantCreds || result.DefaultStorage != "keyring" || result.Exists {
		t.Fatalf("result before mkdir = %+v, want Exists=false", result)
	}
	if _, statErr := os.Stat(wantDir); !os.IsNotExist(statErr) {
		t.Fatalf("auth dir created %q unexpectedly: %v", wantDir, statErr)
	}

	if err := os.MkdirAll(wantDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if err := ExecuteWith([]string{"auth", "dir", "--json"}, nil, &stdout, &stderr); err != nil {
		t.Fatalf("auth dir --json after mkdir error = %v stderr=%q", err, stderr.String())
	}
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("unmarshal after mkdir: %v", err)
	}
	if !result.Exists {
		t.Fatalf("result after mkdir = %+v, want Exists=true", result)
	}

	stdout.Reset()
	stderr.Reset()
	if err := ExecuteWith([]string{"auth", "dir", "--markdown"}, nil, &stdout, &stderr); err != nil {
		t.Fatalf("auth dir --markdown error = %v stderr=%q", err, stderr.String())
	}
	if got := stdout.String(); got != "`"+wantDir+"`\n" {
		t.Fatalf("markdown stdout = %q, want %q", got, "`"+wantDir+"`\n")
	}

	if err := commands.NewAuthDirCommand(&app.Service{}).ValidateArgs([]string{"extra"}); err == nil {
		t.Fatal("auth dir accepted positional argument")
	}
}

func TestConfigKeyCompletion(t *testing.T) {
	clearTGEnv(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	var stdout, stderr bytes.Buffer
	if err := ExecuteWith([]string{"__complete", "config", "get", "r"}, nil, &stdout, &stderr); err != nil {
		t.Fatalf("__complete error = %v stderr=%q", err, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "read-auth") || !strings.Contains(out, "request-timeout") {
		t.Fatalf("completion output = %q, want read-auth and request-timeout", out)
	}

	stdout.Reset()
	stderr.Reset()
	if err := ExecuteWith([]string{"__complete", "config", "get", "w"}, nil, &stdout, &stderr); err != nil {
		t.Fatalf("__complete web-url error = %v stderr=%q", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "web-url") {
		t.Fatalf("completion output = %q, want web-url", stdout.String())
	}
}

func TestConfigAccountPinnedInGitCheckout(t *testing.T) {
	clearTGEnv(t)
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	configDir := filepath.Join(xdg, "tg")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "config.toml"), []byte("account = \"config.example\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	repoDir := t.TempDir()
	runGit := func(cmd *exec.Cmd) {
		t.Helper()
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", cmd.Args, err, out)
		}
	}
	runGit(exec.CommandContext(t.Context(), "git", "init"))
	runGit(exec.CommandContext(t.Context(), "git", "config", "--local", "tangled.user", "did:plc:pinneduser"))
	t.Chdir(repoDir)

	t.Run("git tangled.user overrides config file account", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"config", "get", "account", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config get account error = %v stderr=%q", err, stderr.String())
		}
		var setting backend.ConfigSetting
		if err := json.Unmarshal(stdout.Bytes(), &setting); err != nil {
			t.Fatal(err)
		}
		want := backend.ConfigSetting{
			Key:       "account",
			Value:     "did:plc:pinneduser",
			Default:   "",
			IsDefault: false,
			Source:    backend.ConfigSourceGit,
			Origin:    "tangled.user",
		}
		if setting != want {
			t.Fatalf("account = %+v, want %+v", setting, want)
		}

		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"config", "list", "--show-origin"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config list error = %v stderr=%q", err, stderr.String())
		}
		if !strings.Contains(stdout.String(), "git:tangled.user") || !strings.Contains(stdout.String(), "did:plc:pinneduser") {
			t.Fatalf("human config list = %q, want git:tangled.user and did:plc:pinneduser", stdout.String())
		}
	})

	t.Run("TG_ACCOUNT and --account override git tangled.user", func(t *testing.T) {
		t.Setenv("TG_ACCOUNT", "env.example")

		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"config", "get", "account", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config get account (env) error = %v stderr=%q", err, stderr.String())
		}
		var envSetting backend.ConfigSetting
		if err := json.Unmarshal(stdout.Bytes(), &envSetting); err != nil {
			t.Fatal(err)
		}
		if envSetting.Value != "env.example" || envSetting.Source != backend.ConfigSourceEnv || envSetting.Origin != "TG_ACCOUNT" {
			t.Fatalf("env account = %+v", envSetting)
		}

		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"--account", "flag.example", "config", "get", "account", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config get account (flag) error = %v stderr=%q", err, stderr.String())
		}
		var flagSetting backend.ConfigSetting
		if err := json.Unmarshal(stdout.Bytes(), &flagSetting); err != nil {
			t.Fatal(err)
		}
		if flagSetting.Value != "flag.example" || flagSetting.Source != backend.ConfigSourceFlag || flagSetting.Origin != "--account" {
			t.Fatalf("flag account = %+v", flagSetting)
		}
	})

	t.Run("config path avoids git access", func(t *testing.T) {
		t.Setenv("PATH", "")
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"config", "path", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config path with empty PATH error = %v stderr=%q", err, stderr.String())
		}
		var result backend.ConfigPathResult
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Path != filepath.Join(configDir, "config.toml") || !result.Exists {
			t.Fatalf("result = %+v", result)
		}
	})
}

func TestConfigLayeredFilesAndOverrideOrigins(t *testing.T) {
	clearTGEnv(t)
	dir := t.TempDir()
	xdg := filepath.Join(dir, "xdg")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))

	primaryPath := filepath.Join(xdg, "tg", "config.toml")
	envFile := filepath.Join(dir, "env.toml")
	flagFile := filepath.Join(dir, "flag.toml")
	if err := os.MkdirAll(filepath.Dir(primaryPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(primaryPath, []byte("appview = \"https://primary.example\"\nprotocol = \"ssh\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envFile, []byte("knot = \"envfile.knot\"\nprotocol = \"https\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(flagFile, []byte("ssh-port = 2222\nanonymous = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TG_CONFIG_FILES", envFile)
	t.Setenv("TG_CONFIG_ITEMS", "act-as=envitem.org\n")

	var stdout, stderr bytes.Buffer
	args := []string{
		"--config-file", flagFile,
		"--config-set", "read-auth=signed",
		"--config-set", "via=knot",
		"config", "list", "--show-origin", "--json",
	}
	if err := ExecuteWith(args, nil, &stdout, &stderr); err != nil {
		t.Fatalf("ExecuteWith() error = %v stderr=%q", err, stderr.String())
	}
	var result backend.ConfigListResult
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, stdout.String())
	}
	byKey := make(map[string]backend.ConfigSetting, len(result.Items))
	for _, item := range result.Items {
		byKey[item.Key] = item
	}

	want := map[string]backend.ConfigSetting{
		"act-as":    {Key: "act-as", Value: "envitem.org", Default: "", IsDefault: false, Source: backend.ConfigSourceEnv, Origin: "TG_CONFIG_ITEMS"},
		"anonymous": {Key: "anonymous", Value: "true", Default: "false", IsDefault: false, Source: backend.ConfigSourceConfig, Origin: flagFile},
		"appview":   {Key: "appview", Value: "https://primary.example", Default: termui.DefaultAppview, IsDefault: false, Source: backend.ConfigSourceConfig, Origin: primaryPath},
		"knot":      {Key: "knot", Value: "envfile.knot", Default: "", IsDefault: false, Source: backend.ConfigSourceConfig, Origin: envFile},
		"protocol":  {Key: "protocol", Value: "https", Default: "ssh", IsDefault: false, Source: backend.ConfigSourceConfig, Origin: envFile},
		"read-auth": {Key: "read-auth", Value: "signed", Default: "viewer", IsDefault: false, Source: backend.ConfigSourceFlag, Origin: "--config-set"},
		"ssh-port":  {Key: "ssh-port", Value: "2222", Default: "22", IsDefault: false, Source: backend.ConfigSourceConfig, Origin: flagFile},
		"via":       {Key: "via", Value: "knot", Default: "bobbin", IsDefault: false, Source: backend.ConfigSourceFlag, Origin: "--config-set"},
	}
	if len(byKey) != len(want) {
		t.Fatalf("got keys %v, want %v", byKey, want)
	}
	for key, expected := range want {
		if got := byKey[key]; got != expected {
			t.Errorf("%s = %+v, want %+v", key, got, expected)
		}
	}
}

func TestConfigWritePolicyInspectionAndOrigins(t *testing.T) {
	clearTGEnv(t)
	dir := t.TempDir()
	xdg := filepath.Join(dir, "xdg")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))

	primaryPath := filepath.Join(xdg, "tg", "config.toml")
	if err := os.MkdirAll(filepath.Dir(primaryPath), 0o700); err != nil {
		t.Fatal(err)
	}
	primaryTOML := "[write]\nretries = 3\nbackoff = \"constant\"\nretry-delay = 500\non-attest-failure = \"keep\"\n"
	if err := os.WriteFile(primaryPath, []byte(primaryTOML), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("layered write origins across config, env, overrides, and flags", func(t *testing.T) {
		t.Setenv("TG_WRITE_BACKOFF", "none")
		t.Setenv("TG_CONFIG_ITEMS", "write.retry-delay=750ms\n")
		var stdout, stderr bytes.Buffer
		args := []string{
			"--write-retries=5",
			"--on-attest-failure=rollback",
			"config", "list", "write", "--show-origin", "--json",
		}
		if err := ExecuteWith(args, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith() error = %v stderr=%q", err, stderr.String())
		}
		var result backend.ConfigListResult
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, stdout.String())
		}
		want := []backend.ConfigSetting{
			{Key: "write.backoff", Value: "none", Default: "exponential", IsDefault: false, Source: backend.ConfigSourceEnv, Origin: "TG_WRITE_BACKOFF"},
			{Key: "write.on-attest-failure", Value: "rollback", Default: "defer", IsDefault: false, Source: backend.ConfigSourceFlag, Origin: "--on-attest-failure"},
			{Key: "write.retries", Value: "5", Default: "1", IsDefault: false, Source: backend.ConfigSourceFlag, Origin: "--write-retries"},
			{Key: "write.retry-delay", Value: "750ms", Default: "250ms", IsDefault: false, Source: backend.ConfigSourceEnv, Origin: "TG_CONFIG_ITEMS"},
		}
		if len(result.Items) != len(want) {
			t.Fatalf("items = %+v, want %+v", result.Items, want)
		}
		for i := range want {
			if result.Items[i] != want[i] {
				t.Errorf("items[%d] = %+v, want %+v", i, result.Items[i], want[i])
			}
		}
	})

	t.Run("inline write table override resets omitted keys to defaults", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		args := []string{
			"--config-set", `write={retries = 4}`,
			"config", "list", "write", "--include-defaults", "--show-origin", "--json",
		}
		if err := ExecuteWith(args, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith() error = %v stderr=%q", err, stderr.String())
		}
		var result backend.ConfigListResult
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, stdout.String())
		}
		want := []backend.ConfigSetting{
			{Key: "write.backoff", Value: "exponential", Default: "exponential", IsDefault: true, Source: backend.ConfigSourceDefault},
			{Key: "write.on-attest-failure", Value: "defer", Default: "defer", IsDefault: true, Source: backend.ConfigSourceDefault},
			{Key: "write.retries", Value: "4", Default: "1", IsDefault: false, Source: backend.ConfigSourceFlag, Origin: "--config-set"},
			{Key: "write.retry-delay", Value: "250ms", Default: "250ms", IsDefault: true, Source: backend.ConfigSourceDefault},
		}
		if len(result.Items) != len(want) {
			t.Fatalf("items = %+v, want %+v", result.Items, want)
		}
		for i := range want {
			if result.Items[i] != want[i] {
				t.Errorf("items[%d] = %+v, want %+v", i, result.Items[i], want[i])
			}
		}
	})

	t.Run("config get and completion cover write keys", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"config", "get", "write.retry-delay", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config get write.retry-delay error = %v stderr=%q", err, stderr.String())
		}
		var setting backend.ConfigSetting
		if err := json.Unmarshal(stdout.Bytes(), &setting); err != nil {
			t.Fatal(err)
		}
		want := backend.ConfigSetting{
			Key:       "write.retry-delay",
			Value:     "500ms",
			Default:   "250ms",
			IsDefault: false,
			Source:    backend.ConfigSourceConfig,
			Origin:    primaryPath,
		}
		if setting != want {
			t.Fatalf("write.retry-delay = %+v, want %+v", setting, want)
		}

		root := NewRoot(&app.Service{})
		var directOut bytes.Buffer
		root.SetOut(&directOut)
		root.SetArgs([]string{"--write-retry-delay=1s", "config", "get", "write.retry-delay", "--json"})
		if err := root.Execute(); err != nil {
			t.Fatalf("NewRoot direct write flag error = %v", err)
		}
		var directSetting backend.ConfigSetting
		if err := json.Unmarshal(directOut.Bytes(), &directSetting); err != nil {
			t.Fatal(err)
		}
		if directSetting.Value != "1s" || directSetting.Source != backend.ConfigSourceFlag || directSetting.Origin != "--write-retry-delay" {
			t.Fatalf("directSetting = %+v", directSetting)
		}

		matches, _ := termui.CompleteConfigKeyArg(nil, nil, "write.")
		if strings.Join(matches, ",") != "write.backoff,write.on-attest-failure,write.retries,write.retry-delay" {
			t.Fatalf("completion matches = %v", matches)
		}
	})
}

func TestConfigUIAndColorsInspectionAndOrigins(t *testing.T) {
	clearTGEnv(t)
	dir := t.TempDir()
	xdg := filepath.Join(dir, "xdg")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))

	primaryPath := filepath.Join(xdg, "tg", "config.toml")
	if err := os.MkdirAll(filepath.Dir(primaryPath), 0o700); err != nil {
		t.Fatal(err)
	}
	primaryTOML := strings.Join([]string{
		`[ui]`,
		`color = "never"`,
		`hyperlinks = "never"`,
		`graphics = "none"`,
		``,
		`[colors]`,
		`heading = { fg = "#F0F6FC", bold = true }`,
		`"state open" = "green"`,
	}, "\n") + "\n"
	if err := os.WriteFile(primaryPath, []byte(primaryTOML), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("layered ui origins including env aliases, overrides, flags, and valid colors table", func(t *testing.T) {
		t.Setenv("TG_UI_COLOR", "always")
		t.Setenv("TG_COLOR", "never")
		t.Setenv("TG_UI_HYPERLINKS", "always")
		var stdout, stderr bytes.Buffer
		args := []string{
			"--graphics=kitty",
			"config", "list", "ui", "--show-origin", "--json",
		}
		if err := ExecuteWith(args, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith() error = %v stderr=%q", err, stderr.String())
		}
		var result backend.ConfigListResult
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, stdout.String())
		}
		want := []backend.ConfigSetting{
			{Key: "ui.color", Value: "never", Default: "auto", IsDefault: false, Source: backend.ConfigSourceEnv, Origin: "TG_COLOR"},
			{Key: "ui.graphics", Value: "kitty", Default: "auto", IsDefault: false, Source: backend.ConfigSourceFlag, Origin: "--graphics"},
			{Key: "ui.hyperlinks", Value: "always", Default: "auto", IsDefault: false, Source: backend.ConfigSourceEnv, Origin: "TG_UI_HYPERLINKS"},
		}
		if len(result.Items) != len(want) {
			t.Fatalf("items = %+v, want %+v", result.Items, want)
		}
		for i := range want {
			if result.Items[i] != want[i] {
				t.Errorf("items[%d] = %+v, want %+v", i, result.Items[i], want[i])
			}
		}
	})

	t.Run("inline ui table override resets omitted keys and preserves colors table", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		args := []string{
			"--config-set", `ui={graphics = "kitty"}`,
			"config", "list", "ui", "--include-defaults", "--show-origin", "--json",
		}
		if err := ExecuteWith(args, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith() error = %v stderr=%q", err, stderr.String())
		}
		var result backend.ConfigListResult
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, stdout.String())
		}
		want := []backend.ConfigSetting{
			{Key: "ui.color", Value: "auto", Default: "auto", IsDefault: true, Source: backend.ConfigSourceDefault},
			{Key: "ui.graphics", Value: "kitty", Default: "auto", IsDefault: false, Source: backend.ConfigSourceFlag, Origin: "--config-set"},
			{Key: "ui.hyperlinks", Value: "auto", Default: "auto", IsDefault: true, Source: backend.ConfigSourceDefault},
			{Key: "ui.template", Value: "default", Default: "default", IsDefault: true, Source: backend.ConfigSourceDefault},
		}
		if len(result.Items) != len(want) {
			t.Fatalf("items = %+v, want %+v", result.Items, want)
		}
		for i := range want {
			if result.Items[i] != want[i] {
				t.Errorf("items[%d] = %+v, want %+v", i, result.Items[i], want[i])
			}
		}
	})

	t.Run("config get, NewRoot flags, completion, and colors validation", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"config", "get", "ui.color", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config get ui.color error = %v stderr=%q", err, stderr.String())
		}
		var setting backend.ConfigSetting
		if err := json.Unmarshal(stdout.Bytes(), &setting); err != nil {
			t.Fatal(err)
		}
		want := backend.ConfigSetting{
			Key:       "ui.color",
			Value:     "never",
			Default:   "auto",
			IsDefault: false,
			Source:    backend.ConfigSourceConfig,
			Origin:    primaryPath,
		}
		if setting != want {
			t.Fatalf("ui.color = %+v, want %+v", setting, want)
		}

		root := NewRoot(&app.Service{})
		var directOut bytes.Buffer
		root.SetOut(&directOut)
		root.SetArgs([]string{"--hyperlinks=always", "config", "get", "ui.hyperlinks", "--json"})
		if err := root.Execute(); err != nil {
			t.Fatalf("NewRoot direct --hyperlinks error = %v", err)
		}
		var directSetting backend.ConfigSetting
		if err := json.Unmarshal(directOut.Bytes(), &directSetting); err != nil {
			t.Fatal(err)
		}
		if directSetting.Value != "always" || directSetting.Source != backend.ConfigSourceFlag || directSetting.Origin != "--hyperlinks" {
			t.Fatalf("directSetting = %+v", directSetting)
		}

		matches, _ := termui.CompleteConfigKeyArg(nil, nil, "ui.")
		if strings.Join(matches, ",") != "ui.color,ui.graphics,ui.hyperlinks,ui.template" {
			t.Fatalf("completion matches = %v", matches)
		}

		// Invalid [colors] values fail human config loading, are deferred for --json, and skipped by config path.
		badCfg := filepath.Join(dir, "bad-colors.toml")
		if err := os.WriteFile(badCfg, []byte("[colors]\nheading = \"not-a-color\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"--config", badCfg, "config", "get", "ui.color"}, nil, &stdout, &stderr); err == nil {
			t.Fatal("expected error for invalid [colors] color value")
		}
		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"--config", badCfg, "config", "get", "ui.color", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("--json should defer [colors] error, got err = %v stderr=%q", err, stderr.String())
		}
		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"--config", badCfg, "config", "path"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config path should skip [colors] validation, got err = %v", err)
		}
	})
}

func TestConfigUITemplateInspectionAndOrigins(t *testing.T) {
	clearTGEnv(t)
	dir := t.TempDir()
	xdg := filepath.Join(dir, "xdg")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))

	primaryPath := filepath.Join(xdg, "tg", "config.toml")
	if err := os.MkdirAll(filepath.Dir(primaryPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(primaryPath, []byte("template = \"compact\"\n[templates.compact]\nticket_list = \"key\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("top-level template fallback and env aliases", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"config", "get", "ui.template", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config get ui.template error = %v stderr=%q", err, stderr.String())
		}
		var setting backend.ConfigSetting
		if err := json.Unmarshal(stdout.Bytes(), &setting); err != nil {
			t.Fatal(err)
		}
		want := backend.ConfigSetting{
			Key:       "ui.template",
			Value:     "compact",
			Default:   "default",
			IsDefault: false,
			Source:    backend.ConfigSourceConfig,
			Origin:    primaryPath,
		}
		if setting != want {
			t.Fatalf("ui.template = %+v, want %+v", setting, want)
		}

		t.Setenv("TG_TEMPLATE", "markdown")
		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"config", "get", "ui.template", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("TG_TEMPLATE config get ui.template error = %v stderr=%q", err, stderr.String())
		}
		if err := json.Unmarshal(stdout.Bytes(), &setting); err != nil {
			t.Fatal(err)
		}
		if setting.Value != "markdown" || setting.Source != backend.ConfigSourceEnv || setting.Origin != "TG_TEMPLATE" {
			t.Fatalf("TG_TEMPLATE setting = %+v", setting)
		}

		t.Setenv("TG_UI_TEMPLATE", "json")
		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"config", "get", "ui.template", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("TG_UI_TEMPLATE config get ui.template error = %v stderr=%q", err, stderr.String())
		}
		if err := json.Unmarshal(stdout.Bytes(), &setting); err != nil {
			t.Fatal(err)
		}
		if setting.Value != "json" || setting.Source != backend.ConfigSourceEnv || setting.Origin != "TG_UI_TEMPLATE" {
			t.Fatalf("TG_UI_TEMPLATE setting = %+v", setting)
		}
	})

	t.Run("flag origin, template path skip, and config templates registration", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"-T", "json", "config", "get", "ui.template"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("-T json config get ui.template error = %v stderr=%q", err, stderr.String())
		}
		var setting backend.ConfigSetting
		if err := json.Unmarshal(stdout.Bytes(), &setting); err != nil {
			t.Fatalf("unmarshal -T json: %v\n%s", err, stdout.String())
		}
		if setting.Value != "json" || setting.Source != backend.ConfigSourceFlag || setting.Origin != "--template" {
			t.Fatalf("-T json setting = %+v", setting)
		}

		badCfg := filepath.Join(dir, "broken.toml")
		if err := os.WriteFile(badCfg, []byte("not valid toml = ["), 0o600); err != nil {
			t.Fatal(err)
		}
		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"--config", badCfg, "-T", "json", "config", "path"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("-T json config path error = %v stderr=%q", err, stderr.String())
		}
		var pathRes backend.ConfigPathResult
		if err := json.Unmarshal(stdout.Bytes(), &pathRes); err != nil {
			t.Fatalf("unmarshal -T json config path: %v\n%s", err, stdout.String())
		}
		if pathRes.Path != badCfg || !pathRes.Exists {
			t.Fatalf("pathRes = %+v", pathRes)
		}

		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"config", "templates", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config templates error = %v stderr=%q", err, stderr.String())
		}
		if !strings.Contains(stdout.String(), `"activeTemplate"`) {
			t.Fatalf("config templates output = %q", stdout.String())
		}
	})
}

func TestConfigLoggingInspectionAndOrigins(t *testing.T) {
	clearTGEnv(t)
	dir := t.TempDir()
	xdg := filepath.Join(dir, "xdg")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))

	primaryPath := filepath.Join(xdg, "tg", "config.toml")
	if err := os.MkdirAll(filepath.Dir(primaryPath), 0o700); err != nil {
		t.Fatal(err)
	}
	content := "quiet = true\nverbose = 1\ndebug = false\nlog = \"app=debug\"\n"
	if err := os.WriteFile(primaryPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("layered origins across config, env, overrides, and flags", func(t *testing.T) {
		t.Setenv("TG_LOG", "http=info")
		t.Setenv("TG_DEBUG", "true")
		var stdout, stderr bytes.Buffer
		args := []string{
			"--verbose", "--verbose",
			"--config-set", "quiet=false",
			"config", "list", "--show-origin", "--json",
		}
		if err := ExecuteWith(args, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith() error = %v stderr=%q", err, stderr.String())
		}
		var result backend.ConfigListResult
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, stdout.String())
		}
		byKey := make(map[string]backend.ConfigSetting, len(result.Items))
		for _, item := range result.Items {
			byKey[item.Key] = item
		}
		want := map[string]backend.ConfigSetting{
			"debug":   {Key: "debug", Value: "true", Default: "false", IsDefault: false, Source: backend.ConfigSourceEnv, Origin: "TG_DEBUG"},
			"log":     {Key: "log", Value: "http=info", Default: "", IsDefault: false, Source: backend.ConfigSourceEnv, Origin: "TG_LOG"},
			"quiet":   {Key: "quiet", Value: "false", Default: "false", IsDefault: false, Source: backend.ConfigSourceFlag, Origin: "--config-set"},
			"verbose": {Key: "verbose", Value: "2", Default: "0", IsDefault: false, Source: backend.ConfigSourceFlag, Origin: "--verbose"},
		}
		for key, expected := range want {
			if got := byKey[key]; got != expected {
				t.Errorf("%s = %+v, want %+v", key, got, expected)
			}
		}
	})

	t.Run("config get and NewRoot direct flags for logging settings", func(t *testing.T) {
		root := NewRoot(&app.Service{})
		var directOut bytes.Buffer
		root.SetOut(&directOut)
		root.SetArgs([]string{"--debug", "config", "get", "debug", "--json"})
		if err := root.Execute(); err != nil {
			t.Fatalf("NewRoot --debug error = %v", err)
		}
		var setting backend.ConfigSetting
		if err := json.Unmarshal(directOut.Bytes(), &setting); err != nil {
			t.Fatal(err)
		}
		if setting.Value != "true" || setting.Source != backend.ConfigSourceFlag || setting.Origin != "--debug" {
			t.Fatalf("direct debug setting = %+v", setting)
		}
	})
}

func TestConfigPagerEditorInteractiveOrigins(t *testing.T) {
	clearTGEnv(t)
	dir := t.TempDir()
	xdg := filepath.Join(dir, "xdg")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))

	t.Run("standard env vars PAGER and VISUAL/EDITOR have env origin below config file", func(t *testing.T) {
		t.Setenv("PAGER", "less -R")
		t.Setenv("EDITOR", "vim")
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"config", "list", "--show-origin", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith() error = %v stderr=%q", err, stderr.String())
		}
		var result backend.ConfigListResult
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, stdout.String())
		}
		want := []backend.ConfigSetting{
			{Key: "editor", Value: "vim", Default: "", IsDefault: false, Source: backend.ConfigSourceEnv, Origin: "EDITOR"},
			{Key: "pager", Value: "less -R", Default: "less -FRX", IsDefault: false, Source: backend.ConfigSourceEnv, Origin: "PAGER"},
		}
		if len(result.Items) != len(want) {
			t.Fatalf("items = %+v, want %+v", result.Items, want)
		}
		for i := range want {
			if result.Items[i] != want[i] {
				t.Errorf("items[%d] = %+v, want %+v", i, result.Items[i], want[i])
			}
		}
	})

	t.Run("config file, TG_* env, overrides, and --no-pager/--non-interactive flags", func(t *testing.T) {
		primaryPath := filepath.Join(xdg, "tg", "config.toml")
		if err := os.MkdirAll(filepath.Dir(primaryPath), 0o700); err != nil {
			t.Fatal(err)
		}
		content := "pager = [\"less\", \"-R\"]\n[ui]\ndiff-pager = \"delta\"\neditor = [\"code\", \"--wait\"]\ninteractive = \"always\"\n"
		if err := os.WriteFile(primaryPath, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PAGER", "more")
		t.Setenv("VISUAL", "emacs")
		t.Setenv("TG_EDITOR", "hx")

		var stdout, stderr bytes.Buffer
		args := []string{
			"--no-pager",
			"--non-interactive",
			"config", "list", "--show-origin", "--json",
		}
		if err := ExecuteWith(args, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith() error = %v stderr=%q", err, stderr.String())
		}
		var result backend.ConfigListResult
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, stdout.String())
		}
		byKey := make(map[string]backend.ConfigSetting, len(result.Items))
		for _, item := range result.Items {
			byKey[item.Key] = item
		}
		want := map[string]backend.ConfigSetting{
			"diff-pager":  {Key: "diff-pager", Value: "false", Default: "", IsDefault: false, Source: backend.ConfigSourceFlag, Origin: "--no-pager"},
			"editor":      {Key: "editor", Value: "hx", Default: "", IsDefault: false, Source: backend.ConfigSourceEnv, Origin: "TG_EDITOR"},
			"interactive": {Key: "interactive", Value: "never", Default: "auto", IsDefault: false, Source: backend.ConfigSourceFlag, Origin: "--non-interactive"},
			"pager":       {Key: "pager", Value: "false", Default: "less -FRX", IsDefault: false, Source: backend.ConfigSourceFlag, Origin: "--no-pager"},
		}
		for key, expected := range want {
			if got := byKey[key]; got != expected {
				t.Errorf("%s = %+v, want %+v", key, got, expected)
			}
		}

		// Config file overrides standard env when no TG_* or flag is set.
		t.Setenv("TG_EDITOR", "")
		stdout.Reset()
		stderr.Reset()
		if err := ExecuteWith([]string{"config", "get", "diff-pager", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("config get diff-pager error = %v stderr=%q", err, stderr.String())
		}
		var setting backend.ConfigSetting
		if err := json.Unmarshal(stdout.Bytes(), &setting); err != nil {
			t.Fatal(err)
		}
		if setting.Value != "delta" || setting.Source != backend.ConfigSourceConfig || setting.Origin != primaryPath {
			t.Fatalf("diff-pager = %+v", setting)
		}
	})
}
