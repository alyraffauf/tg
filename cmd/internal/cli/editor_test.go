package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/commands"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

func setInteractiveTerminal(t *testing.T) {
	t.Helper()
	origIn := termui.IsTerminalInput
	origOut := termui.IsTerminal
	t.Cleanup(func() {
		termui.IsTerminalInput = origIn
		termui.IsTerminal = origOut
	})
	termui.IsTerminalInput = func(io.Reader) bool { return true }
	termui.IsTerminal = func(io.Writer) bool { return true }
	t.Setenv("TERM", "xterm-256color")
}

func TestInteractiveEditorChecks(t *testing.T) {
	origIn := termui.IsTerminalInput
	origOut := termui.IsTerminal
	t.Cleanup(func() {
		termui.IsTerminalInput = origIn
		termui.IsTerminal = origOut
	})

	t.Run("never rejects even on a terminal", func(t *testing.T) {
		termui.IsTerminalInput = func(io.Reader) bool { return true }
		termui.IsTerminal = func(io.Writer) bool { return true }
		t.Setenv("TERM", "xterm-256color")

		cmd := commands.NewIssueCreateCommand(&testIssueCreateService{})
		cmd.SetContext(termui.WithUISettings(context.Background(), termui.UISettings{Interactive: termui.InteractiveNever}))
		cmd.SetArgs([]string{"--repo", "alice.example/project"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "non-interactive mode") {
			t.Fatalf("Execute() error = %v, want non-interactive error", err)
		}
	})

	t.Run("auto rejects TERM=dumb without explicit editor", func(t *testing.T) {
		termui.IsTerminalInput = func(io.Reader) bool { return true }
		termui.IsTerminal = func(io.Writer) bool { return true }
		t.Setenv("TERM", "dumb")

		cmd := commands.NewIssueCreateCommand(&testIssueCreateService{})
		cmd.SetContext(termui.WithUISettings(context.Background(), termui.UISettings{
			Interactive:    termui.InteractiveAuto,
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
		termui.IsTerminalInput = func(io.Reader) bool { return true }
		termui.IsTerminal = func(io.Writer) bool { return true }
		t.Setenv("TERM", "dumb")

		pathLog := filepath.Join(t.TempDir(), "path")
		editorSpec, err := termui.ParseEditorValue(writeDraftEditor(t, pathLog, "Dumb term bug\n\nBody\n", 0))
		if err != nil {
			t.Fatal(err)
		}
		service := &testIssueCreateService{}
		cmd := commands.NewIssueCreateCommand(service)
		cmd.SetContext(termui.WithUISettings(context.Background(), termui.UISettings{
			Interactive:    termui.InteractiveAuto,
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
		termui.IsTerminalInput = func(io.Reader) bool { return false }
		termui.IsTerminal = func(io.Writer) bool { return false }

		pathLog := filepath.Join(t.TempDir(), "path")
		editorSpec, err := termui.ParseEditorValue(writeDraftEditor(t, pathLog, "Forced interactive\n\nDetails\n", 0))
		if err != nil {
			t.Fatal(err)
		}
		service := &testIssueCreateService{}
		cmd := commands.NewIssueCreateCommand(service)
		cmd.SetContext(termui.WithUISettings(context.Background(), termui.UISettings{
			Interactive:    termui.InteractiveAlways,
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
		cmd := commands.NewIssueEditCommand(recorder)
		cmd.SetContext(termui.WithUISettings(context.Background(), termui.UISettings{Interactive: termui.InteractiveNever}))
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
		editorSpec, err := termui.ParseEditorValue(writeDraftEditor(t, pathLog, "Updated title\n\nUpdated body\n", 0))
		if err != nil {
			t.Fatal(err)
		}
		recorder := &labelEditRecorder{}
		cmd := commands.NewIssueEditCommand(recorder)
		cmd.SetContext(termui.WithUISettings(context.Background(), termui.UISettings{
			Interactive:    termui.InteractiveAuto,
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
		editorSpec, err := termui.ParseEditorValue(writeDraftEditor(t, pathLog, "Current title\n\nCurrent body\n", 0))
		if err != nil {
			t.Fatal(err)
		}
		recorder := &labelEditRecorder{}
		cmd := commands.NewPREditCommand(recorder)
		cmd.SetContext(termui.WithUISettings(context.Background(), termui.UISettings{
			Interactive:    termui.InteractiveAuto,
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
		editorSpec, err := termui.ParseEditorValue(writeDraftEditor(t, pathLog, "Renamed title\n\nCurrent body\n", 0))
		if err != nil {
			t.Fatal(err)
		}
		recorder := &labelEditRecorder{}
		cmd := commands.NewIssueEditCommand(recorder)
		cmd.SetContext(termui.WithUISettings(context.Background(), termui.UISettings{
			Interactive:    termui.InteractiveAuto,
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
		editorSpec, err := termui.ParseEditorValue(writeDraftEditor(t, pathLog, "Current title\n\nNew body\n", 0))
		if err != nil {
			t.Fatal(err)
		}
		recorder := &labelEditRecorder{}
		cmd := commands.NewIssueEditCommand(recorder)
		cmd.SetContext(termui.WithUISettings(context.Background(), termui.UISettings{
			Interactive:    termui.InteractiveAuto,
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
		bodyWithSentinel := "Before\n" + commands.TitledDraftSentinel + "\nAfter"
		noopScript := writeTestScript(t, "#!/bin/sh\nexit 0\n")
		recorder := &labelEditRecorder{
			view: &backend.ViewResult{
				Rkey:  "ticket",
				CID:   "cid-sentinel",
				Title: "Sentinel test",
				Body:  bodyWithSentinel,
			},
		}
		cmd := commands.NewIssueEditCommand(recorder)
		cmd.SetContext(termui.WithUISettings(context.Background(), termui.UISettings{
			Interactive:    termui.InteractiveAuto,
			Editor:         termui.ProgramSpec{Name: "sh", Args: []string{noopScript}},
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
	origIn := termui.IsTerminalInput
	origOut := termui.IsTerminal
	t.Cleanup(func() {
		termui.IsTerminalInput = origIn
		termui.IsTerminal = origOut
	})
	var stdout, stderr bytes.Buffer
	termui.IsTerminalInput = func(io.Reader) bool { return true }
	termui.IsTerminal = func(w io.Writer) bool { return w == &stderr }
	t.Setenv("TERM", "xterm-256color")

	script := writeTestScript(t, "#!/bin/sh\nprintf 'EDITOR-UI-NOISE\\n'\nprintf 'JSON issue\\n\\nBody text\\n' > \"$1\"\n")
	service := &testIssueCreateService{}
	cmd := commands.NewIssueCreateCommand(service)
	cmd.Flags().Bool("json", true, "")
	cmd.Flags().Bool("markdown", false, "")
	cmd.SetContext(termui.WithUISettings(context.Background(), termui.UISettings{
		Interactive:    termui.InteractiveAuto,
		Editor:         termui.ProgramSpec{Name: "sh", Args: []string{script}},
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
	var parsed backend.CreatedRecordResult
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		t.Fatalf("stdout was not valid JSON: %v\nstdout=%q", err, stdout.String())
	}
	if parsed.URI == "" {
		t.Fatalf("parsed JSON missing URI: %+v", parsed)
	}
}

func TestEditIssueDraftLifecycle(t *testing.T) {
	tests := []struct {
		name       string
		document   string
		exitStatus int
		wantTitle  string
		wantBody   string
		wantError  string
		wantSaved  bool
	}{
		{name: "valid draft", document: "Bug report\n\nDetails\n", wantTitle: "Bug report", wantBody: "Details", wantSaved: true},
		{name: "canceled draft", document: commands.IssueDraftTemplate, wantError: commands.ErrTitledDraftCanceled.Error()},
		{name: "empty body", document: "Bug report\n\n", wantTitle: "Bug report", wantSaved: true},
		{name: "malformed draft", document: "Bug report\nDetails\n", wantError: "second line must be empty", wantSaved: true},
		{name: "failed editor", document: "Unfinished\n\nDraft\n", exitStatus: 23, wantError: "run issue editor", wantSaved: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			pathLog := filepath.Join(t.TempDir(), "path")
			editorPath := writeDraftEditor(t, pathLog, test.document, test.exitStatus)
			t.Setenv("EDITOR", editorPath)

			draft, err := commands.EditIssueDraft(context.Background(), nil, io.Discard, io.Discard)
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("editTitledDraft() error = %v, want containing %q", err, test.wantError)
				}
			} else if err != nil {
				t.Fatalf("editTitledDraft() error = %v", err)
			}
			if draft.Title != test.wantTitle || draft.Body != test.wantBody {
				t.Fatalf("editTitledDraft() = %+v, want title %q and body %q", draft, test.wantTitle, test.wantBody)
			}

			if test.wantSaved {
				info := assertDraftRetained(t, pathLog)
				if permissions := info.Mode().Perm(); permissions != 0o600 {
					t.Fatalf("draft permissions = %o, want 600", permissions)
				}
			} else {
				assertDraftRemoved(t, pathLog)
			}
		})
	}
}

func TestIssueCreateRetainsEditedDraftWhenSubmissionFails(t *testing.T) {
	setInteractiveTerminal(t)
	pathLog := filepath.Join(t.TempDir(), "path")
	t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "Bug report\n\nDetails\n", 0))
	service := &testIssueCreateService{createError: errors.New("network unavailable")}
	command := commands.NewIssueCreateCommand(service)
	command.SetArgs([]string{"--repo", "alice.example/project"})
	command.SetIn(nil)
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	err := command.Execute()
	if err == nil || !strings.Contains(err.Error(), "network unavailable; draft saved to") {
		t.Fatalf("Execute() error = %v", err)
	}
	assertDraftRetained(t, pathLog)
	if service.input.Title != "Bug report" || service.input.Body != "Details" {
		t.Fatalf("submission = %+v", service.input)
	}
}

func TestIssueCreateRemovesEditedDraftAfterSubmission(t *testing.T) {
	setInteractiveTerminal(t)
	pathLog := filepath.Join(t.TempDir(), "path")
	t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "Bug report\n\nDetails\n", 0))
	service := &testIssueCreateService{}
	command := commands.NewIssueCreateCommand(service)
	command.SetArgs([]string{"--repo", "alice.example/project"})
	command.SetIn(nil)
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	assertDraftRemoved(t, pathLog)
}

func TestIssueCreateExplicitInvocationDoesNotOpenEditor(t *testing.T) {
	t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
	service := &testIssueCreateService{}
	command := commands.NewIssueCreateCommand(service)
	command.SetArgs([]string{"Bug report", "--body", "Details", "--repo", "alice.example/project"})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if service.input.Title != "Bug report" || service.input.Body != "Details" {
		t.Fatalf("submission = %+v", service.input)
	}
}

func TestIssueCreatePassesLabelsInExplicitAndEditorModes(t *testing.T) {
	t.Run("explicit title", func(t *testing.T) {
		t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
		service := &testIssueCreateService{}
		command := commands.NewIssueCreateCommand(service)
		command.SetArgs([]string{"Bug report", "--repo", "alice.example/project", "--label", "bug, urgent", "--label", "area-cli"})
		command.SetOut(io.Discard)
		command.SetErr(io.Discard)

		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if len(service.input.Labels) != 2 || service.input.Labels[0] != "bug, urgent" || service.input.Labels[1] != "area-cli" {
			t.Fatalf("labels = %q", service.input.Labels)
		}
	})

	t.Run("editor mode", func(t *testing.T) {
		setInteractiveTerminal(t)
		pathLog := filepath.Join(t.TempDir(), "path")
		t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "Bug report\n\nDetails\n", 0))
		service := &testIssueCreateService{}
		command := commands.NewIssueCreateCommand(service)
		command.SetArgs([]string{"--repo", "alice.example/project", "--label", "area-cli", "--label", "help wanted"})
		command.SetIn(nil)
		command.SetOut(io.Discard)
		command.SetErr(io.Discard)

		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if len(service.input.Labels) != 2 || service.input.Labels[0] != "area-cli" || service.input.Labels[1] != "help wanted" {
			t.Fatalf("labels = %q", service.input.Labels)
		}
		assertDraftRemoved(t, pathLog)
	})

	t.Run("explicit title with attachments and labels", func(t *testing.T) {
		t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
		service := &testIssueCreateService{}
		command := commands.NewIssueCreateCommand(service)
		command.SetArgs([]string{
			"Bug report",
			"--repo", "alice.example/project",
			"-a", "shot.png",
			"--attach", "demo.mp4",
			"--label", "bug",
			"--label", "area-cli",
		})
		command.SetOut(io.Discard)
		command.SetErr(io.Discard)

		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if len(service.input.Attachments) != 2 || service.input.Attachments[0] != "shot.png" || service.input.Attachments[1] != "demo.mp4" {
			t.Fatalf("attachments = %q", service.input.Attachments)
		}
		if len(service.input.Labels) != 2 || service.input.Labels[0] != "bug" || service.input.Labels[1] != "area-cli" {
			t.Fatalf("labels = %q", service.input.Labels)
		}
	})
}

func TestIssueCreateExplicitTitleOnlyRemainsValid(t *testing.T) {
	t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
	service := &testIssueCreateService{}
	command := commands.NewIssueCreateCommand(service)
	command.SetArgs([]string{"Bug report", "--repo", "alice.example/project"})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if service.input.Title != "Bug report" || service.input.Body != "" {
		t.Fatalf("submission = %+v", service.input)
	}
}

type testIssueCreateService struct {
	createError error
	title       string
	body        string
	imageDir    string
	attachments []string
	input       app.CreateIssueInput
	assignees   []string
}

func (service *testIssueCreateService) CreateIssueWithInput(_ context.Context, in app.CreateIssueInput) (*backend.CreatedRecordResult, error) {
	service.title = in.Title
	service.body = in.Body
	service.imageDir = in.ImageDir
	service.attachments = in.Attachments
	service.input = in
	service.assignees = in.Assignees
	if service.createError != nil {
		return nil, service.createError
	}
	return &backend.CreatedRecordResult{URI: "at://did:plc:owner/sh.tangled.repo.issue/123"}, nil
}

func (*testIssueCreateService) TargetFromCWD(context.Context) (backend.Target, error) {
	return backend.Target{Handle: "alice.example", Repo: "project"}, nil
}

func writeDraftEditor(t *testing.T, pathLog, document string, exitStatus int) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "editor.sh")
	contents := "#!/bin/sh\n" +
		"printf '%s' \"$1\" > " + shellQuote(pathLog) + "\n" +
		"cat > \"$1\" <<'TG_ISSUE_DRAFT'\n" + document + "TG_ISSUE_DRAFT\n" +
		"exit " + strconv.Itoa(exitStatus) + "\n"
	if err := os.WriteFile(script, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return "sh " + script
}

func readLoggedDraftPath(t *testing.T, pathLog string) string {
	t.Helper()
	//nolint:gosec // reads test temp file recorded by fake editor
	pathBytes, err := os.ReadFile(pathLog)
	if err != nil {
		t.Fatal(err)
	}
	return string(pathBytes)
}

func assertDraftRemoved(t *testing.T, pathLog string) {
	t.Helper()
	path := readLoggedDraftPath(t, pathLog)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("draft %q still exists: %v", path, err)
	}
}

func assertDraftRetained(t *testing.T, pathLog string) os.FileInfo {
	t.Helper()
	path := readLoggedDraftPath(t, pathLog)
	t.Cleanup(func() { _ = os.Remove(path) })
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("saved draft %q: %v", path, err)
	}
	return info
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func TestCommentCommandsOpenEditorWhenBodyIsOmitted(t *testing.T) {
	tests := []struct {
		name       string
		newCommand func(*testCommentService) *cobra.Command
		wantKind   string
	}{
		{name: "issue", newCommand: func(service *testCommentService) *cobra.Command { return commands.NewIssueCommentCommand(service) }, wantKind: "issue"},
		{name: "pull request", newCommand: func(service *testCommentService) *cobra.Command { return commands.NewPRCommentCommand(service) }, wantKind: "pull"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setInteractiveTerminal(t)
			pathLog := filepath.Join(t.TempDir(), "path")
			t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "A comment\n", 0))
			service := &testCommentService{}
			command := test.newCommand(service)
			command.SetArgs([]string{"123", "--repo", "alice.example/project"})
			command.SetIn(nil)
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)

			if err := command.Execute(); err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			if service.kind != test.wantKind || service.body != "A comment" {
				t.Fatalf("submission = kind %q, body %q", service.kind, service.body)
			}
			assertDraftRemoved(t, pathLog)
		})
	}
}

func TestCommentCommandExplicitBodyDoesNotOpenEditor(t *testing.T) {
	t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
	service := &testCommentService{}
	command := commands.NewIssueCommentCommand(service)
	command.SetArgs([]string{"123", "--body", "Explicit comment", "--repo", "alice.example/project"})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if service.body != "Explicit comment" {
		t.Fatalf("body = %q", service.body)
	}
}

func TestCommentCommandRetainsDraftWhenSubmissionFails(t *testing.T) {
	setInteractiveTerminal(t)
	pathLog := filepath.Join(t.TempDir(), "path")
	t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "Unsubmitted comment\n", 0))
	service := &testCommentService{commentError: errors.New("network unavailable")}
	command := commands.NewIssueCommentCommand(service)
	command.SetArgs([]string{"123", "--repo", "alice.example/project"})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	err := command.Execute()
	if err == nil || !strings.Contains(err.Error(), "network unavailable; draft saved to") {
		t.Fatalf("Execute() error = %v", err)
	}
	assertDraftRetained(t, pathLog)
}

type testCommentService struct {
	commentError error
	kind         string
	body         string
}

func (service *testCommentService) CommentIssue(_ context.Context, _ backend.Target, _, body string, _ ...app.CommentOptions) (*backend.CreatedRecordResult, error) {
	service.kind = "issue"
	service.body = body
	return service.commentResult()
}

func (service *testCommentService) CommentPull(_ context.Context, _ backend.Target, _, body string, _ ...app.CommentOptions) (*backend.CreatedRecordResult, error) {
	service.kind = "pull"
	service.body = body
	return service.commentResult()
}

func (service *testCommentService) commentResult() (*backend.CreatedRecordResult, error) {
	if service.commentError != nil {
		return nil, service.commentError
	}
	return &backend.CreatedRecordResult{URI: "at://did:plc:owner/sh.tangled.feed.comment/123"}, nil
}

func (*testCommentService) TargetFromCWD(context.Context) (backend.Target, error) {
	return backend.Target{Handle: "alice.example", Repo: "project"}, nil
}

func TestPullCreateOpensEditorWhenTitleAndBodyAreOmitted(t *testing.T) {
	setInteractiveTerminal(t)
	pathLog := filepath.Join(t.TempDir(), "path")
	t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "Pull title\n\nPull details\n", 0))
	service := &testPullCreateService{}
	command := commands.NewPRCreateCommand(service)
	command.SetArgs([]string{"--repo", "alice.example/project"})
	command.SetIn(nil)
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if service.input.Title != "Pull title" || service.input.Body != "Pull details" {
		t.Fatalf("CreatePull() input = %+v", service.input)
	}
	assertDraftRemoved(t, pathLog)
}

func TestPullCreateAllowsEmptyEditorBody(t *testing.T) {
	setInteractiveTerminal(t)
	pathLog := filepath.Join(t.TempDir(), "path")
	t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "Pull title\n\n", 0))
	service := &testPullCreateService{}
	command := commands.NewPRCreateCommand(service)
	command.SetArgs([]string{"--repo", "alice.example/project"})
	command.SetIn(nil)
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if service.input.Title != "Pull title" || service.input.Body != "" {
		t.Fatalf("CreatePull() input = %+v", service.input)
	}
}

func TestPullCreateExplicitTitleDoesNotOpenEditor(t *testing.T) {
	t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
	service := &testPullCreateService{}
	command := commands.NewPRCreateCommand(service)
	command.SetArgs([]string{"--title", "Pull title", "--body", "Pull details", "--repo", "alice.example/project"})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if service.input.Title != "Pull title" || service.input.Body != "Pull details" {
		t.Fatalf("CreatePull() input = %+v", service.input)
	}
}

func TestPullCreateFillDoesNotOpenEditor(t *testing.T) {
	t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
	service := &testPullCreateService{}
	command := commands.NewPRCreateCommand(service)
	command.SetArgs([]string{"--fill", "--repo", "alice.example/project"})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !service.input.Fill || service.input.TitleSet || service.input.BodySet || service.input.Title != "" || service.input.Body != "" {
		t.Fatalf("CreatePull() input = %+v", service.input)
	}
}

func TestPullCreateFillAllowsExplicitOverrides(t *testing.T) {
	dir := t.TempDir()
	bodyFile := filepath.Join(dir, "body.md")
	if err := os.WriteFile(bodyFile, []byte("Body from file"), 0o600); err != nil {
		t.Fatal(err)
	}
	emptyBodyFile := filepath.Join(dir, "empty.md")
	if err := os.WriteFile(emptyBodyFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name         string
		args         []string
		wantTitle    string
		wantTitleSet bool
		wantBody     string
		wantBodySet  bool
		wantImageDir string
	}{
		{
			name:         "title override",
			args:         []string{"--fill", "--title", "Custom title", "--repo", "alice.example/project"},
			wantTitle:    "Custom title",
			wantTitleSet: true,
		},
		{
			name:        "body override",
			args:        []string{"--fill", "--body", "Custom body", "--repo", "alice.example/project"},
			wantBody:    "Custom body",
			wantBodySet: true,
		},
		{
			name:        "empty body override",
			args:        []string{"--fill", "--body", "", "--repo", "alice.example/project"},
			wantBody:    "",
			wantBodySet: true,
		},
		{
			name:         "body file override",
			args:         []string{"--fill", "--body-file", bodyFile, "--repo", "alice.example/project"},
			wantBody:     "Body from file",
			wantBodySet:  true,
			wantImageDir: dir,
		},
		{
			name:         "empty body file override",
			args:         []string{"--fill", "--body-file", emptyBodyFile, "--repo", "alice.example/project"},
			wantBody:     "",
			wantBodySet:  true,
			wantImageDir: dir,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
			service := &testPullCreateService{}
			command := commands.NewPRCreateCommand(service)
			command.SetArgs(tt.args)
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)

			if err := command.Execute(); err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			if !service.input.Fill ||
				service.input.Title != tt.wantTitle ||
				service.input.TitleSet != tt.wantTitleSet ||
				service.input.Body != tt.wantBody ||
				service.input.BodySet != tt.wantBodySet ||
				service.input.ImageDir != tt.wantImageDir {
				t.Fatalf("CreatePull() input = %+v", service.input)
			}
		})
	}
}

func TestPullCreateRetainsDraftWhenSubmissionFails(t *testing.T) {
	setInteractiveTerminal(t)
	pathLog := filepath.Join(t.TempDir(), "path")
	t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "Pull title\n\nUnsubmitted details\n", 0))
	service := &testPullCreateService{createError: errors.New("network unavailable")}
	command := commands.NewPRCreateCommand(service)
	command.SetArgs([]string{"--repo", "alice.example/project"})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	err := command.Execute()
	if err == nil || !strings.Contains(err.Error(), "network unavailable; draft saved to") {
		t.Fatalf("Execute() error = %v", err)
	}
	assertDraftRetained(t, pathLog)
}

type testPullCreateService struct {
	createError error
	// partial is returned with createError, as when a ticket outlives a failed patch.
	partial *backend.PRCreateResult
	input   app.CreatePullInput
}

func (service *testPullCreateService) CreatePull(_ context.Context, input app.CreatePullInput) (*backend.PRCreateResult, error) {
	service.input = input
	if service.createError != nil {
		return service.partial, service.createError
	}
	return &backend.PRCreateResult{PatchStatus: backend.PatchSubmitted, URI: "at://did:plc:owner/sh.tangled.repo.pull/123", Base: "main", Head: "feature"}, nil
}

func (*testPullCreateService) TargetFromCWD(context.Context) (backend.Target, error) {
	return backend.Target{Handle: "alice.example", Repo: "project"}, nil
}

func TestPullCreateResolvesImagesFromBodyFileDirectory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "body.md")
	body := "Before ![screen](screen.png) after"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	service := &testPullCreateService{}
	command := commands.NewPRCreateCommand(service)
	command.SetArgs([]string{"--title", "Title", "--body-file", path, "--repo", "alice.example/project"})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)
	if err := command.Execute(); err != nil {
		t.Fatal(err)
	}
	if service.input.Body != body || service.input.ImageDir != dir {
		t.Fatalf("input = %+v", service.input)
	}
}

func TestPullCreatePassesLabelsInExplicitAndEditorModes(t *testing.T) {
	t.Run("explicit title", func(t *testing.T) {
		t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
		service := &testPullCreateService{}
		command := commands.NewPRCreateCommand(service)
		command.SetArgs([]string{"--title", "Pull title", "--repo", "alice.example/project", "--label", "needs, review", "--label", "area-cli"})
		command.SetOut(io.Discard)
		command.SetErr(io.Discard)
		if err := command.Execute(); err != nil {
			t.Fatal(err)
		}
		if len(service.input.Labels) != 2 || service.input.Labels[0] != "needs, review" || service.input.Labels[1] != "area-cli" {
			t.Fatalf("labels = %q", service.input.Labels)
		}
	})

	t.Run("editor mode", func(t *testing.T) {
		setInteractiveTerminal(t)
		pathLog := filepath.Join(t.TempDir(), "path")
		t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "Pull title\n\nDetails\n", 0))
		service := &testPullCreateService{}
		command := commands.NewPRCreateCommand(service)
		command.SetArgs([]string{"--repo", "alice.example/project", "--label", "area-cli"})
		command.SetIn(nil)
		command.SetOut(io.Discard)
		command.SetErr(io.Discard)
		if err := command.Execute(); err != nil {
			t.Fatal(err)
		}
		if len(service.input.Labels) != 1 || service.input.Labels[0] != "area-cli" {
			t.Fatalf("labels = %q", service.input.Labels)
		}
		assertDraftRemoved(t, pathLog)
	})

	t.Run("fill mode", func(t *testing.T) {
		t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
		service := &testPullCreateService{}
		command := commands.NewPRCreateCommand(service)
		command.SetArgs([]string{"--fill", "--repo", "alice.example/project", "--label", "needs, review", "--label", "area-cli"})
		command.SetOut(io.Discard)
		command.SetErr(io.Discard)
		if err := command.Execute(); err != nil {
			t.Fatal(err)
		}
		if !service.input.Fill || service.input.TitleSet || service.input.BodySet {
			t.Fatalf("input = %+v", service.input)
		}
		if len(service.input.Labels) != 2 || service.input.Labels[0] != "needs, review" || service.input.Labels[1] != "area-cli" {
			t.Fatalf("labels = %q", service.input.Labels)
		}
	})

	t.Run("fill mode with attachments and labels", func(t *testing.T) {
		t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
		service := &testPullCreateService{}
		command := commands.NewPRCreateCommand(service)
		command.SetArgs([]string{
			"--fill",
			"--repo", "alice.example/project",
			"-a", "shot.png",
			"--attach", "clip.mp4",
			"--label", "bug",
			"--label", "area-cli",
		})
		command.SetOut(io.Discard)
		command.SetErr(io.Discard)
		if err := command.Execute(); err != nil {
			t.Fatal(err)
		}
		if !service.input.Fill || service.input.TitleSet || service.input.BodySet {
			t.Fatalf("input = %+v", service.input)
		}
		if len(service.input.Attachments) != 2 || service.input.Attachments[0] != "shot.png" || service.input.Attachments[1] != "clip.mp4" {
			t.Fatalf("attachments = %q", service.input.Attachments)
		}
		if len(service.input.Labels) != 2 || service.input.Labels[0] != "bug" || service.input.Labels[1] != "area-cli" {
			t.Fatalf("labels = %q", service.input.Labels)
		}
	})
}

