package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func TestVersionFlagsPreserved(t *testing.T) {
	want := "tg version " + version + "\n"
	for _, args := range [][]string{
		{"--version"},
		{"-v"},
		{"--quiet", "--version"},
		{"--quiet", "-v"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			var stdout, stderr bytes.Buffer
			if err := ExecuteWith(args, nil, &stdout, &stderr); err != nil {
				t.Fatalf("ExecuteWith(%v) error = %v stderr = %q", args, err, stderr.String())
			}
			if stdout.String() != want {
				t.Errorf("stdout = %q, want %q", stdout.String(), want)
			}
			if stderr.Len() != 0 {
				t.Errorf("stderr = %q, want empty", stderr.String())
			}
		})
	}
}

func TestVersionWithVerboseLogsOnlyToStderr(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var stdout, stderr bytes.Buffer
	if err := ExecuteWith([]string{"--verbose", "--version"}, nil, &stdout, &stderr); err != nil {
		t.Fatalf("ExecuteWith() error = %v", err)
	}
	if want := "tg version " + version + "\n"; stdout.String() != want {
		t.Fatalf("stdout = %q, want %q", stdout.String(), want)
	}
	if !strings.Contains(stderr.String(), "level=DEBUG") || !strings.Contains(stderr.String(), "component=cli") {
		t.Fatalf("expected debug log on stderr, got %q", stderr.String())
	}
}

func TestListQueryShorthandAndQuietCoexist(t *testing.T) {
	for _, path := range [][]string{{"issue", "list"}, {"pr", "list"}} {
		t.Run(strings.Join(path, " "), func(t *testing.T) {
			args := append(append([]string{}, path...), "--quiet", "-q", "oauth", "--verbose", "--verbose")
			flags, err := parseFlagSettings(args)
			if err != nil {
				t.Fatalf("parseFlagSettings(%v) error = %v", args, err)
			}
			if !flags.Quiet || !flags.QuietSet {
				t.Fatalf("expected quiet flag set, got %+v", flags)
			}
			if flags.Verbose != 2 || !flags.VerboseSet {
				t.Fatalf("expected verbose=2, got %+v", flags)
			}

			root := NewRoot(&app.Service{})
			cmd, rest, err := root.Find(args)
			if err != nil {
				t.Fatalf("Find(%v) error = %v", args, err)
			}
			if err := cmd.ParseFlags(rest); err != nil {
				t.Fatalf("ParseFlags(%v) error = %v", rest, err)
			}
			if got, _ := cmd.Flags().GetString("query"); got != "oauth" {
				t.Fatalf("query = %q, want oauth", got)
			}
			if got, _ := cmd.Flags().GetBool("quiet"); !got {
				t.Fatal("quiet = false, want true")
			}
		})
	}
}

