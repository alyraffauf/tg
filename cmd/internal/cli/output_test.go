package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/commands"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

func TestWritePagedUsesConfiguredPagerAndSetsDefaultLess(t *testing.T) {
	origTerm := termui.IsTerminal
	origLookup := termui.LookupEnv
	t.Cleanup(func() {
		termui.IsTerminal = origTerm
		termui.LookupEnv = origLookup
	})
	termui.IsTerminal = func(io.Writer) bool { return true }

	script := writeTestScript(t, "#!/bin/sh\nprintf '[paged:%s:%s]\\n' \"$1\" \"$LESS\"\ncat\n")

	t.Run("sets LESS=FRX when unset", func(t *testing.T) {
		termui.LookupEnv = func(string) (string, bool) { return "", false }
		var stdout, stderr bytes.Buffer
		pager := termui.PagerConfig{Program: termui.ProgramSpec{Name: "sh", Args: []string{script, "arg1"}}}
		if err := termui.WritePaged(context.Background(), pager, []byte("hello\n"), &stdout, &stderr); err != nil {
			t.Fatalf("writePaged() error = %v", err)
		}
		if got, want := stdout.String(), "[paged:arg1:FRX]\nhello\n"; got != want {
			t.Fatalf("stdout = %q, want %q", got, want)
		}
		if stderr.Len() != 0 {
			t.Fatalf("unexpected stderr: %q", stderr.String())
		}
	})

	t.Run("preserves existing LESS", func(t *testing.T) {
		t.Setenv("LESS", "-R")
		termui.LookupEnv = os.LookupEnv
		var stdout, stderr bytes.Buffer
		pager := termui.PagerConfig{Program: termui.ProgramSpec{Name: "sh", Args: []string{script, "arg2"}}}
		if err := termui.WritePaged(context.Background(), pager, []byte("world\n"), &stdout, &stderr); err != nil {
			t.Fatalf("writePaged() error = %v", err)
		}
		if got, want := stdout.String(), "[paged:arg2:-R]\nworld\n"; got != want {
			t.Fatalf("stdout = %q, want %q", got, want)
		}
	})
}

func TestWritePagedFallsBackOnSpawnFailureAndNonZeroExit(t *testing.T) {
	origTerm := termui.IsTerminal
	t.Cleanup(func() { termui.IsTerminal = origTerm })
	termui.IsTerminal = func(io.Writer) bool { return true }

	t.Run("missing binary", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		pager := termui.PagerConfig{Program: termui.ProgramSpec{Name: filepath.Join(t.TempDir(), "missing-pager")}}
		if err := termui.WritePaged(context.Background(), pager, []byte("fallback\n"), &stdout, &stderr); err != nil {
			t.Fatalf("writePaged() error = %v", err)
		}
		if stdout.String() != "fallback\n" {
			t.Fatalf("stdout = %q, want fallback output", stdout.String())
		}
		if !strings.Contains(stderr.String(), "could not run pager") {
			t.Fatalf("stderr = %q, want spawn warning", stderr.String())
		}
	})

	t.Run("non-zero exit", func(t *testing.T) {
		script := writeTestScript(t, "#!/bin/sh\ncat >/dev/null\nexit 17\n")
		var stdout, stderr bytes.Buffer
		pager := termui.PagerConfig{Program: termui.ProgramSpec{Name: "sh", Args: []string{script}}}
		if err := termui.WritePaged(context.Background(), pager, []byte("fallback\n"), &stdout, &stderr); err != nil {
			t.Fatalf("writePaged() error = %v", err)
		}
		if stdout.String() != "fallback\n" {
			t.Fatalf("stdout = %q, want fallback output", stdout.String())
		}
		if !strings.Contains(stderr.String(), "failed, printing directly") {
			t.Fatalf("stderr = %q, want exit warning", stderr.String())
		}
	})
}

