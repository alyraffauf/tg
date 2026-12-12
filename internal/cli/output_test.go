package cli

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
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
	result := &app.RepoListResult{
		Items:    []app.RepoItem{{Name: "valid"}},
		Warnings: []app.RecordWarning{{URI: "at://bad", Error: "malformed"}},
	}
	if err := output(command, result, func(*app.RepoListResult) { humanCalled = true }); err != nil {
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

func TestOutputJSONPropagatesWriterFailure(t *testing.T) {
	command := &cobra.Command{}
	command.Flags().Bool("json", true, "")
	command.SetOut(errorWriter{})
	if err := output(command, map[string]string{"key": "value"}, func(map[string]string) {}); !errors.Is(err, errWrite) {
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
	return output(cmd, app.UpdatedRecordResult{Rkey: rkey}, func(app.UpdatedRecordResult) {})
}

var errWrite = errors.New("write failed")

type errorWriter struct{}

func (errorWriter) Write([]byte) (int, error) { return 0, errWrite }

func TestRenderJSONTTYHighlightsWithoutAlteringPayload(t *testing.T) {
	origTerm := isTerminal
	t.Cleanup(func() { isTerminal = origTerm })

	payload := map[string]any{
		"rkey":     "4875",
		"title":    `quote "escaped" and slash \ and unicode 日本語`,
		"count":    -42.5e2,
		"open":     true,
		"draft":    false,
		"archived": nil,
		"labels":   []string{"area:knot", "good-first-issue"},
	}

	isTerminal = func(io.Writer) bool { return false }
	var piped bytes.Buffer
	if err := renderJSON(&piped, payload); err != nil {
		t.Fatalf("piped renderJSON() error = %v", err)
	}
	if strings.Contains(piped.String(), "\x1b[") {
		t.Fatalf("piped JSON contained ANSI escapes: %q", piped.String())
	}

	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	isTerminal = func(io.Writer) bool { return true }
	var tty bytes.Buffer
	if err := renderJSON(&tty, payload); err != nil {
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
	if err := renderJSON(&noColor, payload); err != nil {
		t.Fatalf("NO_COLOR renderJSON() error = %v", err)
	}
	if noColor.String() != piped.String() {
		t.Fatalf("NO_COLOR JSON differed from plain JSON:\ngot:\n%q\nwant:\n%q", noColor.String(), piped.String())
	}
}

func TestRenderJSONPropagatesTTYWriteFailure(t *testing.T) {
	origTerm := isTerminal
	t.Cleanup(func() { isTerminal = origTerm })
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	isTerminal = func(io.Writer) bool { return true }

	if err := renderJSON(errorWriter{}, map[string]string{"key": "value"}); !errors.Is(err, errWrite) {
		t.Fatalf("renderJSON() error = %v, want %v", err, errWrite)
	}
}

func TestRenderJSONSkipsBackgroundProbe(t *testing.T) {
	origTerm := isTerminal
	origProbe := hasDarkBackground
	origProfile := detectColorProfile
	t.Cleanup(func() {
		isTerminal = origTerm
		hasDarkBackground = origProbe
		detectColorProfile = origProfile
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

	isTerminal = func(w io.Writer) bool { return w == tmpFile || w == os.Stdin }
	detectColorProfile = func(*os.File) colorprofile.Profile { return colorprofile.TrueColor }
	probes := 0
	hasDarkBackground = func(_, _ *os.File) bool {
		probes++
		return true
	}

	if err := renderJSON(tmpFile, map[string]string{"ok": "yes"}); err != nil {
		t.Fatalf("renderJSON() error = %v", err)
	}
	if probes != 0 {
		t.Fatalf("renderJSON triggered %d background probes, want 0", probes)
	}
}