func TestLoadConfigQuietVerboseDebugLogPrecedence(t *testing.T) {
	writeCfg := func(t *testing.T, content string) {
		t.Helper()
		xdg := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", xdg)
		if content == "" {
			return
		}
		dir := filepath.Join(xdg, "tg")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	unsetEnvs := func(t *testing.T) {
		t.Helper()
		for _, key := range []string{"TG_QUIET", "TG_VERBOSE", "TG_DEBUG", "TG_LOG"} {
			t.Setenv(key, "")
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
	}

	t.Run("defaults", func(t *testing.T) {
		unsetEnvs(t)
		writeCfg(t, "")
		got, err := loadConfig(flagSettings{})
		if err != nil {
			t.Fatalf("loadConfig() error = %v", err)
		}
		if got.Quiet || got.Verbose != 0 || got.Debug || got.Log != "" {
			t.Fatalf("unexpected defaults: %+v", got)
		}
	})

	t.Run("config file values", func(t *testing.T) {
		unsetEnvs(t)
		writeCfg(t, "quiet = true\nverbose = 2\ndebug = true\nlog = \"http=debug\"\n")
		got, err := loadConfig(flagSettings{})
		if err != nil {
			t.Fatalf("loadConfig() error = %v", err)
		}
		if !got.Quiet || got.Verbose != 2 || !got.Debug || got.Log != "http=debug" {
			t.Fatalf("unexpected config values: %+v", got)
		}
	})

	t.Run("env overrides config", func(t *testing.T) {
		unsetEnvs(t)
		writeCfg(t, "quiet = false\nverbose = 1\ndebug = false\nlog = \"app=info\"\n")
		t.Setenv("TG_QUIET", "true")
		t.Setenv("TG_VERBOSE", "3")
		t.Setenv("TG_DEBUG", "1")
		t.Setenv("TG_LOG", "http=trace")
		got, err := loadConfig(flagSettings{})
		if err != nil {
			t.Fatalf("loadConfig() error = %v", err)
		}
		if !got.Quiet || got.Verbose != 3 || !got.Debug || got.Log != "http=trace" {
			t.Fatalf("unexpected env values: %+v", got)
		}
	})

	t.Run("empty TG_LOG and TG_VERBOSE override config", func(t *testing.T) {
		unsetEnvs(t)
		writeCfg(t, "verbose = 2\nlog = \"http=trace\"\n")
		t.Setenv("TG_VERBOSE", "")
		t.Setenv("TG_LOG", "")
		got, err := loadConfig(flagSettings{})
		if err != nil {
			t.Fatalf("loadConfig() error = %v", err)
		}
		if got.Verbose != 0 || got.Log != "" {
			t.Fatalf("expected empty env to clear verbose and log, got %+v", got)
		}
	})

	t.Run("flags override env and config including explicit false/zero", func(t *testing.T) {
		unsetEnvs(t)
		writeCfg(t, "quiet = true\nverbose = 2\ndebug = true\n")
		t.Setenv("TG_QUIET", "true")
		t.Setenv("TG_VERBOSE", "3")
		t.Setenv("TG_DEBUG", "true")
		got, err := loadConfig(flagSettings{
			Quiet:      false,
			QuietSet:   true,
			Verbose:    0,
			VerboseSet: true,
			Debug:      false,
			DebugSet:   true,
		})
		if err != nil {
			t.Fatalf("loadConfig() error = %v", err)
		}
		if got.Quiet || got.Verbose != 0 || got.Debug {
			t.Fatalf("expected explicit flags to override env/config, got %+v", got)
		}
	})

	t.Run("boolean verbose in config and env", func(t *testing.T) {
		unsetEnvs(t)
		writeCfg(t, "verbose = true\n")
		got, err := loadConfig(flagSettings{})
		if err != nil {
			t.Fatalf("loadConfig() error = %v", err)
		}
		if got.Verbose != 1 {
			t.Fatalf("Verbose = %d, want 1", got.Verbose)
		}
		t.Setenv("TG_VERBOSE", "false")
		got, err = loadConfig(flagSettings{})
		if err != nil {
			t.Fatalf("loadConfig() error = %v", err)
		}
		if got.Verbose != 0 {
			t.Fatalf("Verbose = %d, want 0", got.Verbose)
		}
	})
}

func TestLoadConfigRejectsInvalidVerboseAndLog(t *testing.T) {
	t.Run("negative flag verbose", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		if _, err := loadConfig(flagSettings{Verbose: -1, VerboseSet: true}); err == nil || !strings.Contains(err.Error(), "verbose") {
			t.Fatalf("error = %v, want verbose error", err)
		}
	})

	t.Run("invalid env verbose", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		t.Setenv("TG_VERBOSE", "loud")
		if _, err := loadConfig(flagSettings{}); err == nil || !strings.Contains(err.Error(), "verbose") {
			t.Fatalf("error = %v, want verbose error", err)
		}
	})

	t.Run("invalid TG_LOG", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		t.Setenv("TG_LOG", "bogus=debug")
		if _, err := loadConfig(flagSettings{}); err == nil || !strings.Contains(err.Error(), "log filter") {
			t.Fatalf("error = %v, want log filter error", err)
		}
	})
}