func TestIssueCreatePassesRepeatableAttachments(t *testing.T) {
	t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
	service := &testIssueCreateService{}
	command := commands.NewIssueCreateCommand(service)
	command.SetArgs([]string{
		"Bug report",
		"--repo", "alice.example/project",
		"-a", "shot,1.png",
		"--attach", "demo.mp4",
	})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	want := []string{"shot,1.png", "demo.mp4"}
	if service.title != "Bug report" || !reflect.DeepEqual(service.attachments, want) {
		t.Fatalf("got title=%q attachments=%#v, want %#v", service.title, service.attachments, want)
	}
}

func TestIssueCreateEditorWorkflowPassesAttachments(t *testing.T) {
	setInteractiveTerminal(t)
	pathLog := filepath.Join(t.TempDir(), "path")
	t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "Bug report\n\nSee ![clip](demo.mp4)\n", 0))
	service := &testIssueCreateService{}
	command := commands.NewIssueCreateCommand(service)
	command.SetArgs([]string{"--repo", "alice.example/project", "-a", "demo.mp4"})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if service.title != "Bug report" || !reflect.DeepEqual(service.attachments, []string{"demo.mp4"}) {
		t.Fatalf("got title=%q attachments=%#v", service.title, service.attachments)
	}
	assertDraftRemoved(t, pathLog)
}