func TestWritePagedHandlesEarlyExitBrokenPipe(t *testing.T) {
	origTerm := termui.IsTerminal
	t.Cleanup(func() { termui.IsTerminal = origTerm })
	termui.IsTerminal = func(io.Writer) bool { return true }

	// Exits 0 immediately without reading all of stdin, simulating `q` in less.
	script := writeTestScript(t, "#!/bin/sh\nIFS= read -r first\nprintf '%s\\n' \"$first\"\nexit 0\n")
	payload := []byte("first-line\n" + strings.Repeat("extra line of output for broken pipe testing\n", 10000))

	var stdout, stderr bytes.Buffer
	pager := termui.PagerConfig{Program: termui.ProgramSpec{Name: "sh", Args: []string{script}}}
	if err := termui.WritePaged(context.Background(), pager, payload, &stdout, &stderr); err != nil {
		t.Fatalf("writePaged() error = %v", err)
	}
	if stdout.String() != "first-line\n" {
		t.Fatalf("stdout = %q, want first-line", stdout.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr: %q", stderr.String())
	}
}

func TestWritePagedRespectsCanceledContext(t *testing.T) {
	origTerm := termui.IsTerminal
	t.Cleanup(func() { termui.IsTerminal = origTerm })
	termui.IsTerminal = func(io.Writer) bool { return true }

	t.Run("pre-canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		script := writeTestScript(t, "#!/bin/sh\ncat\n")
		var stdout, stderr bytes.Buffer
		pager := termui.PagerConfig{Program: termui.ProgramSpec{Name: "sh", Args: []string{script}}}
		err := termui.WritePaged(ctx, pager, []byte("should not print\n"), &stdout, &stderr)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("writePaged() error = %v, want context.Canceled", err)
		}
		if stdout.Len() != 0 {
			t.Fatalf("canceled context dumped output directly: stdout=%q", stdout.String())
		}
	})

	t.Run("cancellation during blocking write with descendant holding stdin", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()

		// Spawn a descendant that inherits stdin without reading it so the pipe
		// stays full and blocks Write until runPager closes stdin on cancel.
		script := writeTestScript(t, "#!/bin/sh\n(sleep 5) &\nsleep 5\n")
		payload := bytes.Repeat([]byte("blocking pager line for cancellation test\n"), 20000)

		var stdout, stderr bytes.Buffer
		pager := termui.PagerConfig{Program: termui.ProgramSpec{Name: "sh", Args: []string{script}}}
		done := make(chan error, 1)
		go func() { done <- termui.WritePaged(ctx, pager, payload, &stdout, &stderr) }()
		var err error
		select {
		case err = <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("writePaged hung after cancellation")
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("writePaged() error = %v, want context.DeadlineExceeded", err)
		}
		if stdout.Len() != 0 {
			t.Fatalf("canceled context dumped output directly: len=%d", stdout.Len())
		}
	})
}

func TestOutputPagedPreservesTerminalCapsAndSkipsStructuredOutput(t *testing.T) {
	origTerm := termui.IsTerminal
	origWidth := termui.TerminalWidth
	t.Cleanup(func() {
		termui.IsTerminal = origTerm
		termui.TerminalWidth = origWidth
	})
	termui.IsTerminal = func(io.Writer) bool { return true }
	termui.TerminalWidth = func(io.Writer) int { return 92 }

	script := writeTestScript(t, "#!/bin/sh\nprintf 'PAGED:'\ncat\n")
	ui := termui.UISettings{
		Pager:       termui.PagerConfig{Program: termui.ProgramSpec{Name: "sh", Args: []string{script}}},
		DiffPager:   termui.PagerConfig{Program: termui.ProgramSpec{Name: "sh", Args: []string{script}}},
		Interactive: termui.InteractiveAuto,
	}

	t.Run("human output pages and sees terminal capabilities", func(t *testing.T) {
		cmd := &cobra.Command{}
		cmd.Flags().Bool("json", false, "")
		cmd.Flags().Bool("markdown", false, "")
		var stdout, stderr bytes.Buffer
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		cmd.SetContext(termui.WithUISettings(context.Background(), ui))

		var sawInteractive bool
		var sawWidth int
		err := termui.OutputPaged(cmd, "hello", func(v string) {
			caps := termui.DetectTerminalCaps(cmd.OutOrStdout())
			sawInteractive = caps.Interactive
			sawWidth = caps.Width
			_, _ = io.WriteString(cmd.OutOrStdout(), v+"\n")
		})
		if err != nil {
			t.Fatalf("outputPaged() error = %v", err)
		}
		if !sawInteractive || sawWidth != 92 {
			t.Fatalf("caps = (interactive=%v, width=%d), want (true, 92)", sawInteractive, sawWidth)
		}
		if stdout.String() != "PAGED:hello\n" {
			t.Fatalf("stdout = %q, want %q", stdout.String(), "PAGED:hello\n")
		}
		// Ensure cmd stdout was restored.
		if cmd.OutOrStdout() != &stdout {
			t.Fatal("outputPaged did not restore cmd stdout")
		}
	})

	for _, flagName := range []string{"json", "markdown"} {
		t.Run(flagName+" bypasses pager", func(t *testing.T) {
			cmd := &cobra.Command{}
			cmd.Flags().Bool("json", flagName == "json", "")
			cmd.Flags().Bool("markdown", flagName == "markdown", "")
			var stdout, stderr bytes.Buffer
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)
			cmd.SetContext(termui.WithUISettings(context.Background(), ui))

			if err := termui.OutputPaged(cmd, "hello", func(string) { t.Fatal("human renderer called") }); err != nil {
				t.Fatalf("outputPaged() error = %v", err)
			}
			if strings.HasPrefix(stdout.String(), "PAGED:") {
				t.Fatalf("%s output was paged: %q", flagName, stdout.String())
			}
		})
	}
}

