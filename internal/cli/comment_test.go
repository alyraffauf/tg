package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type fakeCommentManageService struct {
	viewResult   *app.CommentViewResult
	viewErr      error
	editResult   *app.UpdatedRecordResult
	editErr      error
	deleteResult *app.CommentDeleteResult
	deleteErr    error

	lastTarget      app.Target
	lastViewRef     string
	viewCalls       int
	lastEditInput   app.EditCommentInput
	editCalls       int
	lastDeleteInput app.DeleteCommentInput
	deleteCalls     int
}

func (f *fakeCommentManageService) TargetFromCWD(context.Context) (app.Target, error) {
	return app.Target{Handle: "cwd.example", Repo: "project"}, nil
}

func (f *fakeCommentManageService) ViewComment(_ context.Context, target app.Target, ref string) (*app.CommentViewResult, error) {
	f.viewCalls++
	f.lastTarget = target
	f.lastViewRef = ref
	if f.viewErr != nil {
		return nil, f.viewErr
	}
	if f.viewResult != nil {
		return f.viewResult, nil
	}
	return &app.CommentViewResult{
		Rkey:         "c1",
		URI:          "at://did:plc:repo/org.tangled.feed.comment/c1",
		CID:          "bafyold",
		SubjectURI:   "at://did:plc:repo/org.tangled.track.ticket/7",
		SubjectRkey:  "7",
		SubjectKind:  "pull",
		SubjectTitle: "Improve comments",
		Author:       app.Author{DID: "did:plc:alice", Handle: "alice.example"},
		Body:         "Original comment body",
		ReplyTo:      "at://did:plc:repo/org.tangled.feed.comment/p1",
		Commit:       "abcdef1234567890abcdef1234567890abcdef12",
		CreatedAt:    "2026-10-02T00:00:00Z",
	}, nil
}

func (f *fakeCommentManageService) EditComment(_ context.Context, input app.EditCommentInput) (*app.UpdatedRecordResult, error) {
	f.editCalls++
	f.lastTarget = input.Target
	f.lastEditInput = input
	if f.editErr != nil {
		return nil, f.editErr
	}
	if f.editResult != nil {
		return f.editResult, nil
	}
	return &app.UpdatedRecordResult{
		Rkey: "c1",
		URI:  "at://did:plc:repo/org.tangled.feed.comment/c1",
		CID:  "bafynew",
	}, nil
}

func (f *fakeCommentManageService) DeleteComment(_ context.Context, input app.DeleteCommentInput) (*app.CommentDeleteResult, error) {
	f.deleteCalls++
	f.lastTarget = input.Target
	f.lastDeleteInput = input
	if f.deleteErr != nil {
		return nil, f.deleteErr
	}
	if f.deleteResult != nil {
		return f.deleteResult, nil
	}
	return &app.CommentDeleteResult{
		Rkey: "c1",
		URI:  "at://did:plc:repo/org.tangled.feed.comment/c1",
	}, nil
}

func wrapCommentTestCommand(sub *cobra.Command) *cobra.Command {
	root := &cobra.Command{Use: "tg"}
	root.PersistentFlags().Bool("json", false, "")
	root.PersistentFlags().Bool("markdown", false, "")
	root.AddCommand(sub)
	return root
}

func TestCommentCommandRegisteredOnRoot(t *testing.T) {
	root := NewRoot(&app.Service{})
	for _, path := range [][]string{
		{"comment", "view"},
		{"comment", "edit"},
		{"comment", "delete"},
		{"comment", "rm"},
	} {
		if _, _, err := root.Find(path); err != nil {
			t.Fatalf("root.Find(%v) error = %v", path, err)
		}
	}
}

