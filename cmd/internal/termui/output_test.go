package termui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"

	"github.com/alyraffauf/tg/cmd/internal/backend"
)

func TestOutputJSONSerializesWarningsWithoutHumanOutput(t *testing.T) {
	var stdout bytes.Buffer
	command := &cobra.Command{}
	command.Flags().Bool("json", false, "")
	if err := command.Flags().Set("json", "true"); err != nil {
		t.Fatal(err)
	}
	command.SetOut(&stdout)
	humanCalled := false
	result := &backend.RepoListResult{
		Items:    []backend.RepoItem{{Name: "valid"}},
		Warnings: []backend.RecordWarning{{URI: "at://bad", Error: "malformed"}},
	}
	if err := Output(command, result, func(*backend.RepoListResult) { humanCalled = true }); err != nil {
		t.Fatalf("output() error = %v", err)
	}
	if humanCalled {
		t.Fatal("human renderer called in JSON mode")
	}
	want := "{\n  \"items\": [\n    {\n      \"name\": \"valid\",\n      \"uri\": \"\",\n      \"author\": \"\",\n      \"knot\": \"\",\n      \"createdAt\": \"\"\n    }\n  ],\n  \"warnings\": [\n    {\n      \"uri\": \"at://bad\",\n      \"error\": \"malformed\"\n    }\n  ]\n}\n"
	if stdout.String() != want {
		t.Fatalf("JSON output:\n%s\nwant:\n%s", stdout.String(), want)
	}
}

func TestRenderJSONTTYHighlightsWithoutAlteringPayload(t *testing.T) {
	origTerm := IsTerminal
	t.Cleanup(func() { IsTerminal = origTerm })

	payload := map[string]any{
		"rkey":     "4875",
		"title":    `quote "escaped" and slash \ and unicode 日本語`,
		"count":    -42.5e2,
		"open":     true,
		"draft":    false,
		"archived": nil,
		"labels":   []string{"area:knot", "good-first-issue"},
	}

	IsTerminal = func(io.Writer) bool { return false }
	var piped bytes.Buffer
	if err := RenderJSON(&piped, payload); err != nil {
		t.Fatalf("piped renderJSON() error = %v", err)
	}
	if strings.Contains(piped.String(), "\x1b[") {
		t.Fatalf("piped JSON contained ANSI escapes: %q", piped.String())
	}

	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	IsTerminal = func(io.Writer) bool { return true }
	var tty bytes.Buffer
	if err := RenderJSON(&tty, payload); err != nil {
		t.Fatalf("tty renderJSON() error = %v", err)
	}
	if !strings.Contains(tty.String(), "\x1b[") {
		t.Fatalf("tty JSON had no ANSI highlighting: %q", tty.String())
	}
	if stripped := ansi.Strip(tty.String()); stripped != piped.String() {
		t.Fatalf("stripped tty JSON differs from piped JSON:\ngot:\n%s\nwant:\n%s", stripped, piped.String())
	}

	t.Setenv("NO_COLOR", "1")
	var noColor bytes.Buffer
	if err := RenderJSON(&noColor, payload); err != nil {
		t.Fatalf("NO_COLOR renderJSON() error = %v", err)
	}
	if noColor.String() != piped.String() {
		t.Fatalf("NO_COLOR JSON differed from plain JSON:\ngot:\n%q\nwant:\n%q", noColor.String(), piped.String())
	}
}

