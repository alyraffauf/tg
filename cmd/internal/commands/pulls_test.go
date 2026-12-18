package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
)

type testCommentPinService struct {
	lastInput app.PinPullCommentInput
	cwdCalled bool
	result    *backend.UpdatedRecordResult
	err       error
}

func (s *testCommentPinService) TargetFromCWD(context.Context) (backend.Target, error) {
	s.cwdCalled = true
	return backend.Target{Handle: "alice.example", Repo: "project"}, nil
}

func (s *testCommentPinService) PinPullComment(_ context.Context, in app.PinPullCommentInput) (*backend.UpdatedRecordResult, error) {
	s.lastInput = in
	if s.err != nil {
		return nil, s.err
	}
	if s.result != nil {
		return s.result, nil
	}
	return &backend.UpdatedRecordResult{Rkey: "c1", URI: "at://did:plc:repo/org.tangled.feed.comment/c1", CID: "bafynew"}, nil
}

func TestPRCommentCommandPassesRevision(t *testing.T) {
	var capturedOpts []app.CommentOptions
	service := &testPRCommentRecorder{onComment: func(opts []app.CommentOptions) { capturedOpts = opts }}
	command := NewPRCommentCommand(service)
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
		command := NewPRCommentCommand(service)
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

func (r *testPRCommentRecorder) CommentPull(_ context.Context, _ backend.Target, _, _ string, opts ...app.CommentOptions) (*backend.CreatedRecordResult, error) {
	if r.onComment != nil {
		r.onComment(opts)
	}
	return &backend.CreatedRecordResult{Rkey: "c1", URI: "at://did:plc:repo/org.tangled.feed.comment/c1"}, nil
}

func (*testPRCommentRecorder) TargetFromCWD(context.Context) (backend.Target, error) {
	return backend.Target{Handle: "alice.example", Repo: "project"}, nil
}

func TestPRCommentPinCommand(t *testing.T) {
	sha := strings.Repeat("b", 40)

	t.Run("pin with revision and expected cid", func(t *testing.T) {
		service := &testCommentPinService{}
		cmd := NewPRCommentPinCommand(service)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"c1", "--repo", "alice.example/project", "--revision", sha, "--expected-cid", "bafyold"})

		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.lastInput.Target != (backend.Target{Handle: "alice.example", Repo: "project"}) ||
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
		cmd := NewPRCommentPinCommand(service)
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
		if service.lastInput.Comment != uri || !service.lastInput.Unpin || service.lastInput.Target != (backend.Target{}) {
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
			cmd := NewPRCommentPinCommand(service)
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})
			cmd.SetArgs(args)
			if err := cmd.Execute(); err == nil {
				t.Fatalf("Execute(%v) succeeded, want error", args)
			}
		}
	})
}

func TestPullCreateBodyWithoutTitleDoesNotOpenEditor(t *testing.T) {
	command := NewPRCreateCommand(nil)
	command.SetArgs([]string{"--body", "Pull details"})
	command.SetErr(io.Discard)
	err := command.Execute()
	if err == nil || err.Error() != "provide --title or --fill when --body or --body-file is used" {
		t.Fatalf("Execute() error = %v", err)
	}
}

type fakePullDeleteService struct {
	cwdCalls int
	called   bool
	input    app.DeletePullInput
	result   *backend.TicketDeleteResult
	err      error
}

func (f *fakePullDeleteService) TargetFromCWD(context.Context) (backend.Target, error) {
	f.cwdCalls++
	return backend.Target{Handle: "detected.test", Repo: "repo"}, nil
}

func (f *fakePullDeleteService) DeletePull(_ context.Context, input app.DeletePullInput) (*backend.TicketDeleteResult, error) {
	f.called = true
	f.input = input
	if f.err != nil {
		return nil, f.err
	}
	return f.result, nil
}

func newTestPRDeleteRoot(service pullDeleteService) *cobra.Command {
	root := &cobra.Command{Use: "tg", SilenceErrors: true, SilenceUsage: true}
	root.PersistentFlags().Bool("json", false, "Print JSON output")
	root.PersistentFlags().Bool("markdown", false, "Print raw Markdown output")
	pr := &cobra.Command{Use: "pr"}
	pr.AddCommand(NewPRDeleteCommand(service))
	root.AddCommand(pr)
	return root
}

func TestPRDeleteRequiresYesBeforeCallingService(t *testing.T) {
	for _, args := range [][]string{
		{"pr", "delete", "3m2zq4c6pmk2a"},
		{"pr", "rm", "3m2zq4c6pmk2a", "--force"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			service := &fakePullDeleteService{}
			root := newTestPRDeleteRoot(service)
			root.SetArgs(args)
			err := root.Execute()
			if err == nil || !strings.Contains(err.Error(), "--yes") {
				t.Fatalf("Execute() error = %v, want --yes prompt", err)
			}
			if service.called {
				t.Fatal("DeletePull called without --yes")
			}
		})
	}
}