func TestCommentViewOutputsHumanMarkdownJSONAndSanitizes(t *testing.T) {
	service := &fakeCommentManageService{
		viewResult: &app.CommentViewResult{
			Rkey:         "c1",
			URI:          "at://did:plc:repo/org.tangled.feed.comment/c1",
			CID:          "bafyold",
			SubjectURI:   "at://did:plc:repo/org.tangled.track.ticket/7",
			SubjectRkey:  "7",
			SubjectKind:  "pull",
			SubjectTitle: "Title \x1b[31mred\x1b[0m",
			Author:       app.Author{DID: "did:plc:alice", Handle: "alice.example"},
			Body:         "Looks good\x07!",
			ReplyTo:      "at://did:plc:repo/org.tangled.feed.comment/p1",
			Commit:       "abcdef1234567890abcdef1234567890abcdef12",
			CreatedAt:    "2026-10-02T00:00:00Z",
		},
	}

	// Plain output with AT-URI (no --repo needed, does not call CWD).
	var out bytes.Buffer
	cmd := wrapCommentTestCommand(newCommentViewCommand(service))
	cmd.SetArgs([]string{"view", "at://did:plc:repo/org.tangled.feed.comment/c1"})
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("view plain error = %v", err)
	}
	if service.lastTarget.RepoDID != "did:plc:repo" {
		t.Fatalf("target = %+v", service.lastTarget)
	}
	if strings.ContainsAny(out.String(), "\x1b\x07") {
		t.Fatalf("plain output retained control chars: %q", out.String())
	}
	for _, want := range []string{"Pull Request:", "#7 Title red", "Reply To:", "p1", "Commit:", "abcdef1", "Looks good!"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("plain output missing %q:\n%s", want, out.String())
		}
	}

	// Markdown output.
	out.Reset()
	cmd = wrapCommentTestCommand(newCommentViewCommand(service))
	cmd.SetArgs([]string{"view", "--markdown", "c1", "--repo", "alice.example/repo"})
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("view markdown error = %v", err)
	}
	for _, want := range []string{"# Comment (`#c1`)", "**Pull Request:** `#7`", "**Reply To:** `p1`", "**Commit:** `abcdef1`", "**CID:** `bafyold`"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("markdown output missing %q:\n%s", want, out.String())
		}
	}

	// JSON output.
	out.Reset()
	cmd = wrapCommentTestCommand(newCommentViewCommand(service))
	cmd.SetArgs([]string{"view", "--json", "c1"})
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("view json error = %v", err)
	}
	var decoded app.CommentViewResult
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out.String())
	}
	if decoded.Rkey != "c1" || decoded.SubjectKind != "pull" {
		t.Fatalf("decoded = %+v", decoded)
	}
}

func TestCommentEditFlagsAttachmentsAndExclusivity(t *testing.T) {
	dir := t.TempDir()
	bodyPath := filepath.Join(dir, "edited.md")
	if err := os.WriteFile(bodyPath, []byte("Body from file"), 0o600); err != nil {
		t.Fatal(err)
	}

	service := &fakeCommentManageService{}
	var out bytes.Buffer
	cmd := wrapCommentTestCommand(newCommentEditCommand(service))
	cmd.SetArgs([]string{
		"edit", "c1",
		"--repo", "alice.example/repo",
		"--body-file", bodyPath,
		"--attach", "/tmp/a.png",
		"--attach", "/tmp/b.mp4",
		"--revision", "abcdef1234567890abcdef1234567890abcdef12",
		"--expected-cid", "bafyold",
	})
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("edit error = %v", err)
	}
	if service.lastEditInput.Body == nil || *service.lastEditInput.Body != "Body from file" {
		t.Fatalf("body = %v", service.lastEditInput.Body)
	}
	if service.lastEditInput.ImageDir != dir {
		t.Fatalf("imageDir = %q, want %q", service.lastEditInput.ImageDir, dir)
	}
	if !slices.Equal(service.lastEditInput.Attachments, []string{"/tmp/a.png", "/tmp/b.mp4"}) {
		t.Fatalf("attachments = %v", service.lastEditInput.Attachments)
	}
	if service.lastEditInput.Revision != "abcdef1234567890abcdef1234567890abcdef12" || service.lastEditInput.ExpectedCID != "bafyold" {
		t.Fatalf("input = %+v", service.lastEditInput)
	}
	if !strings.Contains(out.String(), "Updated comment at://did:plc:repo/org.tangled.feed.comment/c1") {
		t.Fatalf("stdout = %q", out.String())
	}

	// Mutually exclusive --revision and --unpin.
	cmd = wrapCommentTestCommand(newCommentEditCommand(service))
	cmd.SetArgs([]string{"edit", "c1", "--revision", "HEAD", "--unpin"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "revision") {
		t.Fatalf("expected conflict error, got %v", err)
	}
}