func TestPullCreatePassesRepeatableAttachments(t *testing.T) {
	t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
	service := &testPullCreateService{}
	command := commands.NewPRCreateCommand(service)
	command.SetArgs([]string{
		"--title", "Fix bug",
		"--repo", "alice.example/project",
		"-a", "a,b.png",
		"--attach", "clip.mp4",
	})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	want := []string{"a,b.png", "clip.mp4"}
	if !reflect.DeepEqual(service.input.Attachments, want) {
		t.Fatalf("attachments = %#v, want %#v", service.input.Attachments, want)
	}
}

func TestPullCreateFillWithRepeatableAttachments(t *testing.T) {
	t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
	service := &testPullCreateService{}
	command := commands.NewPRCreateCommand(service)
	command.SetArgs([]string{
		"--repo", "alice.example/project",
		"--fill",
		"-a", "shot.png",
		"--attach", "clip.mp4",
	})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	want := []string{"shot.png", "clip.mp4"}
	if !service.input.Fill || service.input.TitleSet || service.input.BodySet || !reflect.DeepEqual(service.input.Attachments, want) {
		t.Fatalf("input = %+v, want Fill=true TitleSet=false BodySet=false Attachments=%#v", service.input, want)
	}
}

func TestIssueAndPRCreateForwardAssignFlag(t *testing.T) {
	t.Run("issue flags", func(t *testing.T) {
		service := &testIssueCreateService{}
		cmd := commands.NewIssueCreateCommand(service)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"Bug", "--body", "Details", "--assign", "me", "--assign", "bob.test", "--repo", "alice.test/project"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(service.assignees, []string{"me", "bob.test"}) {
			t.Fatalf("assignees = %v", service.assignees)
		}
	})

	t.Run("issue editor", func(t *testing.T) {
		setInteractiveTerminal(t)
		pathLog := filepath.Join(t.TempDir(), "path")
		t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "Bug\n\nDetails\n", 0))
		service := &testIssueCreateService{}
		cmd := commands.NewIssueCreateCommand(service)
		cmd.SetIn(nil)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"--assign", "me", "--repo", "alice.test/project"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(service.assignees, []string{"me"}) {
			t.Fatalf("assignees = %v", service.assignees)
		}
	})

	t.Run("pr flags", func(t *testing.T) {
		service := &testPullCreateService{}
		cmd := commands.NewPRCreateCommand(service)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"--title", "Fix", "--assign", "me", "--assign", "did:plc:bob", "--repo", "alice.test/project"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(service.input.Assignees, []string{"me", "did:plc:bob"}) {
			t.Fatalf("assignees = %v", service.input.Assignees)
		}
	})

	t.Run("pr fill", func(t *testing.T) {
		service := &testPullCreateService{}
		cmd := commands.NewPRCreateCommand(service)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"--fill", "--assign", "me", "--assign", "bob.test", "--repo", "alice.test/project"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if !service.input.Fill || !reflect.DeepEqual(service.input.Assignees, []string{"me", "bob.test"}) {
			t.Fatalf("input = %+v", service.input)
		}
	})

	t.Run("pr editor", func(t *testing.T) {
		setInteractiveTerminal(t)
		pathLog := filepath.Join(t.TempDir(), "path")
		t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "Fix PR\n\nDetails\n", 0))
		service := &testPullCreateService{}
		cmd := commands.NewPRCreateCommand(service)
		cmd.SetIn(nil)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"--assign", "me", "--assign", "bob.test", "--repo", "alice.test/project"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(service.input.Assignees, []string{"me", "bob.test"}) {
			t.Fatalf("assignees = %v", service.input.Assignees)
		}
	})
}