func TestPRDeleteRejectsExplicitEmptyExpectedCID(t *testing.T) {
	for _, args := range [][]string{
		{"pr", "delete", "--yes", "--expected-cid=", "3m2zq4c6pmk2a"},
		{"pr", "delete", "--yes", "--expected-cid", "   ", "3m2zq4c6pmk2a"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			service := &fakePullDeleteService{}
			root := newTestPRDeleteRoot(service)
			root.SetArgs(args)
			err := root.Execute()
			if err == nil || !strings.Contains(err.Error(), "--expected-cid") {
				t.Fatalf("Execute() error = %v, want --expected-cid error", err)
			}
			if service.called {
				t.Fatal("DeletePull called with empty --expected-cid")
			}
		})
	}
}

func TestPRDeletePassesFlagsAndRendersOutputs(t *testing.T) {
	uri := "at://did:plc:repo/org.tangled.track.ticket/3m2zq4c6pmk2a"

	t.Run("human via rm alias", func(t *testing.T) {
		service := &fakePullDeleteService{result: &backend.TicketDeleteResult{Rkey: "3m2zq4c6pmk2a", URI: uri}}
		root := newTestPRDeleteRoot(service)
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs([]string{"pr", "rm", "--yes", "--force", "--expected-cid", "bafycid", "--repo", "alice.test/demo", "3m2zq4c6pmk2a"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if !service.called {
			t.Fatal("DeletePull was not called")
		}
		if service.input.Target.Handle != "alice.test" || service.input.Target.Repo != "demo" || service.input.Rkey != "3m2zq4c6pmk2a" || service.input.ExpectedCID != "bafycid" || !service.input.Force {
			t.Fatalf("input = %+v", service.input)
		}
		if got := out.String(); got != "Deleted pull request 3m2zq4c6pmk2a\n" {
			t.Fatalf("stdout = %q", got)
		}
	})

	t.Run("json", func(t *testing.T) {
		service := &fakePullDeleteService{result: &backend.TicketDeleteResult{Rkey: "3m2zq4c6pmk2a", URI: uri}}
		root := newTestPRDeleteRoot(service)
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs([]string{"--json", "pr", "delete", "--yes", "--repo", "alice.test/demo", "3m2zq4c6pmk2a"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		var got backend.TicketDeleteResult
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal json: %v (%s)", err, out.String())
		}
		if got.Rkey != "3m2zq4c6pmk2a" || got.URI != uri {
			t.Fatalf("json = %+v", got)
		}
	})

	t.Run("markdown", func(t *testing.T) {
		service := &fakePullDeleteService{result: &backend.TicketDeleteResult{Rkey: "3m2zq4c6pmk2a", URI: uri}}
		root := newTestPRDeleteRoot(service)
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs([]string{"--markdown", "pr", "delete", "--yes", "--repo", "alice.test/demo", "3m2zq4c6pmk2a"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if got := out.String(); !strings.Contains(got, "`3m2zq4c6pmk2a`") || !strings.Contains(got, "`"+uri+"`") {
			t.Fatalf("markdown = %q", got)
		}
	})

	t.Run("cwd target detection", func(t *testing.T) {
		service := &fakePullDeleteService{result: &backend.TicketDeleteResult{Rkey: "3m2zq4c6pmk2a", URI: uri}}
		root := newTestPRDeleteRoot(service)
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs([]string{"pr", "delete", "--yes", "3m2zq4c6pmk2a"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.input.Target.Handle != "detected.test" || service.input.Target.Repo != "repo" {
			t.Fatalf("detected target = %+v", service.input.Target)
		}
	})
}

func TestPRDeleteResolvesURLAndATURIAndPreservesSafeguards(t *testing.T) {
	uri := "at://did:plc:repo/org.tangled.track.ticket/3m2zq4c6pmk2a"

	t.Run("web URL without repo or CWD preserves flags", func(t *testing.T) {
		service := &fakePullDeleteService{result: &backend.TicketDeleteResult{Rkey: "3m2zq4c6pmk2a", URI: uri}}
		root := newTestPRDeleteRoot(service)
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs([]string{"pr", "delete", "--yes", "--force", "--expected-cid", "bafycid", "https://tangled.org/alice.test/demo/pulls/3m2zq4c6pmk2a/latest"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.cwdCalls != 0 {
			t.Fatalf("TargetFromCWD called %d times, want 0", service.cwdCalls)
		}
		if !service.called {
			t.Fatal("DeletePull was not called")
		}
		if service.input.Target != (backend.Target{Handle: "alice.test", Repo: "demo"}) || service.input.Rkey != "3m2zq4c6pmk2a" || service.input.ExpectedCID != "bafycid" || !service.input.Force {
			t.Fatalf("input = %+v", service.input)
		}
	})

	t.Run("AT URI without repo or CWD", func(t *testing.T) {
		service := &fakePullDeleteService{result: &backend.TicketDeleteResult{Rkey: "3m2zq4c6pmk2a", URI: uri}}
		root := newTestPRDeleteRoot(service)
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs([]string{"pr", "delete", "--yes", uri})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.cwdCalls != 0 {
			t.Fatalf("TargetFromCWD called %d times, want 0", service.cwdCalls)
		}
		if service.input.Target != (backend.Target{RepoDID: "did:plc:repo"}) || service.input.Rkey != "3m2zq4c6pmk2a" {
			t.Fatalf("input = %+v", service.input)
		}
	})

	t.Run("URL without --yes rejected before calling service", func(t *testing.T) {
		service := &fakePullDeleteService{}
		root := newTestPRDeleteRoot(service)
		root.SetArgs([]string{"pr", "delete", "https://tangled.org/alice.test/demo/pulls/3m2zq4c6pmk2a"})
		err := root.Execute()
		if err == nil || !strings.Contains(err.Error(), "--yes") {
			t.Fatalf("Execute() error = %v, want --yes error", err)
		}
		if service.called || service.cwdCalls != 0 {
			t.Fatalf("unexpected service calls: called=%v cwdCalls=%d", service.called, service.cwdCalls)
		}
	})

	t.Run("issue URL rejected before calling service", func(t *testing.T) {
		service := &fakePullDeleteService{}
		root := newTestPRDeleteRoot(service)
		root.SetArgs([]string{"pr", "delete", "--yes", "https://tangled.org/alice.test/demo/issues/3m2zq4c6pmk2a"})
		err := root.Execute()
		if err == nil || !strings.Contains(err.Error(), "points to an issue, not a pull request") {
			t.Fatalf("Execute() error = %v, want issue URL error", err)
		}
		if service.called {
			t.Fatal("DeletePull called for issue URL")
		}
	})

	t.Run("conflicting --repo rejected before calling service", func(t *testing.T) {
		service := &fakePullDeleteService{}
		root := newTestPRDeleteRoot(service)
		root.SetArgs([]string{"pr", "delete", "--yes", "--repo", "other.test/repo", "https://tangled.org/alice.test/demo/pulls/3m2zq4c6pmk2a"})
		err := root.Execute()
		if err == nil || !strings.Contains(err.Error(), "conflicts with pull request repository") {
			t.Fatalf("Execute() error = %v, want repo conflict error", err)
		}
		if service.called {
			t.Fatal("DeletePull called on --repo conflict")
		}
	})
}

type testPullMergeService struct {
	called bool
	input  app.MergePullInput
	result *backend.MergePullResult
	err    error
}

func (s *testPullMergeService) TargetFromCWD(context.Context) (backend.Target, error) {
	return backend.Target{Handle: "alice.example", Repo: "project"}, nil
}

func (s *testPullMergeService) MergePull(_ context.Context, input app.MergePullInput) (*backend.MergePullResult, error) {
	s.called = true
	s.input = input
	if s.err != nil {
		return nil, s.err
	}
	if s.result != nil {
		return s.result, nil
	}
	return &backend.MergePullResult{
		Rkey:           input.Rkey,
		Style:          string(input.Style),
		Merged:         true,
		StatusRecorded: true,
	}, nil
}

func TestPRMergeFlagsAndStyles(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		stdin       string
		wantStyle   app.MergeStyle
		wantMessage string
		wantAuthor  *app.MergeAuthor
	}{
		{
			name:      "default uses merge style",
			args:      []string{"--repo", "alice.example/project", "3m2zq4c6pmk2a"},
			wantStyle: app.MergeStyleMerge,
		},
		{
			name:        "explicit merge with message and author",
			args:        []string{"--repo", "alice.example/project", "--merge", "-m", "Custom merge", "--author", "Alice <alice@example.com>", "3m2zq4c6pmk2a"},
			wantStyle:   app.MergeStyleMerge,
			wantMessage: "Custom merge",
			wantAuthor:  &app.MergeAuthor{Name: "Alice", Email: "alice@example.com"},
		},
		{
			name:        "squash with stdin message",
			args:        []string{"--repo", "alice.example/project", "--squash", "--message", "-", "3m2zq4c6pmk2a"},
			stdin:       "    indented subject\n\ndetails\n\n",
			wantStyle:   app.MergeStyleSquash,
			wantMessage: "    indented subject\n\ndetails",
		},
		{
			name:      "rebase flag",
			args:      []string{"--repo", "alice.example/project", "--rebase", "3m2zq4c6pmk2a"},
			wantStyle: app.MergeStyleRebase,
		},
		{
			name:      "explicitly false rebase allows squash",
			args:      []string{"--repo", "alice.example/project", "--rebase=false", "--squash", "3m2zq4c6pmk2a"},
			wantStyle: app.MergeStyleSquash,
		},
		{
			name:        "explicitly false rebase allows custom message",
			args:        []string{"--repo", "alice.example/project", "--rebase=false", "-m", "Custom", "3m2zq4c6pmk2a"},
			wantStyle:   app.MergeStyleMerge,
			wantMessage: "Custom",
		},
		{
			name:        "stdin literal dash message preserved",
			args:        []string{"--repo", "alice.example/project", "--squash", "-m", "-", "3m2zq4c6pmk2a"},
			stdin:       "-",
			wantStyle:   app.MergeStyleSquash,
			wantMessage: "-",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			service := &testPullMergeService{}
			command := newPRMergeCommand(service)
			var stdout bytes.Buffer
			command.SetArgs(tc.args)
			command.SetIn(strings.NewReader(tc.stdin))
			command.SetOut(&stdout)
			command.SetErr(&bytes.Buffer{})

			if err := command.Execute(); err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			if !service.called {
				t.Fatal("MergePull() was not called")
			}
			if service.input.Rkey != "3m2zq4c6pmk2a" || service.input.Style != tc.wantStyle || service.input.Message != tc.wantMessage {
				t.Fatalf("input = %+v, want style=%q message=%q", service.input, tc.wantStyle, tc.wantMessage)
			}
			if tc.wantAuthor == nil {
				if service.input.Author != nil {
					t.Fatalf("Author = %+v, want nil", service.input.Author)
				}
			} else if service.input.Author == nil || service.input.Author.Name != tc.wantAuthor.Name || service.input.Author.Email != tc.wantAuthor.Email {
				t.Fatalf("Author = %+v, want %+v", service.input.Author, tc.wantAuthor)
			}
			if got := stdout.String(); got != "Pull request 3m2zq4c6pmk2a merged\n" {
				t.Fatalf("stdout = %q", got)
			}
		})
	}
}

func TestPRMergeFlagConflictsAndValidation(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		stdin string
	}{
		{
			name: "merge and squash conflict",
			args: []string{"--repo", "alice.example/project", "--merge", "--squash", "3m2zq4c6pmk2a"},
		},
		{
			name: "squash and rebase conflict",
			args: []string{"--repo", "alice.example/project", "--squash", "--rebase", "3m2zq4c6pmk2a"},
		},
		{
			name: "merge and rebase conflict",
			args: []string{"--repo", "alice.example/project", "--merge", "--rebase", "3m2zq4c6pmk2a"},
		},
		{
			name: "rebase and message conflict",
			args: []string{"--repo", "alice.example/project", "--rebase", "-m", "Custom", "3m2zq4c6pmk2a"},
		},
		{
			name: "rebase and author conflict",
			args: []string{"--repo", "alice.example/project", "--rebase", "--author", "Alice <alice@example.com>", "3m2zq4c6pmk2a"},
		},
		{
			name: "invalid author rejected before service call",
			args: []string{"--repo", "alice.example/project", "--squash", "--author", "not-an-author", "3m2zq4c6pmk2a"},
		},
		{
			name: "empty author rejected before service call",
			args: []string{"--repo", "alice.example/project", "--squash", "--author", "", "3m2zq4c6pmk2a"},
		},
		{
			name:  "oversized stdin message rejected",
			args:  []string{"--repo", "alice.example/project", "--squash", "-m", "-", "3m2zq4c6pmk2a"},
			stdin: strings.Repeat("a", app.MaxMergeCommitMessageBytes+1),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			service := &testPullMergeService{}
			command := newPRMergeCommand(service)
			command.SetArgs(tc.args)
			command.SetIn(strings.NewReader(tc.stdin))
			command.SetOut(&bytes.Buffer{})
			command.SetErr(&bytes.Buffer{})

			if err := command.Execute(); err == nil {
				t.Fatal("Execute() succeeded, want error")
			}
			if service.called {
				t.Fatal("MergePull() was called despite invalid flags")
			}
		})
	}
}

func TestPRMergeStructuredOutputsIncludeStyle(t *testing.T) {
	t.Run("json", func(t *testing.T) {
		service := &testPullMergeService{}
		command := newPRMergeCommand(service)
		command.Flags().Bool("json", false, "")
		command.Flags().Bool("markdown", false, "")
		var stdout bytes.Buffer
		command.SetArgs([]string{"--json", "--repo", "alice.example/project", "--squash", "3m2zq4c6pmk2a"})
		command.SetOut(&stdout)
		command.SetErr(&bytes.Buffer{})

		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		var result backend.MergePullResult
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("Unmarshal() error = %v (stdout=%q)", err, stdout.String())
		}
		if result.Rkey != "3m2zq4c6pmk2a" || result.Style != "squash" || !result.Merged || !result.StatusRecorded {
			t.Fatalf("result = %+v", result)
		}
	})

	t.Run("markdown", func(t *testing.T) {
		service := &testPullMergeService{}
		command := newPRMergeCommand(service)
		command.Flags().Bool("json", false, "")
		command.Flags().Bool("markdown", false, "")
		var stdout bytes.Buffer
		command.SetArgs([]string{"--markdown", "--repo", "alice.example/project", "--rebase", "3m2zq4c6pmk2a"})
		command.SetOut(&stdout)
		command.SetErr(&bytes.Buffer{})

		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if !strings.Contains(stdout.String(), "- **Style:** rebase\n") {
			t.Fatalf("markdown stdout = %q", stdout.String())
		}
	})
}

type pullUpdateRecorder struct {
	target backend.Target
	got    app.UpdatePullRoundInput
	result *backend.PRUpdateResult
	err    error
	called bool
}

func (r *pullUpdateRecorder) TargetFromCWD(context.Context) (backend.Target, error) {
	return r.target, nil
}

func (r *pullUpdateRecorder) UpdatePullRound(_ context.Context, input app.UpdatePullRoundInput) (*backend.PRUpdateResult, error) {
	r.called = true
	r.got = input
	if r.err != nil {
		return nil, r.err
	}
	if r.result != nil {
		return r.result, nil
	}
	return &backend.PRUpdateResult{
		Rkey:    input.Rkey,
		URI:     "at://did:plc:repo/org.tangled.review.patch/p1",
		CID:     "bafytest",
		Version: 1,
	}, nil
}

func newTestPRUpdateRoot(sub *cobra.Command) *cobra.Command {
	root := &cobra.Command{Use: "tg", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().Bool("json", false, "")
	root.PersistentFlags().Bool("markdown", false, "")
	root.AddCommand(sub)
	return root
}

func TestPRUpdateFlags(t *testing.T) {
	command := NewPRUpdateCommand(&app.Service{})
	for _, want := range []struct {
		name      string
		shorthand string
	}{
		{name: "base", shorthand: "B"},
		{name: "head", shorthand: "H"},
		{name: "repo", shorthand: "R"},
		{name: "source-repo", shorthand: ""},
		{name: "source-branch", shorthand: ""},
		{name: "after", shorthand: ""},
	} {
		flag := command.Flags().Lookup(want.name)
		if flag == nil {
			t.Fatalf("pr update has no --%s flag", want.name)
		}
		if flag.Shorthand != want.shorthand {
			t.Fatalf("--%s shorthand = %q, want %q", want.name, flag.Shorthand, want.shorthand)
		}
	}
}

func TestPRUpdatePassesFlagsAndHandlesZeroAfter(t *testing.T) {
	t.Run("explicit flags including after=0", func(t *testing.T) {
		recorder := &pullUpdateRecorder{}
		root := newTestPRUpdateRoot(NewPRUpdateCommand(recorder))
		var stdout bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&bytes.Buffer{})
		root.SetArgs([]string{
			"--json", "update",
			"--repo", "alice.test/repo",
			"--source-repo", "bob.test/fork",
			"--source-branch", "fix-crash",
			"--base", "HEAD~2",
			"--head", "HEAD",
			"--after", "0",
			"17",
		})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if !recorder.called {
			t.Fatal("UpdatePullRound was not called")
		}
		if recorder.got.Rkey != "17" || recorder.got.Target.Handle != "alice.test" || recorder.got.Target.Repo != "repo" {
			t.Fatalf("target/rkey = %+v", recorder.got)
		}
		if recorder.got.Source == nil || recorder.got.Source.Handle != "bob.test" || recorder.got.Source.Repo != "fork" {
			t.Fatalf("source = %+v", recorder.got.Source)
		}
		if recorder.got.SourceBranch != "fix-crash" || recorder.got.Base != "HEAD~2" || recorder.got.Head != "HEAD" {
			t.Fatalf("revisions = %+v", recorder.got)
		}
		if recorder.got.After == nil || *recorder.got.After != 0 {
			t.Fatalf("After = %v, want 0", recorder.got.After)
		}
		var out backend.PRUpdateResult
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid json %q: %v", stdout.String(), err)
		}
		if out.Version != 1 {
			t.Fatalf("json version = %d, want 1", out.Version)
		}
	})

	t.Run("omitted after passes nil", func(t *testing.T) {
		recorder := &pullUpdateRecorder{target: backend.Target{Handle: "alice.test", Repo: "repo"}}
		root := newTestPRUpdateRoot(NewPRUpdateCommand(recorder))
		var stdout bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&bytes.Buffer{})
		root.SetArgs([]string{"--markdown", "update", "17"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if recorder.got.After != nil {
			t.Fatalf("After = %v, want nil", *recorder.got.After)
		}
		if !strings.Contains(stdout.String(), "- **Version:** 1") {
			t.Fatalf("markdown missing Version: %q", stdout.String())
		}
	})

	t.Run("leading zero after parses as decimal", func(t *testing.T) {
		recorder := &pullUpdateRecorder{target: backend.Target{Handle: "alice.test", Repo: "repo"}}
		root := newTestPRUpdateRoot(NewPRUpdateCommand(recorder))
		root.SetOut(&bytes.Buffer{})
		root.SetErr(&bytes.Buffer{})
		root.SetArgs([]string{"update", "--after", "010", "17"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if recorder.got.After == nil || *recorder.got.After != 10 {
			t.Fatalf("After = %v, want 10 (decimal, not octal)", recorder.got.After)
		}
	})
}

func TestPRUpdateRejectsInvalidFlagValues(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "negative after", args: []string{"update", "--after", "-1", "17"}, want: "--after must be 0 or greater"},
		{name: "hex after", args: []string{"update", "--after", "0x10", "17"}, want: "invalid --after value"},
		{name: "plus after", args: []string{"update", "--after", "+1", "17"}, want: "invalid --after value"},
		{name: "empty after", args: []string{"update", "--after", " ", "17"}, want: "invalid --after value"},
		{name: "empty head", args: []string{"update", "--head", "   ", "17"}, want: "--head must not be empty"},
		{name: "empty base", args: []string{"update", "--base", " ", "17"}, want: "--base must not be empty"},
		{name: "empty source-branch", args: []string{"update", "--source-branch", " ", "17"}, want: "--source-branch must not be empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &pullUpdateRecorder{target: backend.Target{Handle: "alice.test", Repo: "repo"}}
			root := newTestPRUpdateRoot(NewPRUpdateCommand(recorder))
			root.SetOut(&bytes.Buffer{})
			root.SetErr(&bytes.Buffer{})
			root.SetArgs(tc.args)
			err := root.Execute()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want containing %q", err, tc.want)
			}
			if recorder.called {
				t.Fatal("UpdatePullRound was called for invalid flag input")
			}
		})
	}
}

func TestPRUpdateOmitsRecordKeyToInferCurrentBranch(t *testing.T) {
	recorder := &pullUpdateRecorder{target: backend.Target{Handle: "alice.example", Repo: "project"}}
	command := NewPRUpdateCommand(recorder)
	command.SetArgs([]string{"--repo", "upstream.example/project", "--source-repo", "alice.example/project", "--base", "upstream/main"})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !recorder.called {
		t.Fatal("UpdatePullRound was not called")
	}
	if recorder.got.Rkey != "" || recorder.got.RepoDir == "" || recorder.got.Base != "upstream/main" {
		t.Fatalf("input = %+v", recorder.got)
	}
	if recorder.got.Source == nil || recorder.got.Source.String() != "alice.example/project" {
		t.Fatalf("source = %+v", recorder.got.Source)
	}
}

func TestPRUpdateExplicitRecordKey(t *testing.T) {
	recorder := &pullUpdateRecorder{target: backend.Target{Handle: "alice.example", Repo: "project"}}
	command := NewPRUpdateCommand(recorder)
	command.SetArgs([]string{"17"})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if recorder.got.Rkey != "17" || recorder.got.RepoDir == "" {
		t.Fatalf("input = %+v", recorder.got)
	}
}

func TestPRUpdateRejectsEmptyExplicitRecordKey(t *testing.T) {
	recorder := &pullUpdateRecorder{target: backend.Target{Handle: "alice.example", Repo: "project"}}
	command := NewPRUpdateCommand(recorder)
	command.SetArgs([]string{""})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err == nil {
		t.Fatal("Execute() succeeded, want error for empty explicit record key")
	}
	if recorder.called {
		t.Fatal("UpdatePullRound was called for empty explicit record key")
	}
}

func TestPRUpdateAcceptsURLAndATURI(t *testing.T) {
	t.Run("web URL resolves repo and rkey", func(t *testing.T) {
		recorder := &pullUpdateRecorder{target: backend.Target{Handle: "other.example", Repo: "other"}}
		command := NewPRUpdateCommand(recorder)
		command.SetArgs([]string{"https://tangled.org/upstream.example/project/pulls/42/latest"})
		command.SetOut(io.Discard)
		command.SetErr(io.Discard)

		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if !recorder.called || recorder.got.Rkey != "42" || recorder.got.Target.String() != "upstream.example/project" {
			t.Fatalf("called=%v input=%+v", recorder.called, recorder.got)
		}
	})

	t.Run("AT URI resolves repo DID and rkey", func(t *testing.T) {
		recorder := &pullUpdateRecorder{}
		command := NewPRUpdateCommand(recorder)
		command.SetArgs([]string{"at://did:plc:repo/org.tangled.track.ticket/42"})
		command.SetOut(io.Discard)
		command.SetErr(io.Discard)

		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if !recorder.called || recorder.got.Rkey != "42" || recorder.got.Target.RepoDID != "did:plc:repo" {
			t.Fatalf("called=%v input=%+v", recorder.called, recorder.got)
		}
	})

	t.Run("rejects conflicting --repo with URL", func(t *testing.T) {
		recorder := &pullUpdateRecorder{}
		command := NewPRUpdateCommand(recorder)
		command.SetArgs([]string{"--repo", "other.example/other", "https://tangled.org/upstream.example/project/pulls/42"})
		command.SetOut(io.Discard)
		command.SetErr(io.Discard)

		if err := command.Execute(); err == nil {
			t.Fatal("Execute() succeeded, want error for conflicting --repo and URL")
		}
		if recorder.called {
			t.Fatal("UpdatePullRound was called for conflicting --repo and URL")
		}
	})
}

type testPullViewService struct {
	target   backend.Target
	rkey     string
	options  app.ViewOptions
	calls    int
	webCalls int
	webURL   string
}

func (*testPullViewService) TargetFromCWD(context.Context) (backend.Target, error) {
	return backend.Target{Handle: "alice.example", Repo: "project"}, nil
}

func (s *testPullViewService) PullWebURL(_ context.Context, target backend.Target, rkey string, opts ...app.ViewOptions) (string, error) {
	s.webCalls++
	s.target = target
	s.rkey = rkey
	if len(opts) > 0 {
		s.options = opts[0]
	}
	if s.webURL != "" {
		return s.webURL, nil
	}
	return "https://tangled.org/alice.example/project/pulls/42", nil
}

func (s *testPullViewService) ViewPull(_ context.Context, target backend.Target, rkey string, opts ...app.ViewOptions) (*backend.ViewResult, error) {
	s.calls++
	s.target = target
	s.rkey = rkey
	if len(opts) > 0 {
		s.options = opts[0]
	}
	return &backend.ViewResult{
		Rkey:         "42",
		Title:        "Inferred PR",
		State:        "open",
		Author:       backend.Author{Handle: "alice.example"},
		CreatedAt:    "2026-10-01T00:00:00Z",
		SourceBranch: "feature",
		TargetBranch: "main",
		RoundCount:   1,
	}, nil
}

func TestPRViewOmitsRecordKeyToInferCurrentBranch(t *testing.T) {
	service := &testPullViewService{}
	command := newPRViewCommand(service)
	command.SetArgs([]string{"--repo", "upstream.example/project", "--source-repo", "alice.example/project", "--comments", "--checks"})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if service.calls != 1 {
		t.Fatalf("ViewPull calls = %d, want 1", service.calls)
	}
	if service.rkey != "" {
		t.Fatalf("rkey = %q, want empty", service.rkey)
	}
	if service.options.RepoDir == "" || !service.options.Comments || !service.options.Checks {
		t.Fatalf("options = %+v", service.options)
	}
	if service.options.Source == nil || service.options.Source.String() != "alice.example/project" {
		t.Fatalf("source = %+v", service.options.Source)
	}
}

func TestPRViewRejectsSourceRepoWithExplicitRecordKey(t *testing.T) {
	service := &testPullViewService{}
	command := newPRViewCommand(service)
	command.SetArgs([]string{"--source-repo", "alice.example/project", "17"})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err == nil {
		t.Fatal("Execute() succeeded, want error when combining --source-repo with explicit record key")
	}
	if service.calls != 0 {
		t.Fatalf("ViewPull calls = %d, want 0", service.calls)
	}
}

func TestPRViewExplicitRecordKeySkipsRepoDir(t *testing.T) {
	service := &testPullViewService{}
	command := newPRViewCommand(service)
	command.SetArgs([]string{"--repo", "alice.example/project", "17"})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if service.rkey != "17" || service.options.RepoDir != "" {
		t.Fatalf("rkey=%q options=%+v", service.rkey, service.options)
	}
}

func TestPRViewRejectsEmptyExplicitRecordKey(t *testing.T) {
	service := &testPullViewService{}
	command := newPRViewCommand(service)
	command.SetArgs([]string{""})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)

	if err := command.Execute(); err == nil {
		t.Fatal("Execute() succeeded, want error for empty explicit record key")
	}
	if service.calls != 0 {
		t.Fatalf("ViewPull calls = %d, want 0", service.calls)
	}
}

func TestPRViewWebInfersCurrentBranch(t *testing.T) {
	service := &testPullViewService{
		webURL: "https://tangled.org/upstream.example/project/pulls/42",
	}
	var opened string
	stubBrowserOpener(t, func(_ context.Context, rawURL string) error {
		opened = rawURL
		return nil
	})

	root := wrapCommandWithOutputFlags(newPRViewCommand(service))
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"view", "--repo", "upstream.example/project", "--source-repo", "alice.example/project", "--web"})

	if err := root.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if service.webCalls != 1 || service.calls != 0 {
		t.Fatalf("webCalls=%d viewCalls=%d, want 1 and 0", service.webCalls, service.calls)
	}
	if service.rkey != "" || service.options.RepoDir == "" {
		t.Fatalf("rkey=%q options=%+v, want empty rkey and non-empty RepoDir", service.rkey, service.options)
	}
	if service.options.Source == nil || service.options.Source.String() != "alice.example/project" {
		t.Fatalf("source = %+v, want alice.example/project", service.options.Source)
	}
	if opened != service.webURL {
		t.Fatalf("opened = %q, want %q", opened, service.webURL)
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), service.webURL) {
		t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

func TestPRViewWebExplicitRecordKeySkipsRepoDir(t *testing.T) {
	service := &testPullViewService{
		webURL: "https://tangled.org/alice.example/project/pulls/17",
	}
	var opened string
	stubBrowserOpener(t, func(_ context.Context, rawURL string) error {
		opened = rawURL
		return nil
	})

	root := wrapCommandWithOutputFlags(newPRViewCommand(service))
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"view", "--repo", "alice.example/project", "--web", "17"})

	if err := root.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if service.webCalls != 1 || service.calls != 0 {
		t.Fatalf("webCalls=%d viewCalls=%d, want 1 and 0", service.webCalls, service.calls)
	}
	if service.rkey != "17" || service.options.RepoDir != "" || service.options.Source != nil {
		t.Fatalf("rkey=%q options=%+v", service.rkey, service.options)
	}
	if opened != service.webURL {
		t.Fatalf("opened = %q, want %q", opened, service.webURL)
	}
}

