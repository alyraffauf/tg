package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

func TestWritePagedUsesConfiguredPagerAndSetsDefaultLess(t *testing.T) {
	origTerm := isTerminal
	origLookup := lookupEnv
	t.Cleanup(func() {
		isTerminal = origTerm
		lookupEnv = origLookup
	})
	isTerminal = func(io.Writer) bool { return true }

	script := writeTestScript(t, "#!/bin/sh\nprintf '[paged:%s:%s]\\n' \"$1\" \"$LESS\"\ncat\n")

	t.Run("sets LESS=FRX when unset", func(t *testing.T) {
		lookupEnv = func(string) (string, bool) { return "", false }
		var stdout, stderr bytes.Buffer
		pager := pagerConfig{Program: programSpec{Name: "sh", Args: []string{script, "arg1"}}}
		if err := writePaged(context.Background(), pager, []byte("hello\n"), &stdout, &stderr); err != nil {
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
		lookupEnv = os.LookupEnv
		var stdout, stderr bytes.Buffer
		pager := pagerConfig{Program: programSpec{Name: "sh", Args: []string{script, "arg2"}}}
		if err := writePaged(context.Background(), pager, []byte("world\n"), &stdout, &stderr); err != nil {
			t.Fatalf("writePaged() error = %v", err)
		}
		if got, want := stdout.String(), "[paged:arg2:-R]\nworld\n"; got != want {
			t.Fatalf("stdout = %q, want %q", got, want)
		}
	})
}

func TestWritePagedSkipsPagerWhenDisabledNonTerminalOrEmpty(t *testing.T) {
	origTerm := isTerminal
	t.Cleanup(func() { isTerminal = origTerm })

	missing := pagerConfig{Program: programSpec{Name: filepath.Join(t.TempDir(), "missing-pager")}}

	t.Run("non-terminal", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return false }
		var stdout, stderr bytes.Buffer
		if err := writePaged(context.Background(), missing, []byte("plain\n"), &stdout, &stderr); err != nil {
			t.Fatalf("writePaged() error = %v", err)
		}
		if stdout.String() != "plain\n" || stderr.Len() != 0 {
			t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
	})

	t.Run("disabled", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return true }
		var stdout, stderr bytes.Buffer
		if err := writePaged(context.Background(), disabledPagerConfig(), []byte("plain\n"), &stdout, &stderr); err != nil {
			t.Fatalf("writePaged() error = %v", err)
		}
		if stdout.String() != "plain\n" || stderr.Len() != 0 {
			t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
	})

	t.Run("empty payload", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return true }
		var stdout, stderr bytes.Buffer
		if err := writePaged(context.Background(), missing, nil, &stdout, &stderr); err != nil {
			t.Fatalf("writePaged() error = %v", err)
		}
		if stdout.Len() != 0 || stderr.Len() != 0 {
			t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
	})
}