func TestCommentEditEditorFlow(t *testing.T) {
	setInteractiveTerminal(t)
	t.Run("edits current body and removes draft on success", func(t *testing.T) {
		pathLog := filepath.Join(t.TempDir(), "path")
		t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "Edited in editor\n", 0))
		service := &fakeCommentManageService{}
		cmd := wrapCommentTestCommand(newCommentEditCommand(service))
		cmd.SetArgs([]string{"edit", "c1", "--repo", "alice.example/repo"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.editCalls != 1 || service.lastEditInput.Body == nil || *service.lastEditInput.Body != "Edited in editor" {
			t.Fatalf("edit input = %+v", service.lastEditInput)
		}
		if service.lastEditInput.ExpectedCID != "bafyold" {
			t.Fatalf("expected CID from ViewComment, got %q", service.lastEditInput.ExpectedCID)
		}
		assertDraftRemoved(t, pathLog)
	})

	t.Run("skips write when unchanged", func(t *testing.T) {
		pathLog := filepath.Join(t.TempDir(), "path")
		// Script that leaves the pre-populated draft untouched.
		script := filepath.Join(t.TempDir(), "noop-editor.sh")
		if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf '%s' \"$1\" > "+shellQuote(pathLog)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("EDITOR", "sh "+script)
		service := &fakeCommentManageService{}
		var stderr bytes.Buffer
		cmd := wrapCommentTestCommand(newCommentEditCommand(service))
		cmd.SetArgs([]string{"edit", "c1", "--repo", "alice.example/repo"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(&stderr)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.editCalls != 0 {
			t.Fatalf("unchanged draft still called EditComment")
		}
		if !strings.Contains(stderr.String(), "Comment unchanged.") {
			t.Fatalf("stderr = %q", stderr.String())
		}
		assertDraftRemoved(t, pathLog)
	})

	t.Run("does not truncate body containing fixed sentinel", func(t *testing.T) {
		pathLog := filepath.Join(t.TempDir(), "path")
		script := filepath.Join(t.TempDir(), "noop-editor.sh")
		if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf '%s' \"$1\" > "+shellQuote(pathLog)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("EDITOR", "sh "+script)
		bodyWithSentinel := "Before\n" + commentDraftSentinel + "\nAfter"
		service := &fakeCommentManageService{
			viewResult: &app.CommentViewResult{
				Rkey: "c1",
				URI:  "at://did:plc:repo/org.tangled.feed.comment/c1",
				CID:  "bafyold",
				Body: bodyWithSentinel,
			},
		}
		var stderr bytes.Buffer
		cmd := wrapCommentTestCommand(newCommentEditCommand(service))
		cmd.SetArgs([]string{"edit", "c1", "--repo", "alice.example/repo"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(&stderr)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.editCalls != 0 || !strings.Contains(stderr.String(), "Comment unchanged.") {
			t.Fatalf("sentinel in existing body caused truncation/edit: editCalls=%d input=%+v stderr=%q", service.editCalls, service.lastEditInput, stderr.String())
		}
		assertDraftRemoved(t, pathLog)
	})

	t.Run("cancels when cleared", func(t *testing.T) {
		pathLog := filepath.Join(t.TempDir(), "path")
		t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "\n", 0))
		service := &fakeCommentManageService{}
		var stderr bytes.Buffer
		cmd := wrapCommentTestCommand(newCommentEditCommand(service))
		cmd.SetArgs([]string{"edit", "c1", "--repo", "alice.example/repo"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(&stderr)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.editCalls != 0 || !strings.Contains(stderr.String(), "Comment edit canceled.") {
			t.Fatalf("editCalls=%d stderr=%q", service.editCalls, stderr.String())
		}
		assertDraftRemoved(t, pathLog)
	})

	t.Run("retains draft when submission fails", func(t *testing.T) {
		pathLog := filepath.Join(t.TempDir(), "path")
		t.Setenv("EDITOR", writeDraftEditor(t, pathLog, "Failed update\n", 0))
		service := &fakeCommentManageService{editErr: errors.New("knot offline")}
		cmd := wrapCommentTestCommand(newCommentEditCommand(service))
		cmd.SetArgs([]string{"edit", "c1", "--repo", "alice.example/repo"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "knot offline; draft saved to") {
			t.Fatalf("Execute() error = %v", err)
		}
		assertDraftRetained(t, pathLog)
	})
}

func TestCommentDeleteCommandAndOutputs(t *testing.T) {
	service := &fakeCommentManageService{
		deleteResult: &app.CommentDeleteResult{
			Rkey:     "c1",
			URI:      "at://did:plc:repo/org.tangled.feed.comment/c1",
			Warnings: []string{"Bobbin pending"},
		},
	}

	var stdout, stderr bytes.Buffer
	cmd := wrapCommentTestCommand(newCommentDeleteCommand(service))
	cmd.SetArgs([]string{"rm", "https://tangled.org/alice.example/repo/issues/42#comment-c1", "--expected-cid", "bafyold"})
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("delete error = %v", err)
	}
	if service.lastTarget != (app.Target{Handle: "alice.example", Repo: "repo"}) || service.lastDeleteInput.ExpectedCID != "bafyold" {
		t.Fatalf("delete input = %+v", service.lastDeleteInput)
	}
	if !strings.Contains(stdout.String(), "Deleted comment c1") || !strings.Contains(stderr.String(), "Bobbin pending") {
		t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
	}

	stdout.Reset()
	cmd = wrapCommentTestCommand(newCommentDeleteCommand(service))
	cmd.SetArgs([]string{"delete", "--markdown", "c1", "--repo", "alice.example/repo"})
	cmd.SetOut(&stdout)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("delete markdown error = %v", err)
	}
	if !strings.Contains(stdout.String(), "**Deleted:** `c1`") || !strings.Contains(stdout.String(), "**URI:** `at://did:plc:repo/org.tangled.feed.comment/c1`") {
		t.Fatalf("markdown = %q", stdout.String())
	}
}

func TestCommentEditAndDeleteTemplatePreflightAndWriteMetadata(t *testing.T) {
	t.Run("comment edit preflight blocks mutation and editor, valid template renders comment metadata", func(t *testing.T) {
		svc := &fakeCommentManageService{}
		if _, err := executeTemplateTestCmd(newCommentEditCommand(svc), []string{"-R", "aly.gg/tg", "-T", "bogus_field", "--body", "Updated", "c1"}); err == nil || !strings.Contains(err.Error(), "bogus_field") {
			t.Fatalf("comment edit bad -T error = %v, want bogus_field", err)
		}
		if svc.editCalls != 0 || svc.viewCalls != 0 {
			t.Fatalf("calls after bad -T = (edit=%d, view=%d), want (0, 0)", svc.editCalls, svc.viewCalls)
		}

		if _, err := executeTemplateTestCmd(newCommentEditCommand(svc), []string{"-R", "aly.gg/tg", "-T", "bogus_field", "c1"}); err == nil || !strings.Contains(err.Error(), "bogus_field") {
			t.Fatalf("comment edit editor-mode bad -T error = %v, want bogus_field", err)
		}
		if svc.editCalls != 0 || svc.viewCalls != 0 {
			t.Fatalf("editor-mode calls after bad -T = (edit=%d, view=%d), want (0, 0)", svc.editCalls, svc.viewCalls)
		}

		out, err := executeTemplateTestCmd(newCommentEditCommand(svc), []string{"-R", "aly.gg/tg", "-T", `kind ++ "|" ++ action ++ "|" ++ repo ++ "|" ++ id.key()`, "--body", "Updated", "c1"})
		if err != nil || svc.editCalls != 1 || out != "comment|updated|aly.gg/tg|c1\n" {
			t.Fatalf("comment edit valid -T = (out=%q, calls=%d, err=%v)", out, svc.editCalls, err)
		}
	})

	t.Run("comment delete preflight blocks mutation, valid template renders CommentDeleteResult metadata", func(t *testing.T) {
		svc := &fakeCommentManageService{}
		if _, err := executeTemplateTestCmd(newCommentDeleteCommand(svc), []string{"-R", "aly.gg/tg", "-T", "bogus_field", "c1"}); err == nil || !strings.Contains(err.Error(), "bogus_field") {
			t.Fatalf("comment delete bad -T error = %v, want bogus_field", err)
		}
		if svc.deleteCalls != 0 {
			t.Fatalf("DeleteComment calls after bad -T = %d, want 0", svc.deleteCalls)
		}

		out, err := executeTemplateTestCmd(newCommentDeleteCommand(svc), []string{"-R", "aly.gg/tg", "-T", `kind ++ "|" ++ action ++ "|" ++ repo ++ "|" ++ id.key() ++ "|" ++ uri`, "c1"})
		want := "comment|deleted|aly.gg/tg|c1|at://did:plc:repo/org.tangled.feed.comment/c1\n"
		if err != nil || svc.deleteCalls != 1 || out != want {
			t.Fatalf("comment delete valid -T = (out=%q, calls=%d, err=%v), want %q", out, svc.deleteCalls, err, want)
		}
	})
}
