package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type fakeWebService struct {
	cwdTarget   app.Target
	cwdErr      error
	cwdCalls    int
	repoURL     string
	issueURL    string
	pullURL     string
	commentURL  string
	pipelineURL string
	err         error

	gotTarget   app.Target
	gotID       string
	gotWorkflow string
	gotViewOpts app.ViewOptions
	viewCalled  bool
}

func (f *fakeWebService) TargetFromCWD(context.Context) (app.Target, error) {
	f.cwdCalls++
	return f.cwdTarget, f.cwdErr
}

func (f *fakeWebService) ResolveRepoWebURL(_ context.Context, target app.Target) (string, error) {
	f.gotTarget = target
	return f.repoURL, f.err
}

func (f *fakeWebService) IssueWebURL(_ context.Context, target app.Target, rkey string) (string, error) {
	f.gotTarget = target
	f.gotID = rkey
	return f.issueURL, f.err
}

func (f *fakeWebService) PullWebURL(_ context.Context, target app.Target, rkey string, opts ...app.ViewOptions) (string, error) {
	f.gotTarget = target
	f.gotID = rkey
	if len(opts) > 0 {
		f.gotViewOpts = opts[0]
	}
	return f.pullURL, f.err
}

func (f *fakeWebService) CommentWebURL(_ context.Context, target app.Target, commentRef string) (string, error) {
	f.gotTarget = target
	f.gotID = commentRef
	return f.commentURL, f.err
}

func (f *fakeWebService) PipelineWebURL(_ context.Context, target app.Target, pipelineID, workflow string) (string, error) {
	f.gotTarget = target
	f.gotID = pipelineID
	f.gotWorkflow = workflow
	return f.pipelineURL, f.err
}

func (f *fakeWebService) ViewIssue(context.Context, app.Target, string, ...app.ViewOptions) (*app.ViewResult, error) {
	f.viewCalled = true
	return nil, errors.New("unexpected ViewIssue call")
}

func (f *fakeWebService) ViewPull(context.Context, app.Target, string, ...app.ViewOptions) (*app.ViewResult, error) {
	f.viewCalled = true
	return nil, errors.New("unexpected ViewPull call")
}

func (f *fakeWebService) ViewPipeline(context.Context, app.Target, string) (*app.Pipeline, error) {
	f.viewCalled = true
	return nil, errors.New("unexpected ViewPipeline call")
}

func (f *fakeWebService) ViewRepo(context.Context, app.Target) (*app.RepoItem, error) {
	f.viewCalled = true
	return nil, errors.New("unexpected ViewRepo call")
}

func (f *fakeWebService) PipelineStatus(context.Context, app.Target, ...app.PipelineStatusOptions) (*app.PipelineStatusResult, error) {
	return nil, errors.New("unexpected PipelineStatus call")
}

func (f *fakeWebService) RepoReadme(context.Context, app.Target) (string, error) {
	return "", nil
}

func stubBrowserOpener(t *testing.T, fn func(context.Context, string) error) {
	t.Helper()
	prev := openBrowseURL
	openBrowseURL = fn
	t.Cleanup(func() { openBrowseURL = prev })
}

func wrapCommandWithOutputFlags(cmd *cobra.Command) *cobra.Command {
	root := &cobra.Command{Use: "tg", SilenceErrors: true, SilenceUsage: true}
	root.PersistentFlags().Bool("json", false, "Print JSON output")
	root.PersistentFlags().Bool("markdown", false, "Print raw Markdown output")
	root.AddCommand(cmd)
	return root
}

