package app

import (
	"context"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

func TestRepoIssueAndPullWebURL(t *testing.T) {
	service, _, _ := migrationService(t)
	view := service.appview.(testAppview)
	issueItem := ticketList(false).Items[0]
	issueItem.URI = "at://did:plc:repo/" + tangled.IssueCollection + "/109"
	pullItem := ticketList(true).Items[0]
	pullItem.URI = "at://did:plc:repo/" + tangled.IssueCollection + "/123"
	view.getTicketHook = func(uri string) (*tangled.ListItem, error) {
		switch uri {
		case issueItem.URI:
			return &issueItem, nil
		case pullItem.URI:
			return &pullItem, nil
		default:
			return nil, &testNotFoundError{}
		}
	}
	service.appview = view

	repoURL, err := service.ResolveRepoWebURL(context.Background(), Target{RepoDID: "did:plc:repo"})
	if err != nil {
		t.Fatalf("ResolveRepoWebURL(bare DID) error = %v", err)
	}
	if repoURL != "https://tangled.org/owner.test/example" {
		t.Fatalf("ResolveRepoWebURL(bare DID) = %q, want https://tangled.org/owner.test/example", repoURL)
	}

	// Explicit handle/repo builds the URL directly without network calls, even under --via knot.
	offlineService := &Service{readVia: "knot"}
	directRepoURL, err := offlineService.ResolveRepoWebURL(context.Background(), Target{Handle: "owner.test", Repo: "example"})
	if err != nil {
		t.Fatalf("ResolveRepoWebURL(handle/repo offline) error = %v", err)
	}
	if directRepoURL != "https://tangled.org/owner.test/example" {
		t.Fatalf("ResolveRepoWebURL(handle/repo offline) = %q", directRepoURL)
	}

	issueURL, err := service.IssueWebURL(context.Background(), migrationTarget(), "109")
	if err != nil {
		t.Fatalf("IssueWebURL() error = %v", err)
	}
	if issueURL != "https://tangled.org/owner.test/example/issues/109" {
		t.Fatalf("IssueWebURL() = %q", issueURL)
	}

	pullURL, err := service.PullWebURL(context.Background(), migrationTarget(), "123")
	if err != nil {
		t.Fatalf("PullWebURL() error = %v", err)
	}
	if pullURL != "https://tangled.org/owner.test/example/pulls/123" {
		t.Fatalf("PullWebURL() = %q", pullURL)
	}

	if _, err := service.IssueWebURL(context.Background(), migrationTarget(), "123"); err == nil {
		t.Fatal("IssueWebURL(pull rkey) succeeded, want kind mismatch error")
	}
	if _, err := service.PullWebURL(context.Background(), migrationTarget(), "109"); err == nil {
		t.Fatal("PullWebURL(issue rkey) succeeded, want kind mismatch error")
	}

	// Custom --web-url applies to repo, issue, and PR links.
	if err := service.SetWebURL("https://staging.tangled.example/forge/"); err != nil {
		t.Fatalf("SetWebURL() error = %v", err)
	}
	if got, err := service.ResolveRepoWebURL(context.Background(), Target{RepoDID: "did:plc:repo"}); err != nil || got != "https://staging.tangled.example/forge/owner.test/example" {
		t.Fatalf("custom ResolveRepoWebURL() = %q, err = %v", got, err)
	}
	if got, err := service.IssueWebURL(context.Background(), migrationTarget(), "109"); err != nil || got != "https://staging.tangled.example/forge/owner.test/example/issues/109" {
		t.Fatalf("custom IssueWebURL() = %q, err = %v", got, err)
	}
	if got, err := service.PullWebURL(context.Background(), migrationTarget(), "123"); err != nil || got != "https://staging.tangled.example/forge/owner.test/example/pulls/123" {
		t.Fatalf("custom PullWebURL() = %q, err = %v", got, err)
	}
}

func TestPipelineWebURL(t *testing.T) {
	tests := []struct {
		name      string
		pipeline  *spindle.Pipeline
		workflow  string
		webURL    string
		wantURL   string
		wantError string
	}{
		{
			name: "defaults to first workflow",
			pipeline: &spindle.Pipeline{
				ID:   "3n4vbepgd4m22",
				Repo: "did:plc:repo",
				Workflows: []spindle.Workflow{
					{ID: "build.yml", Name: "Build"},
					{ID: "test.yml", Name: "Test"},
				},
			},
			wantURL: "https://tangled.org/owner.test/example/pipelines/3n4vbepgd4m22/workflow/build.yml",
		},
		{
			name: "selects explicit workflow by ID",
			pipeline: &spindle.Pipeline{
				ID:   "3n4vbepgd4m22",
				Repo: "did:plc:repo",
				Workflows: []spindle.Workflow{
					{ID: "build.yml", Name: "Build"},
					{ID: "test.yml", Name: "Test"},
				},
			},
			workflow: "test.yml",
			wantURL:  "https://tangled.org/owner.test/example/pipelines/3n4vbepgd4m22/workflow/test.yml",
		},
		{
			name: "selects explicit workflow by Name and uses ID",
			pipeline: &spindle.Pipeline{
				ID:   "3n4vbepgd4m22",
				Repo: "did:plc:repo",
				Workflows: []spindle.Workflow{
					{ID: "build.yml", Name: "Build"},
					{ID: "test.yml", Name: "Test"},
				},
			},
			workflow: "Test",
			wantURL:  "https://tangled.org/owner.test/example/pipelines/3n4vbepgd4m22/workflow/test.yml",
		},
		{
			name: "honors custom web base URL",
			pipeline: &spindle.Pipeline{
				ID:        "3n4vbepgd4m22",
				Repo:      "did:plc:repo",
				Workflows: []spindle.Workflow{{ID: "build.yml", Name: "Build"}},
			},
			webURL:  "https://staging.tangled.example/forge/",
			wantURL: "https://staging.tangled.example/forge/owner.test/example/pipelines/3n4vbepgd4m22/workflow/build.yml",
		},
		{
			name: "falls back to pipelines listing when empty",
			pipeline: &spindle.Pipeline{
				ID:   "3n4vbepgd4m22",
				Repo: "did:plc:repo",
			},
			wantURL: "https://tangled.org/owner.test/example/pipelines",
		},
		{
			name: "missing explicit workflow",
			pipeline: &spindle.Pipeline{
				ID:        "3n4vbepgd4m22",
				Repo:      "did:plc:repo",
				Workflows: []spindle.Workflow{{ID: "build.yml", Name: "Build"}},
			},
			workflow:  "lint.yml",
			wantError: `pipeline "3n4vbepgd4m22" has no workflow "lint.yml"`,
		},
		{
			name: "pipeline belongs to different repo",
			pipeline: &spindle.Pipeline{
				ID:   "3n4vbepgd4m22",
				Repo: "did:plc:other",
			},
			wantError: "does not belong to repository",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service, _, _ := migrationService(t)
			if tt.webURL != "" {
				if err := service.SetWebURL(tt.webURL); err != nil {
					t.Fatalf("SetWebURL() error = %v", err)
				}
			}
			view := service.appview.(testAppview)
			repoCopy := *view.repo
			repoCopy.Value.Spindle = optionalString("spindle.example")
			view.repo = &repoCopy
			service.appview = view
			service.spindle = testSpindleFactory{client: &testPipelineClient{pipeline: tt.pipeline}}

			got, err := service.PipelineWebURL(context.Background(), migrationTarget(), "3n4vbepgd4m22", tt.workflow)
			if tt.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Fatalf("PipelineWebURL() error = %v, want substring %q", err, tt.wantError)
				}
				return
			}
			if err != nil {
				t.Fatalf("PipelineWebURL() error = %v", err)
			}
			if got != tt.wantURL {
				t.Fatalf("PipelineWebURL() = %q, want %q", got, tt.wantURL)
			}
		})
	}
}