func TestPullCreateReportsRetainedTicketBeforeReturningFailure(t *testing.T) {
	failure := errors.New("submit patch: response lost")
	receipt := &backend.PRCreateResult{PatchStatus: backend.PatchUnknown, URI: "at://did:plc:repo/sh.tangled.repo.issue/123", CID: "bafy", Title: "Pull title", Base: "main", Head: "feature"}

	t.Run("json", func(t *testing.T) {
		command := commands.NewPRCreateCommand(&testPullCreateService{createError: failure, partial: receipt})
		var stdout bytes.Buffer
		command.SetOut(&stdout)
		command.SetErr(&bytes.Buffer{})
		command.Flags().Bool("json", true, "")
		command.SetArgs([]string{"--title", "Pull title", "--repo", "alice.example/project"})
		command.SilenceErrors, command.SilenceUsage = true, true

		if err := command.Execute(); !errors.Is(err, failure) {
			t.Fatalf("err = %v, want %v", err, failure)
		}
		var result backend.PRCreateResult
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("stdout is not a pull result: %v: %q", err, stdout.String())
		}
		if result.URI != receipt.URI || result.PatchStatus != backend.PatchUnknown {
			t.Fatalf("result = %+v, want unknown patch status for %s", result, receipt.URI)
		}
	})

	t.Run("human keeps draft and does not claim success", func(t *testing.T) {
		setInteractiveTerminal(t)
		pathLog := filepath.Join(t.TempDir(), "path")
		t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "Pull title\n\nPull details\n", 0))
		command := commands.NewPRCreateCommand(&testPullCreateService{createError: failure, partial: receipt})
		var stdout, stderr bytes.Buffer
		command.SetOut(&stdout)
		command.SetErr(&stderr)
		command.SetIn(nil)
		command.SetArgs([]string{"--repo", "alice.example/project"})
		command.SilenceErrors, command.SilenceUsage = true, true

		err := command.Execute()
		if !errors.Is(err, failure) {
			t.Fatalf("err = %v, want %v", err, failure)
		}
		if strings.Contains(stdout.String(), "Created pull request") {
			t.Fatalf("stdout claims success: %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), receipt.URI) {
			t.Fatalf("stderr does not name the retained ticket: %q", stderr.String())
		}
		assertDraftRetained(t, pathLog)
	})
}