func TestBrowseCommand(t *testing.T) {
	t.Run("opens repo, issue, pull, comment, and pipeline in browser", func(t *testing.T) {
		tests := []struct {
			name         string
			args         []string
			wantURL      string
			wantTarget   app.Target
			wantID       string
			wantWorkflow string
			wantCWDCalls int
		}{
			{
				name:       "repo positional bare DID",
				args:       []string{"browse", "did:plc:repo"},
				wantURL:    "https://tangled.org/alice.test/demo",
				wantTarget: app.Target{RepoDID: "did:plc:repo"},
			},
			{
				name:         "repo from CWD",
				args:         []string{"browse"},
				wantURL:      "https://tangled.org/alice.test/demo",
				wantTarget:   app.Target{Handle: "alice.test", Repo: "demo"},
				wantCWDCalls: 1,
			},
			{
				name:       "issue via --repo",
				args:       []string{"browse", "--repo", "alice.test/demo", "--issue", "109"},
				wantURL:    "https://tangled.org/alice.test/demo/issues/109",
				wantTarget: app.Target{Handle: "alice.test", Repo: "demo"},
				wantID:     "109",
			},
			{
				name:       "pull request via positional repo",
				args:       []string{"browse", "alice.test/demo", "--pr", "123"},
				wantURL:    "https://tangled.org/alice.test/demo/pulls/123",
				wantTarget: app.Target{Handle: "alice.test", Repo: "demo"},
				wantID:     "123",
			},
			{
				name:         "comment rkey from CWD",
				args:         []string{"browse", "--comment", "3n45dvaryg4uu"},
				wantURL:      "https://tangled.org/alice.test/demo/issues/109#comment-3n45dvaryg4uu",
				wantTarget:   app.Target{Handle: "alice.test", Repo: "demo"},
				wantID:       "3n45dvaryg4uu",
				wantCWDCalls: 1,
			},
			{
				name:       "comment AT-URI skips CWD detection",
				args:       []string{"browse", "--comment", "at://did:plc:repo/org.tangled.feed.comment/3n45dvaryg4uu"},
				wantURL:    "https://tangled.org/alice.test/demo/issues/109#comment-3n45dvaryg4uu",
				wantTarget: app.Target{},
				wantID:     "at://did:plc:repo/org.tangled.feed.comment/3n45dvaryg4uu",
			},
			{
				name:       "comment AT-URI with explicit repo passes target for validation",
				args:       []string{"browse", "-R", "alice.test/demo", "--comment", "at://did:plc:repo/org.tangled.feed.comment/3n45dvaryg4uu"},
				wantURL:    "https://tangled.org/alice.test/demo/issues/109#comment-3n45dvaryg4uu",
				wantTarget: app.Target{Handle: "alice.test", Repo: "demo"},
				wantID:     "at://did:plc:repo/org.tangled.feed.comment/3n45dvaryg4uu",
			},
			{
				name:         "pipeline with explicit workflow",
				args:         []string{"browse", "-R", "alice.test/demo", "--pipeline", "3n4vbepgd4m22", "--workflow", "test.yml"},
				wantURL:      "https://tangled.org/alice.test/demo/pipelines/3n4vbepgd4m22/workflow/test.yml",
				wantTarget:   app.Target{Handle: "alice.test", Repo: "demo"},
				wantID:       "3n4vbepgd4m22",
				wantWorkflow: "test.yml",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				svc := &fakeWebService{
					cwdTarget:   app.Target{Handle: "alice.test", Repo: "demo"},
					repoURL:     "https://tangled.org/alice.test/demo",
					issueURL:    "https://tangled.org/alice.test/demo/issues/109",
					pullURL:     "https://tangled.org/alice.test/demo/pulls/123",
					commentURL:  "https://tangled.org/alice.test/demo/issues/109#comment-3n45dvaryg4uu",
					pipelineURL: "https://tangled.org/alice.test/demo/pipelines/3n4vbepgd4m22/workflow/test.yml",
				}
				var opened string
				stubBrowserOpener(t, func(_ context.Context, rawURL string) error {
					opened = rawURL
					return nil
				})

				root := wrapCommandWithOutputFlags(newBrowseCommand(svc))
				var stdout, stderr bytes.Buffer
				root.SetOut(&stdout)
				root.SetErr(&stderr)
				root.SetArgs(tt.args)
				if err := root.Execute(); err != nil {
					t.Fatalf("Execute(%v) error = %v", tt.args, err)
				}
				if opened != tt.wantURL {
					t.Fatalf("opened = %q, want %q", opened, tt.wantURL)
				}
				if svc.gotTarget != tt.wantTarget {
					t.Fatalf("target = %+v, want %+v", svc.gotTarget, tt.wantTarget)
				}
				if svc.gotID != tt.wantID {
					t.Fatalf("id = %q, want %q", svc.gotID, tt.wantID)
				}
				if svc.gotWorkflow != tt.wantWorkflow {
					t.Fatalf("workflow = %q, want %q", svc.gotWorkflow, tt.wantWorkflow)
				}
				if svc.cwdCalls != tt.wantCWDCalls {
					t.Fatalf("cwdCalls = %d, want %d", svc.cwdCalls, tt.wantCWDCalls)
				}
				if !strings.Contains(stderr.String(), tt.wantURL) {
					t.Fatalf("stderr = %q, want URL %q", stderr.String(), tt.wantURL)
				}
				if stdout.Len() != 0 {
					t.Fatalf("stdout = %q, want empty", stdout.String())
				}
			})
		}
	})

	t.Run("no-browser prints plain, json, and markdown without launching browser", func(t *testing.T) {
		const wantURL = "https://tangled.org/alice.test/demo/issues/109#comment-3n45dvaryg4uu"
		launched := false
		stubBrowserOpener(t, func(context.Context, string) error {
			launched = true
			return nil
		})

		svc := &fakeWebService{commentURL: wantURL}

		// Plain
		root := wrapCommandWithOutputFlags(newBrowseCommand(svc))
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&bytes.Buffer{})
		root.SetArgs([]string{"browse", "--no-browser", "--comment", "at://did:plc:repo/org.tangled.feed.comment/3n45dvaryg4uu"})
		if err := root.Execute(); err != nil {
			t.Fatalf("plain --no-browser error = %v", err)
		}
		if out.String() != wantURL+"\n" {
			t.Fatalf("plain output = %q, want %q", out.String(), wantURL+"\n")
		}

		// JSON
		root = wrapCommandWithOutputFlags(newBrowseCommand(svc))
		out.Reset()
		root.SetOut(&out)
		root.SetErr(&bytes.Buffer{})
		root.SetArgs([]string{"browse", "-n", "--json", "--comment", "at://did:plc:repo/org.tangled.feed.comment/3n45dvaryg4uu"})
		if err := root.Execute(); err != nil {
			t.Fatalf("json --no-browser error = %v", err)
		}
		var parsed app.BrowseResult
		if err := json.Unmarshal(out.Bytes(), &parsed); err != nil || parsed.URL != wantURL {
			t.Fatalf("json output = %q (err=%v), want URL %q", out.String(), err, wantURL)
		}

		// Markdown
		root = wrapCommandWithOutputFlags(newBrowseCommand(svc))
		out.Reset()
		root.SetOut(&out)
		root.SetErr(&bytes.Buffer{})
		root.SetArgs([]string{"browse", "-n", "--markdown", "--comment", "at://did:plc:repo/org.tangled.feed.comment/3n45dvaryg4uu"})
		if err := root.Execute(); err != nil {
			t.Fatalf("markdown --no-browser error = %v", err)
		}
		if out.String() != wantURL+"\n" {
			t.Fatalf("markdown output = %q, want %q", out.String(), wantURL+"\n")
		}
		if launched {
			t.Fatal("browser was launched despite --no-browser")
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		tests := []struct {
			name    string
			args    []string
			wantErr string
		}{
			{"workflow without pipeline", []string{"browse", "--workflow", "test.yml"}, "--workflow requires --pipeline"},
			{"positional and repo flag", []string{"browse", "alice.test/demo", "--repo", "bob.test/other"}, "not both"},
			{"json without no-browser", []string{"browse", "alice.test/demo", "--json"}, "--no-browser"},
			{"markdown without no-browser", []string{"browse", "alice.test/demo", "--markdown"}, "--no-browser"},
			{"mutually exclusive flags", []string{"browse", "--issue", "1", "--pr", "2"}, "if any flags in the group"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				svc := &fakeWebService{}
				root := wrapCommandWithOutputFlags(newBrowseCommand(svc))
				root.SetOut(&bytes.Buffer{})
				root.SetErr(&bytes.Buffer{})
				root.SetArgs(tt.args)
				err := root.Execute()
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Execute(%v) error = %v, want substring %q", tt.args, err, tt.wantErr)
				}
			})
		}
	})
}