func TestCommentWebURL(t *testing.T) {
	setup := func(t *testing.T) (*Service, *testKnot) {
		t.Helper()
		service, _, origin := migrationService(t)
		view := service.appview.(testAppview)
		issueItem := ticketList(false).Items[0]
		issueItem.URI = "at://did:plc:repo/" + tangled.IssueCollection + "/109"
		pullItem := ticketList(true).Items[0]
		pullItem.URI = "at://did:plc:repo/" + tangled.IssueCollection + "/123"
		view.getTicketHook = func(uri string) (*tangled.ListItem, error) {
			switch uri {
			case issueItem.URI:
				return &issueItem, nil
			case pullItem.URI:
				return &pullItem, nil
			default:
				return nil, &testNotFoundError{}
			}
		}
		service.appview = view
		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.FeedCommentCollection + "/3n45dvaryg4uu": {
				URI: "at://did:plc:repo/" + tangled.FeedCommentCollection + "/3n45dvaryg4uu",
				Value: map[string]any{
					"$type": tangled.FeedCommentCollection,
					"subject": map[string]any{
						"uri": issueItem.URI,
						"cid": "bafycid1",
					},
				},
			},
			tangled.FeedCommentCollection + "/3n4qegskuiauy": {
				URI: "at://did:plc:repo/" + tangled.FeedCommentCollection + "/3n4qegskuiauy",
				Value: map[string]any{
					"$type": tangled.FeedCommentCollection,
					"subject": map[string]any{
						"uri": pullItem.URI,
						"cid": "bafycid2",
					},
				},
			},
			tangled.FeedCommentCollection + "/3n4patchcomm": {
				URI: "at://did:plc:repo/" + tangled.FeedCommentCollection + "/3n4patchcomm",
				Value: map[string]any{
					"$type": tangled.FeedCommentCollection,
					"subject": map[string]any{
						"uri": "at://did:plc:repo/" + tangled.PatchCollection + "/round1",
						"cid": "bafycid3",
					},
				},
			},
			tangled.PatchCollection + "/round1": {
				URI: "at://did:plc:repo/" + tangled.PatchCollection + "/round1",
				Value: map[string]any{
					"ticket": pullItem.URI,
				},
			},
			tangled.FeedCommentCollection + "/3n4unsupported": {
				URI: "at://did:plc:repo/" + tangled.FeedCommentCollection + "/3n4unsupported",
				Value: map[string]any{
					"$type": tangled.FeedCommentCollection,
					"subject": map[string]any{
						"uri": "at://did:plc:repo/org.tangled.snippet.string/abc",
						"cid": "bafycid4",
					},
				},
			},
		}
		return service, origin
	}

	t.Run("issue comment by rkey", func(t *testing.T) {
		service, _ := setup(t)
		got, err := service.CommentWebURL(context.Background(), migrationTarget(), "3n45dvaryg4uu")
		if err != nil {
			t.Fatalf("CommentWebURL() error = %v", err)
		}
		want := "https://tangled.org/owner.test/example/issues/109#comment-3n45dvaryg4uu"
		if got != want {
			t.Fatalf("CommentWebURL() = %q, want %q", got, want)
		}
	})

	t.Run("issue comment honors custom web base URL", func(t *testing.T) {
		service, _ := setup(t)
		if err := service.SetWebURL("https://staging.tangled.example/forge/"); err != nil {
			t.Fatalf("SetWebURL() error = %v", err)
		}
		got, err := service.CommentWebURL(context.Background(), migrationTarget(), "3n45dvaryg4uu")
		if err != nil {
			t.Fatalf("CommentWebURL() error = %v", err)
		}
		want := "https://staging.tangled.example/forge/owner.test/example/issues/109#comment-3n45dvaryg4uu"
		if got != want {
			t.Fatalf("CommentWebURL() = %q, want %q", got, want)
		}
	})

	t.Run("pull request comment by rkey", func(t *testing.T) {
		service, _ := setup(t)
		got, err := service.CommentWebURL(context.Background(), migrationTarget(), "3n4qegskuiauy")
		if err != nil {
			t.Fatalf("CommentWebURL() error = %v", err)
		}
		want := "https://tangled.org/owner.test/example/pulls/123#comment-3n4qegskuiauy"
		if got != want {
			t.Fatalf("CommentWebURL() = %q, want %q", got, want)
		}
	})

	t.Run("comment by AT-URI without explicit repo target", func(t *testing.T) {
		service, _ := setup(t)
		uri := "at://did:plc:repo/" + tangled.FeedCommentCollection + "/3n45dvaryg4uu"
		got, err := service.CommentWebURL(context.Background(), Target{}, uri)
		if err != nil {
			t.Fatalf("CommentWebURL(AT-URI) error = %v", err)
		}
		want := "https://tangled.org/owner.test/example/issues/109#comment-3n45dvaryg4uu"
		if got != want {
			t.Fatalf("CommentWebURL(AT-URI) = %q, want %q", got, want)
		}
	})

	t.Run("comment on patch round resolves to pull request", func(t *testing.T) {
		service, _ := setup(t)
		got, err := service.CommentWebURL(context.Background(), migrationTarget(), "3n4patchcomm")
		if err != nil {
			t.Fatalf("CommentWebURL(patch round) error = %v", err)
		}
		want := "https://tangled.org/owner.test/example/pulls/123#comment-3n4patchcomm"
		if got != want {
			t.Fatalf("CommentWebURL(patch round) = %q, want %q", got, want)
		}
	})

	t.Run("comment AT-URI rejects mismatched repository", func(t *testing.T) {
		service, _ := setup(t)
		uri := "at://did:plc:other/" + tangled.FeedCommentCollection + "/3n45dvaryg4uu"
		_, err := service.CommentWebURL(context.Background(), migrationTarget(), uri)
		if err == nil || !strings.Contains(err.Error(), "belongs to repository did:plc:other") {
			t.Fatalf("CommentWebURL(mismatched repo) error = %v", err)
		}
	})

	t.Run("comment with unsupported subject fails", func(t *testing.T) {
		service, _ := setup(t)
		_, err := service.CommentWebURL(context.Background(), migrationTarget(), "3n4unsupported")
		if err == nil || !strings.Contains(err.Error(), "unsupported subject") {
			t.Fatalf("CommentWebURL(unsupported subject) error = %v", err)
		}
	})

	t.Run("bare rkey without repo fails", func(t *testing.T) {
		service, _ := setup(t)
		_, err := service.CommentWebURL(context.Background(), Target{}, "3n45dvaryg4uu")
		if err == nil || !strings.Contains(err.Error(), "repository is required") {
			t.Fatalf("CommentWebURL(no repo) error = %v", err)
		}
	})

	t.Run("collection-level comment AT-URI without record key fails", func(t *testing.T) {
		service, _ := setup(t)
		uri := "at://did:plc:repo/" + tangled.FeedCommentCollection
		_, err := service.CommentWebURL(context.Background(), Target{}, uri)
		if err == nil || !strings.Contains(err.Error(), "missing a record key") {
			t.Fatalf("CommentWebURL(missing rkey) error = %v", err)
		}
	})

	t.Run("comment with foreign-repo subject is rejected", func(t *testing.T) {
		service, origin := setup(t)
		origin.records[tangled.FeedCommentCollection+"/3n4foreign"] = &atproto.GetRecordOutput{
			URI: "at://did:plc:repo/" + tangled.FeedCommentCollection + "/3n4foreign",
			Value: map[string]any{
				"$type": tangled.FeedCommentCollection,
				"subject": map[string]any{
					"uri": "at://did:plc:other/" + tangled.IssueCollection + "/109",
					"cid": "bafycidforeign",
				},
			},
		}
		_, err := service.CommentWebURL(context.Background(), migrationTarget(), "3n4foreign")
		if err == nil || !strings.Contains(err.Error(), "belongs to repository did:plc:other") {
			t.Fatalf("CommentWebURL(foreign subject) error = %v", err)
		}
	})

	t.Run("patch comment with foreign-repo ticket is rejected", func(t *testing.T) {
		service, origin := setup(t)
		origin.records[tangled.FeedCommentCollection+"/3n4patchforeign"] = &atproto.GetRecordOutput{
			URI: "at://did:plc:repo/" + tangled.FeedCommentCollection + "/3n4patchforeign",
			Value: map[string]any{
				"$type": tangled.FeedCommentCollection,
				"subject": map[string]any{
					"uri": "at://did:plc:repo/" + tangled.PatchCollection + "/roundforeign",
					"cid": "bafycidpf",
				},
			},
		}
		origin.records[tangled.PatchCollection+"/roundforeign"] = &atproto.GetRecordOutput{
			URI: "at://did:plc:repo/" + tangled.PatchCollection + "/roundforeign",
			Value: map[string]any{
				"ticket": "at://did:plc:other/" + tangled.IssueCollection + "/123",
			},
		}
		_, err := service.CommentWebURL(context.Background(), migrationTarget(), "3n4patchforeign")
		if err == nil || !strings.Contains(err.Error(), "belongs to repository did:plc:other") {
			t.Fatalf("CommentWebURL(foreign patch ticket) error = %v", err)
		}
	})

	t.Run("fostered patch comment resolves via foster knot under --via knot", func(t *testing.T) {
		service, origin := setup(t)
		foster := &testKnot{
			records: map[string]*atproto.GetRecordOutput{
				tangled.FeedCommentCollection + "/3n4foster": {
					URI: "at://did:plc:repo/" + tangled.FeedCommentCollection + "/3n4foster",
					Value: map[string]any{
						"$type": tangled.FeedCommentCollection,
						"subject": map[string]any{
							"uri": "at://did:plc:repo/" + tangled.PatchCollection + "/fosterround",
							"cid": "bafycidfoster",
						},
					},
				},
				tangled.PatchCollection + "/fosterround": {
					URI: "at://did:plc:repo/" + tangled.PatchCollection + "/fosterround",
					Value: map[string]any{
						"ticket": "at://did:plc:repo/" + tangled.IssueCollection + "/123",
					},
				},
				tangled.IssueCollection + "/123": {
					URI:   "at://did:plc:repo/" + tangled.IssueCollection + "/123",
					Value: ticketRecord("Fostered PR", "", "main"),
				},
			},
		}
		origin.legacy = true
		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.RepoCollection + "/self": {
				URI: "at://did:plc:repo/" + tangled.RepoCollection + "/self",
				Value: map[string]any{
					"$type": tangled.RepoCollection,
					"declaration": map[string]any{
						"owner": "did:plc:owner",
						"name":  "example",
					},
				},
			},
		}
		service.fosterKnot = "foster.example"
		service.readVia = "knot"
		service.knot = &routedKnotFactory{
			byHost: map[string]knotClient{
				"foster.example": foster,
			},
			fallback: origin,
		}

		got, err := service.CommentWebURL(context.Background(), Target{RepoDID: "did:plc:repo"}, "3n4foster")
		if err != nil {
			t.Fatalf("CommentWebURL(fostered patch) error = %v", err)
		}
		want := "https://tangled.org/owner.test/example/pulls/123#comment-3n4foster"
		if got != want {
			t.Fatalf("CommentWebURL(fostered patch) = %q, want %q", got, want)
		}
	})

	t.Run("direct knot mode works without bobbin", func(t *testing.T) {
		service, origin := setup(t)
		service.readVia = "knot"
		origin.records[tangled.RepoCollection+"/self"] = &atproto.GetRecordOutput{
			URI: "at://did:plc:repo/" + tangled.RepoCollection + "/self",
			Value: map[string]any{
				"$type": tangled.RepoCollection,
				"declaration": map[string]any{
					"owner": "did:plc:owner",
					"name":  "example",
				},
			},
		}
		origin.records[tangled.IssueCollection+"/109"] = &atproto.GetRecordOutput{
			URI:   "at://did:plc:repo/" + tangled.IssueCollection + "/109",
			Value: ticketRecord("Issue", "", ""),
		}
		got, err := service.CommentWebURL(context.Background(), Target{RepoDID: "did:plc:repo"}, "3n45dvaryg4uu")
		if err != nil {
			t.Fatalf("CommentWebURL(--via knot) error = %v", err)
		}
		want := "https://tangled.org/owner.test/example/issues/109#comment-3n45dvaryg4uu"
		if got != want {
			t.Fatalf("CommentWebURL(--via knot) = %q, want %q", got, want)
		}
	})
}

type testNotFoundError struct{}

func (*testNotFoundError) Error() string { return "not found" }

type routedKnotFactory struct {
	byHost   map[string]knotClient
	fallback knotClient
}

func (f *routedKnotFactory) clientFor(host string) knotClient {
	if c, ok := f.byHost[host]; ok {
		return c
	}
	return f.fallback
}

func (f *routedKnotFactory) New(host, _ string) knotClient {
	return f.clientFor(host)
}

func (f *routedKnotFactory) NewPublic(host string) knotClient {
	return f.clientFor(host)
}

func (f *routedKnotFactory) NewRestricted(host string, _ bool) knotClient {
	return f.clientFor(host)
}