func TestQuietModeSuppressesStatusAndWarningsButPreservesStructuredOutput(t *testing.T) {
	newCmd := func(quiet, jsonOut, mdOut bool) (*cobra.Command, *bytes.Buffer, *bytes.Buffer) {
		var stdout, stderr bytes.Buffer
		cmd := &cobra.Command{}
		cmd.Flags().Bool("quiet", quiet, "")
		cmd.Flags().Bool("json", jsonOut, "")
		cmd.Flags().Bool("markdown", mdOut, "")
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		return cmd, &stdout, &stderr
	}

	t.Run("human status suppressed when quiet", func(t *testing.T) {
		cmd, stdout, stderr := newCmd(true, false, false)
		res := &app.UpdatedRecordResult{Rkey: "abc", Warnings: []string{"dropped deleted label"}}
		if err := outputStatus(cmd, res, func(r *app.UpdatedRecordResult) {
			_, _ = stdout.WriteString("Updated " + r.Rkey + "\n")
		}); err != nil {
			t.Fatal(err)
		}
		if stdout.Len() != 0 {
			t.Fatalf("expected empty stdout in quiet human mode, got %q", stdout.String())
		}
		if stderr.Len() != 0 {
			t.Fatalf("expected suppressed warnings in quiet mode, got %q", stderr.String())
		}
	})

	t.Run("human status and warnings printed when not quiet", func(t *testing.T) {
		cmd, stdout, stderr := newCmd(false, false, false)
		res := &app.UpdatedRecordResult{Rkey: "abc", Warnings: []string{"dropped deleted label"}}
		if err := outputStatus(cmd, res, func(r *app.UpdatedRecordResult) {
			_, _ = stdout.WriteString("Updated " + r.Rkey + "\n")
		}); err != nil {
			t.Fatal(err)
		}
		if stdout.String() != "Updated abc\n" {
			t.Fatalf("stdout = %q, want Updated abc", stdout.String())
		}
		if !strings.Contains(stderr.String(), "dropped deleted label") {
			t.Fatalf("stderr = %q, want warning", stderr.String())
		}
	})

	t.Run("json output preserved when quiet", func(t *testing.T) {
		cmd, stdout, stderr := newCmd(true, true, false)
		res := &app.CreatedRecordResult{URI: "at://did:plc:alice/org.tangled.track.ticket/1", Rkey: "1"}
		if err := outputStatus(cmd, res, func(*app.CreatedRecordResult) {
			t.Fatal("human renderer must not run in JSON mode")
		}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stdout.String(), `"rkey": "1"`) {
			t.Fatalf("stdout = %q, want JSON payload", stdout.String())
		}
		if stderr.Len() != 0 {
			t.Fatalf("stderr = %q, want empty", stderr.String())
		}
	})

	t.Run("markdown output preserved while warnings suppressed when quiet", func(t *testing.T) {
		cmd, stdout, stderr := newCmd(true, false, true)
		res := &app.UpdatedRecordResult{Rkey: "abc", Warnings: []string{"dropped deleted label"}}
		if err := outputStatus(cmd, res, func(*app.UpdatedRecordResult) {
			t.Fatal("human renderer must not run in Markdown mode")
		}); err != nil {
			t.Fatal(err)
		}
		if stdout.Len() == 0 {
			t.Fatal("expected Markdown output even in quiet mode")
		}
		if stderr.Len() != 0 {
			t.Fatalf("expected stderr warnings suppressed in quiet mode, got %q", stderr.String())
		}
	})

	t.Run("record and single warnings respect quiet", func(t *testing.T) {
		quietCmd, _, quietErr := newCmd(true, false, false)
		renderCommandWarning(quietCmd, "optional warning")
		renderCommandRecordWarnings(quietCmd, []app.RecordWarning{{URI: "at://bad", Error: "malformed"}})
		if quietErr.Len() != 0 {
			t.Fatalf("expected no warnings in quiet mode, got %q", quietErr.String())
		}

		normalCmd, _, normalErr := newCmd(false, false, false)
		renderCommandWarning(normalCmd, "optional warning")
		renderCommandRecordWarnings(normalCmd, []app.RecordWarning{{URI: "at://bad", Error: "malformed"}})
		if !strings.Contains(normalErr.String(), "optional warning") || !strings.Contains(normalErr.String(), "malformed") {
			t.Fatalf("expected warnings in normal mode, got %q", normalErr.String())
		}
	})
}

