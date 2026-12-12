package cli

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func fakeTerminal(t *testing.T, width, height int) {
	t.Helper()
	origTerm, origWidth, origHeight, origLookup := isTerminal, terminalWidth, terminalHeight, lookupEnv
	t.Cleanup(func() {
		isTerminal, terminalWidth, terminalHeight, lookupEnv = origTerm, origWidth, origHeight, origLookup
	})
	isTerminal = func(io.Writer) bool { return true }
	terminalWidth = func(io.Writer) int { return width }
	terminalHeight = func(io.Writer) int { return height }
	lookupEnv = func(name string) (string, bool) {
		if name == "TERM" {
			return "xterm-256color", true
		}
		return "", false
	}
}

func TestTransientOutputCountsRows(t *testing.T) {
	link := ansi.SetHyperlink("https://example.com") + "\x1b[38;2;1;2;3mlink\x1b[m" + ansi.ResetHyperlink()
	tests := []struct {
		name   string
		writes []string
		rows   int
	}{
		{"short line", []string{"abc\n"}, 1},
		{"exactly full line", []string{"0123456789\n"}, 1},
		{"wrapped line", []string{"01234567890\n"}, 2},
		{"escape sequences take no columns", []string{"012345" + link + "\n"}, 1},
		{"wide character wraps whole", []string{"012345678日\n"}, 2},
		{"split across writes", []string{"01234", "567890", "\n"}, 2},
		{"unfinished line", []string{"a\nb"}, 1},
		{"carriage return", []string{"0123456789\r0\n"}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fakeTerminal(t, 10, 24)
			out := newTransientOutput(&bytes.Buffer{})
			for _, write := range tt.writes {
				_, _ = io.WriteString(out, write)
			}
			if out.rows != tt.rows {
				t.Fatalf("rows = %d, want %d", out.rows, tt.rows)
			}
		})
	}
}

func TestTransientOutputErase(t *testing.T) {
	t.Run("moves up and clears below", func(t *testing.T) {
		fakeTerminal(t, 10, 24)
		var buffer bytes.Buffer
		out := newTransientOutput(&buffer)
		_, _ = io.WriteString(out, "first\nsecond line wraps\n")
		out.Erase()
		if want := "\r" + ansi.CursorUp(3) + ansi.EraseScreenBelow; !strings.HasSuffix(buffer.String(), want) {
			t.Fatalf("output %q does not end with %q", buffer.String(), want)
		}
	})

	t.Run("single partial line", func(t *testing.T) {
		fakeTerminal(t, 80, 24)
		var buffer bytes.Buffer
		out := newTransientOutput(&buffer)
		_, _ = io.WriteString(out, "Callback URL: ")
		out.Erase()
		if want := "Callback URL: \r" + ansi.EraseScreenBelow; buffer.String() != want {
			t.Fatalf("output = %q, want %q", buffer.String(), want)
		}
	})

	skips := []struct {
		name  string
		setup func(t *testing.T)
	}{
		{"not a terminal", func(t *testing.T) {
			t.Helper()
			fakeTerminal(t, 10, 24)
			isTerminal = func(io.Writer) bool { return false }
		}},
		{"scrolled out of view", func(t *testing.T) {
			t.Helper()
			fakeTerminal(t, 10, 2)
		}},
		{"dumb terminal", func(t *testing.T) {
			t.Helper()
			fakeTerminal(t, 10, 24)
			lookupEnv = func(name string) (string, bool) { return "dumb", name == "TERM" }
		}},
	}
	for _, tt := range skips {
		t.Run(tt.name, func(t *testing.T) {
			tt.setup(t)
			var buffer bytes.Buffer
			out := newTransientOutput(&buffer)
			_, _ = io.WriteString(out, "one\ntwo\n")
			before := buffer.String()
			out.Erase()
			if buffer.String() != before {
				t.Fatalf("Erase wrote %q", strings.TrimPrefix(buffer.String(), before))
			}
		})
	}

	t.Run("resized terminal", func(t *testing.T) {
		fakeTerminal(t, 10, 24)
		var buffer bytes.Buffer
		out := newTransientOutput(&buffer)
		_, _ = io.WriteString(out, "one\n")
		terminalWidth = func(io.Writer) int { return 80 }
		before := buffer.String()
		out.Erase()
		if buffer.String() != before {
			t.Fatalf("Erase wrote %q after resize", strings.TrimPrefix(buffer.String(), before))
		}
	})
}
