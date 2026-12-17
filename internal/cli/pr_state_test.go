package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type pullUpdateRecorder struct {
	target app.Target
	got    app.UpdatePullRoundInput
	result *app.PRUpdateResult
	err    error
	called bool
}

func (r *pullUpdateRecorder) TargetFromCWD(context.Context) (app.Target, error) {
	return r.target, nil
}

func (r *pullUpdateRecorder) UpdatePullRound(_ context.Context, input app.UpdatePullRoundInput) (*app.PRUpdateResult, error) {
	r.called = true
	r.got = input
	if r.err != nil {
		return nil, r.err
	}
	if r.result != nil {
		return r.result, nil
	}
	return &app.PRUpdateResult{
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
	command := newPRUpdateCommand(&app.Service{})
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
		root := newTestPRUpdateRoot(newPRUpdateCommand(recorder))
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
		var out app.PRUpdateResult
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid json %q: %v", stdout.String(), err)
		}
		if out.Version != 1 {
			t.Fatalf("json version = %d, want 1", out.Version)
		}
	})

	t.Run("omitted after passes nil", func(t *testing.T) {
		recorder := &pullUpdateRecorder{target: app.Target{Handle: "alice.test", Repo: "repo"}}
		root := newTestPRUpdateRoot(newPRUpdateCommand(recorder))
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
		recorder := &pullUpdateRecorder{target: app.Target{Handle: "alice.test", Repo: "repo"}}
		root := newTestPRUpdateRoot(newPRUpdateCommand(recorder))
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
			recorder := &pullUpdateRecorder{target: app.Target{Handle: "alice.test", Repo: "repo"}}
			root := newTestPRUpdateRoot(newPRUpdateCommand(recorder))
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
	recorder := &pullUpdateRecorder{target: app.Target{Handle: "alice.example", Repo: "project"}}
	command := newPRUpdateCommand(recorder)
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
	recorder := &pullUpdateRecorder{target: app.Target{Handle: "alice.example", Repo: "project"}}
	command := newPRUpdateCommand(recorder)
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
	recorder := &pullUpdateRecorder{target: app.Target{Handle: "alice.example", Repo: "project"}}
	command := newPRUpdateCommand(recorder)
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
		recorder := &pullUpdateRecorder{target: app.Target{Handle: "other.example", Repo: "other"}}
		command := newPRUpdateCommand(recorder)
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
		command := newPRUpdateCommand(recorder)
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
		command := newPRUpdateCommand(recorder)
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
