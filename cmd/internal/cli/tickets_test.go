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
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/commands"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

type fakeCommentManageService struct {
	viewResult   *backend.CommentViewResult
	viewErr      error
	editResult   *backend.UpdatedRecordResult
	editErr      error
	deleteResult *backend.CommentDeleteResult
	deleteErr    error

	lastTarget      backend.Target
	lastViewRef     string
	viewCalls       int
	lastEditInput   app.EditCommentInput
	editCalls       int
	lastDeleteInput app.DeleteCommentInput
	deleteCalls     int
}

func (f *fakeCommentManageService) TargetFromCWD(context.Context) (backend.Target, error) {
	return backend.Target{Handle: "cwd.example", Repo: "project"}, nil
}

func (f *fakeCommentManageService) ViewComment(_ context.Context, target backend.Target, ref string) (*backend.CommentViewResult, error) {
	f.viewCalls++
	f.lastTarget = target
	f.lastViewRef = ref
	if f.viewErr != nil {
		return nil, f.viewErr
	}
	if f.viewResult != nil {
		return f.viewResult, nil
	}
	return &backend.CommentViewResult{
		Rkey:         "c1",
		URI:          "at://did:plc:repo/org.tangled.feed.comment/c1",
		CID:          "bafyold",
		SubjectURI:   "at://did:plc:repo/org.tangled.track.ticket/7",
		SubjectRkey:  "7",
		SubjectKind:  "pull",
		SubjectTitle: "Improve comments",
		Author:       backend.Author{DID: "did:plc:alice", Handle: "alice.example"},
		Body:         "Original comment body",
		ReplyTo:      "at://did:plc:repo/org.tangled.feed.comment/p1",
		Commit:       "abcdef1234567890abcdef1234567890abcdef12",
		CreatedAt:    "2026-10-02T00:00:00Z",
	}, nil
}

func (f *fakeCommentManageService) EditComment(_ context.Context, input app.EditCommentInput) (*backend.UpdatedRecordResult, error) {
	f.editCalls++
	f.lastTarget = input.Target
	f.lastEditInput = input
	if f.editErr != nil {
		return nil, f.editErr
	}
	if f.editResult != nil {
		return f.editResult, nil
	}
	return &backend.UpdatedRecordResult{
		Rkey: "c1",
		URI:  "at://did:plc:repo/org.tangled.feed.comment/c1",
		CID:  "bafynew",
	}, nil
}

func (f *fakeCommentManageService) DeleteComment(_ context.Context, input app.DeleteCommentInput) (*backend.CommentDeleteResult, error) {
	f.deleteCalls++
	f.lastTarget = input.Target
	f.lastDeleteInput = input
	if f.deleteErr != nil {
		return nil, f.deleteErr
	}
	if f.deleteResult != nil {
		return f.deleteResult, nil
	}
	return &backend.CommentDeleteResult{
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
		viewResult: &backend.CommentViewResult{
			Rkey:         "c1",
			URI:          "at://did:plc:repo/org.tangled.feed.comment/c1",
			CID:          "bafyold",
			SubjectURI:   "at://did:plc:repo/org.tangled.track.ticket/7",
			SubjectRkey:  "7",
			SubjectKind:  "pull",
			SubjectTitle: "Title \x1b[31mred\x1b[0m",
			Author:       backend.Author{DID: "did:plc:alice", Handle: "alice.example"},
			Body:         "Looks good\x07!",
			ReplyTo:      "at://did:plc:repo/org.tangled.feed.comment/p1",
			Commit:       "abcdef1234567890abcdef1234567890abcdef12",
			CreatedAt:    "2026-10-02T00:00:00Z",
		},
	}

	// Plain output with AT-URI (no --repo needed, does not call CWD).
	var out bytes.Buffer
	cmd := wrapCommentTestCommand(commands.NewCommentViewCommand(service))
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
	cmd = wrapCommentTestCommand(commands.NewCommentViewCommand(service))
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
	cmd = wrapCommentTestCommand(commands.NewCommentViewCommand(service))
	cmd.SetArgs([]string{"view", "--json", "c1"})
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("view json error = %v", err)
	}
	var decoded backend.CommentViewResult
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
	cmd := wrapCommentTestCommand(commands.NewCommentEditCommand(service))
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
	cmd = wrapCommentTestCommand(commands.NewCommentEditCommand(service))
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
		cmd := wrapCommentTestCommand(commands.NewCommentEditCommand(service))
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
		cmd := wrapCommentTestCommand(commands.NewCommentEditCommand(service))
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
		bodyWithSentinel := "Before\n" + commands.CommentDraftSentinel + "\nAfter"
		service := &fakeCommentManageService{
			viewResult: &backend.CommentViewResult{
				Rkey: "c1",
				URI:  "at://did:plc:repo/org.tangled.feed.comment/c1",
				CID:  "bafyold",
				Body: bodyWithSentinel,
			},
		}
		var stderr bytes.Buffer
		cmd := wrapCommentTestCommand(commands.NewCommentEditCommand(service))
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
		cmd := wrapCommentTestCommand(commands.NewCommentEditCommand(service))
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
		cmd := wrapCommentTestCommand(commands.NewCommentEditCommand(service))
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
		deleteResult: &backend.CommentDeleteResult{
			Rkey:     "c1",
			URI:      "at://did:plc:repo/org.tangled.feed.comment/c1",
			Warnings: []string{"Bobbin pending"},
		},
	}

	var stdout, stderr bytes.Buffer
	cmd := wrapCommentTestCommand(commands.NewCommentDeleteCommand(service))
	cmd.SetArgs([]string{"rm", "https://tangled.org/alice.example/repo/issues/42#comment-c1", "--expected-cid", "bafyold"})
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("delete error = %v", err)
	}
	if service.lastTarget != (backend.Target{Handle: "alice.example", Repo: "repo"}) || service.lastDeleteInput.ExpectedCID != "bafyold" {
		t.Fatalf("delete input = %+v", service.lastDeleteInput)
	}
	if !strings.Contains(stdout.String(), "Deleted comment c1") || !strings.Contains(stderr.String(), "Bobbin pending") {
		t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
	}

	stdout.Reset()
	cmd = wrapCommentTestCommand(commands.NewCommentDeleteCommand(service))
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
		if _, err := executeTemplateTestCmd(commands.NewCommentEditCommand(svc), []string{"-R", "aly.gg/tg", "-T", "bogus_field", "--body", "Updated", "c1"}); err == nil || !strings.Contains(err.Error(), "bogus_field") {
			t.Fatalf("comment edit bad -T error = %v, want bogus_field", err)
		}
		if svc.editCalls != 0 || svc.viewCalls != 0 {
			t.Fatalf("calls after bad -T = (edit=%d, view=%d), want (0, 0)", svc.editCalls, svc.viewCalls)
		}

		if _, err := executeTemplateTestCmd(commands.NewCommentEditCommand(svc), []string{"-R", "aly.gg/tg", "-T", "bogus_field", "c1"}); err == nil || !strings.Contains(err.Error(), "bogus_field") {
			t.Fatalf("comment edit editor-mode bad -T error = %v, want bogus_field", err)
		}
		if svc.editCalls != 0 || svc.viewCalls != 0 {
			t.Fatalf("editor-mode calls after bad -T = (edit=%d, view=%d), want (0, 0)", svc.editCalls, svc.viewCalls)
		}

		out, err := executeTemplateTestCmd(commands.NewCommentEditCommand(svc), []string{"-R", "aly.gg/tg", "-T", `kind ++ "|" ++ action ++ "|" ++ repo ++ "|" ++ id.key()`, "--body", "Updated", "c1"})
		if err != nil || svc.editCalls != 1 || out != "comment|updated|aly.gg/tg|c1\n" {
			t.Fatalf("comment edit valid -T = (out=%q, calls=%d, err=%v)", out, svc.editCalls, err)
		}
	})

	t.Run("comment delete preflight blocks mutation, valid template renders CommentDeleteResult metadata", func(t *testing.T) {
		svc := &fakeCommentManageService{}
		if _, err := executeTemplateTestCmd(commands.NewCommentDeleteCommand(svc), []string{"-R", "aly.gg/tg", "-T", "bogus_field", "c1"}); err == nil || !strings.Contains(err.Error(), "bogus_field") {
			t.Fatalf("comment delete bad -T error = %v, want bogus_field", err)
		}
		if svc.deleteCalls != 0 {
			t.Fatalf("DeleteComment calls after bad -T = %d, want 0", svc.deleteCalls)
		}

		out, err := executeTemplateTestCmd(commands.NewCommentDeleteCommand(svc), []string{"-R", "aly.gg/tg", "-T", `kind ++ "|" ++ action ++ "|" ++ repo ++ "|" ++ id.key() ++ "|" ++ uri`, "c1"})
		want := "comment|deleted|aly.gg/tg|c1|at://did:plc:repo/org.tangled.feed.comment/c1\n"
		if err != nil || svc.deleteCalls != 1 || out != want {
			t.Fatalf("comment delete valid -T = (out=%q, calls=%d, err=%v), want %q", out, svc.deleteCalls, err, want)
		}
	})
}

