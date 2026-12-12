package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"

	"github.com/alyraffauf/tg/internal/app"
)

func TestJSONAndMarkdownFlagsAreMutuallyExclusive(t *testing.T) {
	var stderr bytes.Buffer
	err := ExecuteWith([]string{"--json", "--markdown", "auth", "status"}, nil, &bytes.Buffer{}, &stderr)
	if !errors.Is(err, errConflictingOutputFormats) {
		t.Fatalf("ExecuteWith() error = %v, want %v", err, errConflictingOutputFormats)
	}
	if !strings.Contains(stderr.String(), "--json and --markdown cannot be used together") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestOutputMarkdownStaysRawOnColorTTY(t *testing.T) {
	origTerm := isTerminal
	t.Cleanup(func() { isTerminal = origTerm })
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	isTerminal = func(io.Writer) bool { return true }

	command := &cobra.Command{}
	command.Flags().Bool("json", false, "")
	command.Flags().Bool("markdown", true, "")
	var stdout bytes.Buffer
	command.SetOut(&stdout)
	command.SetErr(&bytes.Buffer{})

	item := &app.RepoItem{
		Name:        "core",
		Author:      "tangled.org",
		Description: "Monorepo for Tangled <!-- no comment",
		Knot:        "knot1.tangled.sh",
		URI:         "at://did:plc:repo/org.tangled.repo.manifest/self",
		CreatedAt:   "2025-02-23T18:43:18Z",
		Labels:      []app.Label{{Name: "good-first-issue", Color: "#8B5CF6"}},
		Pipeline: &app.Pipeline{
			Workflows: []app.PipelineWorkflow{
				{Name: "test", Status: "success"},
				{Name: "lint", Status: "failed"},
			},
		},
	}

	if err := outputWithMarkdown(command, item, func(w io.Writer, repo *app.RepoItem) error {
		return renderRepoViewMarkdown(w, repo, "# Hello\n\nBody text.\n\n")
	}, func(*app.RepoItem) {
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
	items := []app.Item{{
		Rkey:         `48|83`,
		Title:        `Fix a\|b and c|d` + "\nnewline",
		State:        "open",
		Author:       app.Author{Handle: "markbennett.ca"},
		UpdatedAt:    "2026-12-04T13:44:29Z",
		SourceBranch: "fix/pipe",
		TargetBranch: "master",
		Labels: []app.Label{
			{Name: `a\|b`, Color: "#8B5CF6"},
			{URI: "at://repo/label/deleted"},
		},
	}}

	var buf bytes.Buffer
	columns := []listColumn{columnRkey, columnState, columnTitle, columnBranch, columnLabels}
	if err := renderItemListMarkdown(&buf, items, columns, "No issues found."); err != nil {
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
	if err := renderItemListMarkdown(&empty, nil, nil, "No issues found."); err != nil {
		t.Fatal(err)
	}
	if empty.String() != "_No issues found._\n" {
		t.Fatalf("empty markdown = %q", empty.String())
	}
}

func TestRenderRepoSearchMarkdownIncludesAuthorAndStars(t *testing.T) {
	var buf bytes.Buffer
	err := renderRepoListMarkdown(&buf, []app.RepoItem{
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
	if got, want := markdownCode("plain"), "`plain`"; got != want {
		t.Fatalf("markdownCode(plain) = %q, want %q", got, want)
	}
	if got, want := markdownCode("a`b"), "``a`b``"; got != want {
		t.Fatalf("markdownCode(a`b) = %q, want %q", got, want)
	}
	if got, want := markdownCode("`edge`"), "`` `edge` ``"; got != want {
		t.Fatalf("markdownCode(`edge`) = %q, want %q", got, want)
	}
	// CommonMark §6.1: non-breaking space is not an ASCII space, so surrounding
	// ASCII spaces must be preserved by extra padding.
	if got, want := markdownCode(" \u00a0 "), "`  \u00a0  `"; got != want {
		t.Fatalf("markdownCode(nbsp) = %q, want %q", got, want)
	}

	block := markdownCodeBlock("md", "before\n```go\nfmt.Println()\n```\nafter")
	if !strings.HasPrefix(block, "````md\n") || !strings.HasSuffix(block, "\n````\n") {
		t.Fatalf("markdownCodeBlock did not widen fence for embedded triple backticks:\n%s", block)
	}
}

func TestRenderMarkdownDomainViewsAndEdgeCases(t *testing.T) {
	t.Run("multiline title and single branch do not inject headings or dangling arrows", func(t *testing.T) {
		var buf bytes.Buffer
		err := renderMarkdownValue(&buf, &app.ViewResult{
			Rkey:         "4875",
			Title:        "First line\n# Injected",
			State:        "open",
			Author:       app.Author{Handle: "aly.codes"},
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
		err := renderMarkdownValue(&buf, &app.StringViewResult{
			Rkey:        "3jz7x",
			Filename:    "main.go",
			Description: "unclosed ``` fence",
			Author:      app.Author{Handle: "aly.codes"},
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
		if err := renderPipelineLogEventMarkdown(&logOut, &logErr, app.PipelineLogEvent{
			Control: &app.PipelineLogControl{Workflow: "test.yml", Status: "start", Content: "Run tests", Command: &cmd},
		}); err != nil {
			t.Fatal(err)
		}
		if err := renderPipelineLogEventMarkdown(&logOut, &logErr, app.PipelineLogEvent{
			Data: &app.PipelineLogData{Workflow: "test.yml", Stream: "stdout", Content: "\x1b[32mline1\x1b[0m\n# not heading\n"},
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
		if err := renderMarkdownValue(&repoBuf, &app.RepoCreateResult{
			Handle: "aly.codes", Name: "secret", Knot: "knot1.tangled.sh", RepoDID: "did:plc:repo", Private: true, Declared: false,
		}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(repoBuf.String(), "- **Declared:** false") || !strings.Contains(repoBuf.String(), "did:plc:repo") {
			t.Fatalf("repo create partial failure missing recovery guidance:\n%s", repoBuf.String())
		}

		var prBuf bytes.Buffer
		if err := renderMarkdownValue(&prBuf, &app.PRCreateResult{
			Title: "Test", URI: "at://did:plc:repo/org.tangled.track.ticket/1", PatchStatus: app.PatchRejected,
		}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(prBuf.String(), "patch was rejected") {
			t.Fatalf("pr create rejected patch missing guidance:\n%s", prBuf.String())
		}
	})

	t.Run("pr watch batch and streaming markdown", func(t *testing.T) {
		service := &pullWatchCommandStub{
			results: []*app.PullWatchResult{{
				Events:     []app.PullWatchEvent{{ObservedAt: "2026-12-05T12:00:00Z", Type: "comment", Source: "knot", Data: json.RawMessage(`{"id":"1"}`)}},
				Cursor:     "cur-1",
				StopReason: "timeout",
				Coverage:   map[string]string{"knot": "ok", "spindle": "partial"},
				Errors:     []app.PullWatchError{{Source: "spindle", Code: "event_too_large", Message: "exceeds limit", EventID: "ev-9"}},
			}},
		}
		cmd := newPRWatchCommand(service)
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
			results: []*app.PullWatchResult{{
				Events: []app.PullWatchEvent{{ObservedAt: "2026-12-05T12:00:00Z", Type: "round", Source: "knot", Data: json.RawMessage(`{"round":2}`)}},
				Cursor: "cur-2",
				Errors: []app.PullWatchError{{Source: "knot", Code: "event_too_large", Message: "too big", EventID: "ev-2"}},
			}},
		}
		streamCmd := newPRWatchCommand(streamService)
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
		if err := output(command, &app.DeletedRecordResult{Rkey: "abc"}, func(*app.DeletedRecordResult) {}); !errors.Is(err, errWrite) {
			t.Fatalf("output() error = %v, want %v", err, errWrite)
		}
	})
}

type pullWatchCommandStub struct {
	results []*app.PullWatchResult
	index   int
}

func (s *pullWatchCommandStub) TargetFromCWD(context.Context) (app.Target, error) {
	return app.Target{Handle: "aly.codes", Repo: "tg"}, nil
}

func (s *pullWatchCommandStub) WatchPullBatch(_ context.Context, _ app.PullWatchInput) (*app.PullWatchResult, error) {
	if s.index >= len(s.results) {
		return nil, context.Canceled
	}
	res := s.results[s.index]
	s.index++
	return res, nil
}
