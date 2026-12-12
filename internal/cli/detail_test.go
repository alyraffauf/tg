package cli

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"

	"github.com/alyraffauf/tg/internal/app"
)

func TestRenderDetail(t *testing.T) {
	origTerm := isTerminal
	origWidth := terminalWidth
	t.Cleanup(func() {
		isTerminal = origTerm
		terminalWidth = origWidth
	})

	fields := []detailField{
		{"Title", "add config tunables"},
		{"Author", "aly.codes"},
		{"Created", "2026-07-17T05:33:20+03:00"},
	}
	const body = "likely should use viper: https://github.com/spf13/viper"

	t.Run("piped renders plain labels and verbatim body", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return false }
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
		isTerminal = func(io.Writer) bool { return true }
		terminalWidth = func(io.Writer) int { return 80 }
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
		isTerminal = func(io.Writer) bool { return false }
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
		isTerminal = func(io.Writer) bool { return false }
		var buf bytes.Buffer
		unevenFields := []detailField{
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
		got := labelColumnWidth([]detailField{{"Title", ""}, {"Author", ""}})
		const want = len("Author") + 2
		if got != want {
			t.Errorf("labelColumnWidth = %d, want %d", got, want)
		}
	})
}

func TestRenderDetailDocument(t *testing.T) {
	origTerm := isTerminal
	origWidth := terminalWidth
	t.Cleanup(func() {
		isTerminal = origTerm
		terminalWidth = origWidth
	})

	doc := detailDocument{
		title:      "RSA-signed commits fail verification in knotmirror",
		identifier: "#4880",
		state:      "open",
		meta:       []string{"ethanholz.com", "2026-12-03 10:00:00 EST"},
		fields: []detailField{
			{"Branch", "feature/very-long-branch-name-for-rsa-commit-verification → master"},
			{"URI", "at://did:plc:j5hmlfdrwkvtxm7cjmu7j2is/org.tangled.track.ticket/4880"},
		},
		labels: []app.Label{
			{Name: "good-first-issue", Color: "#8B5CF6"},
			{Name: "area:appview", Color: "#F59E0B"},
			{URI: "at://did:plc:repo/org.tangled.label.definition/deleted"},
		},
		body: "Verify commits with `git verify-commit`.",
		plainFields: []detailField{
			{"Title", "RSA-signed commits fail verification in knotmirror"},
			{"Status", "open"},
			{"Author", "ethanholz.com"},
		},
	}

	t.Run("piped stays plain key-value pairs", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return false }
		var buf bytes.Buffer
		renderDetailDocument(&buf, doc)
		out := buf.String()

		if strings.Contains(out, "\x1b[") {
			t.Fatalf("piped output should contain no ANSI escapes: %q", out)
		}
		if strings.Contains(out, "┃") {
			t.Fatalf("piped output should not contain terminal accent bar:\n%s", out)
		}
		for _, want := range []string{"Title:", "Status:", "Author:", "Verify commits with `git verify-commit`."} {
			if !strings.Contains(out, want) {
				t.Errorf("piped output missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("tty renders hierarchy and wraps cleanly at narrow width", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		t.Setenv("TERM", "xterm-256color")
		isTerminal = func(io.Writer) bool { return true }
		terminalWidth = func(io.Writer) int { return 48 }

		var buf bytes.Buffer
		renderDetailDocument(&buf, doc)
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
		isTerminal = func(io.Writer) bool { return true }
		terminalWidth = func(io.Writer) int { return 48 }

		unbrokenDoc := doc
		unbrokenDoc.title = "unbroken-super-long-title-without-any-spaces-at-all-50chars"
		unbrokenDoc.subtitle = "https://tangled.org/tangled.org/core/commit/8d8ba08ff6aeaea059940b20be0ba63c5fbf6d0c"

		var buf bytes.Buffer
		renderDetailDocument(&buf, unbrokenDoc)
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
		isTerminal = func(io.Writer) bool { return true }
		terminalWidth = func(io.Writer) int { return 80 }

		var buf bytes.Buffer
		renderDetailDocument(&buf, detailDocument{
			identifier: "#4880",
			state:      "open",
		})
		if !strings.Contains(buf.String(), "#4880") {
			t.Fatalf("empty title hid identifier:\n%s", buf.String())
		}
	})
}