func TestPRViewWebRejectsJSONWithoutRecordKey(t *testing.T) {
	service := &testPullViewService{}
	root := wrapCommandWithOutputFlags(newPRViewCommand(service))
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"view", "--web", "--json"})

	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "--web cannot be used with --json or --markdown") {
		t.Fatalf("Execute() error = %v", err)
	}
	if service.webCalls != 0 || service.calls != 0 {
		t.Fatalf("webCalls=%d viewCalls=%d, want 0 and 0", service.webCalls, service.calls)
	}
}

func TestPRViewAcceptsURLAndATURI(t *testing.T) {
	t.Run("web URL resolves repo and rkey", func(t *testing.T) {
		service := &testPullViewService{}
		command := newPRViewCommand(service)
		command.SetArgs([]string{"https://tangled.org/upstream.example/project/pulls/42"})
		command.SetOut(io.Discard)
		command.SetErr(io.Discard)

		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.calls != 1 || service.rkey != "42" || service.target.String() != "upstream.example/project" || service.options.RepoDir != "" {
			t.Fatalf("calls=%d target=%+v rkey=%q options=%+v", service.calls, service.target, service.rkey, service.options)
		}
	})

	t.Run("AT URI with --web resolves repo DID and rkey", func(t *testing.T) {
		service := &testPullViewService{
			webURL: "https://tangled.org/upstream.example/project/pulls/42",
		}
		var opened string
		stubBrowserOpener(t, func(_ context.Context, rawURL string) error {
			opened = rawURL
			return nil
		})

		root := wrapCommandWithOutputFlags(newPRViewCommand(service))
		root.SetOut(io.Discard)
		root.SetErr(io.Discard)
		root.SetArgs([]string{"view", "--web", "at://did:plc:repo/org.tangled.track.ticket/42"})

		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.webCalls != 1 || service.calls != 0 || service.rkey != "42" || service.target.RepoDID != "did:plc:repo" || opened != service.webURL {
			t.Fatalf("webCalls=%d calls=%d target=%+v rkey=%q opened=%q", service.webCalls, service.calls, service.target, service.rkey, opened)
		}
	})

	t.Run("rejects --source-repo with URL", func(t *testing.T) {
		service := &testPullViewService{}
		command := newPRViewCommand(service)
		command.SetArgs([]string{"--source-repo", "alice.example/fork", "https://tangled.org/upstream.example/project/pulls/42"})
		command.SetOut(io.Discard)
		command.SetErr(io.Discard)

		if err := command.Execute(); err == nil {
			t.Fatal("Execute() succeeded, want error combining --source-repo with PR URL")
		}
		if service.calls != 0 {
			t.Fatalf("calls = %d, want 0", service.calls)
		}
	})
}

