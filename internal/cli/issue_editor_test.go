package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

func TestParseTitledDraft(t *testing.T) {
	tests := []struct {
		name      string
		document  string
		wantTitle string
		wantBody  string
		wantError string
	}{
		{name: "title only", document: "Bug report\n", wantTitle: "Bug report"},
		{name: "empty body", document: "Bug report\n\n", wantTitle: "Bug report"},
		{name: "body", document: "Bug report\n\nSteps to reproduce\n\nMore detail\n", wantTitle: "Bug report", wantBody: "Steps to reproduce\n\nMore detail"},
		{name: "indented code body", document: "Bug report\n\n    code\n", wantTitle: "Bug report", wantBody: "    code"},
		{name: "trailing spaces preserved", document: "Bug report\n\nDetails  \n", wantTitle: "Bug report", wantBody: "Details  "},
		{name: "CRLF", document: "Bug report\r\n\r\nDetails\r\n", wantTitle: "Bug report", wantBody: "Details"},
		{name: "instructions removed", document: "Bug report\n\nDetails\n" + titledDraftSentinel + "\nignored", wantTitle: "Bug report", wantBody: "Details"},
		{name: "other HTML comment retained", document: "Bug report\n\n<!-- keep this -->", wantTitle: "Bug report", wantBody: "<!-- keep this -->"},
		{name: "untouched template cancels", document: titledDraftTemplate, wantError: errTitledDraftCanceled.Error()},
		{name: "whitespace cancels", document: " \n\n\t", wantError: errTitledDraftCanceled.Error()},
		{name: "missing second line", document: "Bug report", wantError: "title must be followed by an empty line"},
		{name: "nonempty second line", document: "Bug report\nDetails", wantError: "second line must be empty"},
		{name: "empty title with body", document: "\n\nDetails", wantError: "title must not be empty"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			title, body, err := parseTitledDraft(test.document)
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("parseTitledDraft() error = %v, want containing %q", err, test.wantError)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseTitledDraft() error = %v", err)
			}
			if title != test.wantTitle || body != test.wantBody {
				t.Fatalf("parseTitledDraft() = (%q, %q), want (%q, %q)", title, body, test.wantTitle, test.wantBody)
			}
		})
	}
}

func TestIssueCreateBodyWithoutTitleDoesNotOpenEditor(t *testing.T) {
	command := newIssueCreateCommand(nil)
	command.SetArgs([]string{"--body", "details"})
	command.SetErr(io.Discard)
	err := command.Execute()
	if err == nil || err.Error() != "title is required when --body or --body-file is used" {
		t.Fatalf("Execute() error = %v", err)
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
		{name: "canceled draft", document: issueDraftTemplate, wantError: errTitledDraftCanceled.Error()},
		{name: "empty body", document: "Bug report\n\n", wantTitle: "Bug report", wantSaved: true},
		{name: "malformed draft", document: "Bug report\nDetails\n", wantError: "second line must be empty", wantSaved: true},
		{name: "failed editor", document: "Unfinished\n\nDraft\n", exitStatus: 23, wantError: "run issue editor", wantSaved: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			pathLog := filepath.Join(t.TempDir(), "path")
			editorPath := writeDraftEditor(t, pathLog, test.document, test.exitStatus)
			t.Setenv("EDITOR", editorPath)

			draft, err := editIssueDraft(context.Background(), nil, io.Discard, io.Discard)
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
	command := newIssueCreateCommand(service)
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
	command := newIssueCreateCommand(service)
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
	command := newIssueCreateCommand(service)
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
		command := newIssueCreateCommand(service)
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
		command := newIssueCreateCommand(service)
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
		command := newIssueCreateCommand(service)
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
	command := newIssueCreateCommand(service)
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

func TestRemoveTitledDraftWarnsWhenRemovalFails(t *testing.T) {
	var errorOutput strings.Builder
	path := t.TempDir()
	if err := os.WriteFile(filepath.Join(path, "draft"), []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	removeTitledDraft(path, "issue", &errorOutput)
	if !strings.Contains(errorOutput.String(), "warning: remove issue draft") {
		t.Fatalf("warning = %q", errorOutput.String())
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

func (service *testIssueCreateService) CreateIssueWithInput(_ context.Context, in app.CreateIssueInput) (*app.CreatedRecordResult, error) {
	service.title = in.Title
	service.body = in.Body
	service.imageDir = in.ImageDir
	service.attachments = in.Attachments
	service.input = in
	service.assignees = in.Assignees
	if service.createError != nil {
		return nil, service.createError
	}
	return &app.CreatedRecordResult{URI: "at://did:plc:owner/sh.tangled.repo.issue/123"}, nil
}

func (*testIssueCreateService) TargetFromCWD(context.Context) (app.Target, error) {
	return app.Target{Handle: "alice.example", Repo: "project"}, nil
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