func TestQuietModePreservesPartialFailureDiagnostics(t *testing.T) {
	var stdout, stderr bytes.Buffer
	cmd := &cobra.Command{}
	cmd.Flags().Bool("quiet", true, "")
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)

	renderPullCreate(cmd, &app.PRCreateResult{
		URI:         "at://did:plc:repo/org.tangled.track.ticket/1",
		PatchStatus: app.PatchRejected,
	})
	if !strings.Contains(stderr.String(), "patch was rejected") {
		t.Fatalf("quiet mode suppressed partial-failure diagnostic: %q", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	renderPullCreate(cmd, &app.PRCreateResult{
		URI:  "at://did:plc:repo/org.tangled.track.ticket/1",
		Head: "feat",
		Base: "main",
	})
	if stdout.Len() != 0 {
		t.Fatalf("quiet mode printed routine PR confirmation: %q", stdout.String())
	}

	stderr.Reset()
	renderRepoCreate(cmd, &app.RepoCreateResult{
		Handle:   "alice.example",
		Name:     "demo",
		RepoDID:  "did:plc:repo123",
		Declared: false,
	})
	if !strings.Contains(stderr.String(), "no confirmed owner declaration") {
		t.Fatalf("quiet mode suppressed repo create partial-failure diagnostic: %q", stderr.String())
	}
}

func TestExecuteWithVerboseTraceLogsHTTPAndKeepsJSONClean(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	prevDefault := slog.Default()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Set-Cookie", "sid=super-secret-cookie-value")
		_, _ = w.Write([]byte(`{"actors":[{"did":"did:plc:alice","handle":"alice.example","displayName":"Alice"}],"token":"should-not-leak-tok"}`))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := ExecuteWith([]string{
		"--appview", server.URL,
		"--anonymous",
		"--json",
		"--verbose=3",
		"actor", "search", "ali",
	}, nil, &stdout, &stderr)
	if err != nil {
		t.Fatalf("ExecuteWith() error = %v stderr = %q", err, stderr.String())
	}
	if slog.Default() != prevDefault {
		t.Fatal("ExecuteWith() did not restore slog.Default()")
	}

	var parsed app.ActorSearchResult
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		t.Fatalf("stdout was not valid JSON: %v\nstdout=%q", err, stdout.String())
	}
	if len(parsed.Actors) != 1 || parsed.Actors[0].Handle != "alice.example" {
		t.Fatalf("unexpected actors: %+v", parsed.Actors)
	}

	logs := stderr.String()
	if !strings.Contains(logs, "component=http") || !strings.Contains(logs, "level=TRACE") {
		t.Fatalf("expected HTTP TRACE logs on stderr, got:\n%s", logs)
	}
	if !strings.Contains(logs, "resp_headers=") || !strings.Contains(logs, "resp_body=") {
		t.Fatalf("expected headers and body preview at --verbose=3, got:\n%s", logs)
	}
	for _, secret := range []string{"super-secret-cookie-value", "should-not-leak-tok"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("stderr logs leaked secret %q:\n%s", secret, logs)
		}
	}
}

func TestExecuteWithDebugAndQuietRestoresDefaultLoggerOnError(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	prevDefault := slog.Default()

	var stdout, stderr bytes.Buffer
	err := ExecuteWith([]string{"--quiet", "--debug", "issue", "edit", "abc123"}, nil, &stdout, &stderr)
	if err == nil {
		t.Fatal("expected error for missing edit flags")
	}
	if slog.Default() != prevDefault {
		t.Fatal("ExecuteWith() did not restore slog.Default() after error")
	}
	if !strings.Contains(stderr.String(), "Error:") {
		t.Fatalf("quiet mode must still render errors, got %q", stderr.String())
	}
	if !strings.Contains(stderr.String(), "component=cli") {
		t.Fatalf("expected debug CLI log on stderr, got %q", stderr.String())
	}
}

func TestQuietDefaultFromConfigCanBeDisabledByFlag(t *testing.T) {
	root := newRootWithDefaults(&app.Service{}, rootDefaults{quiet: true})
	cmd, args, err := root.Find([]string{"issue", "list"})
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.ParseFlags(args); err != nil {
		t.Fatal(err)
	}
	if !isQuiet(cmd) {
		t.Fatal("expected quiet default from config to be true")
	}

	root2 := newRootWithDefaults(&app.Service{}, rootDefaults{quiet: true})
	cmd2, args2, err := root2.Find([]string{"issue", "list", "--quiet=false"})
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd2.ParseFlags(args2); err != nil {
		t.Fatal(err)
	}
	if isQuiet(cmd2) {
		t.Fatal("expected --quiet=false to override quiet default")
	}
}