type testReactionService struct {
	cwdTarget    backend.Target
	cwdErr       error
	cwdCalls     int
	createCalls  int
	createTarget backend.Target
	createInput  app.CreateReactionInput
	createRes    *backend.ReactionCreateResult
	createErr    error
	deleteCalls  int
	deleteTarget backend.Target
	deleteInput  app.DeleteReactionInput
	deleteRes    *backend.ReactionDeleteResult
	deleteErr    error
}

func (s *testReactionService) TargetFromCWD(context.Context) (backend.Target, error) {
	s.cwdCalls++
	return s.cwdTarget, s.cwdErr
}

func (s *testReactionService) CreateReaction(_ context.Context, target backend.Target, input app.CreateReactionInput) (*backend.ReactionCreateResult, error) {
	s.createCalls++
	s.createTarget = target
	s.createInput = input
	return s.createRes, s.createErr
}

func (s *testReactionService) DeleteReaction(_ context.Context, target backend.Target, input app.DeleteReactionInput) (*backend.ReactionDeleteResult, error) {
	s.deleteCalls++
	s.deleteTarget = target
	s.deleteInput = input
	return s.deleteRes, s.deleteErr
}

func TestReactionCreateCommandOutputsAndTargetResolution(t *testing.T) {
	svc := &testReactionService{
		cwdTarget: backend.Target{Handle: "alice.test", Repo: "demo"},
		createRes: &backend.ReactionCreateResult{
			Rkey:     "rx1",
			URI:      "at://did:plc:repo/org.tangled.feed.reaction/rx1",
			CID:      "bafycid",
			Subject:  "at://did:plc:repo/org.tangled.track.ticket/42",
			Reaction: "🚀",
			Warnings: []string{"Bobbin pending"},
		},
	}

	// Human output + CWD detection + warning on stderr.
	var stdout, stderr bytes.Buffer
	cmd := commands.NewReactionCreateCommand(svc)
	cmd.Flags().Bool("json", false, "")
	cmd.Flags().Bool("markdown", false, "")
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"rocket", "--on", "42"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("create execute error = %v", err)
	}
	if svc.cwdCalls != 1 || svc.createTarget != svc.cwdTarget || svc.createInput.Reaction != "rocket" || svc.createInput.Ticket != "42" {
		t.Fatalf("cwdCalls=%d target=%+v input=%+v", svc.cwdCalls, svc.createTarget, svc.createInput)
	}
	if !strings.Contains(stdout.String(), "Added reaction 🚀 (at://did:plc:repo/org.tangled.feed.reaction/rx1)") {
		t.Fatalf("stdout = %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "Bobbin pending") {
		t.Fatalf("stderr = %q", stderr.String())
	}

	// AT-URI skips CWD detection and outputs JSON.
	svc.cwdErr = errors.New("should not detect CWD")
	stdout.Reset()
	stderr.Reset()
	cmdJSON := commands.NewReactionCreateCommand(svc)
	cmdJSON.Flags().Bool("json", false, "")
	cmdJSON.Flags().Bool("markdown", false, "")
	cmdJSON.SetOut(&stdout)
	cmdJSON.SetErr(&stderr)
	cmdJSON.SetArgs([]string{"--json", "👍", "--on-comment", "at://did:plc:repo/org.tangled.feed.comment/c1"})
	if err := cmdJSON.Execute(); err != nil {
		t.Fatalf("create --json error = %v", err)
	}
	if svc.cwdCalls != 1 || svc.createTarget != (backend.Target{}) || svc.createInput.Comment != "at://did:plc:repo/org.tangled.feed.comment/c1" {
		t.Fatalf("cwdCalls=%d target=%+v input=%+v", svc.cwdCalls, svc.createTarget, svc.createInput)
	}
	var decoded backend.ReactionCreateResult
	if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
		t.Fatalf("json decode error = %v\n%s", err, stdout.String())
	}
	if decoded.Rkey != "rx1" || decoded.Reaction != "🚀" {
		t.Fatalf("decoded = %+v", decoded)
	}

	// Markdown output.
	stdout.Reset()
	cmdMD := commands.NewReactionCreateCommand(svc)
	cmdMD.Flags().Bool("json", false, "")
	cmdMD.Flags().Bool("markdown", false, "")
	cmdMD.SetOut(&stdout)
	cmdMD.SetErr(&stderr)
	cmdMD.SetArgs([]string{"--markdown", "rocket", "--repo", "alice.test/demo", "--on", "42"})
	if err := cmdMD.Execute(); err != nil {
		t.Fatalf("create --markdown error = %v", err)
	}
	for _, want := range []string{"🚀", "`at://did:plc:repo/org.tangled.track.ticket/42`", "`rx1`"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("markdown missing %q:\n%s", want, stdout.String())
		}
	}
}

