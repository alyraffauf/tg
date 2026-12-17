package cli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

type testPullViewService struct {
	target   app.Target
	rkey     string
	options  app.ViewOptions
	calls    int
	webCalls int
	webURL   string
}

func (*testPullViewService) TargetFromCWD(context.Context) (app.Target, error) {
	return app.Target{Handle: "alice.example", Repo: "project"}, nil
}

func (s *testPullViewService) PullWebURL(_ context.Context, target app.Target, rkey string, opts ...app.ViewOptions) (string, error) {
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

func (s *testPullViewService) ViewPull(_ context.Context, target app.Target, rkey string, opts ...app.ViewOptions) (*app.ViewResult, error) {
	s.calls++
	s.target = target
	s.rkey = rkey
	if len(opts) > 0 {
		s.options = opts[0]
	}
	return &app.ViewResult{
		Rkey:         "42",
		Title:        "Inferred PR",
		State:        "open",
		Author:       app.Author{Handle: "alice.example"},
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
