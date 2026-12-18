package commands

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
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

func TestParseCommentDraft(t *testing.T) {
	tests := []struct {
		name     string
		document string
		want     string
	}{
		{name: "body", document: "A comment\n\nWith detail\n", want: "A comment\n\nWith detail"},
		{name: "indented code", document: "    code\n", want: "    code"},
		{name: "trailing spaces preserved", document: "A comment  \n", want: "A comment  "},
		{name: "CRLF", document: "A comment\r\n\r\nWith detail\r\n", want: "A comment\n\nWith detail"},
		{name: "instructions removed", document: "A comment\n" + CommentDraftSentinel + "\nignored", want: "A comment"},
		{name: "other HTML comment retained", document: "<!-- keep this -->", want: "<!-- keep this -->"},
		{name: "empty", document: commentDraftTemplate},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := parseCommentDraft(test.document); got != test.want {
				t.Fatalf("parseCommentDraft() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestStringContents(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "hello.md")
	if err := os.WriteFile(file, []byte("# hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty.txt")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "binary.bin")
	if err := os.WriteFile(binary, []byte{0xff, 0xfe, 0xfd}, 0o600); err != nil {
		t.Fatal(err)
	}
	oversize := filepath.Join(dir, "big.txt")
	//nolint:gosec // creates test fixture file inside t.TempDir()
	f, err := os.Create(oversize)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxStringContents + 1); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name         string
		stdin        string
		args         []string
		filenameFlag string
		wantContents string
		wantFilename string
		wantErr      bool
	}{
		{name: "file with basename", args: []string{file}, wantContents: "# hello", wantFilename: "hello.md"},
		{name: "file with flag override", args: []string{file}, filenameFlag: "custom.md", wantContents: "# hello", wantFilename: "custom.md"},
		{name: "missing file", args: []string{filepath.Join(dir, "nope")}, wantErr: true},
		{name: "empty file", args: []string{empty}, wantErr: true},
		{name: "non-UTF-8 file", args: []string{binary}, wantErr: true},
		{name: "oversize file", args: []string{oversize}, wantErr: true},
		{name: "stdin without filename", stdin: "# hello", wantErr: true},
		{name: "stdin with filename", stdin: "# from stdin", args: []string{"-"}, filenameFlag: "stdin.md", wantContents: "# from stdin", wantFilename: "stdin.md"},
		{name: "stdin with filename but empty", args: []string{"-"}, filenameFlag: "stdin.md", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			contents, filename, err := stringContents(strings.NewReader(tt.stdin), tt.args, tt.filenameFlag)
			if (err != nil) != tt.wantErr {
				t.Fatalf("stringContents() err = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if contents != tt.wantContents {
				t.Errorf("contents = %q, want %q", contents, tt.wantContents)
			}
			if filename != tt.wantFilename {
				t.Errorf("filename = %q, want %q", filename, tt.wantFilename)
			}
		})
	}
}

type oversizedStringReader struct{ read int }

func (reader *oversizedStringReader) Read(data []byte) (int, error) {
	if reader.read >= maxStringContents+2 {
		return 0, io.EOF
	}
	count := min(len(data), maxStringContents+2-reader.read)
	for i := range data[:count] {
		data[i] = 'x'
	}
	reader.read += count
	return count, nil
}

func TestStringContentsStopsReadingOversizedInput(t *testing.T) {
	reader := &oversizedStringReader{}
	_, _, err := stringContents(reader, nil, "input.txt")
	if err == nil {
		t.Fatal("accepted oversized contents")
	}
	if reader.read > maxStringContents+1 {
		t.Fatalf("consumed %d bytes beyond size limit", reader.read)
	}
}

func TestStringDeleteCmd(t *testing.T) {
	command := newStringDeleteCommand(nil)
	if command == nil {
		t.Fatal("stringDeleteCmd is nil")
	}
	if command.Use != "delete <record-key>" {
		t.Errorf("Use = %q, want %q", command.Use, "delete <record-key>")
	}
	// cobra.ExactArgs(1): zero args must error, one arg must succeed.
	if err := command.Args(nil, []string{}); err == nil {
		t.Error("expected error for zero args, got nil")
	}
	if err := command.Args(nil, []string{"3k2abc"}); err != nil {
		t.Errorf("expected no error for one arg, got %v", err)
	}
	if err := command.Args(nil, []string{"a", "b"}); err == nil {
		t.Error("expected error for two args, got nil")
	}
}

func TestEditCommandsSupportAttachOnlyAndMixedEdits(t *testing.T) {
	for _, kind := range []string{"issue", "pull"} {
		t.Run(kind, func(t *testing.T) {
			recorder := &attachEditRecorder{}
			newCmd := func() *cobra.Command {
				if kind == "pull" {
					return NewPREditCommand(recorder)
				}
				return NewIssueEditCommand(recorder)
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
					return NewPRCommentCommand(recorder)
				}
				return NewIssueCommentCommand(recorder)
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

	cmd := NewPRCommentCommand(recorder)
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

	replyCmd := NewPRCommentCommand(recorder)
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

func (*attachEditRecorder) TargetFromCWD(context.Context) (backend.Target, error) {
	return backend.Target{Handle: "alice.test", Repo: "project"}, nil
}

func (*attachEditRecorder) ViewIssue(context.Context, backend.Target, string, ...app.ViewOptions) (*backend.ViewResult, error) {
	return &backend.ViewResult{}, nil
}

func (*attachEditRecorder) ViewPull(context.Context, backend.Target, string, ...app.ViewOptions) (*backend.ViewResult, error) {
	return &backend.ViewResult{}, nil
}

func (r *attachEditRecorder) EditIssue(_ context.Context, input app.EditTicketInput) (*backend.UpdatedRecordResult, error) {
	r.last = input
	return &backend.UpdatedRecordResult{Rkey: input.Rkey}, nil
}

func (r *attachEditRecorder) EditPull(ctx context.Context, input app.EditTicketInput) (*backend.UpdatedRecordResult, error) {
	return r.EditIssue(ctx, input)
}

type attachCommentRecorder struct {
	body string
	opts app.CommentOptions
}

func (*attachCommentRecorder) TargetFromCWD(context.Context) (backend.Target, error) {
	return backend.Target{Handle: "alice.test", Repo: "project"}, nil
}

func (r *attachCommentRecorder) CommentIssue(_ context.Context, _ backend.Target, _, body string, opts ...app.CommentOptions) (*backend.CreatedRecordResult, error) {
	r.body = body
	r.opts = app.CommentOptions{}
	if len(opts) > 0 {
		r.opts = opts[0]
	}
	return &backend.CreatedRecordResult{URI: "at://did:plc:repo/org.tangled.feed.comment/1"}, nil
}

func (r *attachCommentRecorder) CommentPull(ctx context.Context, target backend.Target, rkey, body string, opts ...app.CommentOptions) (*backend.CreatedRecordResult, error) {
	return r.CommentIssue(ctx, target, rkey, body, opts...)
}

func TestExplicitEmptyBodyConflictsWithFile(t *testing.T) {
	cmd := NewIssueCreateCommand(nil)
	cmd.SetArgs([]string{"title", "--body=", "--body-file=missing.md"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "[body body-file]") {
		t.Fatalf("expected mutually exclusive body sources, got %v", err)
	}
}
