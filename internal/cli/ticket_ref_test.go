package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func TestIssueAndPRCommandsAcceptURLAndATURIWithoutRepoOrCWD(t *testing.T) {
	t.Run("issue edit resolves URL without CWD and rejects pull URL", func(t *testing.T) {
		recorder := &ticketRefEditRecorder{}
		cmd := newIssueEditCommand(recorder)
		cmd.SetArgs([]string{"https://tangled.org/aly.gg/tg/issues/122", "--title", "Updated"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if recorder.cwdCalls != 0 {
			t.Fatalf("TargetFromCWD called %d times, want 0", recorder.cwdCalls)
		}
		if recorder.input.Target != (app.Target{Handle: "aly.gg", Repo: "tg"}) || recorder.input.Rkey != "122" {
			t.Fatalf("input = %+v", recorder.input)
		}

		bad := newIssueEditCommand(recorder)
		bad.SetArgs([]string{"https://tangled.org/aly.gg/tg/pulls/123", "--title", "Updated"})
		bad.SetOut(io.Discard)
		bad.SetErr(io.Discard)
		if err := bad.Execute(); err == nil || !strings.Contains(err.Error(), "points to a pull request, not an issue") {
			t.Fatalf("pull URL on issue edit error = %v", err)
		}
	})

	t.Run("pr edit resolves AT URI without CWD and rejects conflicting --repo", func(t *testing.T) {
		recorder := &ticketRefEditRecorder{}
		cmd := newPREditCommand(recorder)
		cmd.SetArgs([]string{"at://did:plc:repo/org.tangled.track.ticket/123", "--title", "Updated"})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if recorder.cwdCalls != 0 {
			t.Fatalf("TargetFromCWD called %d times, want 0", recorder.cwdCalls)
		}
		if recorder.input.Target != (app.Target{RepoDID: "did:plc:repo"}) || recorder.input.Rkey != "123" {
			t.Fatalf("input = %+v", recorder.input)
		}

		conflict := newPREditCommand(recorder)
		conflict.SetArgs([]string{"https://tangled.org/aly.gg/tg/pulls/123/latest", "--repo", "other.test/repo", "--title", "Updated"})
		conflict.SetOut(io.Discard)
		conflict.SetErr(io.Discard)
		if err := conflict.Execute(); err == nil || !strings.Contains(err.Error(), "conflicts with pull request repository") {
			t.Fatalf("conflicting --repo error = %v", err)
		}
	})

	t.Run("issue and pr comment resolve URL and fail before opening editor on conflict", func(t *testing.T) {
		t.Setenv("EDITOR", filepath.Join(t.TempDir(), "missing-editor"))
		svc := &ticketRefCommentRecorder{}
		issueCmd := newIssueCommentCommand(svc)
		issueCmd.SetArgs([]string{"https://tangled.org/@aly.gg/tg/issues/122#comment-abc", "--body", "Hello"})
		issueCmd.SetOut(io.Discard)
		issueCmd.SetErr(io.Discard)
		if err := issueCmd.Execute(); err != nil {
			t.Fatalf("issue comment Execute() error = %v", err)
		}
		if svc.target != (app.Target{Handle: "aly.gg", Repo: "tg"}) || svc.rkey != "122" {
			t.Fatalf("got (%+v, %q)", svc.target, svc.rkey)
		}

		prCmd := newPRCommentCommand(svc)
		prCmd.SetArgs([]string{"https://tangled.org/aly.gg/tg/pulls/123/latest", "--body", "LGTM"})
		prCmd.SetOut(io.Discard)
		prCmd.SetErr(io.Discard)
		if err := prCmd.Execute(); err != nil {
			t.Fatalf("pr comment Execute() error = %v", err)
		}
		if svc.target != (app.Target{Handle: "aly.gg", Repo: "tg"}) || svc.rkey != "123" {
			t.Fatalf("got (%+v, %q)", svc.target, svc.rkey)
		}

		conflictCmd := newPRCommentCommand(svc)
		conflictCmd.SetArgs([]string{"https://tangled.org/aly.gg/tg/pulls/123", "--repo", "other.test/repo"})
		conflictCmd.SetOut(io.Discard)
		conflictCmd.SetErr(io.Discard)
		if err := conflictCmd.Execute(); err == nil || !strings.Contains(err.Error(), "conflicts with pull request repository") {
			t.Fatalf("conflicting comment error = %v", err)
		}
	})

	t.Run("pr watch resolves web URL and AT URI without CWD", func(t *testing.T) {
		svc := &watchCommandService{}
		cmd := newPRWatchCommand(svc)
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.Flags().Bool("json", false, "")
		cmd.SetArgs([]string{"https://tangled.org/aly.gg/tg/pulls/123/latest", "--json", "--batch"})
		var out bytes.Buffer
		cmd.SetOut(&out)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if len(svc.inputs) != 1 || svc.inputs[0].Target != (app.Target{Handle: "aly.gg", Repo: "tg"}) || svc.inputs[0].Rkey != "123" {
			t.Fatalf("inputs = %+v", svc.inputs)
		}

		svc2 := &watchCommandService{}
		cmd2 := newPRWatchCommand(svc2)
		cmd2.SilenceUsage = true
		cmd2.SilenceErrors = true
		cmd2.Flags().Bool("json", false, "")
		cmd2.SetArgs([]string{"at://did:plc:repo/org.tangled.track.ticket/99", "--json", "--batch"})
		cmd2.SetOut(io.Discard)
		if err := cmd2.Execute(); err != nil {
			t.Fatalf("Execute(AT URI) error = %v", err)
		}
		if len(svc2.inputs) != 1 || svc2.inputs[0].Target != (app.Target{RepoDID: "did:plc:repo"}) || svc2.inputs[0].Rkey != "99" {
			t.Fatalf("inputs = %+v", svc2.inputs)
		}
	})

	t.Run("issue and pr view --web pass resolved target and rkey from URL and AT URI", func(t *testing.T) {
		issueSvc := &fakeWebService{issueURL: "https://tangled.org/alice.test/demo/issues/109"}
		var opened string
		stubBrowserOpener(t, func(_ context.Context, rawURL string) error {
			opened = rawURL
			return nil
		})
		issueRoot := wrapCommandWithOutputFlags(newIssueViewCommand(issueSvc))
		issueRoot.SetOut(io.Discard)
		issueRoot.SetErr(io.Discard)
		issueRoot.SetArgs([]string{"view", "--web", "https://tangled.org/alice.test/demo/issues/109"})
		if err := issueRoot.Execute(); err != nil {
			t.Fatalf("issue view --web error = %v", err)
		}
		if issueSvc.gotTarget != (app.Target{Handle: "alice.test", Repo: "demo"}) || issueSvc.gotID != "109" || opened != issueSvc.issueURL {
			t.Fatalf("issue view --web got target=%+v id=%q opened=%q", issueSvc.gotTarget, issueSvc.gotID, opened)
		}
		if issueSvc.viewCalled {
			t.Fatal("ViewIssue called when --web was set")
		}

		prSvc := &fakeWebService{pullURL: "https://tangled.org/alice.test/demo/pulls/123"}
		opened = ""
		prRoot := wrapCommandWithOutputFlags(newPRViewCommand(prSvc))
		prRoot.SetOut(io.Discard)
		prRoot.SetErr(io.Discard)
		prRoot.SetArgs([]string{"view", "--web", "at://did:plc:repo/org.tangled.track.ticket/123"})
		if err := prRoot.Execute(); err != nil {
			t.Fatalf("pr view --web error = %v", err)
		}
		if prSvc.gotTarget != (app.Target{RepoDID: "did:plc:repo"}) || prSvc.gotID != "123" || opened != prSvc.pullURL {
			t.Fatalf("pr view --web got target=%+v id=%q opened=%q", prSvc.gotTarget, prSvc.gotID, opened)
		}
		if prSvc.viewCalled {
			t.Fatal("ViewPull called when --web was set")
		}
	})

	t.Run("all issue, PR, and stream commands reject mismatched URL kind and conflicting --repo before network", func(t *testing.T) {
		svc := &app.Service{}
		cases := []struct {
			name    string
			cmd     func() *cobra.Command
			args    []string
			wantErr string
		}{
			{
				name:    "issue view rejects pull URL",
				cmd:     func() *cobra.Command { return newIssueViewCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/pulls/123"},
				wantErr: "points to a pull request, not an issue",
			},
			{
				name:    "issue close rejects conflicting --repo",
				cmd:     func() *cobra.Command { return newIssueCloseCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/issues/122", "--repo", "aly.gg/other"},
				wantErr: "conflicts with issue repository",
			},
			{
				name:    "issue complete rejects bad AT URI collection",
				cmd:     func() *cobra.Command { return newIssueCompleteCommand(svc) },
				args:    []string{"at://did:plc:repo/org.tangled.feed.comment/1"},
				wantErr: "expected org.tangled.track.ticket",
			},
			{
				name:    "issue reopen rejects pull URL",
				cmd:     func() *cobra.Command { return newIssueReopenCommand(svc) },
				args:    []string{"https://tangled.org/did:plc:repo/pulls/123"},
				wantErr: "points to a pull request, not an issue",
			},
			{
				name:    "issue delete rejects pull URL",
				cmd:     func() *cobra.Command { return newIssueDeleteCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/pulls/123", "--yes"},
				wantErr: "points to a pull request, not an issue",
			},
			{
				name:    "issue delete rejects conflicting --repo",
				cmd:     func() *cobra.Command { return newIssueDeleteCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/issues/122", "--repo", "aly.gg/other", "--yes"},
				wantErr: "conflicts with issue repository",
			},
			{
				name:    "pr view rejects issue URL",
				cmd:     func() *cobra.Command { return newPRViewCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/issues/122"},
				wantErr: "points to an issue, not a pull request",
			},
			{
				name:    "pr checks rejects conflicting --repo DID",
				cmd:     func() *cobra.Command { return newPRChecksCommand(svc) },
				args:    []string{"at://did:plc:repo/org.tangled.track.ticket/123", "--repo", "did:plc:other"},
				wantErr: "conflicts with pull request repository",
			},
			{
				name:    "pr diff rejects issue URL",
				cmd:     func() *cobra.Command { return newPRDiffCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/issues/122"},
				wantErr: "points to an issue, not a pull request",
			},
			{
				name:    "pr checkout rejects conflicting --repo",
				cmd:     func() *cobra.Command { return newPRCheckoutCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/pulls/123", "--repo", "aly.gg/other"},
				wantErr: "conflicts with pull request repository",
			},
			{
				name:    "pr close rejects issue URL",
				cmd:     func() *cobra.Command { return newPRCloseCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/issues/122"},
				wantErr: "points to an issue, not a pull request",
			},
			{
				name:    "pr reopen rejects conflicting --repo",
				cmd:     func() *cobra.Command { return newPRReopenCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/pulls/123", "--repo", "aly.gg/other"},
				wantErr: "conflicts with pull request repository",
			},
			{
				name:    "pr update rejects issue URL",
				cmd:     func() *cobra.Command { return newPRUpdateCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/issues/122"},
				wantErr: "points to an issue, not a pull request",
			},
			{
				name:    "pr merge rejects conflicting --repo",
				cmd:     func() *cobra.Command { return newPRMergeCommand(svc) },
				args:    []string{"at://did:plc:repo/org.tangled.track.ticket/123", "--repo", "did:plc:other"},
				wantErr: "conflicts with pull request repository",
			},
			{
				name:    "pr mark-merged rejects issue URL",
				cmd:     func() *cobra.Command { return newPRMarkMergedCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/issues/122"},
				wantErr: "points to an issue, not a pull request",
			},
			{
				name:    "pr delete rejects issue URL",
				cmd:     func() *cobra.Command { return newPRDeleteCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/issues/122", "--yes"},
				wantErr: "points to an issue, not a pull request",
			},
			{
				name:    "pr delete rejects conflicting --repo",
				cmd:     func() *cobra.Command { return newPRDeleteCommand(svc) },
				args:    []string{"https://tangled.org/aly.gg/tg/pulls/123", "--repo", "aly.gg/other", "--yes"},
				wantErr: "conflicts with pull request repository",
			},
			{
				name:    "stream --issue rejects pull URL",
				cmd:     func() *cobra.Command { return newStreamCommand(svc) },
				args:    []string{"--issue", "https://tangled.org/aly.gg/tg/pulls/123"},
				wantErr: "points to a pull request, not an issue",
			},
			{
				name:    "stream --pr rejects issue URL",
				cmd:     func() *cobra.Command { return newStreamCommand(svc) },
				args:    []string{"--pr", "https://tangled.org/aly.gg/tg/issues/122"},
				wantErr: "points to an issue, not a pull request",
			},
			{
				name:    "stream --pr rejects conflicting --repo",
				cmd:     func() *cobra.Command { return newStreamCommand(svc) },
				args:    []string{"--pr", "https://tangled.org/aly.gg/tg/pulls/123", "--repo", "aly.gg/other"},
				wantErr: "conflicts with pull request repository",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cmd := tc.cmd()
				cmd.SilenceUsage = true
				cmd.SilenceErrors = true
				cmd.SetArgs(tc.args)
				cmd.SetOut(io.Discard)
				cmd.SetErr(io.Discard)
				err := cmd.Execute()
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Execute() error = %v, want containing %q", err, tc.wantErr)
				}
			})
		}
	})
}

type ticketRefEditRecorder struct {
	cwdCalls int
	input    app.EditTicketInput
}

func (r *ticketRefEditRecorder) TargetFromCWD(context.Context) (app.Target, error) {
	r.cwdCalls++
	return app.Target{}, errors.New("unexpected CWD detection")
}

func (*ticketRefEditRecorder) ViewIssue(context.Context, app.Target, string, ...app.ViewOptions) (*app.ViewResult, error) {
	return &app.ViewResult{}, nil
}

func (*ticketRefEditRecorder) ViewPull(context.Context, app.Target, string, ...app.ViewOptions) (*app.ViewResult, error) {
	return &app.ViewResult{}, nil
}

func (r *ticketRefEditRecorder) EditIssue(_ context.Context, input app.EditTicketInput) (*app.UpdatedRecordResult, error) {
	r.input = input
	return &app.UpdatedRecordResult{Rkey: input.Rkey}, nil
}

func (r *ticketRefEditRecorder) EditPull(_ context.Context, input app.EditTicketInput) (*app.UpdatedRecordResult, error) {
	r.input = input
	return &app.UpdatedRecordResult{Rkey: input.Rkey}, nil
}

type ticketRefCommentRecorder struct {
	target app.Target
	rkey   string
	body   string
}

func (*ticketRefCommentRecorder) TargetFromCWD(context.Context) (app.Target, error) {
	return app.Target{}, errors.New("unexpected CWD detection")
}

func (r *ticketRefCommentRecorder) CommentIssue(_ context.Context, target app.Target, rkey, body string, _ ...app.CommentOptions) (*app.CreatedRecordResult, error) {
	r.target, r.rkey, r.body = target, rkey, body
	return &app.CreatedRecordResult{URI: "at://did:plc:repo/org.tangled.feed.comment/1"}, nil
}

func (r *ticketRefCommentRecorder) CommentPull(_ context.Context, target app.Target, rkey, body string, _ ...app.CommentOptions) (*app.CreatedRecordResult, error) {
	r.target, r.rkey, r.body = target, rkey, body
	return &app.CreatedRecordResult{URI: "at://did:plc:repo/org.tangled.feed.comment/1"}, nil
}