func TestWriteDiffOutputUsesDiffPagerAndRespectsNoPager(t *testing.T) {
	origTerm := termui.IsTerminal
	t.Cleanup(func() { termui.IsTerminal = origTerm })
	termui.IsTerminal = func(io.Writer) bool { return true }

	pagerScript := writeTestScript(t, "#!/bin/sh\nprintf 'PAGER:'\ncat\n")
	diffScript := writeTestScript(t, "#!/bin/sh\nprintf 'DIFF:'\ncat\n")

	t.Run("diff-pager overrides pager", func(t *testing.T) {
		cmd := &cobra.Command{}
		var stdout, stderr bytes.Buffer
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		cmd.SetContext(termui.WithUISettings(context.Background(), termui.UISettings{
			Pager:     termui.PagerConfig{Program: termui.ProgramSpec{Name: "sh", Args: []string{pagerScript}}},
			DiffPager: termui.PagerConfig{Program: termui.ProgramSpec{Name: "sh", Args: []string{diffScript}}},
		}))
		if err := termui.WriteDiffOutput(cmd, []byte("diff --git a/x b/x\n")); err != nil {
			t.Fatalf("writeDiffOutput() error = %v", err)
		}
		if stdout.String() != "DIFF:diff --git a/x b/x\n" {
			t.Fatalf("stdout = %q", stdout.String())
		}
	})

	t.Run("no-pager disables diff-pager", func(t *testing.T) {
		cmd := &cobra.Command{}
		var stdout, stderr bytes.Buffer
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		cmd.SetContext(termui.WithUISettings(context.Background(), termui.UISettings{
			Pager:     termui.DisabledPagerConfig(),
			DiffPager: termui.DisabledPagerConfig(),
		}))
		if err := termui.WriteDiffOutput(cmd, []byte("diff --git a/x b/x\n")); err != nil {
			t.Fatalf("writeDiffOutput() error = %v", err)
		}
		if stdout.String() != "diff --git a/x b/x\n" {
			t.Fatalf("stdout = %q", stdout.String())
		}
	})
}

func writeTestScript(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "script.sh")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOutputJSONPropagatesWriterFailure(t *testing.T) {
	command := &cobra.Command{}
	command.Flags().Bool("json", true, "")
	command.SetOut(errorWriter{})
	if err := termui.Output(command, map[string]string{"key": "value"}, func(map[string]string) {}); !errors.Is(err, errWrite) {
		t.Fatalf("output() error = %v", err)
	}
}

func TestOutputRecordUpdate(t *testing.T) {
	for _, test := range []struct {
		name string
		json bool
		want string
	}{
		{name: "human", want: ""},
		{name: "json", json: true, want: "{\n  \"rkey\": \"abc123\"\n}\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var stdout bytes.Buffer
			command := &cobra.Command{}
			command.Flags().Bool("json", test.json, "")
			command.SetOut(&stdout)
			if err := outputRecordUpdate(command, "abc123"); err != nil {
				t.Fatalf("outputRecordUpdate() error = %v", err)
			}
			if got := stdout.String(); got != test.want {
				t.Errorf("output = %q, want %q", got, test.want)
			}
		})
	}
}