func TestWritePagedFallsBackOnSpawnFailureAndNonZeroExit(t *testing.T) {
	origTerm := isTerminal
	t.Cleanup(func() { isTerminal = origTerm })
	isTerminal = func(io.Writer) bool { return true }

	t.Run("missing binary", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		pager := pagerConfig{Program: programSpec{Name: filepath.Join(t.TempDir(), "missing-pager")}}
		if err := writePaged(context.Background(), pager, []byte("fallback\n"), &stdout, &stderr); err != nil {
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
		pager := pagerConfig{Program: programSpec{Name: "sh", Args: []string{script}}}
		if err := writePaged(context.Background(), pager, []byte("fallback\n"), &stdout, &stderr); err != nil {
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
	origTerm := isTerminal
	t.Cleanup(func() { isTerminal = origTerm })
	isTerminal = func(io.Writer) bool { return true }

	// Exits 0 immediately without reading all of stdin, simulating `q` in less.
	script := writeTestScript(t, "#!/bin/sh\nIFS= read -r first\nprintf '%s\\n' \"$first\"\nexit 0\n")
	payload := []byte("first-line\n" + strings.Repeat("extra line of output for broken pipe testing\n", 10000))

	var stdout, stderr bytes.Buffer
	pager := pagerConfig{Program: programSpec{Name: "sh", Args: []string{script}}}
	if err := writePaged(context.Background(), pager, payload, &stdout, &stderr); err != nil {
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
	origTerm := isTerminal
	t.Cleanup(func() { isTerminal = origTerm })
	isTerminal = func(io.Writer) bool { return true }

	t.Run("pre-canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		script := writeTestScript(t, "#!/bin/sh\ncat\n")
		var stdout, stderr bytes.Buffer
		pager := pagerConfig{Program: programSpec{Name: "sh", Args: []string{script}}}
		err := writePaged(ctx, pager, []byte("should not print\n"), &stdout, &stderr)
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
		pager := pagerConfig{Program: programSpec{Name: "sh", Args: []string{script}}}
		start := time.Now()
		err := writePaged(ctx, pager, payload, &stdout, &stderr)
		elapsed := time.Since(start)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("writePaged() error = %v, want context.DeadlineExceeded", err)
		}
		if elapsed > 3*time.Second {
			t.Fatalf("writePaged() hung for %v after cancellation", elapsed)
		}
		if stdout.Len() != 0 {
			t.Fatalf("canceled context dumped output directly: len=%d", stdout.Len())
		}
	})
}

func TestOutputPagedPreservesTerminalCapsAndSkipsStructuredOutput(t *testing.T) {
	origTerm := isTerminal
	origWidth := terminalWidth
	t.Cleanup(func() {
		isTerminal = origTerm
		terminalWidth = origWidth
	})
	isTerminal = func(io.Writer) bool { return true }
	terminalWidth = func(io.Writer) int { return 92 }

	script := writeTestScript(t, "#!/bin/sh\nprintf 'PAGED:'\ncat\n")
	ui := uiSettings{
		Pager:       pagerConfig{Program: programSpec{Name: "sh", Args: []string{script}}},
		DiffPager:   pagerConfig{Program: programSpec{Name: "sh", Args: []string{script}}},
		Interactive: interactiveAuto,
	}

	t.Run("human output pages and sees terminal capabilities", func(t *testing.T) {
		cmd := &cobra.Command{}
		cmd.Flags().Bool("json", false, "")
		cmd.Flags().Bool("markdown", false, "")
		var stdout, stderr bytes.Buffer
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		cmd.SetContext(withUISettings(context.Background(), ui))

		var sawInteractive bool
		var sawWidth int
		err := outputPaged(cmd, "hello", func(v string) {
			caps := detectTerminalCaps(cmd.OutOrStdout())
			sawInteractive = caps.interactive
			sawWidth = caps.width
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
			cmd.SetContext(withUISettings(context.Background(), ui))

			if err := outputPaged(cmd, "hello", func(string) { t.Fatal("human renderer called") }); err != nil {
				t.Fatalf("outputPaged() error = %v", err)
			}
			if strings.HasPrefix(stdout.String(), "PAGED:") {
				t.Fatalf("%s output was paged: %q", flagName, stdout.String())
			}
		})
	}
}

func TestWriteDiffOutputUsesDiffPagerAndRespectsNoPager(t *testing.T) {
	origTerm := isTerminal
	t.Cleanup(func() { isTerminal = origTerm })
	isTerminal = func(io.Writer) bool { return true }

	pagerScript := writeTestScript(t, "#!/bin/sh\nprintf 'PAGER:'\ncat\n")
	diffScript := writeTestScript(t, "#!/bin/sh\nprintf 'DIFF:'\ncat\n")

	t.Run("diff-pager overrides pager", func(t *testing.T) {
		cmd := &cobra.Command{}
		var stdout, stderr bytes.Buffer
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		cmd.SetContext(withUISettings(context.Background(), uiSettings{
			Pager:     pagerConfig{Program: programSpec{Name: "sh", Args: []string{pagerScript}}},
			DiffPager: pagerConfig{Program: programSpec{Name: "sh", Args: []string{diffScript}}},
		}))
		if err := writeDiffOutput(cmd, []byte("diff --git a/x b/x\n")); err != nil {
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
		cmd.SetContext(withUISettings(context.Background(), uiSettings{
			Pager:     disabledPagerConfig(),
			DiffPager: disabledPagerConfig(),
		}))
		if err := writeDiffOutput(cmd, []byte("diff --git a/x b/x\n")); err != nil {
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
