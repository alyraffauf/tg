package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func TestIssueCreatePassesRepeatableAttachments(t *testing.T) {
	t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
	service := &testIssueCreateService{}
	command := newIssueCreateCommand(service)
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
	command := newIssueCreateCommand(service)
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
	command := newPRCreateCommand(service)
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
	command := newPRCreateCommand(service)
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

func TestEditCommandsSupportAttachOnlyAndMixedEdits(t *testing.T) {
	for _, kind := range []string{"issue", "pull"} {
		t.Run(kind, func(t *testing.T) {
			recorder := &attachEditRecorder{}
			newCmd := func() *cobra.Command {
				if kind == "pull" {
					return newPREditCommand(recorder)
				}
				return newIssueEditCommand(recorder)
			}

			// Empty edit rejected with clear message mentioning --attach.
			emptyCmd := newCmd()
			emptyCmd.SetArgs([]string{"ticket", "--repo", "bob.test/repo"})
			emptyCmd.SetErr(io.Discard)
			if err := emptyCmd.Execute(); err == nil || !strings.Contains(err.Error(), "--attach") {
				t.Fatalf("empty edit error = %v", err)
			}

			// Attach-only edit passes attachments without setting body.
			attachCmd := newCmd()
			attachCmd.SetArgs([]string{"ticket", "--repo", "bob.test/repo", "-a", "shot,1.png", "--attach", "clip.mp4"})
			attachCmd.SetOut(io.Discard)
			attachCmd.SetErr(io.Discard)
			if err := attachCmd.Execute(); err != nil {
				t.Fatalf("attach-only edit error = %v", err)
			}
			want := []string{"shot,1.png", "clip.mp4"}
			if recorder.last.Body != nil || !reflect.DeepEqual(recorder.last.Attachments, want) {
				t.Fatalf("edit input = %+v, want nil body and attachments %#v", recorder.last, want)
			}
		})
	}
}

func TestCommentCommandsSupportAttachmentsWithoutEditorAndReplies(t *testing.T) {
	t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
	for _, kind := range []string{"issue", "pull"} {
		t.Run(kind, func(t *testing.T) {
			recorder := &attachCommentRecorder{}
			newCmd := func() *cobra.Command {
				if kind == "pull" {
					return newPRCommentCommand(recorder)
				}
				return newIssueCommentCommand(recorder)
			}

			// Attachment-only reply does not open editor and passes reply-to + attachments.
			cmd := newCmd()
			cmd.SetArgs([]string{"123", "--repo", "alice.example/project", "--reply-to", "c1", "-a", "a,1.png", "--attach", "demo.mp4"})
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			if err := cmd.Execute(); err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			want := []string{"a,1.png", "demo.mp4"}
			if recorder.body != "" || recorder.opts.ReplyTo != "c1" || !reflect.DeepEqual(recorder.opts.Attachments, want) {
				t.Fatalf("got body=%q opts=%+v", recorder.body, recorder.opts)
			}

			// Body-file passes ImageDir alongside attachments.
			dir := t.TempDir()
			bodyPath := filepath.Join(dir, "comment.md")
			if err := os.WriteFile(bodyPath, []byte("Look ![a](a.png)"), 0o600); err != nil {
				t.Fatal(err)
			}
			fileCmd := newCmd()
			fileCmd.SetArgs([]string{"123", "--repo", "alice.example/project", "-F", bodyPath, "-a", "demo.mp4"})
			fileCmd.SetOut(io.Discard)
			fileCmd.SetErr(io.Discard)
			if err := fileCmd.Execute(); err != nil {
				t.Fatalf("body-file comment error = %v", err)
			}
			if recorder.opts.ImageDir != dir || !reflect.DeepEqual(recorder.opts.Attachments, []string{"demo.mp4"}) {
				t.Fatalf("opts = %+v, want ImageDir=%q", recorder.opts, dir)
			}
		})
	}
}

func TestPRCommentRevisionWithAttachments(t *testing.T) {
	recorder := &attachCommentRecorder{}
	sha := "0123456789abcdef0123456789abcdef01234567"

	cmd := newPRCommentCommand(recorder)
	cmd.SetArgs([]string{"123", "--repo", "alice.example/project", "--revision", sha, "-a", "shot.png", "--attach", "demo.mp4"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("pinned attachment-only pr comment error = %v", err)
	}
	if recorder.body != "" {
		t.Fatalf("body = %q, want empty", recorder.body)
	}
	if recorder.opts.Revision != sha {
		t.Fatalf("revision = %q, want %q", recorder.opts.Revision, sha)
	}
	if !reflect.DeepEqual(recorder.opts.Attachments, []string{"shot.png", "demo.mp4"}) {
		t.Fatalf("attachments = %#v", recorder.opts.Attachments)
	}

	replyCmd := newPRCommentCommand(recorder)
	replyCmd.SetArgs([]string{"123", "--repo", "alice.example/project", "-r", sha, "-b", "Check this", "-a", "demo.mp4", "--reply-to", "c1"})
	replyCmd.SetOut(io.Discard)
	replyCmd.SetErr(io.Discard)
	if err := replyCmd.Execute(); err != nil {
		t.Fatalf("pinned reply with attachment error = %v", err)
	}
	if recorder.body != "Check this" || recorder.opts.ReplyTo != "c1" || recorder.opts.Revision != sha || !reflect.DeepEqual(recorder.opts.Attachments, []string{"demo.mp4"}) {
		t.Fatalf("got body=%q opts=%+v", recorder.body, recorder.opts)
	}
}

type attachEditRecorder struct {
	last app.EditTicketInput
}

func (*attachEditRecorder) TargetFromCWD(context.Context) (app.Target, error) {
	return app.Target{Handle: "alice.test", Repo: "project"}, nil
}

func (*attachEditRecorder) ViewIssue(context.Context, app.Target, string, ...app.ViewOptions) (*app.ViewResult, error) {
	return &app.ViewResult{}, nil
}

func (*attachEditRecorder) ViewPull(context.Context, app.Target, string, ...app.ViewOptions) (*app.ViewResult, error) {
	return &app.ViewResult{}, nil
}

func (r *attachEditRecorder) EditIssue(_ context.Context, input app.EditTicketInput) (*app.UpdatedRecordResult, error) {
	r.last = input
	return &app.UpdatedRecordResult{Rkey: input.Rkey}, nil
}

func (r *attachEditRecorder) EditPull(ctx context.Context, input app.EditTicketInput) (*app.UpdatedRecordResult, error) {
	return r.EditIssue(ctx, input)
}

type attachCommentRecorder struct {
	body string
	opts app.CommentOptions
}

func (*attachCommentRecorder) TargetFromCWD(context.Context) (app.Target, error) {
	return app.Target{Handle: "alice.test", Repo: "project"}, nil
}

func (r *attachCommentRecorder) CommentIssue(_ context.Context, _ app.Target, _, body string, opts ...app.CommentOptions) (*app.CreatedRecordResult, error) {
	r.body = body
	r.opts = app.CommentOptions{}
	if len(opts) > 0 {
		r.opts = opts[0]
	}
	return &app.CreatedRecordResult{URI: "at://did:plc:repo/org.tangled.feed.comment/1"}, nil
}

func (r *attachCommentRecorder) CommentPull(ctx context.Context, target app.Target, rkey, body string, opts ...app.CommentOptions) (*app.CreatedRecordResult, error) {
	return r.CommentIssue(ctx, target, rkey, body, opts...)
}
