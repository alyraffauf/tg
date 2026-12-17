package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

type testCommentPinService struct {
	lastInput app.PinPullCommentInput
	cwdCalled bool
	result    *app.UpdatedRecordResult
	err       error
}

func (s *testCommentPinService) TargetFromCWD(context.Context) (app.Target, error) {
	s.cwdCalled = true
	return app.Target{Handle: "alice.example", Repo: "project"}, nil
}

func (s *testCommentPinService) PinPullComment(_ context.Context, in app.PinPullCommentInput) (*app.UpdatedRecordResult, error) {
	s.lastInput = in
	if s.err != nil {
		return nil, s.err
	}
	if s.result != nil {
		return s.result, nil
	}
	return &app.UpdatedRecordResult{Rkey: "c1", URI: "at://did:plc:repo/org.tangled.feed.comment/c1", CID: "bafynew"}, nil
}

func TestPRCommentCommandPassesRevision(t *testing.T) {
	var capturedOpts []app.CommentOptions
	service := &testPRCommentRecorder{onComment: func(opts []app.CommentOptions) { capturedOpts = opts }}
	command := newPRCommentCommand(service)
	sha := strings.Repeat("a", 40)
	command.SetArgs([]string{"12", "--repo", "alice.example/project", "--body", "Check this commit", "--revision", sha})
	var out bytes.Buffer
	command.SetOut(&out)
	command.SetErr(&out)

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if len(capturedOpts) != 1 || capturedOpts[0].Revision != sha || capturedOpts[0].RepoDir == "" {
		t.Fatalf("captured options = %+v", capturedOpts)
	}
}

func TestPRCommentCommandRejectsExplicitBlankRevision(t *testing.T) {
	for _, rev := range []string{"", "   "} {
		called := false
		service := &testPRCommentRecorder{onComment: func([]app.CommentOptions) { called = true }}
		command := newPRCommentCommand(service)
		command.SetArgs([]string{"12", "--repo", "alice.example/project", "--body", "Check this commit", "--revision=" + rev})
		command.SetOut(&bytes.Buffer{})
		command.SetErr(&bytes.Buffer{})

		if err := command.Execute(); err == nil || !strings.Contains(err.Error(), "--revision must not be empty") {
			t.Fatalf("Execute(--revision=%q) error = %v", rev, err)
		}
		if called {
			t.Fatalf("CommentPull called for blank --revision=%q", rev)
		}
	}
}

type testPRCommentRecorder struct {
	onComment func([]app.CommentOptions)
}

func (r *testPRCommentRecorder) CommentPull(_ context.Context, _ app.Target, _, _ string, opts ...app.CommentOptions) (*app.CreatedRecordResult, error) {
	if r.onComment != nil {
		r.onComment(opts)
	}
	return &app.CreatedRecordResult{Rkey: "c1", URI: "at://did:plc:repo/org.tangled.feed.comment/c1"}, nil
}

func (*testPRCommentRecorder) TargetFromCWD(context.Context) (app.Target, error) {
	return app.Target{Handle: "alice.example", Repo: "project"}, nil
}

func TestPRCommentPinCommand(t *testing.T) {
	sha := strings.Repeat("b", 40)

	t.Run("pin with revision and expected cid", func(t *testing.T) {
		service := &testCommentPinService{}
		cmd := newPRCommentPinCommand(service)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"c1", "--repo", "alice.example/project", "--revision", sha, "--expected-cid", "bafyold"})

		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.lastInput.Target != (app.Target{Handle: "alice.example", Repo: "project"}) ||
			service.lastInput.Comment != "c1" ||
			service.lastInput.Revision != sha ||
			service.lastInput.Unpin ||
			service.lastInput.ExpectedCID != "bafyold" ||
			service.lastInput.RepoDir == "" {
			t.Fatalf("input = %+v", service.lastInput)
		}
		if !strings.Contains(out.String(), "Pinned comment c1") {
			t.Fatalf("output = %q", out.String())
		}
	})

	t.Run("unpin by AT-URI skips CWD target lookup", func(t *testing.T) {
		service := &testCommentPinService{}
		cmd := newPRCommentPinCommand(service)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		uri := "at://did:plc:repo/org.tangled.feed.comment/c1"
		cmd.SetArgs([]string{uri, "--unpin"})

		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.cwdCalled {
			t.Fatal("unexpected CWD lookup for explicit AT-URI")
		}
		if service.lastInput.Comment != uri || !service.lastInput.Unpin || service.lastInput.Target != (app.Target{}) {
			t.Fatalf("input = %+v", service.lastInput)
		}
		if !strings.Contains(out.String(), "Unpinned comment c1") {
			t.Fatalf("output = %q", out.String())
		}
	})

	t.Run("rejects missing or conflicting flags", func(t *testing.T) {
		for _, args := range [][]string{
			{"c1", "--repo", "alice.example/project"},
			{"c1", "--repo", "alice.example/project", "--revision", sha, "--unpin"},
		} {
			service := &testCommentPinService{}
			cmd := newPRCommentPinCommand(service)
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})
			cmd.SetArgs(args)
			if err := cmd.Execute(); err == nil {
				t.Fatalf("Execute(%v) succeeded, want error", args)
			}
		}
	})
}
