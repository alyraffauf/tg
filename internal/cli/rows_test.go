package cli

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/alyraffauf/tg/internal/app"
)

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
			if got := shortDate(tt.timestamp); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLocalTimestamp(t *testing.T) {
	originalLocation := time.Local
	t.Cleanup(func() { time.Local = originalLocation })
	time.Local = time.FixedZone("Test", -5*60*60)

	if got, want := localTimestamp("2026-07-21T10:30:00Z"), "2026-07-21 05:30:00 Test"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got, want := localTimestamp("not a timestamp"), "not a timestamp"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestRenderTable(t *testing.T) {
	origTerm := isTerminal
	origWidth := terminalWidth
	t.Cleanup(func() {
		isTerminal = origTerm
		terminalWidth = origWidth
	})

	header := []string{"RKEY", "TITLE"}
	rows := [][]string{
		{"1", "Fix bug"},
		{"2", "Add feature"},
	}

	t.Run("empty prints message", func(t *testing.T) {
		var buf bytes.Buffer
		renderTable(&buf, header, nil, "nothing here")
		if got := buf.String(); got != "nothing here\n" {
			t.Fatalf("got %q, want %q", got, "nothing here\n")
		}
	})

	t.Run("piped is plain", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return false }
		var buf bytes.Buffer
		renderTable(&buf, header, rows, "")
		out := buf.String()

		// One line per header + row.
		if got := strings.Count(out, "\n"); got != len(rows)+1 {
			t.Fatalf("got %d lines, want %d", got, len(rows)+1)
		}
		for _, want := range []string{"RKEY", "TITLE", "1", "Fix bug", "2", "Add feature"} {
			if !strings.Contains(out, want) {
				t.Errorf("output missing %q:\n%s", want, out)
			}
		}
		if strings.ContainsAny(out, "│─╭╮╰╯├┤┬┴┼") {
			t.Errorf("piped output should have no border glyphs:\n%s", out)
		}
	})

	t.Run("tty has a header separator", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return true }
		var buf bytes.Buffer
		renderTable(&buf, header, rows, "")
		out := buf.String()

		for _, want := range []string{"RKEY", "TITLE", "1", "Fix bug", "2", "Add feature"} {
			if !strings.Contains(out, want) {
				t.Errorf("output missing %q:\n%s", want, out)
			}
		}
		if !strings.HasPrefix(out, "\n") {
			t.Errorf("tty output should have top padding before headers:\n%q", out)
		}
		if !strings.Contains(out, "─") {
			t.Errorf("tty output should have a header separator:\n%s", out)
		}
		if strings.ContainsAny(out, "│╭╮╰╯") {
			t.Errorf("tty output should not have an outer border:\n%s", out)
		}
	})

	t.Run("tty with unknown width renders natural", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return true }
		terminalWidth = func(io.Writer) int { return 0 }

		longRows := [][]string{
			{"3jz7x", "Fix leak in the resolver cache layer"},
		}
		var buf bytes.Buffer
		renderTable(&buf, []string{"RKEY", "TITLE"}, longRows, "")
		out := buf.String()

		if !strings.Contains(out, "Fix leak in the resolver cache layer") {
			t.Errorf("natural render should not truncate:\n%s", out)
		}
		if strings.Contains(out, "…") {
			t.Errorf("natural render should not truncate:\n%s", out)
		}
		if strings.ContainsAny(out, "│╭╮╰╯") {
			t.Errorf("tty output should not have an outer border:\n%s", out)
		}
	})

	t.Run("narrow terminal shrinks to fit", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return true }
		const cols = 40
		terminalWidth = func(io.Writer) int { return cols }

		narrowRows := [][]string{
			{"3jz7x", "Fix leak in the resolver cache layer"},
			{"3k2ab", "Support --json output for repo list command"},
		}
		var buf bytes.Buffer
		renderTable(&buf, []string{"RKEY", "TITLE"}, narrowRows, "")
		out := buf.String()

		if !strings.Contains(out, "…") {
			t.Errorf("narrow output should truncate with …:\n%s", out)
		}
		for i, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
			if w := lipgloss.Width(line); w > cols {
				t.Errorf("line %d is %d cols wide (max %d):\n%s", i, w, cols, line)
			}
		}
	})

	t.Run("untrusted ANSI in cells is stripped while explicit preStyled cells keep styles", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return true }
		terminalWidth = func(io.Writer) int { return 100 }

		t.Setenv("NO_COLOR", "1")
		t.Setenv("TERM", "xterm-256color")
		var noColorBuf bytes.Buffer
		renderPipelineWorkflows(&noColorBuf, []app.PipelineWorkflow{{
			Name:   "test.yml",
			Status: "failed",
			Error:  "boom\x1b[31m\x1b]8;;https://evil.example\x07",
		}})
		if strings.Contains(noColorBuf.String(), "\x1b") {
			t.Fatalf("NO_COLOR workflow table leaked ANSI escape: %q", noColorBuf.String())
		}
		if !strings.Contains(noColorBuf.String(), "boom") {
			t.Fatalf("workflow error missing sanitized text:\n%s", noColorBuf.String())
		}

		t.Setenv("NO_COLOR", "")
		var colorBuf bytes.Buffer
		renderPipelineList(&colorBuf, []app.Pipeline{{
			ID:        "3n4abc",
			Commit:    "abcdef123456",
			Trigger:   map[string]any{"$type": "org.tangled.event.push", "ref": "refs/heads/main\x1b[31m"},
			Workflows: []app.PipelineWorkflow{{Name: "test.yml", Status: "success"}},
			CreatedAt: "2026-12-15T00:00:00Z",
		}})
		out := colorBuf.String()
		if !strings.Contains(out, "\x1b[") || !strings.Contains(out, "✓ 1 passed") {
			t.Fatalf("color pipeline list lost locally styled status:\n%q", out)
		}
		if strings.Contains(out, "refs/heads/main\x1b[31m") {
			t.Fatalf("remote trigger retained injected ANSI escape:\n%q", out)
		}
	})
}