func TestStringCreateOpensEditorForTerminalInput(t *testing.T) {
	setInteractiveTerminal(t)
	pathLog := filepath.Join(t.TempDir(), "path")
	t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "package main\n", 0))
	service := &testStringCreateService{}
	command := commands.NewStringCreateCommand(service)
	command.SetArgs([]string{"--filename", "main.go"})
	command.SetIn(strings.NewReader("ignored terminal input"))
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if service.input.Filename != "main.go" || service.input.Contents != "package main\n" {
		t.Fatalf("CreateString() input = %+v", service.input)
	}
	assertDraftRemoved(t, pathLog)
}

func TestStringCreateReadsNonterminalInputWithoutEditor(t *testing.T) {
	originalIsTerminalInput := termui.IsTerminalInput
	t.Cleanup(func() { termui.IsTerminalInput = originalIsTerminalInput })
	termui.IsTerminalInput = func(io.Reader) bool { return false }
	t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
	service := &testStringCreateService{}
	command := commands.NewStringCreateCommand(service)
	command.SetArgs([]string{"--filename", "stdin.md"})
	command.SetIn(strings.NewReader("piped contents"))
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if service.input.Contents != "piped contents" {
		t.Fatalf("contents = %q", service.input.Contents)
	}
}

func TestStringCreateExplicitInputsDoNotOpenEditorForTerminalInput(t *testing.T) {
	originalIsTerminalInput := termui.IsTerminalInput
	t.Cleanup(func() { termui.IsTerminalInput = originalIsTerminalInput })
	termui.IsTerminalInput = func(io.Reader) bool { return true }
	t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))

	t.Run("standard input", func(t *testing.T) {
		service := &testStringCreateService{}
		command := commands.NewStringCreateCommand(service)
		command.SetArgs([]string{"-", "--filename", "stdin.md"})
		command.SetIn(strings.NewReader("standard input contents"))
		command.SetOut(io.Discard)
		command.SetErr(io.Discard)

		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.input.Filename != "stdin.md" || service.input.Contents != "standard input contents" {
			t.Fatalf("CreateString() input = %+v", service.input)
		}
	})

	t.Run("file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "file.md")
		if err := os.WriteFile(path, []byte("file contents"), 0o600); err != nil {
			t.Fatal(err)
		}
		service := &testStringCreateService{}
		command := commands.NewStringCreateCommand(service)
		command.SetArgs([]string{path})
		command.SetIn(strings.NewReader("ignored terminal input"))
		command.SetOut(io.Discard)
		command.SetErr(io.Discard)

		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.input.Filename != "file.md" || service.input.Contents != "file contents" {
			t.Fatalf("CreateString() input = %+v", service.input)
		}
	})
}

