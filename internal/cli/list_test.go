package cli

import (
	"bytes"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func TestParseListColumns(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    []listColumn
		wantErr bool
	}{
		{name: "empty uses defaults", raw: "", want: nil},
		{name: "valid list", raw: "rkey,title,state,labels", want: []listColumn{columnRkey, columnTitle, columnState, columnLabels}},
		{name: "id alias and whitespace", raw: " ID , Title , Updated ", want: []listColumn{columnRkey, columnTitle, columnUpdated}},
		{name: "all columns", raw: "rkey,title,state,author,assignees,updated,created,labels,comments,branch", want: validListColumns},
		{name: "unknown column", raw: "rkey,bogus", wantErr: true},
		{name: "empty segment", raw: "rkey,,title", wantErr: true},
		{name: "duplicate column", raw: "rkey,id", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseListColumns(tt.raw)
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

func TestListCommandsValidateColumnsBeforeFetch(t *testing.T) {
	for _, tc := range []struct {
		name string
		cmd  func() *cobra.Command
	}{
		{name: "issue list", cmd: func() *cobra.Command { return newIssueListCommand(nil) }},
		{name: "pr list", cmd: func() *cobra.Command { return newPRListCommand(nil) }},
	} {
		t.Run(tc.name+"/unknown", func(t *testing.T) {
			command := tc.cmd()
			command.SetArgs([]string{"--columns", "rkey,nonexistent"})
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			err := command.Execute()
			if err == nil || !strings.Contains(err.Error(), `unknown column "nonexistent"`) {
				t.Fatalf("Execute() error = %v", err)
			}
		})

		t.Run(tc.name+"/empty", func(t *testing.T) {
			command := tc.cmd()
			command.SetArgs([]string{"--columns", ""})
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			err := command.Execute()
			if err == nil || !strings.Contains(err.Error(), "columns cannot be empty") {
				t.Fatalf("Execute() error = %v", err)
			}
		})
	}
}

func TestRenderListResponsiveWidths(t *testing.T) {
	origTerm := isTerminal
	origWidth := terminalWidth
	t.Cleanup(func() {
		isTerminal = origTerm
		terminalWidth = origWidth
	})
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	isTerminal = func(io.Writer) bool { return true }

	items := []app.Item{
		{
			Rkey:      "4883",
			Title:     "Zena files aren't counted in repo language stats 🚀 日本語テスト",
			State:     "open",
			Author:    app.Author{Handle: "markbennett.ca"},
			UpdatedAt: "2026-12-04T13:44:29Z",
			Labels: []app.Label{
				{Name: "good-first-issue", Color: "#8B5CF6"},
				{Name: "area:appview", Color: "#F59E0B"},
			},
		},
		{
			Rkey:      "4767",
			Title:     "use static favicon colors across light and dark modes",
			State:     "closed",
			Author:    app.Author{Handle: "boltless.me"},
			UpdatedAt: "2026-11-15T09:12:00Z",
			Labels: []app.Label{
				{Name: "enhancement", Color: "#06B6D4"},
				{URI: "at://did:plc:repo/org.tangled.label.definition/orphaned-label"},
			},
		},
		{
			Rkey:         "99",
			Title:        "pr view: expose the latest patch round's base, head, and count",
			State:        "merged",
			Author:       app.Author{Handle: "spencergilbert.dev"},
			UpdatedAt:    "2026-11-21T16:00:00Z",
			SourceBranch: "feat/patch-round-metadata",
			TargetBranch: "master",
		},
	}

	for _, cols := range []int{40, 80, 120} {
		t.Run(fmt.Sprintf("width_%03d", cols), func(t *testing.T) {
			terminalWidth = func(io.Writer) int { return cols }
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

			if cols == 40 {
				if !strings.Contains(out, "┃") {
					t.Errorf("width 40 should use stacked accent-bar layout:\n%s", out)
				}
			} else {
				if !strings.Contains(out, "─") {
					t.Errorf("width %d should include header rule:\n%s", cols, out)
				}
			}
		})
	}
}

func TestRenderListExplicitColumns(t *testing.T) {
	origTerm := isTerminal
	origWidth := terminalWidth
	t.Cleanup(func() {
		isTerminal = origTerm
		terminalWidth = origWidth
	})
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")

	items := []app.Item{{
		Rkey:         "4880",
		Title:        "RSA-signed commits fail verification",
		State:        "open",
		Author:       app.Author{Handle: "ethanholz.com"},
		UpdatedAt:    "2026-12-03T10:00:00Z",
		CommentCount: 4,
		SourceBranch: "fix/rsa",
		TargetBranch: "master",
		Labels:       []app.Label{{Name: "bugfix", Color: "#EF4444"}},
	}}
	columns := []listColumn{columnRkey, columnState, columnTitle, columnComments, columnBranch, columnLabels}

	t.Run("interactive", func(t *testing.T) {
		isTerminal = func(io.Writer) bool { return true }
		terminalWidth = func(io.Writer) int { return 120 }

		var buf bytes.Buffer
		renderListWithColumns(&buf, items, columns, "empty")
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
		isTerminal = func(io.Writer) bool { return false }

		var buf bytes.Buffer
		renderListWithColumns(&buf, items, columns, "empty")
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
		isTerminal = func(io.Writer) bool { return true }
		for _, cols := range []int{16, 20, 24} {
			terminalWidth = func(io.Writer) int { return cols }
			var buf bytes.Buffer
			renderListWithColumns(&buf, items, validListColumns, "empty")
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
	if got := completeListColumns("r"); !reflect.DeepEqual(got, []string{"rkey"}) {
		t.Fatalf("completeListColumns(r) = %v, want [rkey]", got)
	}
	got := completeListColumns("id,ti")
	if !reflect.DeepEqual(got, []string{"id,title"}) {
		t.Fatalf("completeListColumns(id,ti) = %v, want [id,title]", got)
	}
	afterID := completeListColumns("id,")
	for _, candidate := range afterID {
		if strings.HasSuffix(candidate, ",rkey") {
			t.Fatalf("completeListColumns(id,) should exclude already-selected rkey: %v", afterID)
		}
	}
}

func renderList(writer io.Writer, items []app.Item, emptyMessage string) {
	renderListWithColumns(writer, items, nil, emptyMessage)
}