func TestWritePagedSkipsPagerWhenDisabledNonTerminalOrEmpty(t *testing.T) {
	origTerm := IsTerminal
	t.Cleanup(func() { IsTerminal = origTerm })

	missing := PagerConfig{Program: ProgramSpec{Name: filepath.Join(t.TempDir(), "missing-pager")}}

	t.Run("non-terminal", func(t *testing.T) {
		IsTerminal = func(io.Writer) bool { return false }
		var stdout, stderr bytes.Buffer
		if err := WritePaged(context.Background(), missing, []byte("plain\n"), &stdout, &stderr); err != nil {
			t.Fatalf("writePaged() error = %v", err)
		}
		if stdout.String() != "plain\n" || stderr.Len() != 0 {
			t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
	})

	t.Run("disabled", func(t *testing.T) {
		IsTerminal = func(io.Writer) bool { return true }
		var stdout, stderr bytes.Buffer
		if err := WritePaged(context.Background(), DisabledPagerConfig(), []byte("plain\n"), &stdout, &stderr); err != nil {
			t.Fatalf("writePaged() error = %v", err)
		}
		if stdout.String() != "plain\n" || stderr.Len() != 0 {
			t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
	})

	t.Run("empty payload", func(t *testing.T) {
		IsTerminal = func(io.Writer) bool { return true }
		var stdout, stderr bytes.Buffer
		if err := WritePaged(context.Background(), missing, nil, &stdout, &stderr); err != nil {
			t.Fatalf("writePaged() error = %v", err)
		}
		if stdout.Len() != 0 || stderr.Len() != 0 {
			t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
	})
}

func TestCommandBody(t *testing.T) {
	bodyFile := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(bodyFile, []byte("body from file\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		body     string
		bodyFile string
		want     string
		wantErr  bool
	}{
		{name: "body flag", body: "inline body", want: "inline body"},
		{name: "neither", want: ""},
		{name: "body file", bodyFile: bodyFile, want: "body from file\n"},
		{name: "both", body: "inline", bodyFile: bodyFile, wantErr: true},
		{name: "missing file", bodyFile: filepath.Join(t.TempDir(), "nope.md"), wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := CommandBody(tt.body, tt.bodyFile)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

type stubHandleSearcher struct {
	result     *backend.ActorSearchResult
	err        error
	lastPrefix string
	lastLimit  int
	calls      int
}

func (s *stubHandleSearcher) SearchActors(_ context.Context, prefix string, limit int) (*backend.ActorSearchResult, error) {
	s.calls++
	s.lastPrefix = prefix
	s.lastLimit = limit
	return s.result, s.err
}

func TestCompleteHandleArgAndFlag(t *testing.T) {
	searcher := &stubHandleSearcher{
		result: &backend.ActorSearchResult{
			Actors: []backend.ActorSearchMatch{
				{DID: "did:plc:1", Handle: "alice.test"},
				{DID: "did:plc:2", Handle: "alice.test"},        // duplicate
				{DID: "did:plc:3", Handle: "alison.test\tevil"}, // control/tab rejected
				{DID: "did:plc:4", Handle: "alice.test/repo"},   // malformed handle rejected
				{DID: "did:plc:5", Handle: "handle.invalid"},    // invalid handle sentinel rejected
				{DID: "did:plc:6", Handle: "alicia.test"},
			},
		},
	}

	fn := completeHandleArgWith(searcher, 0)
	cmd := &cobra.Command{Use: "test"}

	// Empty, DID, handle/repo, and wrong arg index do not hit network.
	for _, tc := range []struct {
		args []string
		word string
	}{
		{nil, ""},
		{nil, "did:plc:123"},
		{nil, "alice.test/repo"},
		{[]string{"existing"}, "ali"},
	} {
		got, dir := fn(cmd, tc.args, tc.word)
		if len(got) != 0 || dir != cobra.ShellCompDirectiveNoFileComp {
			t.Fatalf("fn(%v, %q) = (%v, %v), want empty/NoFileComp", tc.args, tc.word, got, dir)
		}
	}
	if searcher.calls != 0 {
		t.Fatalf("searcher called %d times on skipped inputs", searcher.calls)
	}

	// Normal prefix returns deduplicated sanitized handles.
	got, dir := fn(cmd, nil, "ali")
	if dir != cobra.ShellCompDirectiveNoFileComp || !slices.Equal(got, []string{"alice.test", "alicia.test"}) {
		t.Fatalf("fn(ali) = (%v, %v)", got, dir)
	}
	if searcher.lastPrefix != "ali" || searcher.lastLimit != handleCompletionLimit {
		t.Fatalf("search args = (%q, %d)", searcher.lastPrefix, searcher.lastLimit)
	}

	// Leading @ is stripped for lookup and preserved in completions.
	gotAt, _ := fn(cmd, nil, "@ali")
	if !slices.Equal(gotAt, []string{"@alice.test", "@alicia.test"}) || searcher.lastPrefix != "ali" {
		t.Fatalf("fn(@ali) = %v (prefix %q)", gotAt, searcher.lastPrefix)
	}

	// Flag completion works regardless of positional args and fails silently on errors.
	flagFn := completeHandleFlagWith(searcher)
	gotFlag, _ := flagFn(cmd, []string{"repo"}, "ali")
	if !slices.Equal(gotFlag, []string{"alice.test", "alicia.test"}) {
		t.Fatalf("flagFn = %v", gotFlag)
	}

	searcher.err = errors.New("offline")
	gotErr, dirErr := flagFn(cmd, nil, "ali")
	if len(gotErr) != 0 || dirErr != cobra.ShellCompDirectiveNoFileComp {
		t.Fatalf("error case = (%v, %v), want empty/NoFileComp", gotErr, dirErr)
	}
}

func TestLoadConfigReadAuthAnonymousAndActAs(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TG_READ_AUTH", "proxied")
	t.Setenv("TG_ACT_AS", "acme.test")

	cfg, err := LoadConfig(FlagSettings{})
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}
	if cfg.ReadAuth != "proxied" || cfg.ActAs != "acme.test" {
		t.Fatalf("cfg = %+v", cfg)
	}

	anonCfg, err := LoadConfig(FlagSettings{Anonymous: true, AnonymousSet: true})
	if err != nil {
		t.Fatalf("loadConfig(--anonymous) error = %v", err)
	}
	if anonCfg.ReadAuth != "none" || !anonCfg.Anonymous {
		t.Fatalf("anonCfg = %+v, want ReadAuth=none", anonCfg)
	}
}

func TestLoadConfigAccountExplicitFlag(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv("TG_ACCOUNT", "")
	tgDir := filepath.Join(cfgDir, "tg")
	if err := os.MkdirAll(tgDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tgDir, "config.toml"), []byte("account = \"config.test\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	fromFile, err := LoadConfig(FlagSettings{})
	if err != nil {
		t.Fatal(err)
	}
	if fromFile.Account != "config.test" || fromFile.AccountExplicit {
		t.Fatalf("fromFile = %+v, want Account=config.test AccountExplicit=false", fromFile)
	}

	t.Setenv("TG_ACCOUNT", "env.test")
	fromEnv, err := LoadConfig(FlagSettings{})
	if err != nil {
		t.Fatal(err)
	}
	if fromEnv.Account != "env.test" || !fromEnv.AccountExplicit {
		t.Fatalf("fromEnv = %+v, want Account=env.test AccountExplicit=true", fromEnv)
	}

	fromFlag, err := LoadConfig(FlagSettings{Account: "flag.test", AccountSet: true})
	if err != nil {
		t.Fatal(err)
	}
	if fromFlag.Account != "flag.test" || !fromFlag.AccountExplicit {
		t.Fatalf("fromFlag = %+v, want Account=flag.test AccountExplicit=true", fromFlag)
	}
}

func TestLabelBadgeSanitizationAndAlphaHexColor(t *testing.T) {
	if got := labelDisplayName(backend.Label{Name: "\x1b[31mbug\x1b[0m\nnext"}); got != "bug next" {
		t.Fatalf("labelDisplayName sanitized = %q, want %q", got, "bug next")
	}
	for _, valid := range []string{"#f00", "#f008", "#a855f7", "#a855f7cc"} {
		if _, ok := parseHexColor(valid); !ok {
			t.Fatalf("parseHexColor(%q) = false, want true", valid)
		}
	}
	for _, invalid := range []string{"#f00g", "#a855f7zz", "#12345"} {
		if _, ok := parseHexColor(invalid); ok {
			t.Fatalf("parseHexColor(%q) = true, want false", invalid)
		}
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
		got, err := LoadConfig(FlagSettings{})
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
		got, err := LoadConfig(FlagSettings{})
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
		got, err := LoadConfig(FlagSettings{})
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
		got, err := LoadConfig(FlagSettings{})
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
		got, err := LoadConfig(FlagSettings{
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
		got, err := LoadConfig(FlagSettings{})
		if err != nil {
			t.Fatalf("loadConfig() error = %v", err)
		}
		if got.Verbose != 1 {
			t.Fatalf("Verbose = %d, want 1", got.Verbose)
		}
		t.Setenv("TG_VERBOSE", "false")
		got, err = LoadConfig(FlagSettings{})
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
		if _, err := LoadConfig(FlagSettings{Verbose: -1, VerboseSet: true}); err == nil || !strings.Contains(err.Error(), "verbose") {
			t.Fatalf("error = %v, want verbose error", err)
		}
	})

	t.Run("invalid env verbose", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		t.Setenv("TG_VERBOSE", "loud")
		if _, err := LoadConfig(FlagSettings{}); err == nil || !strings.Contains(err.Error(), "verbose") {
			t.Fatalf("error = %v, want verbose error", err)
		}
	})

	t.Run("invalid TG_LOG", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		t.Setenv("TG_LOG", "bogus=debug")
		if _, err := LoadConfig(FlagSettings{}); err == nil || !strings.Contains(err.Error(), "log filter") {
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
		res := &backend.UpdatedRecordResult{Rkey: "abc", Warnings: []string{"dropped deleted label"}}
		if err := OutputStatus(cmd, res, func(r *backend.UpdatedRecordResult) {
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
		res := &backend.UpdatedRecordResult{Rkey: "abc", Warnings: []string{"dropped deleted label"}}
		if err := OutputStatus(cmd, res, func(r *backend.UpdatedRecordResult) {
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
		res := &backend.CreatedRecordResult{URI: "at://did:plc:alice/org.tangled.track.ticket/1", Rkey: "1"}
		if err := OutputStatus(cmd, res, func(*backend.CreatedRecordResult) {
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
		res := &backend.UpdatedRecordResult{Rkey: "abc", Warnings: []string{"dropped deleted label"}}
		if err := OutputStatus(cmd, res, func(*backend.UpdatedRecordResult) {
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
		RenderCommandWarning(quietCmd, "optional warning")
		RenderCommandRecordWarnings(quietCmd, []backend.RecordWarning{{URI: "at://bad", Error: "malformed"}})
		if quietErr.Len() != 0 {
			t.Fatalf("expected no warnings in quiet mode, got %q", quietErr.String())
		}

		normalCmd, _, normalErr := newCmd(false, false, false)
		RenderCommandWarning(normalCmd, "optional warning")
		RenderCommandRecordWarnings(normalCmd, []backend.RecordWarning{{URI: "at://bad", Error: "malformed"}})
		if !strings.Contains(normalErr.String(), "optional warning") || !strings.Contains(normalErr.String(), "malformed") {
			t.Fatalf("expected warnings in normal mode, got %q", normalErr.String())
		}
	})
}

func TestPipelineTriggerMarkdownIncludesRefAndInputs(t *testing.T) {
	var output bytes.Buffer
	err := renderPipelineTriggerMarkdown(&output, &backend.PipelineTriggerResult{
		Commit:    strings.Repeat("a", 40),
		Ref:       "refs/tags/v1.0.0",
		Pipeline:  "p1",
		Pipelines: []string{"p1"},
		Workflows: []string{"deploy.yml"},
		Inputs: []backend.PipelineTriggerInput{
			{Key: "ENVIRONMENT", Value: "staging"},
			{Key: "TAGS", Value: "a,b"},
		},
	})
	if err != nil {
		t.Fatalf("renderPipelineTriggerMarkdown() error = %v", err)
	}
	got := output.String()
	for _, want := range []string{
		"- **Ref:** `refs/tags/v1.0.0`",
		"- **Inputs:** `ENVIRONMENT=staging`, `TAGS=a,b`",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("markdown = %q, missing %q", got, want)
		}
	}
}

func TestFormatByteSize(t *testing.T) {
	tests := []struct {
		size int64
		want string
	}{
		{size: -1, want: "0 B"},
		{size: 0, want: "0 B"},
		{size: 34, want: "34 B"},
		{size: 1023, want: "1023 B"},
		{size: 1024, want: "1.0 KB"},
		{size: 4095, want: "4.0 KB"},
		{size: 34967, want: "34.1 KB"},
		{size: 150 * 1024, want: "150 KB"},
		{size: 5 * 1024 * 1024, want: "5.0 MB"},
	}
	for _, tt := range tests {
		if got := FormatByteSize(tt.size); got != tt.want {
			t.Errorf("formatByteSize(%d) = %q, want %q", tt.size, got, tt.want)
		}
	}
}

func TestRelativeTime(t *testing.T) {
	origNow := NowFunc
	t.Cleanup(func() { NowFunc = origNow })
	anchor := time.Date(2026, 12, 15, 15, 0, 0, 0, time.UTC)
	NowFunc = func() time.Time { return anchor }

	tests := []struct {
		ts   string
		want string
	}{
		{ts: "", want: ""},
		{ts: anchor.Add(-20 * time.Second).Format(time.RFC3339), want: "just now"},
		{ts: anchor.Add(-12 * time.Minute).Format(time.RFC3339), want: "12m ago"},
		{ts: anchor.Add(-5 * time.Hour).Format(time.RFC3339), want: "5h ago"},
		{ts: anchor.Add(-3 * 24 * time.Hour).Format(time.RFC3339), want: "3d ago"},
		{ts: anchor.Add(-28 * 24 * time.Hour).Format(time.RFC3339), want: "4w ago"},
		{ts: anchor.Add(-150 * 24 * time.Hour).Format(time.RFC3339), want: "5mo ago"},
		{ts: anchor.Add(-400 * 24 * time.Hour).Format(time.RFC3339), want: "1y ago"},
		{ts: "not-a-timestamp", want: "not-a-timestamp"},
		{ts: "bad-date\x1b[31m\x07", want: "bad-date"},
	}
	for _, tt := range tests {
		if got := RelativeTime(tt.ts); got != tt.want {
			t.Errorf("relativeTime(%q) = %q, want %q", tt.ts, got, tt.want)
		}
	}
}

func TestExitCode(t *testing.T) {
	if got := ExitCode(nil); got != 0 {
		t.Fatalf("ExitCode(nil) = %d, want 0", got)
	}
	if got := ExitCode(errors.New("boom")); got != 1 {
		t.Fatalf("ExitCode(generic) = %d, want 1", got)
	}
	if got := ExitCode(fmt.Errorf("%w after 5s", backend.ErrStreamTimeout)); got != 8 {
		t.Fatalf("ExitCode(ErrStreamTimeout) = %d, want 8", got)
	}
}

func TestResolveHandleOrSelf(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		resolver  fakeAccountHandleResolver
		want      string
		wantCalls int
		wantError bool
	}{
		{
			name: "explicit handle",
			args: []string{"other.test"},
			resolver: fakeAccountHandleResolver{
				handle: "self.test",
			},
			want: "other.test",
		},
		{
			name: "authenticated user",
			resolver: fakeAccountHandleResolver{
				handle: "self.test",
			},
			want:      "self.test",
			wantCalls: 1,
		},
		{
			name: "authentication failure",
			resolver: fakeAccountHandleResolver{
				err: errors.New("not logged in"),
			},
			wantCalls: 1,
			wantError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResolveHandleOrSelf(context.Background(), tt.args, &tt.resolver)
			if (err != nil) != tt.wantError {
				t.Fatalf("resolveHandleOrSelf() error = %v, want error %t", err, tt.wantError)
			}
			if got != tt.want {
				t.Fatalf("resolveHandleOrSelf() = %q, want %q", got, tt.want)
			}
			if tt.resolver.calls != tt.wantCalls {
				t.Fatalf("HandleOrSelf() calls = %d, want %d", tt.resolver.calls, tt.wantCalls)
			}
		})
	}
}

func TestResolveCloneTarget(t *testing.T) {
	tests := []struct {
		name      string
		arg       string
		resolver  fakeAccountHandleResolver
		want      backend.Target
		wantCalls int
		wantError bool
	}{
		{
			name: "explicit handle and repo",
			arg:  "other.test/tg",
			want: backend.Target{Handle: "other.test", Repo: "tg"},
		},
		{
			name: "authenticated user repo",
			arg:  "tg",
			resolver: fakeAccountHandleResolver{
				handle: "self.test",
			},
			want:      backend.Target{Handle: "self.test", Repo: "tg"},
			wantCalls: 1,
		},
		{
			name: "authentication failure",
			arg:  "tg",
			resolver: fakeAccountHandleResolver{
				err: errors.New("not logged in"),
			},
			wantCalls: 1,
			wantError: true,
		},
		{
			name:      "empty repo",
			wantError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResolveCloneTarget(context.Background(), tt.arg, &tt.resolver)
			if (err != nil) != tt.wantError {
				t.Fatalf("resolveCloneTarget() error = %v, want error %t", err, tt.wantError)
			}
			if got != tt.want {
				t.Fatalf("resolveCloneTarget() = %+v, want %+v", got, tt.want)
			}
			if tt.resolver.calls != tt.wantCalls {
				t.Fatalf("HandleOrSelf() calls = %d, want %d", tt.resolver.calls, tt.wantCalls)
			}
		})
	}
}

type fakeAccountHandleResolver struct {
	handle string
	err    error
	calls  int
}

func (r *fakeAccountHandleResolver) HandleOrSelf(context.Context, string) (string, error) {
	r.calls++
	return r.handle, r.err
}

func TestConfigValidationRejectsBadTemplatesAliasesAndColors(t *testing.T) {
	tests := []struct {
		name    string
		toml    string
		wantErr string
	}{
		{
			name:    "redefining json template",
			toml:    "[templates.json]\nticket_list = 'id'\n",
			wantErr: "json",
		},
		{
			name:    "unknown template slot key",
			toml:    "[templates.compact]\nunknown_slot = 'id'\n",
			wantErr: "unknown template key",
		},
		{
			name:    "invalid color name",
			toml:    "[colors]\nid = 'octarine'\n",
			wantErr: "not a valid color",
		},
		{
			name:    "invalid alias syntax",
			toml:    "[template-aliases]\n'bad(' = 'id'\n",
			wantErr: "template-aliases",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(tc.toml), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := LoadTemplateConfig(path)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("loadTemplateConfig() error = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestTemplateEnvPrecedence(t *testing.T) {
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.toml")
	if err := os.WriteFile(cfgPath, []byte("[ui]\ntemplate = \"from-config\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TG_TEMPLATE", "from-tg-template")
	t.Setenv("TG_UI_TEMPLATE", "")
	cfg, err := LoadTemplateConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Default != "from-tg-template" {
		t.Fatalf("Default = %q, want from-tg-template", cfg.Default)
	}

	t.Setenv("TG_UI_TEMPLATE", "from-ui-env")
	cfg, err = LoadTemplateConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Default != "from-ui-env" {
		t.Fatalf("Default = %q, want from-ui-env", cfg.Default)
	}
}

func TestPipelineTrigger(t *testing.T) {
	trigger := map[string]any{
		"$type":        "org.tangled.event.pullRequest",
		"sourceBranch": "feature",
		"targetBranch": "main",
	}
	if got := PipelineTrigger(trigger); got != "pull request feature → main" {
		t.Fatalf("pipelineTrigger() = %q", got)
	}
}

func TestOutputMarkdownStaysRawOnColorTTY(t *testing.T) {
	origTerm := IsTerminal
	t.Cleanup(func() { IsTerminal = origTerm })
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	IsTerminal = func(io.Writer) bool { return true }

	command := &cobra.Command{}
	command.Flags().Bool("json", false, "")
	command.Flags().Bool("markdown", true, "")
	var stdout bytes.Buffer
	command.SetOut(&stdout)
	command.SetErr(&bytes.Buffer{})

	item := &backend.RepoItem{
		Name:        "core",
		Author:      "tangled.org",
		Description: "Monorepo for Tangled <!-- no comment",
		Knot:        "knot1.tangled.sh",
		URI:         "at://did:plc:repo/org.tangled.repo.manifest/self",
		CreatedAt:   "2025-02-23T18:43:18Z",
		Labels:      []backend.Label{{Name: "good-first-issue", Color: "#8B5CF6"}},
		Pipeline: &backend.Pipeline{
			Workflows: []backend.PipelineWorkflow{
				{Name: "test", Status: "success"},
				{Name: "lint", Status: "failed"},
			},
		},
	}

	if err := OutputWithMarkdown(command, item, func(w io.Writer, repo *backend.RepoItem) error {
		return RenderRepoViewMarkdown(w, repo, "# Hello\n\nBody text.\n\n")
	}, func(*backend.RepoItem) {
		t.Fatal("human renderer called in markdown mode")
	}); err != nil {
		t.Fatalf("outputWithMarkdown() error = %v", err)
	}

	out := stdout.String()
	if strings.Contains(out, "\x1b[") {
		t.Fatalf("markdown output contained ANSI escapes on TTY: %q", out)
	}
	for _, want := range []string{
		"# core (`tangled.org`)",
		`Monorepo for Tangled \<\!-- no comment`,
		"- **Knot:** `knot1.tangled.sh`",
		"- **Labels:** `good-first-issue`",
		"- **Pipeline:** ✗ 1 failed · ✓ 1 passed",
		"# Hello\n\nBody text.\n\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("markdown output missing %q:\n%s", want, out)
		}
	}
}

func TestRenderItemListMarkdownEscapingAndGFMRoundTrip(t *testing.T) {
	items := []backend.Item{{
		Rkey:         `48|83`,
		Title:        `Fix a\|b and c|d` + "\nnewline",
		State:        "open",
		Author:       backend.Author{Handle: "markbennett.ca"},
		UpdatedAt:    "2026-12-04T13:44:29Z",
		SourceBranch: "fix/pipe",
		TargetBranch: "master",
		Labels: []backend.Label{
			{Name: `a\|b`, Color: "#8B5CF6"},
			{URI: "at://repo/label/deleted"},
		},
	}}

	var buf bytes.Buffer
	columns := []ListColumn{ColumnRkey, columnState, ColumnTitle, columnBranch, columnLabels}
	if err := RenderItemListMarkdown(&buf, items, columns, "No issues found."); err != nil {
		t.Fatalf("renderItemListMarkdown() error = %v", err)
	}

	// Verify rendered HTML via Goldmark's GFM table parser preserves literal a\|b
	// in both prose and inline code cells without breaking columns.
	var html bytes.Buffer
	md := goldmark.New(goldmark.WithExtensions(extension.GFM))
	if err := md.Convert(buf.Bytes(), &html); err != nil {
		t.Fatalf("goldmark.Convert() error = %v", err)
	}
	rendered := html.String()
	for _, want := range []string{
		"<td><code>48|83</code></td>",
		`<td>Fix a\|b and c|d newline</td>`,
		"<td><code>fix/pipe</code> -&gt; <code>master</code></td>",
		`<td><code>a\|b</code>, <code>at://repo/label/deleted</code></td>`,
	} {
		if !strings.Contains(rendered, want) {
			t.Errorf("GFM HTML missing %q\nmarkdown:\n%s\nhtml:\n%s", want, buf.String(), rendered)
		}
	}

	var empty bytes.Buffer
	if err := RenderItemListMarkdown(&empty, nil, nil, "No issues found."); err != nil {
		t.Fatal(err)
	}
	if empty.String() != "_No issues found._\n" {
		t.Fatalf("empty markdown = %q", empty.String())
	}
}

func TestRenderRepoSearchMarkdownIncludesAuthorAndStars(t *testing.T) {
	var buf bytes.Buffer
	err := RenderRepoListMarkdown(&buf, []backend.RepoItem{
		{Author: "alice.test", Name: "tg", Knot: "knot1.tangled.sh", Description: "CLI", Stars: 42},
		{Author: "bob.test", Name: "tg", Knot: "knot2.tangled.sh", Description: "Fork", Private: true, Stars: 7},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"| Name | Knot | Description | Stars |",
		"| alice.test/tg | `knot1.tangled.sh` | CLI | 42 |",
		"| bob.test/tg (private) | `knot2.tangled.sh` | Fork | 7 |",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("repo search markdown missing %q:\n%s", want, out)
		}
	}
}

func TestMarkdownCodeAndFenceSafety(t *testing.T) {
	if got, want := MarkdownCode("plain"), "`plain`"; got != want {
		t.Fatalf("markdownCode(plain) = %q, want %q", got, want)
	}
	if got, want := MarkdownCode("a`b"), "``a`b``"; got != want {
		t.Fatalf("markdownCode(a`b) = %q, want %q", got, want)
	}
	if got, want := MarkdownCode("`edge`"), "`` `edge` ``"; got != want {
		t.Fatalf("markdownCode(`edge`) = %q, want %q", got, want)
	}
	// CommonMark §6.1: non-breaking space is not an ASCII space, so surrounding
	// ASCII spaces must be preserved by extra padding.
	if got, want := MarkdownCode(" \u00a0 "), "`  \u00a0  `"; got != want {
		t.Fatalf("markdownCode(nbsp) = %q, want %q", got, want)
	}

	block := MarkdownCodeBlock("md", "before\n```go\nfmt.Println()\n```\nafter")
	if !strings.HasPrefix(block, "````md\n") || !strings.HasSuffix(block, "\n````\n") {
		t.Fatalf("markdownCodeBlock did not widen fence for embedded triple backticks:\n%s", block)
	}
}

func TestParseListColumns(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    []ListColumn
		wantErr bool
	}{
		{name: "empty uses defaults", raw: "", want: nil},
		{name: "valid list", raw: "rkey,title,state,labels", want: []ListColumn{ColumnRkey, ColumnTitle, columnState, columnLabels}},
		{name: "id alias and whitespace", raw: " ID , Title , Updated ", want: []ListColumn{ColumnRkey, ColumnTitle, columnUpdated}},
		{name: "all columns", raw: "rkey,title,state,author,assignees,updated,created,labels,comments,branch", want: validListColumns},
		{name: "unknown column", raw: "rkey,bogus", wantErr: true},
		{name: "empty segment", raw: "rkey,,title", wantErr: true},
		{name: "duplicate column", raw: "rkey,id", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseListColumns(tt.raw)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseListColumns(%q) = %v, want error", tt.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseListColumns(%q) error = %v", tt.raw, err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("parseListColumns(%q) = %v, want %v", tt.raw, got, tt.want)
			}
		})
	}
}

func TestRenderListExplicitColumns(t *testing.T) {
	origTerm := IsTerminal
	origWidth := TerminalWidth
	t.Cleanup(func() {
		IsTerminal = origTerm
		TerminalWidth = origWidth
	})
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")

	items := []backend.Item{{
		Rkey:         "4880",
		Title:        "RSA-signed commits fail verification",
		State:        "open",
		Author:       backend.Author{Handle: "ethanholz.com"},
		UpdatedAt:    "2026-12-03T10:00:00Z",
		CommentCount: 4,
		SourceBranch: "fix/rsa",
		TargetBranch: "master",
		Labels:       []backend.Label{{Name: "bugfix", Color: "#EF4444"}},
	}}
	columns := []ListColumn{ColumnRkey, columnState, ColumnTitle, columnComments, columnBranch, columnLabels}

	t.Run("interactive", func(t *testing.T) {
		IsTerminal = func(io.Writer) bool { return true }
		TerminalWidth = func(io.Writer) int { return 120 }

		var buf bytes.Buffer
		RenderListWithColumns(&buf, items, columns, "empty")
		out := buf.String()

		for _, want := range []string{"RKEY", "STATE", "TITLE", "COMMENTS", "BRANCH", "LABELS", "4880", "open", "4", "fix/rsa → master", "bugfix"} {
			if !strings.Contains(out, want) {
				t.Errorf("output missing %q:\n%s", want, out)
			}
		}
		if strings.Contains(out, "ethanholz.com") {
			t.Errorf("unselected author column should be omitted:\n%s", out)
		}
	})

	t.Run("piped", func(t *testing.T) {
		IsTerminal = func(io.Writer) bool { return false }

		var buf bytes.Buffer
		RenderListWithColumns(&buf, items, columns, "empty")
		out := buf.String()

		if strings.Contains(out, "\x1b[") {
			t.Fatalf("piped output should contain no ANSI escapes: %q", out)
		}
		if strings.Contains(out, "ethanholz.com") {
			t.Errorf("unselected author column should be omitted:\n%s", out)
		}
		if !strings.Contains(out, "fix/rsa → master") || !strings.Contains(out, "bugfix") {
			t.Errorf("piped output missing selected values:\n%s", out)
		}
	})

	t.Run("very narrow terminal stacks all explicit columns in order", func(t *testing.T) {
		IsTerminal = func(io.Writer) bool { return true }
		for _, cols := range []int{16, 20, 24} {
			TerminalWidth = func(io.Writer) int { return cols }
			var buf bytes.Buffer
			RenderListWithColumns(&buf, items, validListColumns, "empty")
			out := buf.String()

			for i, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
				if w := lipgloss.Width(line); w > cols {
					t.Errorf("width %d: line %d is %d cols wide (max %d):\n%s", cols, i, w, cols, line)
				}
			}
			// Preserve column order in stacked output.
			rkeyIdx := strings.Index(out, "RKEY:")
			titleIdx := strings.Index(out, "TITLE:")
			labelsIdx := strings.Index(out, "LABELS:")
			if rkeyIdx < 0 || titleIdx <= rkeyIdx || labelsIdx <= titleIdx {
				t.Errorf("width %d: stacked explicit columns out of order:\n%s", cols, out)
			}
		}
	})
}

func TestCompleteListColumns(t *testing.T) {
	if got := CompleteListColumns("r"); !reflect.DeepEqual(got, []string{"rkey"}) {
		t.Fatalf("completeListColumns(r) = %v, want [rkey]", got)
	}
	got := CompleteListColumns("id,ti")
	if !reflect.DeepEqual(got, []string{"id,title"}) {
		t.Fatalf("completeListColumns(id,ti) = %v, want [id,title]", got)
	}
	afterID := CompleteListColumns("id,")
	for _, candidate := range afterID {
		if strings.HasSuffix(candidate, ",rkey") {
			t.Fatalf("completeListColumns(id,) should exclude already-selected rkey: %v", afterID)
		}
	}
}

func TestShortDate(t *testing.T) {
	originalLocation := time.Local
	t.Cleanup(func() { time.Local = originalLocation })
	time.Local = time.FixedZone("Test", -5*60*60)

	tests := []struct {
		name      string
		timestamp string
		want      string
	}{
		{name: "iso timestamp", timestamp: "2026-07-21T10:30:00Z", want: "2026-07-21"},
		{name: "timezone crosses date boundary", timestamp: "2026-07-21T02:30:00Z", want: "2026-07-20"},
		{name: "date only", timestamp: "2026-07-21", want: "2026-07-21"},
		{name: "short string", timestamp: "2026", want: "2026"},
		{name: "empty", timestamp: "", want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ShortDate(tt.timestamp); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLocalTimestamp(t *testing.T) {
	originalLocation := time.Local
	t.Cleanup(func() { time.Local = originalLocation })
	time.Local = time.FixedZone("Test", -5*60*60)

	if got, want := LocalTimestamp("2026-07-21T10:30:00Z"), "2026-07-21 05:30:00 Test"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got, want := LocalTimestamp("not a timestamp"), "not a timestamp"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestRenderDetail(t *testing.T) {
	origTerm := IsTerminal
	origWidth := TerminalWidth
	t.Cleanup(func() {
		IsTerminal = origTerm
		TerminalWidth = origWidth
	})

	fields := []DetailField{
		{"Title", "add config tunables"},
		{"Author", "aly.codes"},
		{"Created", "2026-07-17T05:33:20+03:00"},
	}
	const body = "likely should use viper: https://github.com/spf13/viper"

	t.Run("piped renders plain labels and verbatim body", func(t *testing.T) {
		IsTerminal = func(io.Writer) bool { return false }
		var buf bytes.Buffer
		renderDetail(&buf, fields, body)
		out := buf.String()

		for _, want := range []string{"Title:", "Author:", "Created:", "add config tunables", "aly.codes"} {
			if !strings.Contains(out, want) {
				t.Errorf("output missing %q:\n%s", want, out)
			}
		}
		if !strings.Contains(out, "\n"+body+"\n") {
			t.Errorf("piped body should be verbatim:\n%s", out)
		}
		if strings.Contains(out, "\x1b") {
			t.Errorf("piped output should have no ANSI escapes:\n%q", out)
		}
	})

	t.Run("tty renders labels and markdown body", func(t *testing.T) {
		IsTerminal = func(io.Writer) bool { return true }
		TerminalWidth = func(io.Writer) int { return 80 }
		var buf bytes.Buffer
		renderDetail(&buf, fields, body)
		out := buf.String()

		for _, want := range []string{"Title:", "Author:", "Created:", "add config tunables", "aly.codes"} {
			if !strings.Contains(out, want) {
				t.Errorf("output missing %q:\n%s", want, out)
			}
		}
		if !strings.Contains(out, "likely should use viper") {
			t.Errorf("tty body text should be present:\n%s", out)
		}
	})

	t.Run("empty body omits body section", func(t *testing.T) {
		IsTerminal = func(io.Writer) bool { return false }
		var buf bytes.Buffer
		renderDetail(&buf, fields, "")
		out := buf.String()

		if strings.HasSuffix(out, "\n\n") {
			t.Errorf("empty body should not leave a trailing blank section:\n%q", out)
		}
		if strings.Contains(out, body) {
			t.Errorf("empty body should not emit body text:\n%s", out)
		}
	})

	t.Run("labels align to widest", func(t *testing.T) {
		IsTerminal = func(io.Writer) bool { return false }
		var buf bytes.Buffer
		unevenFields := []DetailField{
			{"A", "va"},
			{"LongerLabel", "vb"},
		}
		renderDetail(&buf, unevenFields, "")
		lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
		if len(lines) < 2 {
			t.Fatalf("expected at least 2 lines, got %d", len(lines))
		}
		colA := strings.Index(lines[0], "va")
		colB := strings.Index(lines[1], "vb")
		if colA < 0 || colB < 0 {
			t.Fatalf("values not found:\n%s", buf.String())
		}
		if colA != colB {
			t.Errorf("values not aligned: col %d vs %d\n%s", colA, colB, buf.String())
		}
	})

	t.Run("label column width accounts for colon and separator", func(t *testing.T) {
		got := labelColumnWidth([]DetailField{{"Title", ""}, {"Author", ""}})
		const want = len("Author") + 2
		if got != want {
			t.Errorf("labelColumnWidth = %d, want %d", got, want)
		}
	})
}

func TestRenderDetailDocument(t *testing.T) {
	origTerm := IsTerminal
	origWidth := TerminalWidth
	t.Cleanup(func() {
		IsTerminal = origTerm
		TerminalWidth = origWidth
	})

	doc := DetailDocument{
		Title:      "RSA-signed commits fail verification in knotmirror",
		Identifier: "#4880",
		State:      "open",
		Meta:       []string{"ethanholz.com", "2026-12-03 10:00:00 EST"},
		Fields: []DetailField{
			{"Branch", "feature/very-long-branch-name-for-rsa-commit-verification → master"},
			{"URI", "at://did:plc:j5hmlfdrwkvtxm7cjmu7j2is/org.tangled.track.ticket/4880"},
		},
		Labels: []backend.Label{
			{Name: "good-first-issue", Color: "#8B5CF6"},
			{Name: "area:appview", Color: "#F59E0B"},
			{URI: "at://did:plc:repo/org.tangled.label.definition/deleted"},
		},
		Body: "Verify commits with `git verify-commit`.",
		PlainFields: []DetailField{
			{"Title", "RSA-signed commits fail verification in knotmirror"},
			{"State", "open"},
			{"Author", "ethanholz.com"},
		},
	}

	t.Run("piped stays plain key-value pairs", func(t *testing.T) {
		IsTerminal = func(io.Writer) bool { return false }
		var buf bytes.Buffer
		RenderDetailDocument(&buf, doc)
		out := buf.String()

		if strings.Contains(out, "\x1b[") {
			t.Fatalf("piped output should contain no ANSI escapes: %q", out)
		}
		if strings.Contains(out, "┃") {
			t.Fatalf("piped output should not contain terminal accent bar:\n%s", out)
		}
		for _, want := range []string{"Title:", "State:", "Author:", "Verify commits with `git verify-commit`."} {
			if !strings.Contains(out, want) {
				t.Errorf("piped output missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("tty renders hierarchy and wraps cleanly at narrow width", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		t.Setenv("TERM", "xterm-256color")
		IsTerminal = func(io.Writer) bool { return true }
		TerminalWidth = func(io.Writer) int { return 48 }

		var buf bytes.Buffer
		RenderDetailDocument(&buf, doc)
		out := buf.String()

		for _, want := range []string{"┃", "#4880", "open", "good-first-issue", "area:appview", "at://did:plc:repo/", "─", "Verify commits"} {
			if !strings.Contains(out, want) {
				t.Errorf("tty detail output missing %q:\n%s", want, out)
			}
		}
		for i, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
			if w := lipgloss.Width(line); w > 48 {
				t.Errorf("line %d is %d cols wide (max 48):\n%s", i, w, line)
			}
		}
	})

	t.Run("tty with NO_COLOR emits no ANSI escapes and wraps long lines", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		t.Setenv("TERM", "xterm-256color")
		IsTerminal = func(io.Writer) bool { return true }
		TerminalWidth = func(io.Writer) int { return 48 }

		unbrokenDoc := doc
		unbrokenDoc.Title = "unbroken-super-long-title-without-any-spaces-at-all-50chars"
		unbrokenDoc.Subtitle = "https://tangled.org/tangled.org/core/commit/8d8ba08ff6aeaea059940b20be0ba63c5fbf6d0c"

		var buf bytes.Buffer
		RenderDetailDocument(&buf, unbrokenDoc)
		out := buf.String()
		if strings.Contains(out, "\x1b[") {
			t.Fatalf("NO_COLOR detail output contained ANSI escapes: %q", out)
		}
		for i, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
			if w := lipgloss.Width(line); w > 48 {
				t.Errorf("NO_COLOR line %d is %d cols wide (max 48):\n%s", i, w, line)
			}
		}
	})

	t.Run("empty title still renders identifier", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		t.Setenv("TERM", "xterm-256color")
		IsTerminal = func(io.Writer) bool { return true }
		TerminalWidth = func(io.Writer) int { return 80 }

		var buf bytes.Buffer
		RenderDetailDocument(&buf, DetailDocument{
			Identifier: "#4880",
			State:      "open",
		})
		if !strings.Contains(buf.String(), "#4880") {
			t.Fatalf("empty title hid identifier:\n%s", buf.String())
		}
	})
}

type portraitFetcher struct{ calls int }

func (f *portraitFetcher) ActorAvatars(_ context.Context, dids []string) map[string][]byte {
	f.calls++
	return map[string][]byte{dids[0]: {1, 2, 3}}
}

func TestTicketPortraitsWithImplicitPager(t *testing.T) {
	for _, tt := range []struct {
		name                 string
		rows                 int
		explicit, wantImages bool
	}{
		{"fits", 20, false, true}, {"full terminal", 2, false, false}, {"custom pager", 20, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fakeTerminal(t, 80, tt.rows)
			cfg := DefaultTerminalConfig()
			cfg.Graphics = graphicsKitty
			previous := SetTerminalConfig(cfg)
			t.Cleanup(func() { SetTerminalConfig(previous) })
			var out bytes.Buffer
			pager := defaultPagerConfig()
			if tt.explicit {
				pager = PagerConfig{Program: ProgramSpec{Name: "cat"}}
			}
			cmd := &cobra.Command{}
			cmd.SetContext(WithUISettings(t.Context(), UISettings{Pager: pager}))
			cmd.SetOut(&out)
			fake := new(portraitFetcher)
			items := []backend.Item{{Rkey: "122", Title: strings.Repeat("界", 35), State: "open", Author: backend.Author{DID: "did:plc:example", Handle: "example.test"}, Labels: []backend.Label{{Name: "enhancement"}}}}
			if !tt.explicit {
				t.Setenv("PATH", t.TempDir())
			}
			if err := OutputPaged(cmd, items, func(items []backend.Item) {
				writer := cmd.OutOrStdout()
				RenderWithAvatars(t.Context(), writer, fake, ListAuthorDIDs(writer, items, nil), func(portraits *AvatarSet) {
					RenderListWithColumnsAndAvatars(writer, items, nil, portraits, backend.TicketKindIssue, "empty")
				})
			}); err != nil {
				t.Fatal(err)
			}
			text := out.String()
			if !tt.wantImages {
				var expected bytes.Buffer
				RenderListWithColumnsAndAvatars(&expected, items, nil, nil, backend.TicketKindIssue, "empty")
				if text != expected.String() {
					t.Errorf("paged output %q, want %q", text, expected.String())
				}
			}
			if !strings.Contains(text, "example.test") || strings.Contains(text, "\x1b_G") != tt.wantImages || strings.ContainsRune(text, KittyPlaceholderRune) != tt.wantImages || (fake.calls == 1) != tt.wantImages {
				t.Fatalf("fetches %d, output %q", fake.calls, text)
			}
		})
	}
}

func TestLongTicketIDsLeaveRoomForTitles(t *testing.T) {
	for _, width := range []int{36, 40, 60, 65, 80} {
		items := []backend.Item{{Rkey: strings.Repeat("1", 13), State: "completed"}}
		columns := defaultInteractiveColumns(backend.TicketKindIssue, width)
		widths := defaultListWidths(items, columns, width)
		minTitle := min(14, width-13-11-2*listColumnGap)
		if widths[0] < 13 || widths[1] < 11 || widths[2] < minTitle || sumInts(widths)+listColumnGap*(len(columns)-1) > width {
			t.Errorf("column widths at %d = %v", width, widths)
		}
	}
}

func TestTicketListColumnsStayPut(t *testing.T) {
	for _, tc := range []struct {
		width int
		want  string
	}{
		{44, "ID STATE TITLE"},
		{59, "ID STATE TITLE"},
		{60, "ID STATE TITLE AUTHOR LABELS"},
		{80, "ID STATE TITLE AUTHOR LABELS"},
		{92, "ID STATE TITLE AUTHOR LABELS UPDATED"},
		{120, "ID STATE TITLE AUTHOR LABELS UPDATED"},
	} {
		t.Run(strconv.Itoa(tc.width), func(t *testing.T) {
			fakeTerminal(t, tc.width, 24)
			for _, kind := range []backend.TicketKind{backend.TicketKindIssue, backend.TicketKindPull} {
				want := tc.want
				if kind == backend.TicketKindPull && tc.width >= 118 {
					want = "ID STATE TITLE AUTHOR LABELS BRANCH UPDATED"
				}
				checkTicketPages(t, tc.width, kind, want)
			}
		})
	}
}

func checkTicketPages(t *testing.T, width int, kind backend.TicketKind, want string) {
	t.Helper()
	items := []backend.Item{
		{Rkey: "999", Title: "Short", State: "open"},
		{Rkey: "1000", Title: strings.Repeat("界", 100), State: "completed", Author: backend.Author{Handle: "aly.gg"}, Labels: []backend.Label{{Name: "bug"}}, SourceBranch: "fix", TargetBranch: "main"},
	}
	var header string
	for i, item := range items {
		var out bytes.Buffer
		RenderListWithColumnsAndAvatars(&out, []backend.Item{item}, nil, nil, kind, "empty")
		lines := strings.Split(strings.Trim(ansi.Strip(out.String()), "\n"), "\n")
		if len(lines) != 3 || strings.Join(strings.Fields(lines[0]), " ") != want || lipgloss.Width(lines[2]) > width {
			t.Fatalf("%s at width %d: unexpected table:\n%s", kind, width, out.String())
		}
		if i == 0 {
			header = lines[0]
		} else if lines[0] != header {
			t.Errorf("columns moved between pages:\n%s\n%s", header, lines[0])
		}
		if width >= 60 {
			if i == 0 && strings.Count(lines[2], "—") < 2 {
				t.Errorf("missing author and labels should be explicit: %s", lines[2])
			}
			if i == 1 && (!strings.Contains(lines[2], "aly.gg") || !strings.Contains(lines[2], "bug")) {
				t.Errorf("missing author or label: %s", lines[2])
			}
		}
	}
}

func TestReadmeImages(t *testing.T) {
	var imageData bytes.Buffer
	if err := png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 160, 90))); err != nil {
		t.Fatal(err)
	}
	const readme = "Before [source][ref]\n\n[![diagram](./docs/a%20b.png)](https://example.org)\n\nAfter\n\n[ref]: https://example.org"
	for _, tc := range []struct {
		name                                 string
		paged, explicit, disabled, wantImage bool
	}{
		{"direct", false, false, false, true},
		{"implicit pager", true, false, false, true},
		{"explicit pager", true, true, false, false},
		{"graphics disabled", false, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeTerminal(t, 44, 10)
			cfg := DefaultTerminalConfig()
			cfg.Graphics = graphicsKitty
			if tc.disabled {
				cfg.Graphics = GraphicsNone
			}
			prev := SetTerminalConfig(cfg)
			t.Cleanup(func() { SetTerminalConfig(prev) })
			var pager PagerConfig
			if tc.paged {
				pager = defaultPagerConfig()
			}
			if tc.explicit {
				pager = PagerConfig{Program: ProgramSpec{Name: "cat"}}
			}
			var out bytes.Buffer
			cmd := &cobra.Command{}
			cmd.SetOut(&out)
			cmd.SetContext(WithUISettings(t.Context(), UISettings{Pager: pager}))
			calls := 0
			doc := DetailDocument{Title: "repo", Body: readme, LoadImage: func(name string) ([]byte, error) {
				calls++
				if name != "docs/a b.png" {
					t.Fatalf("unexpected image %q", name)
				}
				return imageData.Bytes(), nil
			}}
			if err := OutputPaged(cmd, doc, func(d DetailDocument) { RenderDetailDocument(cmd.OutOrStdout(), d) }); err != nil {
				t.Fatal(err)
			}
			raw := out.String()
			if (calls == 1) != tc.wantImage || strings.Contains(raw, "\x1b_G") != tc.wantImage || strings.ContainsRune(raw, KittyPlaceholderRune) != tc.wantImage {
				t.Fatalf("image calls %d, expected graphics %v, output %.300q", calls, tc.wantImage, raw)
			}
			text := ansi.Strip(raw)
			if !strings.Contains(text, "diagram") || strings.Contains(text, "TGIMG") || !strings.Contains(text, "After") {
				t.Fatalf("lost README text: %q", text)
			}
			if tc.wantImage {
				assertReadmeGrid(t, text)
			}
		})
	}
}

func assertReadmeGrid(t *testing.T, text string) {
	t.Helper()
	start := strings.IndexRune(text, KittyPlaceholderRune)
	if start < strings.Index(text, "diagram") || start > strings.Index(text, "After") {
		t.Fatal("image out of order")
	}
	for line := range strings.SplitSeq(text, "\n") {
		if strings.ContainsRune(line, KittyPlaceholderRune) && ansi.StringWidth(line) > 44 {
			t.Errorf("image exceeds terminal width: %q", line)
		}
	}
}