func TestOutputRecordUpdatePropagatesWriterFailure(t *testing.T) {
	command := &cobra.Command{}
	command.Flags().Bool("json", true, "")
	command.SetOut(errorWriter{})
	if err := outputRecordUpdate(command, "abc123"); !errors.Is(err, errWrite) {
		t.Fatalf("outputRecordUpdate() error = %v", err)
	}
}

func outputRecordUpdate(cmd *cobra.Command, rkey string) error {
	return termui.Output(cmd, backend.UpdatedRecordResult{Rkey: rkey}, func(backend.UpdatedRecordResult) {})
}

var errWrite = errors.New("write failed")

type errorWriter struct{}

func (errorWriter) Write([]byte) (int, error) { return 0, errWrite }

func TestRenderJSONPropagatesTTYWriteFailure(t *testing.T) {
	origTerm := termui.IsTerminal
	t.Cleanup(func() { termui.IsTerminal = origTerm })
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	termui.IsTerminal = func(io.Writer) bool { return true }

	if err := termui.RenderJSON(errorWriter{}, map[string]string{"key": "value"}); !errors.Is(err, errWrite) {
		t.Fatalf("renderJSON() error = %v, want %v", err, errWrite)
	}
}

func TestRenderJSONSkipsBackgroundProbe(t *testing.T) {
	origTerm := termui.IsTerminal
	origProbe := termui.HasDarkBackground
	origProfile := termui.DetectColorProfile
	t.Cleanup(func() {
		termui.IsTerminal = origTerm
		termui.HasDarkBackground = origProbe
		termui.DetectColorProfile = origProfile
		resetTerminalCaches()
	})
	resetTerminalCaches()

	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("COLORFGBG", "")

	tmpFile, err := os.CreateTemp(t.TempDir(), "json-tty")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tmpFile.Close() })

	termui.IsTerminal = func(w io.Writer) bool { return w == tmpFile || w == os.Stdin }
	termui.DetectColorProfile = func(*os.File) colorprofile.Profile { return colorprofile.TrueColor }
	probes := 0
	termui.HasDarkBackground = func(_, _ *os.File) bool {
		probes++
		return true
	}

	if err := termui.RenderJSON(tmpFile, map[string]string{"ok": "yes"}); err != nil {
		t.Fatalf("renderJSON() error = %v", err)
	}
	if probes != 0 {
		t.Fatalf("renderJSON triggered %d background probes, want 0", probes)
	}
}