type watchCommandService struct{ inputs []backend.PullWatchInput }

func (*watchCommandService) TargetFromCWD(context.Context) (backend.Target, error) {
	return backend.Target{}, errors.New("unexpected target detection")
}

func (service *watchCommandService) WatchPullBatch(_ context.Context, input backend.PullWatchInput) (*backend.PullWatchResult, error) {
	service.inputs = append(service.inputs, input)
	if len(service.inputs) > 1 {
		return nil, errors.New("end test stream")
	}
	return &backend.PullWatchResult{Events: []backend.PullWatchEvent{{ID: "one", Type: "ticket.updated", Data: json.RawMessage(`{"title":"edited"}`), Cursor: "next"}, {ID: "two", Type: "round.discovered", Data: json.RawMessage(`{"head":"abc"}`), Cursor: "last"}}, Cursor: "last", Errors: []backend.PullWatchError{}, Coverage: map[string]string{}}, nil
}

func TestPRWatchStreamsNDJSONAndContinuesFromDeliveredCursor(t *testing.T) {
	service := &watchCommandService{}
	command := NewPRWatchCommand(service)
	command.SilenceUsage = true
	command.SilenceErrors = true
	command.Flags().Bool("json", false, "")
	command.SetArgs([]string{"99", "--repo", "alice.test/repo", "--json", "--cursor=before"})
	var output bytes.Buffer
	command.SetOut(&output)
	if err := command.Execute(); err == nil || err.Error() != "end test stream" {
		t.Fatalf("err=%v", err)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("output=%s", output.String())
	}
	for _, line := range lines {
		var event backend.PullWatchEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
	}
	if len(service.inputs) != 2 || service.inputs[0].Cursor != "before" || service.inputs[1].Cursor != "last" || service.inputs[0].Target.Handle != "alice.test" {
		t.Fatalf("inputs=%+v", service.inputs)
	}
}

func TestPRWatchBatchReturnsOneEnvelope(t *testing.T) {
	service := &watchCommandService{}
	command := NewPRWatchCommand(service)
	command.SilenceUsage = true
	command.SilenceErrors = true
	command.Flags().Bool("json", false, "")
	command.SetArgs([]string{"99", "--repo", "alice.test/repo", "--json", "--batch"})
	var output bytes.Buffer
	command.SetOut(&output)
	if err := command.Execute(); err != nil {
		t.Fatal(err)
	}
	var result backend.PullWatchResult
	if err := json.Unmarshal(output.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Events) != 2 || result.Cursor != "last" || len(service.inputs) != 1 {
		t.Fatalf("result=%+v", result)
	}
}