func TestExecuteWithTGLogFilterStandalone(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TG_LOG", "http=debug")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Tangled-Viewer", "viewer-token-leak-check")
		_, _ = w.Write([]byte(`{"actors":[]}`))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := ExecuteWith([]string{
		"--appview", server.URL,
		"--anonymous",
		"--json",
		"actor", "search", "ali",
	}, nil, &stdout, &stderr)
	if err != nil {
		t.Fatalf("ExecuteWith() error = %v stderr = %q", err, stderr.String())
	}
	logs := stderr.String()
	if !strings.Contains(logs, "component=http") || !strings.Contains(logs, "resp_headers=") {
		t.Fatalf("expected HTTP debug logs via TG_LOG=http=debug, got:\n%s", logs)
	}
	if strings.Contains(logs, "component=cli") {
		t.Fatalf("TG_LOG=http=debug should not enable component=cli debug logs:\n%s", logs)
	}
	if strings.Contains(logs, "viewer-token-leak-check") {
		t.Fatalf("logs leaked X-Tangled-Viewer header:\n%s", logs)
	}
}

func TestOverlappingExecuteWithCallsRestoreDefaultLogger(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	prevDefault := slog.Default()

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			var stdout, stderr bytes.Buffer
			if err := ExecuteWith([]string{"--verbose", "--version"}, nil, &stdout, &stderr); err != nil {
				t.Errorf("ExecuteWith() error = %v", err)
			}
			if stdout.String() != "tg version "+version+"\n" {
				t.Errorf("stdout = %q", stdout.String())
			}
		})
	}
	wg.Wait()
	if slog.Default() != prevDefault {
		t.Fatal("overlapping ExecuteWith() calls left slog.Default() modified")
	}
}

type fakeQuietSecretService struct{}

func (fakeQuietSecretService) TargetFromCWD(context.Context) (app.Target, error) {
	return app.Target{Handle: "alice.example", Repo: "demo"}, nil
}

func (fakeQuietSecretService) AddSecret(_ context.Context, _ app.Target, key, _ string) (*app.SecretAddResult, error) {
	return &app.SecretAddResult{Key: key, Added: true}, nil
}

func (fakeQuietSecretService) DeleteSecret(_ context.Context, _ app.Target, key string) (*app.SecretDeleteResult, error) {
	return &app.SecretDeleteResult{Key: key, Deleted: true}, nil
}

func TestSecretCommandsQuietStatusParity(t *testing.T) {
	runCmd := func(t *testing.T, sub *cobra.Command, args ...string) (string, string) {
		t.Helper()
		root := &cobra.Command{Use: "tg", SilenceErrors: true, SilenceUsage: true}
		configureRoot(root)
		secretCmd := &cobra.Command{Use: "secret"}
		secretCmd.AddCommand(sub)
		root.AddCommand(secretCmd)
		var stdout, stderr bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		root.SetIn(strings.NewReader("synth-secret-stdin\n"))
		root.SetArgs(append([]string{"secret"}, args...))
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute(%v) error = %v stderr = %q", args, err, stderr.String())
		}
		return stdout.String(), stderr.String()
	}

	svc := fakeQuietSecretService{}
	if out, errOut := runCmd(t, newSecretAddCommand(svc), "add", "DEPLOY_TOKEN", "--quiet"); out != "" || errOut != "" {
		t.Fatalf("secret add --quiet stdout=%q stderr=%q, want empty", out, errOut)
	}
	if out, _ := runCmd(t, newSecretAddCommand(svc), "add", "DEPLOY_TOKEN", "--quiet", "--json"); !strings.Contains(out, `"key": "DEPLOY_TOKEN"`) {
		t.Fatalf("secret add --quiet --json stdout=%q, want JSON payload", out)
	}
	if out, _ := runCmd(t, newSecretAddCommand(svc), "add", "DEPLOY_TOKEN", "--quiet", "-T", "key"); strings.TrimSpace(out) != "DEPLOY_TOKEN" {
		t.Fatalf("secret add --quiet -T key stdout=%q, want DEPLOY_TOKEN", out)
	}
	if out, errOut := runCmd(t, newSecretDeleteCommand(svc), "delete", "DEPLOY_TOKEN", "--quiet"); out != "" || errOut != "" {
		t.Fatalf("secret delete --quiet stdout=%q stderr=%q, want empty", out, errOut)
	}
	if out, _ := runCmd(t, newSecretDeleteCommand(svc), "delete", "DEPLOY_TOKEN", "--quiet", "--json"); !strings.Contains(out, `"key": "DEPLOY_TOKEN"`) {
		t.Fatalf("secret delete --quiet --json stdout=%q, want JSON payload", out)
	}
}