func TestReactionDeleteCommandAndAlias(t *testing.T) {
	svc := &testReactionService{
		cwdErr: errors.New("no git repo"),
		deleteRes: &backend.ReactionDeleteResult{
			Rkey: "rx1",
			URI:  "at://did:plc:repo/org.tangled.feed.reaction/rx1",
		},
	}

	root := commands.NewReactionCommand(svc)
	root.PersistentFlags().Bool("json", false, "")
	root.PersistentFlags().Bool("markdown", false, "")

	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"rm", "at://did:plc:repo/org.tangled.feed.reaction/rx1"})
	if err := root.Execute(); err != nil {
		t.Fatalf("rm execute error = %v", err)
	}
	if svc.cwdCalls != 0 || svc.deleteTarget != (backend.Target{}) || svc.deleteInput.Reaction != "at://did:plc:repo/org.tangled.feed.reaction/rx1" {
		t.Fatalf("cwdCalls=%d target=%+v input=%+v", svc.cwdCalls, svc.deleteTarget, svc.deleteInput)
	}
	if !strings.Contains(stdout.String(), "Deleted reaction at://did:plc:repo/org.tangled.feed.reaction/rx1") {
		t.Fatalf("stdout = %q", stdout.String())
	}

	// Delete by emoji + --on with explicit --repo and --markdown.
	stdout.Reset()
	root.SetArgs([]string{"delete", "--markdown", "--repo", "alice.test/demo", "--on", "42", "rocket"})
	if err := root.Execute(); err != nil {
		t.Fatalf("delete --markdown error = %v", err)
	}
	if svc.deleteTarget != (backend.Target{Handle: "alice.test", Repo: "demo"}) || svc.deleteInput.Ticket != "42" || svc.deleteInput.Reaction != "rocket" {
		t.Fatalf("target=%+v input=%+v", svc.deleteTarget, svc.deleteInput)
	}
	if !strings.Contains(stdout.String(), "`rx1`") || !strings.Contains(stdout.String(), "`at://did:plc:repo/org.tangled.feed.reaction/rx1`") {
		t.Fatalf("markdown = %q", stdout.String())
	}
}

func TestReactionFlagValidation(t *testing.T) {
	root := NewRoot(&app.Service{})
	cmd, _, err := root.Find([]string{"reaction", "create"})
	if err != nil {
		t.Fatalf("find reaction create: %v", err)
	}
	if !strings.Contains(cmd.Long, "thumbs_up") || !strings.Contains(cmd.Long, "rocket") {
		t.Fatalf("help missing reaction table:\n%s", cmd.Long)
	}

	// Missing both --on and --on-comment.
	var errOut bytes.Buffer
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&errOut)
	root.SetArgs([]string{"reaction", "create", "rocket"})
	if err := root.Execute(); err == nil {
		t.Fatal("expected error when neither --on nor --on-comment is provided")
	}

	// Both --on and --on-comment on delete.
	root2 := NewRoot(&app.Service{})
	root2.SetOut(&bytes.Buffer{})
	root2.SetErr(&bytes.Buffer{})
	root2.SetArgs([]string{"reaction", "delete", "rocket", "--on", "42", "--on-comment", "c1"})
	if err := root2.Execute(); err == nil {
		t.Fatal("expected error when both --on and --on-comment are provided")
	}

	// Explicitly supplied blank --on / --on-comment must fail without calling DeleteReaction or CreateReaction.
	svc := &testReactionService{
		cwdTarget: backend.Target{Handle: "alice.test", Repo: "demo"},
		createRes: &backend.ReactionCreateResult{Rkey: "rx1", URI: "at://did:plc:repo/org.tangled.feed.reaction/rx1", Reaction: "🚀"},
		deleteRes: &backend.ReactionDeleteResult{Rkey: "rx1", URI: "at://did:plc:repo/org.tangled.feed.reaction/rx1"},
	}
	for _, argv := range [][]string{
		{"delete", "rx1", "--repo", "alice.test/demo", "--on", ""},
		{"delete", "rx1", "--repo", "alice.test/demo", "--on", "   "},
		{"delete", "rx1", "--repo", "alice.test/demo", "--on-comment", ""},
		{"create", "rocket", "--repo", "alice.test/demo", "--on", ""},
		{"create", "rocket", "--repo", "alice.test/demo", "--on-comment", "   "},
	} {
		rxRoot := commands.NewReactionCommand(svc)
		rxRoot.PersistentFlags().Bool("json", false, "")
		rxRoot.PersistentFlags().Bool("markdown", false, "")
		rxRoot.SetOut(&bytes.Buffer{})
		rxRoot.SetErr(&bytes.Buffer{})
		rxRoot.SetArgs(argv)
		if err := rxRoot.Execute(); err == nil {
			t.Fatalf("args %v succeeded, want blank target error", argv)
		}
	}
	if svc.createInput != (app.CreateReactionInput{}) || svc.deleteInput != (app.DeleteReactionInput{}) {
		t.Fatalf("blank target flags dispatched mutation: create=%+v delete=%+v", svc.createInput, svc.deleteInput)
	}
}

