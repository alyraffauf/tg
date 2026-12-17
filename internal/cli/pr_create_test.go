package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

func TestPullCreateOpensEditorWhenTitleAndBodyAreOmitted(t *testing.T) {
	setInteractiveTerminal(t)
	pathLog := filepath.Join(t.TempDir(), "path")
	t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "Pull title\n\nPull details\n", 0))
	service := &testPullCreateService{}
	command := newPRCreateCommand(service)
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
	command := newPRCreateCommand(service)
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
	command := newPRCreateCommand(service)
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

func TestPullCreateBodyWithoutTitleDoesNotOpenEditor(t *testing.T) {
	command := newPRCreateCommand(nil)
	command.SetArgs([]string{"--body", "Pull details"})
	command.SetErr(io.Discard)
	err := command.Execute()
	if err == nil || err.Error() != "provide --title or --fill when --body or --body-file is used" {
		t.Fatalf("Execute() error = %v", err)
	}
}

func TestPullCreateFillDoesNotOpenEditor(t *testing.T) {
	t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
	service := &testPullCreateService{}
	command := newPRCreateCommand(service)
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
			command := newPRCreateCommand(service)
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
	command := newPRCreateCommand(service)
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
	partial *app.PRCreateResult
	input   app.CreatePullInput
}

func (service *testPullCreateService) CreatePull(_ context.Context, input app.CreatePullInput) (*app.PRCreateResult, error) {
	service.input = input
	if service.createError != nil {
		return service.partial, service.createError
	}
	return &app.PRCreateResult{PatchStatus: app.PatchSubmitted, URI: "at://did:plc:owner/sh.tangled.repo.pull/123", Base: "main", Head: "feature"}, nil
}

func (*testPullCreateService) TargetFromCWD(context.Context) (app.Target, error) {
	return app.Target{Handle: "alice.example", Repo: "project"}, nil
}

func TestPullCreateResolvesImagesFromBodyFileDirectory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "body.md")
	body := "Before ![screen](screen.png) after"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	service := &testPullCreateService{}
	command := newPRCreateCommand(service)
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
		command := newPRCreateCommand(service)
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
		command := newPRCreateCommand(service)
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
		command := newPRCreateCommand(service)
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
		command := newPRCreateCommand(service)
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