func TestStringCreateRetainsDraftWhenSubmissionFails(t *testing.T) {
	setInteractiveTerminal(t)
	pathLog := filepath.Join(t.TempDir(), "path")
	t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "unsubmitted contents\n", 0))
	service := &testStringCreateService{createError: errors.New("network unavailable")}
	command := commands.NewStringCreateCommand(service)
	command.SetArgs([]string{"--filename", "draft.txt"})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	err := command.Execute()
	if err == nil || !strings.Contains(err.Error(), "network unavailable; draft saved to") {
		t.Fatalf("Execute() error = %v", err)
	}
	assertDraftRetained(t, pathLog)
}

func TestStringCreateRequiresFilenameBeforeOpeningEditor(t *testing.T) {
	setInteractiveTerminal(t)
	t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
	command := commands.NewStringCreateCommand(nil)
	command.SetErr(io.Discard)

	err := command.Execute()
	if err == nil || err.Error() != "provide --filename when composing in an editor" {
		t.Fatalf("Execute() error = %v", err)
	}
}

func TestStringCreateCancelsEmptyEditorDraft(t *testing.T) {
	setInteractiveTerminal(t)
	pathLog := filepath.Join(t.TempDir(), "path")
	t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "", 0))
	service := &testStringCreateService{}
	command := commands.NewStringCreateCommand(service)
	command.SetArgs([]string{"--filename", "empty.txt"})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if service.calls != 0 {
		t.Fatalf("CreateString() calls = %d, want 0", service.calls)
	}
	assertDraftRemoved(t, pathLog)
}