func TestReactionPreflightDynamicTemplate(t *testing.T) {
	defaultCfg := termui.TemplateConfig{Default: "default"}
	svc := &testReactionService{
		cwdErr: errors.New("should not resolve CWD before template preflight"),
		createRes: &backend.ReactionCreateResult{
			Rkey:     "rx1",
			URI:      "at://did:plc:repo/org.tangled.feed.reaction/rx1",
			CID:      "bafycid",
			Subject:  "at://did:plc:repo/org.tangled.track.ticket/42",
			Reaction: "🚀",
		},
		deleteRes: &backend.ReactionDeleteResult{
			Rkey: "rx1",
			URI:  "at://did:plc:repo/org.tangled.feed.reaction/rx1",
		},
	}

	if _, err := runTestSubcommand(t, commands.NewReactionCreateCommand(svc), defaultCfg, "rocket", "--repo", "alice.test/demo", "--on", "42", "-T", "typo_field"); err == nil || !strings.Contains(err.Error(), "typo_field") {
		t.Fatalf("reaction create invalid -T err = %v, want unknown field error", err)
	}
	if _, err := runTestSubcommand(t, commands.NewReactionDeleteCommand(svc), defaultCfg, "rx1", "--repo", "alice.test/demo", "-T", "typo_field"); err == nil || !strings.Contains(err.Error(), "typo_field") {
		t.Fatalf("reaction delete invalid -T err = %v, want unknown field error", err)
	}
	if _, err := runTestSubcommand(t, commands.NewReactionDeleteCommand(svc), defaultCfg, "rocket", "--repo", "alice.test/demo", "--on", "42", "-T", "typo_field"); err == nil || !strings.Contains(err.Error(), "typo_field") {
		t.Fatalf("reaction delete by emoji invalid -T err = %v, want unknown field error", err)
	}
	if svc.cwdCalls != 0 || svc.createCalls != 0 || svc.deleteCalls != 0 {
		t.Fatalf("invalid -T dispatched service calls: cwd=%d create=%d delete=%d", svc.cwdCalls, svc.createCalls, svc.deleteCalls)
	}

	out, err := runTestSubcommand(t, commands.NewReactionCreateCommand(svc), defaultCfg, "rocket", "--repo", "alice.test/demo", "--on", "42", "-T", "reaction")
	if err != nil {
		t.Fatalf("reaction create valid -T err = %v", err)
	}
	if svc.createCalls != 1 || strings.TrimSpace(out) != "🚀" {
		t.Fatalf("createCalls=%d out=%q", svc.createCalls, out)
	}
	out, err = runTestSubcommand(t, commands.NewReactionDeleteCommand(svc), defaultCfg, "rx1", "--repo", "alice.test/demo", "-T", "rkey")
	if err != nil {
		t.Fatalf("reaction delete valid -T err = %v", err)
	}
	if svc.deleteCalls != 1 || strings.TrimSpace(out) != "rx1" {
		t.Fatalf("deleteCalls=%d out=%q", svc.deleteCalls, out)
	}
}

func TestRootRegistersLabelSubcommands(t *testing.T) {
	root := NewRoot(&app.Service{})
	for _, path := range [][]string{
		{"label"},
		{"label", "list"},
		{"label", "create"},
		{"label", "edit"},
		{"label", "delete"},
	} {
		cmd, _, err := root.Find(path)
		if err != nil || cmd == nil {
			t.Fatalf("find %v: cmd=%v err=%v", path, cmd, err)
		}
	}
}

type labelEditRecorder struct {
	view        *backend.ViewResult
	target      backend.Target
	rkey        string
	title, body *string
	attachments []string
	labels      backend.LabelEditInput
	expectedCID []string
	cwdCalls    int
	calls       int
}

func (recorder *labelEditRecorder) TargetFromCWD(context.Context) (backend.Target, error) {
	recorder.cwdCalls++
	return backend.Target{Handle: "alice.test", Repo: "project"}, nil
}

func (recorder *labelEditRecorder) ViewIssue(context.Context, backend.Target, string, ...app.ViewOptions) (*backend.ViewResult, error) {
	if recorder.view != nil {
		return recorder.view, nil
	}
	return &backend.ViewResult{Rkey: "ticket", CID: "snapshot-cid", Title: "Current title", Body: "Current body"}, nil
}

func (recorder *labelEditRecorder) ViewPull(ctx context.Context, target backend.Target, rkey string, opts ...app.ViewOptions) (*backend.ViewResult, error) {
	return recorder.ViewIssue(ctx, target, rkey, opts...)
}