func TestJSONAndMarkdownFlagsAreMutuallyExclusive(t *testing.T) {
	var stderr bytes.Buffer
	err := ExecuteWith([]string{"--json", "--markdown", "auth", "status"}, nil, &bytes.Buffer{}, &stderr)
	if !errors.Is(err, termui.ErrConflictingOutputFormats) {
		t.Fatalf("ExecuteWith() error = %v, want %v", err, termui.ErrConflictingOutputFormats)
	}
	if !strings.Contains(stderr.String(), "--json and --markdown cannot be used together") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestRenderMarkdownDomainViewsAndEdgeCases(t *testing.T) {
	t.Run("multiline title and single branch do not inject headings or dangling arrows", func(t *testing.T) {
		var buf bytes.Buffer
		err := termui.RenderMarkdownValue(&buf, &backend.ViewResult{
			Rkey:         "4875",
			Title:        "First line\n# Injected",
			State:        "open",
			Author:       backend.Author{Handle: "aly.codes"},
			CreatedAt:    "2026-12-05T12:00:00Z",
			SourceBranch: "feat/only-source",
			Body:         "Line 1\n\n",
		})
		if err != nil {
			t.Fatal(err)
		}
		out := buf.String()
		if strings.Contains(out, "\n# Injected") {
			t.Fatalf("multiline title created a second heading:\n%s", out)
		}
		if strings.Contains(out, "->") {
			t.Fatalf("single-branch PR printed dangling arrow:\n%s", out)
		}
		if !strings.Contains(out, "- **Branch:** `feat/only-source`\n") {
			t.Fatalf("missing single branch:\n%s", out)
		}
		if !strings.HasSuffix(out, "Line 1\n\n") {
			t.Fatalf("body lost trailing blank line: %q", out)
		}
	})

	t.Run("string view escapes description fence and fences contents", func(t *testing.T) {
		var buf bytes.Buffer
		err := termui.RenderMarkdownValue(&buf, &backend.StringViewResult{
			Rkey:        "3jz7x",
			Filename:    "main.go",
			Description: "unclosed ``` fence",
			Author:      backend.Author{Handle: "aly.codes"},
			CreatedAt:   "2026-12-05T12:00:00Z",
			Contents:    "package main\n",
		})
		if err != nil {
			t.Fatal(err)
		}
		out := buf.String()
		if !strings.Contains(out, "unclosed \\`\\`\\` fence") {
			t.Fatalf("description fence was not escaped:\n%s", out)
		}
		if !strings.Contains(out, "```go\npackage main\n```\n") {
			t.Fatalf("string view markdown:\n%s", out)
		}
	})

	t.Run("pipeline logs strip ANSI and fence chunks", func(t *testing.T) {
		var logOut, logErr bytes.Buffer
		cmd := "go test ./..."
		if err := commands.RenderPipelineLogEventMarkdown(&logOut, &logErr, backend.PipelineLogEvent{
			Control: &backend.PipelineLogControl{Workflow: "test.yml", Status: "start", Content: "Run tests", Command: &cmd},
		}); err != nil {
			t.Fatal(err)
		}
		if err := commands.RenderPipelineLogEventMarkdown(&logOut, &logErr, backend.PipelineLogEvent{
			Data: &backend.PipelineLogData{Workflow: "test.yml", Stream: "stdout", Content: "\x1b[32mline1\x1b[0m\n# not heading\n"},
		}); err != nil {
			t.Fatal(err)
		}
		out := logOut.String()
		if strings.Contains(out, "\x1b[") {
			t.Fatalf("pipeline log markdown kept ANSI escapes: %q", out)
		}
		if !strings.Contains(out, "```\n[test.yml] line1\n[test.yml] # not heading\n```\n") {
			t.Fatalf("pipeline log markdown not fenced:\n%s", out)
		}
	})

	t.Run("partial mutation recovery guidance preserved", func(t *testing.T) {
		var repoBuf bytes.Buffer
		if err := termui.RenderMarkdownValue(&repoBuf, &backend.RepoCreateResult{
			Handle: "aly.codes", Name: "secret", Knot: "knot1.tangled.sh", RepoDID: "did:plc:repo", Private: true, Declared: false,
		}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(repoBuf.String(), "- **Declared:** false") || !strings.Contains(repoBuf.String(), "did:plc:repo") {
			t.Fatalf("repo create partial failure missing recovery guidance:\n%s", repoBuf.String())
		}

		var prBuf bytes.Buffer
		if err := termui.RenderMarkdownValue(&prBuf, &backend.PRCreateResult{
			Title: "Test", URI: "at://did:plc:repo/org.tangled.track.ticket/1", PatchStatus: backend.PatchRejected,
		}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(prBuf.String(), "patch was rejected") {
			t.Fatalf("pr create rejected patch missing guidance:\n%s", prBuf.String())
		}
	})

	t.Run("pr watch batch and streaming markdown", func(t *testing.T) {
		service := &pullWatchCommandStub{
			results: []*backend.PullWatchResult{{
				Events:     []backend.PullWatchEvent{{ObservedAt: "2026-12-05T12:00:00Z", Type: "comment", Source: "knot", Data: json.RawMessage(`{"id":"1"}`)}},
				Cursor:     "cur-1",
				StopReason: "timeout",
				Coverage:   map[string]string{"knot": "ok", "spindle": "partial"},
				Errors:     []backend.PullWatchError{{Source: "spindle", Code: "event_too_large", Message: "exceeds limit", EventID: "ev-9"}},
			}},
		}
		cmd := commands.NewPRWatchCommand(service)
		cmd.Flags().Bool("json", false, "")
		cmd.Flags().Bool("markdown", false, "")
		var stdout bytes.Buffer
		cmd.SetOut(&stdout)
		cmd.SetArgs([]string{"42", "--batch", "--markdown"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("batch watch --markdown error = %v", err)
		}
		out := stdout.String()
		for _, want := range []string{
			"- `2026-12-05T12:00:00Z` **comment** (`knot`)",
			"- **Cursor:** `cur-1`",
			"- **Stop Reason:** timeout",
			"- **Coverage:** `knot`=ok, `spindle`=partial",
			"## Errors",
			"`event_too_large` (`spindle`): exceeds limit (`ev-9`)",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("batch watch markdown missing %q:\n%s", want, out)
			}
		}

		// Streaming mode emits markdown event lines and stops on error.
		streamService := &pullWatchCommandStub{
			results: []*backend.PullWatchResult{{
				Events: []backend.PullWatchEvent{{ObservedAt: "2026-12-05T12:00:00Z", Type: "round", Source: "knot", Data: json.RawMessage(`{"round":2}`)}},
				Cursor: "cur-2",
				Errors: []backend.PullWatchError{{Source: "knot", Code: "event_too_large", Message: "too big", EventID: "ev-2"}},
			}},
		}
		streamCmd := commands.NewPRWatchCommand(streamService)
		streamCmd.Flags().Bool("json", false, "")
		streamCmd.Flags().Bool("markdown", false, "")
		var streamOut bytes.Buffer
		streamCmd.SetOut(&streamOut)
		streamCmd.SetArgs([]string{"42", "--markdown"})
		err := streamCmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "event_too_large") {
			t.Fatalf("streaming watch --markdown error = %v", err)
		}
		if !strings.Contains(streamOut.String(), "- `2026-12-05T12:00:00Z` **round** (`knot`) `{\"round\":2}`") {
			t.Fatalf("streaming watch markdown = %q", streamOut.String())
		}
	})

	t.Run("propagates write error", func(t *testing.T) {
		command := &cobra.Command{}
		command.Flags().Bool("json", false, "")
		command.Flags().Bool("markdown", true, "")
		command.SetOut(errorWriter{})
		command.SetErr(io.Discard)
		if err := termui.Output(command, &backend.DeletedRecordResult{Rkey: "abc"}, func(*backend.DeletedRecordResult) {}); !errors.Is(err, errWrite) {
			t.Fatalf("output() error = %v, want %v", err, errWrite)
		}
	})
}

type pullWatchCommandStub struct {
	results []*backend.PullWatchResult
	index   int
}

func (s *pullWatchCommandStub) TargetFromCWD(context.Context) (backend.Target, error) {
	return backend.Target{Handle: "aly.codes", Repo: "tg"}, nil
}

func (s *pullWatchCommandStub) WatchPullBatch(_ context.Context, _ backend.PullWatchInput) (*backend.PullWatchResult, error) {
	if s.index >= len(s.results) {
		return nil, context.Canceled
	}
	res := s.results[s.index]
	s.index++
	return res, nil
}

func TestVersionFlagsPreserved(t *testing.T) {
	want := "tg version " + termui.Version + "\n"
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
	if want := "tg version " + termui.Version + "\n"; stdout.String() != want {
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

	var parsed backend.ActorSearchResult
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
	if !termui.IsQuiet(cmd) {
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
	if termui.IsQuiet(cmd2) {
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
			if stdout.String() != "tg version "+termui.Version+"\n" {
				t.Errorf("stdout = %q", stdout.String())
			}
		})
	}
	wg.Wait()
	if slog.Default() != prevDefault {
		t.Fatal("overlapping ExecuteWith() calls left slog.Default() modified")
	}
}

func TestRenderListResponsiveWidths(t *testing.T) {
	origTerm := termui.IsTerminal
	origWidth := termui.TerminalWidth
	t.Cleanup(func() {
		termui.IsTerminal = origTerm
		termui.TerminalWidth = origWidth
	})
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	termui.IsTerminal = func(io.Writer) bool { return true }

	items := []backend.Item{
		{
			Rkey:      "4883",
			Title:     "Zena files aren't counted in repo language stats 🚀 日本語テスト",
			State:     "open",
			Author:    backend.Author{Handle: "markbennett.ca"},
			UpdatedAt: "2026-12-04T13:44:29Z",
			Labels: []backend.Label{
				{Name: "good-first-issue", Color: "#8B5CF6"},
				{Name: "area:appview", Color: "#F59E0B"},
			},
		},
		{
			Rkey:      "4767",
			Title:     "use static favicon colors across light and dark modes",
			State:     "closed",
			Author:    backend.Author{Handle: "boltless.me"},
			UpdatedAt: "2026-11-15T09:12:00Z",
			Labels: []backend.Label{
				{Name: "enhancement", Color: "#06B6D4"},
				{URI: "at://did:plc:repo/org.tangled.label.definition/orphaned-label"},
			},
		},
		{
			Rkey:         "99",
			Title:        "pr view: expose the latest patch round's base, head, and count",
			State:        "merged",
			Author:       backend.Author{Handle: "spencergilbert.dev"},
			UpdatedAt:    "2026-11-21T16:00:00Z",
			SourceBranch: "feat/patch-round-metadata",
			TargetBranch: "master",
		},
	}

	for _, cols := range []int{40, 80, 120} {
		t.Run(fmt.Sprintf("width_%03d", cols), func(t *testing.T) {
			termui.TerminalWidth = func(io.Writer) int { return cols }
			var buf bytes.Buffer
			renderList(&buf, items, "empty")
			out := buf.String()

			for i, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
				if w := lipgloss.Width(line); w > cols {
					t.Errorf("width %d: line %d is %d cols wide (max %d):\n%s", cols, i, w, cols, line)
				}
			}

			// State names must always remain readable alongside color.
			for _, state := range []string{"open", "closed", "merged"} {
				if !strings.Contains(out, state) {
					t.Errorf("width %d: output missing state %q:\n%s", cols, state, out)
				}
			}

			lines := strings.Split(strings.TrimSpace(out), "\n")
			if len(lines) != 2+len(items) || !strings.Contains(lines[1], "─") {
				t.Fatalf("expected header, rule and one row per item:\n%s", out)
			}
			for _, name := range []string{"ID", "STATE", "TITLE"} {
				if !strings.Contains(lines[0], name) {
					t.Errorf("missing %s heading:\n%s", name, out)
				}
			}
			if strings.Contains(out, "markbennett.ca") != (cols >= 60) {
				t.Errorf("unexpected author visibility at %d columns:\n%s", cols, out)
			}
		})
	}
}

func renderList(writer io.Writer, items []backend.Item, emptyMessage string) {
	termui.RenderListWithColumns(writer, items, nil, emptyMessage)
}

type recordingPipelineLogsService struct {
	target       backend.Target
	pipeline     string
	workflows    []string
	checkStatus  bool
	statusResult *backend.PipelineStatusResult
	statusErr    error
	events       []backend.PipelineLogEvent
	logsResult   backend.PipelineLogsResult
	err          error
}

func (service *recordingPipelineLogsService) TargetFromCWD(context.Context) (backend.Target, error) {
	return backend.Target{}, errors.New("unexpected target detection")
}

func (service *recordingPipelineLogsService) PipelineStatus(context.Context, backend.Target, ...backend.PipelineStatusOptions) (*backend.PipelineStatusResult, error) {
	if service.statusResult != nil || service.statusErr != nil {
		return service.statusResult, service.statusErr
	}
	return nil, errors.New("unexpected pipeline status lookup")
}

func (service *recordingPipelineLogsService) PipelineLogs(_ context.Context, target backend.Target, pipeline string, workflows []string, callback func(backend.PipelineLogEvent) error, opts ...backend.PipelineLogsOptions) (backend.PipelineLogsResult, error) {
	service.target = target
	service.pipeline = pipeline
	service.workflows = append([]string(nil), workflows...)
	if len(opts) > 0 {
		service.checkStatus = opts[0].CheckStatus
	}
	for _, event := range service.events {
		if err := callback(event); err != nil {
			return backend.PipelineLogsResult{}, err
		}
	}
	return service.logsResult, service.err
}

func TestPipelineLogsJSONStreamsNDJSONToStdout(t *testing.T) {
	service := &recordingPipelineLogsService{events: []backend.PipelineLogEvent{
		{Type: "data", Data: &backend.PipelineLogData{Stream: "stdout", Content: "out", Workflow: "build"}},
		{Type: "data", Data: &backend.PipelineLogData{Stream: "stderr", Content: "err", Workflow: "build"}},
	}}
	command := commands.NewPipelineLogsCommand(service)
	command.Flags().Bool("json", false, "")
	command.SetArgs([]string{"pipeline-1", "--repo", "owner.test/example", "--workflow", "build", "--json"})
	var stdout, stderr bytes.Buffer
	command.SetOut(&stdout)
	command.SetErr(&stderr)
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"content":"out"`) || !strings.Contains(lines[1], `"content":"err"`) {
		t.Fatalf("NDJSON output = %q", stdout.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q", stderr.String())
	}
	if service.target.String() != "owner.test/example" || service.pipeline != "pipeline-1" || len(service.workflows) != 1 || service.workflows[0] != "build" {
		t.Fatalf("service input: target=%s pipeline=%q workflows=%q", service.target, service.pipeline, service.workflows)
	}
}

func TestPipelineLogsJSONPropagatesStreamAndWriterErrors(t *testing.T) {
	streamFailure := errors.New("stream failed")
	service := &recordingPipelineLogsService{err: streamFailure}
	command := commands.NewPipelineLogsCommand(service)
	command.Flags().Bool("json", false, "")
	command.SetArgs([]string{"pipeline-1", "--repo", "owner.test/example", "--json"})
	command.SetOut(&bytes.Buffer{})
	if err := command.Execute(); !errors.Is(err, streamFailure) {
		t.Fatalf("stream error = %v", err)
	}

	service.err = nil
	service.events = []backend.PipelineLogEvent{{Type: "data", Data: &backend.PipelineLogData{Content: "line"}}}
	command = commands.NewPipelineLogsCommand(service)
	command.Flags().Bool("json", false, "")
	command.SetArgs([]string{"pipeline-1", "--repo", "owner.test/example", "--json"})
	command.SetOut(errorWriter{})
	if err := command.Execute(); !errors.Is(err, errWrite) {
		t.Fatalf("writer error = %v", err)
	}
}

func TestPipelineLogsExitStatus(t *testing.T) {
	for _, tc := range []struct {
		name            string
		args            []string
		logsResult      backend.PipelineLogsResult
		streamErr       error
		wantCheckStatus bool
		wantPipeline    string
		wantErr         error
	}{
		{
			name:            "without flag exits zero even when logsResult is not succeeded",
			args:            []string{"pipeline-1", "--repo", "owner.test/example", "--json"},
			logsResult:      backend.PipelineLogsResult{Succeeded: false},
			wantCheckStatus: false,
			wantPipeline:    "pipeline-1",
			wantErr:         nil,
		},
		{
			name:            "with flag exits zero when succeeded",
			args:            []string{"pipeline-1", "--repo", "owner.test/example", "--exit-status", "--json"},
			logsResult:      backend.PipelineLogsResult{Succeeded: true},
			wantCheckStatus: true,
			wantPipeline:    "pipeline-1",
			wantErr:         nil,
		},
		{
			name:            "with flag returns errPipelineFailed after streaming logs when unsuccessful",
			args:            []string{"pipeline-1", "--repo", "owner.test/example", "--workflow", "lint.yml", "--exit-status", "--json"},
			logsResult:      backend.PipelineLogsResult{Succeeded: false},
			wantCheckStatus: true,
			wantPipeline:    "pipeline-1",
			wantErr:         commands.ErrPipelineFailed,
		},
		{
			name:            "with flag and omitted pipeline ID checks latest pipeline",
			args:            []string{"--repo", "owner.test/example", "--exit-status"},
			logsResult:      backend.PipelineLogsResult{Succeeded: false},
			wantCheckStatus: true,
			wantPipeline:    "latest-1",
			wantErr:         commands.ErrPipelineFailed,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := &recordingPipelineLogsService{
				statusResult: &backend.PipelineStatusResult{Pipeline: &backend.Pipeline{ID: "latest-1"}},
				events:       []backend.PipelineLogEvent{{Type: "data", Data: &backend.PipelineLogData{Stream: "stdout", Content: "log line\n", Workflow: "lint.yml"}}},
				logsResult:   tc.logsResult,
				err:          tc.streamErr,
			}
			command := commands.NewPipelineLogsCommand(service)
			command.SilenceErrors = true
			command.SilenceUsage = true
			command.Flags().Bool("json", false, "")
			command.Flags().Bool("markdown", false, "")
			command.SetArgs(tc.args)
			var stdout, stderr bytes.Buffer
			command.SetOut(&stdout)
			command.SetErr(&stderr)

			err := command.Execute()
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Execute() error = %v, want %v", err, tc.wantErr)
			}
			if service.checkStatus != tc.wantCheckStatus || service.pipeline != tc.wantPipeline {
				t.Fatalf("checkStatus=%t pipeline=%q, want checkStatus=%t pipeline=%q", service.checkStatus, service.pipeline, tc.wantCheckStatus, tc.wantPipeline)
			}
			if !strings.Contains(stdout.String(), "log line") {
				t.Fatalf("stdout missing streamed logs: %q", stdout.String())
			}
			if stderr.Len() != 0 {
				t.Fatalf("unexpected stderr = %q", stderr.String())
			}
		})
	}
}