func TestStringCreateNonInteractiveBehavior(t *testing.T) {
	t.Run("rejects TTY without file in non-interactive mode", func(t *testing.T) {
		setInteractiveTerminal(t)
		cmd := commands.NewStringCreateCommand(&testStringCreateService{})
		cmd.SetContext(termui.WithUISettings(context.Background(), termui.UISettings{Interactive: termui.InteractiveNever}))
		cmd.SetArgs([]string{"--filename", "note.txt"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "non-interactive mode") {
			t.Fatalf("Execute() error = %v", err)
		}
	})

	t.Run("reads piped stdin in non-interactive mode", func(t *testing.T) {
		originalIsTerminalInput := termui.IsTerminalInput
		t.Cleanup(func() { termui.IsTerminalInput = originalIsTerminalInput })
		termui.IsTerminalInput = func(io.Reader) bool { return false }

		service := &testStringCreateService{}
		cmd := commands.NewStringCreateCommand(service)
		cmd.SetContext(termui.WithUISettings(context.Background(), termui.UISettings{Interactive: termui.InteractiveNever}))
		cmd.SetArgs([]string{"--filename", "stdin.txt"})
		cmd.SetIn(strings.NewReader("piped body"))
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.input.Contents != "piped body" {
			t.Fatalf("contents = %q", service.input.Contents)
		}
	})
}

type testStringCreateService struct {
	createError error
	input       backend.CreateStringInput
	calls       int
}

func (service *testStringCreateService) CreateString(_ context.Context, input backend.CreateStringInput) (*backend.CreatedRecordResult, error) {
	service.calls++
	service.input = input
	if service.createError != nil {
		return nil, service.createError
	}
	return &backend.CreatedRecordResult{URI: "at://did:plc:owner/sh.tangled.string/123"}, nil
}