func (recorder *labelEditRecorder) EditIssue(_ context.Context, input app.EditTicketInput) (*backend.UpdatedRecordResult, error) {
	recorder.calls++
	recorder.target, recorder.rkey, recorder.title, recorder.body = input.Target, input.Rkey, input.Title, input.Body
	recorder.attachments = input.Attachments
	recorder.labels, recorder.expectedCID = input.Labels, []string{input.ExpectedCID}
	return &backend.UpdatedRecordResult{Rkey: input.Rkey}, nil
}

func (recorder *labelEditRecorder) EditPull(ctx context.Context, input app.EditTicketInput) (*backend.UpdatedRecordResult, error) {
	return recorder.EditIssue(ctx, input)
}

func TestLabelOnlyEdits(t *testing.T) {
	t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
	for _, kind := range []string{"issue", "pull"} {
		for _, withText := range []bool{false, true} {
			t.Run(kind+map[bool]string{false: "/labels", true: "/labels-and-text"}[withText], func(t *testing.T) {
				recorder := &labelEditRecorder{}
				command := commands.NewIssueEditCommand(recorder)
				if kind == "pull" {
					command = commands.NewPREditCommand(recorder)
				}
				args := []string{"ticket", "--repo", "bob.test/other", "--add-label", "bug, urgent", "--add-label", "help wanted", "--remove-label", "done", "--expected-cid", "current"}
				if withText {
					args = append(args, "--title", "New title", "--body", "")
				}
				command.SetArgs(args)
				command.SetOut(io.Discard)
				command.SetErr(io.Discard)
				if err := command.Execute(); err != nil {
					t.Fatal(err)
				}
				if recorder.calls != 1 || recorder.target.Handle != "bob.test" || recorder.target.Repo != "other" {
					t.Fatalf("unexpected call: %+v", recorder)
				}
				want := backend.LabelEditInput{AddLabels: []string{"bug, urgent", "help wanted"}, RemoveLabels: []string{"done"}}
				if !reflect.DeepEqual(recorder.labels, want) {
					t.Fatalf("labels = %#v, want %#v", recorder.labels, want)
				}
				if !reflect.DeepEqual(recorder.expectedCID, []string{"current"}) {
					t.Fatalf("expected CID = %v", recorder.expectedCID)
				}
				if withText {
					if recorder.title == nil || *recorder.title != "New title" || recorder.body == nil || *recorder.body != "" {
						t.Fatal("explicit title and empty body not preserved")
					}
				} else if recorder.title != nil || recorder.body != nil {
					t.Fatal("label-only edit changes title or body")
				}
			})
		}
	}
}

func TestRenderListLabelNames(t *testing.T) {
	var output bytes.Buffer
	renderList(&output, []backend.Item{{Rkey: "ticket", Title: "Problem", Labels: []backend.Label{{Name: "bug"}, {Name: "help wanted"}, {URI: "at://repo/label/unknown"}}}}, "empty")
	for _, want := range []string{"LABELS", "bug, help wanted, at://repo/label/unknown"} {
		if !strings.Contains(output.String(), want) {
			t.Fatalf("output %q does not contain %q", output.String(), want)
		}
	}
}

func TestEditClearAndReplaceLabelFlags(t *testing.T) {
	for _, kind := range []string{"issue", "pull"} {
		t.Run(kind+"/clear-only", func(t *testing.T) {
			recorder := &labelEditRecorder{}
			command := commands.NewIssueEditCommand(recorder)
			if kind == "pull" {
				command = commands.NewPREditCommand(recorder)
			}
			command.SetArgs([]string{"ticket", "--repo", "bob.test/other", "--clear-labels", "--expected-cid", "cid1"})
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			if err := command.Execute(); err != nil {
				t.Fatal(err)
			}
			want := backend.LabelEditInput{ClearLabels: true}
			if !reflect.DeepEqual(recorder.labels, want) {
				t.Fatalf("labels = %#v, want %#v", recorder.labels, want)
			}
		})

		t.Run(kind+"/replace", func(t *testing.T) {
			recorder := &labelEditRecorder{}
			command := commands.NewIssueEditCommand(recorder)
			if kind == "pull" {
				command = commands.NewPREditCommand(recorder)
			}
			command.SetArgs([]string{"ticket", "--repo", "bob.test/other", "--clear-labels", "--add-label", "area-cli", "--add-label", "bug, urgent"})
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			if err := command.Execute(); err != nil {
				t.Fatal(err)
			}
			want := backend.LabelEditInput{ClearLabels: true, AddLabels: []string{"area-cli", "bug, urgent"}}
			if !reflect.DeepEqual(recorder.labels, want) {
				t.Fatalf("labels = %#v, want %#v", recorder.labels, want)
			}
		})

		t.Run(kind+"/clear-false-allows-remove", func(t *testing.T) {
			recorder := &labelEditRecorder{}
			command := commands.NewIssueEditCommand(recorder)
			if kind == "pull" {
				command = commands.NewPREditCommand(recorder)
			}
			command.SetArgs([]string{"ticket", "--repo", "bob.test/other", "--clear-labels=false", "--remove-label", "bug"})
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			if err := command.Execute(); err != nil {
				t.Fatal(err)
			}
			want := backend.LabelEditInput{RemoveLabels: []string{"bug"}}
			if !reflect.DeepEqual(recorder.labels, want) {
				t.Fatalf("labels = %#v, want %#v", recorder.labels, want)
			}
		})

		t.Run(kind+"/clear-conflicts-with-remove", func(t *testing.T) {
			recorder := &labelEditRecorder{}
			command := commands.NewIssueEditCommand(recorder)
			if kind == "pull" {
				command = commands.NewPREditCommand(recorder)
			}
			command.SetArgs([]string{"ticket", "--clear-labels", "--remove-label", "bug"})
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			if err := command.Execute(); err == nil {
				t.Fatal("accepted --clear-labels with --remove-label")
			}
			if recorder.calls != 0 {
				t.Fatalf("calls = %d", recorder.calls)
			}
		})

		t.Run(kind+"/replace-labels-with-attachments", func(t *testing.T) {
			recorder := &labelEditRecorder{}
			command := commands.NewIssueEditCommand(recorder)
			if kind == "pull" {
				command = commands.NewPREditCommand(recorder)
			}
			command.SetArgs([]string{
				"ticket",
				"--repo", "bob.test/other",
				"-a", "shot.png",
				"--attach", "demo.mp4",
				"--clear-labels",
				"--add-label", "docs",
			})
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			if err := command.Execute(); err != nil {
				t.Fatal(err)
			}
			wantLabels := backend.LabelEditInput{ClearLabels: true, AddLabels: []string{"docs"}}
			wantAttachments := []string{"shot.png", "demo.mp4"}
			if !reflect.DeepEqual(recorder.labels, wantLabels) || !reflect.DeepEqual(recorder.attachments, wantAttachments) {
				t.Fatalf("labels=%#v attachments=%#v", recorder.labels, recorder.attachments)
			}
		})
	}
}

