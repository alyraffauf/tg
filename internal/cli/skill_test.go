package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alyraffauf/tg"
	"github.com/alyraffauf/tg/internal/app"
)

func TestSkillShowOutputModes(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	t.Run("human output prints raw skill even on color TTY", func(t *testing.T) {
		origTerm := isTerminal
		t.Cleanup(func() { isTerminal = origTerm })
		t.Setenv("NO_COLOR", "")
		t.Setenv("TERM", "xterm-256color")
		isTerminal = func(io.Writer) bool { return true }

		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"skill", "show"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith(skill show) error = %v stderr = %q", err, stderr.String())
		}
		if stdout.String() != tg.SkillMarkdown {
			t.Fatal("skill show stdout did not match embedded SKILL.md verbatim")
		}
		if strings.Contains(stdout.String(), "\x1b[") {
			t.Fatal("skill show emitted ANSI escape codes on TTY")
		}
		if stderr.Len() != 0 {
			t.Fatalf("unexpected stderr = %q", stderr.String())
		}
	})

	t.Run("json output", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"skill", "show", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith(skill show --json) error = %v stderr = %q", err, stderr.String())
		}
		var got app.SkillShowResult
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal json: %v (output=%q)", err, stdout.String())
		}
		if got.Name != "tg" || got.Version != version || got.Content != tg.SkillMarkdown {
			t.Fatalf("unexpected JSON result: name=%q version=%q contentLen=%d", got.Name, got.Version, len(got.Content))
		}
	})

	t.Run("markdown output", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"skill", "show", "--markdown"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith(skill show --markdown) error = %v stderr = %q", err, stderr.String())
		}
		if stdout.String() != tg.SkillMarkdown {
			t.Fatal("skill show --markdown did not match embedded SKILL.md verbatim")
		}
	})
}

func TestSkillPathOutputModes(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dataHome := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dataHome)
	wantPath := filepath.Join(dataHome, "tg", "skills", "tg", "SKILL.md")

	t.Run("human output writes skill and prints path", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"skill", "path"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith(skill path) error = %v stderr = %q", err, stderr.String())
		}
		if got := stdout.String(); got != wantPath+"\n" {
			t.Fatalf("stdout = %q, want %q", got, wantPath+"\n")
		}
		content, err := os.ReadFile(wantPath) //nolint:gosec // reads materialized skill in temp directory
		if err != nil {
			t.Fatalf("read written skill: %v", err)
		}
		if string(content) != tg.SkillMarkdown {
			t.Fatal("written skill file did not match embedded SKILL.md")
		}
	})

	t.Run("json output", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"skill", "path", "--json"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith(skill path --json) error = %v stderr = %q", err, stderr.String())
		}
		var got app.SkillPathResult
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal json: %v (output=%q)", err, stdout.String())
		}
		if got.Name != "tg" || got.Version != version || got.Path != wantPath {
			t.Fatalf("unexpected JSON result: %+v", got)
		}
	})

	t.Run("markdown output", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := ExecuteWith([]string{"skill", "path", "--markdown"}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("ExecuteWith(skill path --markdown) error = %v stderr = %q", err, stderr.String())
		}
		if got, want := stdout.String(), markdownCode(wantPath)+"\n"; got != want {
			t.Fatalf("stdout = %q, want %q", got, want)
		}
	})
}

func TestSkillCommandValidationAndWriteErrors(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	for _, args := range [][]string{
		{"skill", "show", "extra"},
		{"skill", "path", "extra"},
	} {
		var stderr bytes.Buffer
		if err := ExecuteWith(args, nil, &bytes.Buffer{}, &stderr); err == nil {
			t.Fatalf("ExecuteWith(%v) succeeded with unexpected positional argument", args)
		}
	}

	var stderr bytes.Buffer
	err := ExecuteWith([]string{"skill", "show", "--json", "--markdown"}, nil, &bytes.Buffer{}, &stderr)
	if !errors.Is(err, errConflictingOutputFormats) {
		t.Fatalf("conflicting output flags error = %v, want %v", err, errConflictingOutputFormats)
	}

	for _, args := range [][]string{
		{"skill", "show"},
		{"skill", "path"},
	} {
		if err := ExecuteWith(args, nil, errorWriter{}, io.Discard); !errors.Is(err, errWrite) {
			t.Fatalf("ExecuteWith(%v) write error = %v, want %v", args, err, errWrite)
		}
	}

	var helpOut bytes.Buffer
	if err := ExecuteWith([]string{"skill", "--help"}, nil, &helpOut, &bytes.Buffer{}); err != nil {
		t.Fatalf("ExecuteWith(skill --help) error = %v", err)
	}
	for _, want := range []string{"show", "path", "agent skill"} {
		if !strings.Contains(helpOut.String(), want) {
			t.Fatalf("skill --help missing %q:\n%s", want, helpOut.String())
		}
	}
}
