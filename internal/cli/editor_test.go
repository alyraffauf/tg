package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

func TestReadDraftContentsStopsAtLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "draft")
	if err := os.WriteFile(path, []byte("123456789"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := readDraftContents(path, "string", 8)
	if err == nil || !strings.Contains(err.Error(), "contents exceed") || !strings.Contains(err.Error(), path) {
		t.Fatalf("readDraftContents() error = %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("retained draft %q: %v", path, err)
	}
}

func TestEditDraftRemovesUntouchedDraftWhenEditorCannotOpen(t *testing.T) {
	t.Setenv("SNAP_REVISION", "test")
	t.Setenv("TMPDIR", t.TempDir())

	_, err := editDraft(context.Background(), "issue", "tg-issue-*.md", "template", nil, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "open issue editor") {
		t.Fatalf("editDraft() error = %v", err)
	}
	entries, err := os.ReadDir(os.Getenv("TMPDIR"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("temporary directory contains %v after editor setup failure", entries)
	}
}

func setInteractiveTerminal(t *testing.T) {
	t.Helper()
	origIn := isTerminalInput
	origOut := isTerminal
	t.Cleanup(func() {
		isTerminalInput = origIn
		isTerminal = origOut
	})
	isTerminalInput = func(io.Reader) bool { return true }
	isTerminal = func(io.Writer) bool { return true }
	t.Setenv("TERM", "xterm-256color")
}

func TestInteractiveEditorChecks(t *testing.T) {
	origIn := isTerminalInput
	origOut := isTerminal
	t.Cleanup(func() {
		isTerminalInput = origIn
		isTerminal = origOut
	})

	t.Run("never rejects even on a terminal", func(t *testing.T) {
		isTerminalInput = func(io.Reader) bool { return true }
		isTerminal = func(io.Writer) bool { return true }
		t.Setenv("TERM", "xterm-256color")

		cmd := newIssueCreateCommand(&testIssueCreateService{})
		cmd.SetContext(withUISettings(context.Background(), uiSettings{Interactive: interactiveNever}))
		cmd.SetArgs([]string{"--repo", "alice.example/project"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "non-interactive mode") {
			t.Fatalf("Execute() error = %v, want non-interactive error", err)
		}
	})

	t.Run("auto rejects TERM=dumb without explicit editor", func(t *testing.T) {
		isTerminalInput = func(io.Reader) bool { return true }
		isTerminal = func(io.Writer) bool { return true }
		t.Setenv("TERM", "dumb")

		cmd := newIssueCreateCommand(&testIssueCreateService{})
		cmd.SetContext(withUISettings(context.Background(), uiSettings{
			Interactive:    interactiveAuto,
			EditorExplicit: false,
		}))
		cmd.SetArgs([]string{"--repo", "alice.example/project"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "TERM=dumb") {
			t.Fatalf("Execute() error = %v, want TERM=dumb error", err)
		}
	})

	t.Run("auto allows TERM=dumb when editor is explicit", func(t *testing.T) {
		isTerminalInput = func(io.Reader) bool { return true }
		isTerminal = func(io.Writer) bool { return true }
		t.Setenv("TERM", "dumb")

		pathLog := filepath.Join(t.TempDir(), "path")
		editorSpec, err := parseEditorValue(writeDraftEditor(t, pathLog, "Dumb term bug\n\nBody\n", 0))
		if err != nil {
			t.Fatal(err)
		}
		service := &testIssueCreateService{}
		cmd := newIssueCreateCommand(service)
		cmd.SetContext(withUISettings(context.Background(), uiSettings{
			Interactive:    interactiveAuto,
			Editor:         editorSpec,
			EditorExplicit: true,
		}))
		cmd.SetArgs([]string{"--repo", "alice.example/project"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.title != "Dumb term bug" || service.body != "Body" {
			t.Fatalf("submission = (%q, %q)", service.title, service.body)
		}
	})

	t.Run("always opens configured editor without a terminal", func(t *testing.T) {
		isTerminalInput = func(io.Reader) bool { return false }
		isTerminal = func(io.Writer) bool { return false }

		pathLog := filepath.Join(t.TempDir(), "path")
		editorSpec, err := parseEditorValue(writeDraftEditor(t, pathLog, "Forced interactive\n\nDetails\n", 0))
		if err != nil {
			t.Fatal(err)
		}
		service := &testIssueCreateService{}
		cmd := newIssueCreateCommand(service)
		cmd.SetContext(withUISettings(context.Background(), uiSettings{
			Interactive:    interactiveAlways,
			Editor:         editorSpec,
			EditorExplicit: true,
		}))
		cmd.SetArgs([]string{"--repo", "alice.example/project"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.title != "Forced interactive" || service.body != "Details" {
			t.Fatalf("submission = (%q, %q)", service.title, service.body)
		}
	})
}

func TestTicketEditOpensEditorWhenInteractiveAndRejectsNonInteractive(t *testing.T) {
	t.Run("non-interactive rejects issue edit without flags", func(t *testing.T) {
		recorder := &labelEditRecorder{}
		cmd := newIssueEditCommand(recorder)
		cmd.SetContext(withUISettings(context.Background(), uiSettings{Interactive: interactiveNever}))
		cmd.SetArgs([]string{"ticket", "--repo", "bob.test/other"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "non-interactive mode") {
			t.Fatalf("Execute() error = %v", err)
		}
		if recorder.calls != 0 {
			t.Fatalf("EditIssue called %d times, want 0", recorder.calls)
		}
	})

	t.Run("interactive issue edit submits changed title and body", func(t *testing.T) {
		setInteractiveTerminal(t)
		pathLog := filepath.Join(t.TempDir(), "path")
		editorSpec, err := parseEditorValue(writeDraftEditor(t, pathLog, "Updated title\n\nUpdated body\n", 0))
		if err != nil {
			t.Fatal(err)
		}
		recorder := &labelEditRecorder{}
		cmd := newIssueEditCommand(recorder)
		cmd.SetContext(withUISettings(context.Background(), uiSettings{
			Interactive:    interactiveAuto,
			Editor:         editorSpec,
			EditorExplicit: true,
		}))
		cmd.SetArgs([]string{"ticket", "--repo", "bob.test/other"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if recorder.calls != 1 || recorder.title == nil || *recorder.title != "Updated title" || recorder.body == nil || *recorder.body != "Updated body" {
			t.Fatalf("unexpected edit: %+v", recorder)
		}
		assertDraftRemoved(t, pathLog)
	})

	t.Run("interactive pr edit skips write when unchanged", func(t *testing.T) {
		setInteractiveTerminal(t)
		pathLog := filepath.Join(t.TempDir(), "path")
		editorSpec, err := parseEditorValue(writeDraftEditor(t, pathLog, "Current title\n\nCurrent body\n", 0))
		if err != nil {
			t.Fatal(err)
		}
		recorder := &labelEditRecorder{}
		cmd := newPREditCommand(recorder)
		cmd.SetContext(withUISettings(context.Background(), uiSettings{
			Interactive:    interactiveAuto,
			Editor:         editorSpec,
			EditorExplicit: true,
		}))
		cmd.SetArgs([]string{"ticket", "--repo", "bob.test/other"})
		cmd.SetOut(io.Discard)
		var stderr strings.Builder
		cmd.SetErr(&stderr)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if recorder.calls != 0 {
			t.Fatalf("EditPull called %d times, want 0", recorder.calls)
		}
		if !strings.Contains(stderr.String(), "No changes.") {
			t.Fatalf("stderr = %q, want No changes.", stderr.String())
		}
		assertDraftRemoved(t, pathLog)
	})

	t.Run("title-only edit submits only title and defaults expected CID to snapshot", func(t *testing.T) {
		setInteractiveTerminal(t)
		pathLog := filepath.Join(t.TempDir(), "path")
		editorSpec, err := parseEditorValue(writeDraftEditor(t, pathLog, "Renamed title\n\nCurrent body\n", 0))
		if err != nil {
			t.Fatal(err)
		}
		recorder := &labelEditRecorder{}
		cmd := newIssueEditCommand(recorder)
		cmd.SetContext(withUISettings(context.Background(), uiSettings{
			Interactive:    interactiveAuto,
			Editor:         editorSpec,
			EditorExplicit: true,
		}))
		cmd.SetArgs([]string{"ticket", "--repo", "bob.test/other"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if recorder.calls != 1 {
			t.Fatalf("EditIssue called %d times, want 1", recorder.calls)
		}
		if recorder.title == nil || *recorder.title != "Renamed title" {
			t.Fatalf("title = %v, want Renamed title", recorder.title)
		}
		if recorder.body != nil {
			t.Fatalf("body = %q, want nil for unchanged body", *recorder.body)
		}
		if len(recorder.expectedCID) != 1 || recorder.expectedCID[0] != "snapshot-cid" {
			t.Fatalf("expectedCID = %v, want [snapshot-cid]", recorder.expectedCID)
		}
		assertDraftRemoved(t, pathLog)
	})

	t.Run("explicit expected-cid is preserved during interactive edit", func(t *testing.T) {
		setInteractiveTerminal(t)
		pathLog := filepath.Join(t.TempDir(), "path")
		editorSpec, err := parseEditorValue(writeDraftEditor(t, pathLog, "Current title\n\nNew body\n", 0))
		if err != nil {
			t.Fatal(err)
		}
		recorder := &labelEditRecorder{}
		cmd := newIssueEditCommand(recorder)
		cmd.SetContext(withUISettings(context.Background(), uiSettings{
			Interactive:    interactiveAuto,
			Editor:         editorSpec,
			EditorExplicit: true,
		}))
		cmd.SetArgs([]string{"ticket", "--repo", "bob.test/other", "--expected-cid", "explicit-cid"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if recorder.title != nil {
			t.Fatalf("title = %q, want nil for unchanged title", *recorder.title)
		}
		if recorder.body == nil || *recorder.body != "New body" {
			t.Fatalf("body = %v, want New body", recorder.body)
		}
		if len(recorder.expectedCID) != 1 || recorder.expectedCID[0] != "explicit-cid" {
			t.Fatalf("expectedCID = %v, want [explicit-cid]", recorder.expectedCID)
		}
		assertDraftRemoved(t, pathLog)
	})

	t.Run("body containing literal draft sentinel round-trips without truncation", func(t *testing.T) {
		setInteractiveTerminal(t)
		bodyWithSentinel := "Before\n" + titledDraftSentinel + "\nAfter"
		noopScript := writeTestScript(t, "#!/bin/sh\nexit 0\n")
		recorder := &labelEditRecorder{
			view: &app.ViewResult{
				Rkey:  "ticket",
				CID:   "cid-sentinel",
				Title: "Sentinel test",
				Body:  bodyWithSentinel,
			},
		}
		cmd := newIssueEditCommand(recorder)
		cmd.SetContext(withUISettings(context.Background(), uiSettings{
			Interactive:    interactiveAuto,
			Editor:         programSpec{Name: "sh", Args: []string{noopScript}},
			EditorExplicit: true,
		}))
		cmd.SetArgs([]string{"ticket", "--repo", "bob.test/other"})
		cmd.SetOut(io.Discard)
		var stderr strings.Builder
		cmd.SetErr(&stderr)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if recorder.calls != 0 {
			t.Fatalf("EditIssue called %d times on unchanged sentinel body, want 0", recorder.calls)
		}
		if !strings.Contains(stderr.String(), "No changes.") {
			t.Fatalf("stderr = %q, want No changes.", stderr.String())
		}
	})
}

func TestEditorDoesNotCorruptStructuredJSONStdout(t *testing.T) {
	origIn := isTerminalInput
	origOut := isTerminal
	t.Cleanup(func() {
		isTerminalInput = origIn
		isTerminal = origOut
	})
	var stdout, stderr bytes.Buffer
	isTerminalInput = func(io.Reader) bool { return true }
	isTerminal = func(w io.Writer) bool { return w == &stderr }
	t.Setenv("TERM", "xterm-256color")

	script := writeTestScript(t, "#!/bin/sh\nprintf 'EDITOR-UI-NOISE\\n'\nprintf 'JSON issue\\n\\nBody text\\n' > \"$1\"\n")
	service := &testIssueCreateService{}
	cmd := newIssueCreateCommand(service)
	cmd.Flags().Bool("json", true, "")
	cmd.Flags().Bool("markdown", false, "")
	cmd.SetContext(withUISettings(context.Background(), uiSettings{
		Interactive:    interactiveAuto,
		Editor:         programSpec{Name: "sh", Args: []string{script}},
		EditorExplicit: true,
	}))
	cmd.SetArgs([]string{"--repo", "alice.example/project"})
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !strings.Contains(stderr.String(), "EDITOR-UI-NOISE") {
		t.Fatalf("stderr = %q, want editor UI routed to stderr", stderr.String())
	}
	var parsed app.CreatedRecordResult
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		t.Fatalf("stdout was not valid JSON: %v\nstdout=%q", err, stdout.String())
	}
	if parsed.URI == "" {
		t.Fatalf("parsed JSON missing URI: %+v", parsed)
	}
}