func TestTicketLabelCommands(t *testing.T) {
	root := NewRoot(&app.Service{})
	for _, path := range [][]string{{"issue", "label"}, {"pr", "label"}} {
		if _, _, err := root.Find(path); err != nil {
			t.Fatalf("find %v: %v", path, err)
		}
	}

	for _, kind := range []string{"issue", "pull"} {
		newCmd := func(recorder *labelEditRecorder) *cobra.Command {
			if kind == "pull" {
				return commands.NewPRLabelCommand(recorder)
			}
			return commands.NewIssueLabelCommand(recorder)
		}

		t.Run(kind+"/add-and-remove", func(t *testing.T) {
			recorder := &labelEditRecorder{}
			var stdout bytes.Buffer
			command := newCmd(recorder)
			command.SetArgs([]string{"ticket", "bug, urgent", "area-cli", "-r", "wontfix", "--repo", "bob.test/other", "--expected-cid", "cid1"})
			command.SetOut(&stdout)
			command.SetErr(io.Discard)
			if err := command.Execute(); err != nil {
				t.Fatal(err)
			}
			want := backend.LabelEditInput{AddLabels: []string{"bug, urgent", "area-cli"}, RemoveLabels: []string{"wontfix"}}
			if recorder.calls != 1 || !reflect.DeepEqual(recorder.labels, want) || !reflect.DeepEqual(recorder.expectedCID, []string{"cid1"}) {
				t.Fatalf("recorder = %+v", recorder)
			}
			if !strings.Contains(stdout.String(), "Updated") || !strings.Contains(stdout.String(), "ticket") {
				t.Fatalf("stdout = %q", stdout.String())
			}
		})

		t.Run(kind+"/clear-and-replace", func(t *testing.T) {
			recorder := &labelEditRecorder{}
			command := newCmd(recorder)
			command.SetArgs([]string{"ticket", "--clear", "area-cli", "--repo", "bob.test/other"})
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			if err := command.Execute(); err != nil {
				t.Fatal(err)
			}
			want := backend.LabelEditInput{ClearLabels: true, AddLabels: []string{"area-cli"}}
			if !reflect.DeepEqual(recorder.labels, want) {
				t.Fatalf("labels = %#v, want %#v", recorder.labels, want)
			}
		})

		t.Run(kind+"/clear-only", func(t *testing.T) {
			recorder := &labelEditRecorder{}
			command := newCmd(recorder)
			command.SetArgs([]string{"ticket", "--clear", "--repo", "bob.test/other"})
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			if err := command.Execute(); err != nil {
				t.Fatal(err)
			}
			want := backend.LabelEditInput{ClearLabels: true, AddLabels: []string{}}
			if !reflect.DeepEqual(recorder.labels, want) {
				t.Fatalf("labels = %#v, want %#v", recorder.labels, want)
			}
		})

		t.Run(kind+"/clear-false-allows-remove", func(t *testing.T) {
			recorder := &labelEditRecorder{}
			command := newCmd(recorder)
			command.SetArgs([]string{"ticket", "--clear=false", "--remove", "bug", "--repo", "bob.test/other"})
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)
			if err := command.Execute(); err != nil {
				t.Fatal(err)
			}
			want := backend.LabelEditInput{AddLabels: []string{}, RemoveLabels: []string{"bug"}}
			if !reflect.DeepEqual(recorder.labels, want) {
				t.Fatalf("labels = %#v, want %#v", recorder.labels, want)
			}
		})

		t.Run(kind+"/rejects-empty-and-conflicting", func(t *testing.T) {
			for _, args := range [][]string{{"ticket"}, {"ticket", "--clear", "--remove", "bug"}} {
				recorder := &labelEditRecorder{}
				command := newCmd(recorder)
				command.SetArgs(args)
				command.SetOut(io.Discard)
				command.SetErr(io.Discard)
				if err := command.Execute(); err == nil {
					t.Fatalf("args %v unexpectedly succeeded", args)
				}
				if recorder.calls != 0 {
					t.Fatalf("args %v invoked service", args)
				}
			}
		})
	}
}