func TestViewCommandsWebFlag(t *testing.T) {
	tests := []struct {
		name         string
		build        func(*fakeWebService) *cobra.Command
		args         []string
		wantURL      string
		wantID       string
		wantWorkflow string
	}{
		{
			name:    "issue view --web",
			build:   func(s *fakeWebService) *cobra.Command { return newIssueViewCommand(s) },
			args:    []string{"view", "109", "-R", "alice.test/demo", "--web"},
			wantURL: "https://tangled.org/alice.test/demo/issues/109",
			wantID:  "109",
		},
		{
			name:    "pr view --web",
			build:   func(s *fakeWebService) *cobra.Command { return newPRViewCommand(s) },
			args:    []string{"view", "123", "-R", "alice.test/demo", "-w"},
			wantURL: "https://tangled.org/alice.test/demo/pulls/123",
			wantID:  "123",
		},
		{
			name:    "pr view --web infers current branch without record key",
			build:   func(s *fakeWebService) *cobra.Command { return newPRViewCommand(s) },
			args:    []string{"view", "-R", "alice.test/demo", "--source-repo", "bob.test/demo", "-w"},
			wantURL: "https://tangled.org/alice.test/demo/pulls/123",
			wantID:  "",
		},
		{
			name:         "pipeline view --web with workflow",
			build:        func(s *fakeWebService) *cobra.Command { return newPipelineViewCommand(s) },
			args:         []string{"view", "3n4vbepgd4m22", "-R", "alice.test/demo", "--web", "--workflow", "test.yml"},
			wantURL:      "https://tangled.org/alice.test/demo/pipelines/3n4vbepgd4m22/workflow/test.yml",
			wantID:       "3n4vbepgd4m22",
			wantWorkflow: "test.yml",
		},
		{
			name:    "repo view --web",
			build:   func(s *fakeWebService) *cobra.Command { return newRepoViewCommand(s) },
			args:    []string{"view", "alice.test/demo", "--web"},
			wantURL: "https://tangled.org/alice.test/demo",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &fakeWebService{
				repoURL:     "https://tangled.org/alice.test/demo",
				issueURL:    "https://tangled.org/alice.test/demo/issues/109",
				pullURL:     "https://tangled.org/alice.test/demo/pulls/123",
				pipelineURL: "https://tangled.org/alice.test/demo/pipelines/3n4vbepgd4m22/workflow/test.yml",
			}
			var opened string
			stubBrowserOpener(t, func(_ context.Context, rawURL string) error {
				opened = rawURL
				return nil
			})

			root := wrapCommandWithOutputFlags(tt.build(svc))
			var stdout, stderr bytes.Buffer
			root.SetOut(&stdout)
			root.SetErr(&stderr)
			root.SetArgs(tt.args)
			if err := root.Execute(); err != nil {
				t.Fatalf("Execute(%v) error = %v", tt.args, err)
			}
			if opened != tt.wantURL {
				t.Fatalf("opened = %q, want %q", opened, tt.wantURL)
			}
			if svc.gotID != tt.wantID {
				t.Fatalf("id = %q, want %q", svc.gotID, tt.wantID)
			}
			if svc.gotWorkflow != tt.wantWorkflow {
				t.Fatalf("workflow = %q, want %q", svc.gotWorkflow, tt.wantWorkflow)
			}
			if svc.viewCalled {
				t.Fatal("view method was called when --web was set")
			}
			if !strings.Contains(stderr.String(), tt.wantURL) {
				t.Fatalf("stderr = %q, want URL %q", stderr.String(), tt.wantURL)
			}
		})
	}

	t.Run("rejects --web with --json or --markdown", func(t *testing.T) {
		for _, formatFlag := range []string{"--json", "--markdown"} {
			for _, tc := range []struct {
				name  string
				build func(*fakeWebService) *cobra.Command
				args  []string
			}{
				{"issue", func(s *fakeWebService) *cobra.Command { return newIssueViewCommand(s) }, []string{"view", "109", "--web", formatFlag}},
				{"pr", func(s *fakeWebService) *cobra.Command { return newPRViewCommand(s) }, []string{"view", "123", "--web", formatFlag}},
				{"pipeline", func(s *fakeWebService) *cobra.Command { return newPipelineViewCommand(s) }, []string{"view", "p1", "--web", formatFlag}},
				{"repo", func(s *fakeWebService) *cobra.Command { return newRepoViewCommand(s) }, []string{"view", "alice.test/demo", "--web", formatFlag}},
			} {
				t.Run(tc.name+"/"+formatFlag, func(t *testing.T) {
					svc := &fakeWebService{}
					root := wrapCommandWithOutputFlags(tc.build(svc))
					root.SetOut(&bytes.Buffer{})
					root.SetErr(&bytes.Buffer{})
					root.SetArgs(tc.args)
					err := root.Execute()
					if err == nil || !strings.Contains(err.Error(), "--web cannot be used with --json or --markdown") {
						t.Fatalf("Execute(%v) error = %v", tc.args, err)
					}
				})
			}
		}
	})

	t.Run("pipeline view rejects --workflow without --web", func(t *testing.T) {
		svc := &fakeWebService{}
		root := wrapCommandWithOutputFlags(newPipelineViewCommand(svc))
		root.SetOut(&bytes.Buffer{})
		root.SetErr(&bytes.Buffer{})
		root.SetArgs([]string{"view", "p1", "--workflow", "test.yml"})
		err := root.Execute()
		if err == nil || !strings.Contains(err.Error(), "--workflow requires --web") {
			t.Fatalf("error = %v, want --workflow requires --web", err)
		}
	})

	t.Run("openInBrowser refuses non-http URLs", func(t *testing.T) {
		cmd := &cobra.Command{Use: "test"}
		cmd.SetErr(&bytes.Buffer{})
		if err := openInBrowser(cmd, "file:///etc/passwd"); err == nil {
			t.Fatal("openInBrowser accepted file:// URL")
		}
	})
}