func TestLabelCommandsAndEditsAcceptTicketRefs(t *testing.T) {
	t.Run("issue label resolves web URL and AT URI without CWD and rejects pull URL", func(t *testing.T) {
		recorder := &labelEditRecorder{}
		cmd := commands.NewIssueLabelCommand(recorder)
		cmd.SetArgs([]string{"https://tangled.org/aly.gg/tg/issues/122", "bug", "--remove", "wontfix"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if recorder.cwdCalls != 0 || recorder.target != (backend.Target{Handle: "aly.gg", Repo: "tg"}) || recorder.rkey != "122" {
			t.Fatalf("recorder = %+v", recorder)
		}
		want := backend.LabelEditInput{AddLabels: []string{"bug"}, RemoveLabels: []string{"wontfix"}}
		if !reflect.DeepEqual(recorder.labels, want) {
			t.Fatalf("labels = %#v, want %#v", recorder.labels, want)
		}

		atRecorder := &labelEditRecorder{}
		atCmd := commands.NewIssueLabelCommand(atRecorder)
		atCmd.SetArgs([]string{"at://did:plc:repo/org.tangled.track.ticket/122", "--clear", "docs"})
		atCmd.SetOut(io.Discard)
		atCmd.SetErr(io.Discard)
		if err := atCmd.Execute(); err != nil {
			t.Fatalf("AT URI Execute() error = %v", err)
		}
		if atRecorder.cwdCalls != 0 || atRecorder.target != (backend.Target{RepoDID: "did:plc:repo"}) || atRecorder.rkey != "122" {
			t.Fatalf("atRecorder = %+v", atRecorder)
		}

		bad := commands.NewIssueLabelCommand(&labelEditRecorder{})
		bad.SetArgs([]string{"https://tangled.org/aly.gg/tg/pulls/130", "bug"})
		bad.SetOut(io.Discard)
		bad.SetErr(io.Discard)
		if err := bad.Execute(); err == nil || !strings.Contains(err.Error(), "points to a pull request, not an issue") {
			t.Fatalf("pull URL on issue label error = %v", err)
		}
	})

	t.Run("pr label resolves web URL without CWD and rejects issue URL or conflicting --repo", func(t *testing.T) {
		recorder := &labelEditRecorder{}
		cmd := commands.NewPRLabelCommand(recorder)
		cmd.SetArgs([]string{"https://tangled.org/aly.gg/tg/pulls/130/latest", "--clear", "area-cli"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if recorder.cwdCalls != 0 || recorder.target != (backend.Target{Handle: "aly.gg", Repo: "tg"}) || recorder.rkey != "130" {
			t.Fatalf("recorder = %+v", recorder)
		}
		want := backend.LabelEditInput{ClearLabels: true, AddLabels: []string{"area-cli"}}
		if !reflect.DeepEqual(recorder.labels, want) {
			t.Fatalf("labels = %#v, want %#v", recorder.labels, want)
		}

		badKind := commands.NewPRLabelCommand(&labelEditRecorder{})
		badKind.SetArgs([]string{"https://tangled.org/aly.gg/tg/issues/122", "bug"})
		badKind.SetOut(io.Discard)
		badKind.SetErr(io.Discard)
		if err := badKind.Execute(); err == nil || !strings.Contains(err.Error(), "points to an issue, not a pull request") {
			t.Fatalf("issue URL on pr label error = %v", err)
		}

		conflict := commands.NewPRLabelCommand(&labelEditRecorder{})
		conflict.SetArgs([]string{"https://tangled.org/aly.gg/tg/pulls/130", "--repo", "other.test/repo", "bug"})
		conflict.SetOut(io.Discard)
		conflict.SetErr(io.Discard)
		if err := conflict.Execute(); err == nil || !strings.Contains(err.Error(), "conflicts with pull request repository") {
			t.Fatalf("conflicting --repo error = %v", err)
		}
	})

	t.Run("issue and pr edit resolve URL and AT URI with --clear-labels", func(t *testing.T) {
		issueRec := &labelEditRecorder{}
		issueCmd := commands.NewIssueEditCommand(issueRec)
		issueCmd.SetArgs([]string{"https://tangled.org/aly.gg/tg/issues/122", "--clear-labels", "--add-label", "docs"})
		issueCmd.SetOut(io.Discard)
		issueCmd.SetErr(io.Discard)
		if err := issueCmd.Execute(); err != nil {
			t.Fatalf("issue edit Execute() error = %v", err)
		}
		if issueRec.cwdCalls != 0 || issueRec.target != (backend.Target{Handle: "aly.gg", Repo: "tg"}) || issueRec.rkey != "122" {
			t.Fatalf("issueRec = %+v", issueRec)
		}
		if !reflect.DeepEqual(issueRec.labels, backend.LabelEditInput{ClearLabels: true, AddLabels: []string{"docs"}}) {
			t.Fatalf("issueRec.labels = %#v", issueRec.labels)
		}

		prRec := &labelEditRecorder{}
		prCmd := commands.NewPREditCommand(prRec)
		prCmd.SetArgs([]string{"at://did:plc:repo/org.tangled.track.ticket/130", "--clear-labels", "--add-label", "area-cli"})
		prCmd.SetOut(io.Discard)
		prCmd.SetErr(io.Discard)
		if err := prCmd.Execute(); err != nil {
			t.Fatalf("pr edit Execute() error = %v", err)
		}
		if prRec.cwdCalls != 0 || prRec.target != (backend.Target{RepoDID: "did:plc:repo"}) || prRec.rkey != "130" {
			t.Fatalf("prRec = %+v", prRec)
		}
		if !reflect.DeepEqual(prRec.labels, backend.LabelEditInput{ClearLabels: true, AddLabels: []string{"area-cli"}}) {
			t.Fatalf("prRec.labels = %#v", prRec.labels)
		}
	})
}

type testIssueDeleteService struct {
	cwdTarget   backend.Target
	cwdErr      error
	cwdCalls    int
	deleteCalls int
	gotTarget   backend.Target
	gotRkey     string
	gotCIDs     []string
	result      *backend.TicketDeleteResult
	deleteErr   error
}

func (s *testIssueDeleteService) TargetFromCWD(context.Context) (backend.Target, error) {
	s.cwdCalls++
	return s.cwdTarget, s.cwdErr
}

func (s *testIssueDeleteService) DeleteIssue(_ context.Context, target backend.Target, rkey string, expectedCID ...string) (*backend.TicketDeleteResult, error) {
	s.deleteCalls++
	s.gotTarget = target
	s.gotRkey = rkey
	s.gotCIDs = append([]string(nil), expectedCID...)
	if s.deleteErr != nil {
		return nil, s.deleteErr
	}
	if s.result != nil {
		return s.result, nil
	}
	return &backend.TicketDeleteResult{
		Rkey: rkey,
		URI:  "at://did:plc:repo/org.tangled.track.ticket/" + rkey,
	}, nil
}

func TestIssueDeleteRequiresYesBeforeTouchingService(t *testing.T) {
	service := &testIssueDeleteService{}
	command := commands.NewIssueDeleteCommand(service)
	command.SetArgs([]string{"42"})
	command.SetErr(io.Discard)

	err := command.Execute()
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("Execute() error = %v, want --yes confirmation error", err)
	}
	if service.cwdCalls != 0 || service.deleteCalls != 0 {
		t.Fatalf("service called without --yes: cwd=%d delete=%d", service.cwdCalls, service.deleteCalls)
	}
}

func TestIssueDeleteRejectsEmptyExpectedCIDFlag(t *testing.T) {
	service := &testIssueDeleteService{}
	command := commands.NewIssueDeleteCommand(service)
	command.SetArgs([]string{"--yes", "--expected-cid=", "--repo", "alice.test/repo", "42"})
	command.SetErr(io.Discard)

	err := command.Execute()
	if err == nil || !strings.Contains(err.Error(), "--expected-cid must not be empty") {
		t.Fatalf("Execute() error = %v, want empty expected-cid error", err)
	}
	if service.deleteCalls != 0 {
		t.Fatalf("service called with empty --expected-cid: %d", service.deleteCalls)
	}
}

func TestIssueDeletePassesFlagsAndRendersOutputs(t *testing.T) {
	for _, mode := range []string{"human", "json", "markdown"} {
		t.Run(mode, func(t *testing.T) {
			service := &testIssueDeleteService{
				result: &backend.TicketDeleteResult{
					Rkey:     "42",
					URI:      "at://did:plc:repo/org.tangled.track.ticket/42",
					Warnings: []string{"deleted at://did:plc:repo/org.tangled.track.ticket/42, but Bobbin has not confirmed indexing: NotSettled"},
				},
			}
			root := &cobra.Command{Use: "tg", SilenceErrors: true, SilenceUsage: true}
			root.PersistentFlags().Bool("json", false, "")
			root.PersistentFlags().Bool("markdown", false, "")
			root.AddCommand(commands.NewIssueDeleteCommand(service))

			args := []string{"delete", "--yes", "--repo", "alice.test/repo", "--expected-cid", "bafycid", "42"}
			switch mode {
			case "json":
				args = append([]string{"--json"}, args...)
			case "markdown":
				args = append([]string{"--markdown"}, args...)
			}
			var stdout, stderr bytes.Buffer
			root.SetArgs(args)
			root.SetOut(&stdout)
			root.SetErr(&stderr)

			if err := root.Execute(); err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			if service.deleteCalls != 1 || service.gotTarget != (backend.Target{Handle: "alice.test", Repo: "repo"}) || service.gotRkey != "42" || len(service.gotCIDs) != 1 || service.gotCIDs[0] != "bafycid" {
				t.Fatalf("service call = calls:%d target:%+v rkey:%q cids:%v", service.deleteCalls, service.gotTarget, service.gotRkey, service.gotCIDs)
			}

			switch mode {
			case "human":
				if stdout.String() != "Deleted issue 42\n" {
					t.Fatalf("stdout = %q", stdout.String())
				}
				if !strings.Contains(stderr.String(), "Bobbin has not confirmed indexing") {
					t.Fatalf("stderr = %q, want warning", stderr.String())
				}
			case "json":
				var got backend.TicketDeleteResult
				if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
					t.Fatalf("decode JSON: %v (%q)", err, stdout.String())
				}
				if got.Rkey != "42" || got.URI != "at://did:plc:repo/org.tangled.track.ticket/42" || len(got.Warnings) != 1 {
					t.Fatalf("json = %+v", got)
				}
				if stderr.Len() != 0 {
					t.Fatalf("stderr = %q, want empty in --json mode", stderr.String())
				}
			case "markdown":
				out := stdout.String()
				if !strings.Contains(out, "- **Deleted:** `42`") || !strings.Contains(out, "- **URI:** `at://did:plc:repo/org.tangled.track.ticket/42`") {
					t.Fatalf("markdown = %q", out)
				}
				if !strings.Contains(stderr.String(), "Bobbin has not confirmed indexing") {
					t.Fatalf("stderr = %q, want warning", stderr.String())
				}
			}
		})
	}
}

func TestIssueDeleteRegisteredWithRmAliasAndWrapsErrors(t *testing.T) {
	root := NewRoot(&app.Service{})
	cmd, _, err := root.Find([]string{"issue", "rm"})
	if err != nil {
		t.Fatalf("Find(issue rm) error = %v", err)
	}
	if cmd.Name() != "delete" {
		t.Fatalf("Find(issue rm) = %q, want delete", cmd.Name())
	}

	service := &testIssueDeleteService{
		cwdTarget: backend.Target{Handle: "alice.test", Repo: "repo"},
		deleteErr: errors.New("only a repository owner or collaborator can delete an issue"),
	}
	command := commands.NewIssueDeleteCommand(service)
	command.SetArgs([]string{"--yes", "42"})
	command.SetErr(io.Discard)
	err = command.Execute()
	if err == nil || !strings.Contains(err.Error(), "delete issue:") {
		t.Fatalf("Execute() error = %v, want wrapped delete issue error", err)
	}
}

func TestPRDeleteRegisteredInRoot(t *testing.T) {
	root := NewRoot(&app.Service{})
	cmd, _, err := root.Find([]string{"pr", "delete"})
	if err != nil {
		t.Fatalf("find pr delete: %v", err)
	}
	if cmd.Name() != "delete" {
		t.Fatalf("command name = %q, want delete", cmd.Name())
	}
	aliasCmd, _, err := root.Find([]string{"pr", "rm"})
	if err != nil {
		t.Fatalf("find pr rm: %v", err)
	}
	if aliasCmd != cmd {
		t.Fatal("pr rm alias did not resolve to pr delete")
	}
}
