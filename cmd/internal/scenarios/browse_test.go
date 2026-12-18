package scenarios

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/gitutil"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

func TestRepoIssueAndPullWebURL(t *testing.T) {
	service, _, _ := migrationService(t)
	view := service.Appview.(testAppview)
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
	service.Appview = view

	repoURL, err := service.ResolveRepoWebURL(context.Background(), backend.Target{RepoDID: "did:plc:repo"})
	if err != nil {
		t.Fatalf("ResolveRepoWebURL(bare DID) error = %v", err)
	}
	if repoURL != "https://tangled.org/owner.test/example" {
		t.Fatalf("ResolveRepoWebURL(bare DID) = %q, want https://tangled.org/owner.test/example", repoURL)
	}

	// Explicit handle/repo builds the URL directly without network calls, even under --via knot.
	offlineService := &app.Service{ReadVia: "knot"}
	directRepoURL, err := offlineService.ResolveRepoWebURL(context.Background(), backend.Target{Handle: "owner.test", Repo: "example"})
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
	if got, err := service.ResolveRepoWebURL(context.Background(), backend.Target{RepoDID: "did:plc:repo"}); err != nil || got != "https://staging.tangled.example/forge/owner.test/example" {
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
			view := service.Appview.(testAppview)
			repoCopy := *view.repo
			repoCopy.Value.Spindle = backend.OptionalString("spindle.example")
			view.repo = &repoCopy
			service.Appview = view
			service.Spindle = testSpindleFactory{client: &testPipelineClient{pipeline: tt.pipeline}}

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
	setup := func(t *testing.T) (*app.Service, *testKnot) {
		t.Helper()
		service, _, origin := migrationService(t)
		view := service.Appview.(testAppview)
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
		service.Appview = view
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
		got, err := service.CommentWebURL(context.Background(), backend.Target{}, uri)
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
		_, err := service.CommentWebURL(context.Background(), backend.Target{}, "3n45dvaryg4uu")
		if err == nil || !strings.Contains(err.Error(), "repository is required") {
			t.Fatalf("CommentWebURL(no repo) error = %v", err)
		}
	})

	t.Run("collection-level comment AT-URI without record key fails", func(t *testing.T) {
		service, _ := setup(t)
		uri := "at://did:plc:repo/" + tangled.FeedCommentCollection
		_, err := service.CommentWebURL(context.Background(), backend.Target{}, uri)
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
					Value: app.TicketRecord("Fostered PR", "", "main"),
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
		service.FosterKnot = "foster.example"
		service.ReadVia = "knot"
		service.Knot = &routedKnotFactory{
			byHost: map[string]backend.KnotClient{
				"foster.example": foster,
			},
			fallback: origin,
		}

		got, err := service.CommentWebURL(context.Background(), backend.Target{RepoDID: "did:plc:repo"}, "3n4foster")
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
		service.ReadVia = "knot"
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
			Value: app.TicketRecord("Issue", "", ""),
		}
		got, err := service.CommentWebURL(context.Background(), backend.Target{RepoDID: "did:plc:repo"}, "3n45dvaryg4uu")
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
	byHost   map[string]backend.KnotClient
	fallback backend.KnotClient
}

func (f *routedKnotFactory) clientFor(host string) backend.KnotClient {
	if c, ok := f.byHost[host]; ok {
		return c
	}
	return f.fallback
}

func (f *routedKnotFactory) New(host, _ string) backend.KnotClient {
	return f.clientFor(host)
}

func (f *routedKnotFactory) NewPublic(host string) backend.KnotClient {
	return f.clientFor(host)
}

func (f *routedKnotFactory) NewRestricted(host string, _ bool) backend.KnotClient {
	return f.clientFor(host)
}

func TestCreatePullJJBookmarkSelectionAndStackDisambiguation(t *testing.T) {
	baseOID := strings.Repeat("b", 40)
	headOID := strings.Repeat("a", 40)

	t.Run("picks single bookmark above target branch", func(t *testing.T) {
		service, _, origin := migrationService(t)
		git := service.Git.(*testGit)
		git.repoKind = gitutil.RepoKindJJ
		git.candidateBranches = []string{"feat-jj"}
		git.commits = map[string]string{"feat-jj": headOID, baseOID: baseOID}
		view := service.Appview.(testAppview)
		view.refs = map[string]map[string]string{
			"did:plc:repo": {
				"refs/heads/main":    baseOID,
				"refs/heads/feat-jj": headOID,
			},
		}
		service.Appview = view

		result, err := service.CreatePull(context.Background(), app.CreatePullInput{Target: migrationTarget(), Title: "JJ PR"})
		if err != nil {
			t.Fatalf("CreatePull() error = %v", err)
		}
		if result.Head != "feat-jj" || result.Base != "main" {
			t.Fatalf("result = %+v", result)
		}
		if !slices.Equal(git.candidateOnto, []string{baseOID}) {
			t.Fatalf("candidateOnto = %q, want [%s]", git.candidateOnto, baseOID)
		}
		if len(origin.procedureMethods) != 2 {
			t.Fatalf("writes = %v", origin.procedureMethods)
		}
	})

	t.Run("disambiguates stacked bookmarks by skipping open PR", func(t *testing.T) {
		service, _, _ := migrationService(t)
		git := service.Git.(*testGit)
		git.repoKind = gitutil.RepoKindJJ
		git.candidateBranches = []string{"top", "below"}
		git.commits = map[string]string{"top": headOID, baseOID: baseOID}

		view := service.Appview.(testAppview)
		view.refs = map[string]map[string]string{
			"did:plc:repo": {
				"refs/heads/main": baseOID,
				"refs/heads/top":  headOID,
			},
		}
		view.pulls = ticketList(true)
		var patch tangled.Patch
		if err := json.Unmarshal([]byte(`{"uri":"at://did:plc:repo/org.tangled.review.patch/p1","cid":"`+testCID+`","value":{"base":{"oid":"`+baseOID+`"},"head":{"oid":"`+headOID+`"},"source":{"repo":"did:plc:repo","branch":"below"}}}`), &patch); err != nil {
			t.Fatal(err)
		}
		view.patches = []tangled.Patch{patch}
		service.Appview = view

		result, err := service.CreatePull(context.Background(), app.CreatePullInput{Target: migrationTarget(), Title: "Stacked JJ PR"})
		if err != nil {
			t.Fatalf("CreatePull() error = %v", err)
		}
		if result.Head != "top" {
			t.Fatalf("Head = %q, want top", result.Head)
		}
	})

	t.Run("rejects ambiguous stacked bookmarks without open PRs", func(t *testing.T) {
		service, _, origin := migrationService(t)
		git := service.Git.(*testGit)
		git.repoKind = gitutil.RepoKindJJ
		git.candidateBranches = []string{"top", "below"}
		view := service.Appview.(testAppview)
		view.pulls = &tangled.List{}
		service.Appview = view

		_, err := service.CreatePull(context.Background(), app.CreatePullInput{Target: migrationTarget(), Title: "PR"})
		if err == nil || !strings.Contains(err.Error(), "top, below") || !strings.Contains(err.Error(), "--head") {
			t.Fatalf("CreatePull() error = %v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected writes: %v", origin.procedureMethods)
		}
	})

	t.Run("falls back to remote default branch when origin/HEAD is unset in jj", func(t *testing.T) {
		service, _, origin := migrationService(t)
		origin.defaultBranch = &knot.DefaultBranch{Name: "main", Hash: baseOID}
		git := service.Git.(*testGit)
		git.repoKind = gitutil.RepoKindJJ
		git.pullBases = map[string]gitutil.PullBase{}
		git.candidateBranches = []string{"feat-jj"}
		git.commits = map[string]string{"feat-jj": headOID, baseOID: baseOID}

		view := service.Appview.(testAppview)
		view.refs = map[string]map[string]string{
			"did:plc:repo": {
				"refs/heads/main":    baseOID,
				"refs/heads/feat-jj": headOID,
			},
		}
		service.Appview = view

		result, err := service.CreatePull(context.Background(), app.CreatePullInput{Target: migrationTarget(), Title: "JJ fallback base"})
		if err != nil {
			t.Fatalf("CreatePull() error = %v", err)
		}
		if result.Base != "main" || result.Head != "feat-jj" {
			t.Fatalf("result = %+v", result)
		}
	})

	t.Run("patch lookup error during stack disambiguation refuses to guess", func(t *testing.T) {
		service, _, origin := migrationService(t)
		git := service.Git.(*testGit)
		git.repoKind = gitutil.RepoKindJJ
		git.candidateBranches = []string{"upper", "lower"}
		view := service.Appview.(testAppview)
		view.pulls = ticketList(true)
		view.listPatchesErr = errors.New("appview patches unavailable")
		service.Appview = view

		_, err := service.CreatePull(context.Background(), app.CreatePullInput{Target: migrationTarget(), Title: "PR"})
		if err == nil || !strings.Contains(err.Error(), "upper, lower") || !strings.Contains(err.Error(), "--head") {
			t.Fatalf("CreatePull() error = %v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected writes: %v", origin.procedureMethods)
		}
	})

	t.Run("UpdatePullRound resolves jj head revision without requiring origin remote", func(t *testing.T) {
		nextOID := strings.Repeat("d", 40)
		service, _, origin := migrationService(t)
		git := service.Git.(*testGit)
		git.repoKind = gitutil.RepoKindJJ
		git.pullBases = map[string]gitutil.PullBase{}
		git.commits = map[string]string{"@-": nextOID, "feat-jj": nextOID, baseOID: baseOID}

		view := service.Appview.(testAppview)
		view.ticket = &ticketList(true).Items[0]
		view.refs = map[string]map[string]string{
			"did:plc:repo": {
				"refs/heads/main":    baseOID,
				"refs/heads/feat-jj": nextOID,
			},
		}
		var patch tangled.Patch
		if err := json.Unmarshal([]byte(`{"uri":"at://did:plc:repo/org.tangled.review.patch/p1","cid":"`+testCID+`","value":{"base":{"oid":"`+baseOID+`"},"head":{"oid":"`+headOID+`"},"source":{"repo":"did:plc:repo","branch":"feat-jj"}}}`), &patch); err != nil {
			t.Fatal(err)
		}
		view.patches = []tangled.Patch{patch}
		service.Appview = view
		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.IssueCollection + "/3m2zq4c6pmk2a": {URI: view.ticket.URI, CID: cidPointer(), Value: app.TicketRecord("PR", "", "main")},
		}

		if _, err := service.UpdatePullRound(context.Background(), app.UpdatePullRoundInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Head: "@-"}); err != nil {
			t.Fatalf("UpdatePullRound() error = %v", err)
		}
	})

	t.Run("unpushed jj bookmark suggests jj git push", func(t *testing.T) {
		service, _, _ := migrationService(t)
		git := service.Git.(*testGit)
		git.repoKind = gitutil.RepoKindJJ
		git.candidateBranches = []string{"feat-jj"}
		git.commits = map[string]string{"feat-jj": headOID, baseOID: baseOID}
		view := service.Appview.(testAppview)
		view.refs = map[string]map[string]string{
			"did:plc:repo": {
				"refs/heads/main":    baseOID,
				"refs/heads/feat-jj": strings.Repeat("c", 40),
			},
		}
		service.Appview = view

		_, err := service.CreatePull(context.Background(), app.CreatePullInput{Target: migrationTarget(), Title: "PR"})
		if err == nil || !strings.Contains(err.Error(), "jj git push --bookmark feat-jj") {
			t.Fatalf("CreatePull() error = %v", err)
		}
	})
}

func TestPipelineStatusBranchAndJJBookmarkDetection(t *testing.T) {
	mainOID := strings.Repeat("1", 40)
	featOID := strings.Repeat("2", 40)
	refs := map[string]string{
		"refs/heads/main": mainOID,
		"refs/heads/feat": featOID,
	}

	t.Run("detects jj bookmark above default branch", func(t *testing.T) {
		client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{
			Pipelines: []spindle.Pipeline{{ID: "p-feat", Commit: featOID, Workflows: []spindle.Workflow{{Status: "success"}}}},
		}}}
		git := &testGit{repoKind: gitutil.RepoKindJJ, candidateBranches: []string{"feat"}}
		service := testService(&testPDS{}, git, &testKnot{gitRefs: &knot.GitRefs{DefaultBranch: "main", Refs: refs}})
		service.Appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot: "knot.example", Spindle: backend.OptionalString("spindle.example"), RepoDid: backend.OptionalString("did:plc:repo"),
		}}}
		service.Spindle = testSpindleFactory{client: client}

		status, err := service.PipelineStatus(context.Background(), backend.Target{Handle: "owner.test", Repo: "example"}, backend.PipelineStatusOptions{UseCurrentBranch: true})
		if err != nil {
			t.Fatalf("PipelineStatus() error = %v", err)
		}
		if status.Pipeline.ID != "p-feat" || status.Commit != featOID {
			t.Fatalf("status = %+v", status)
		}
		if !slices.Equal(git.candidateOnto, []string{"main"}) {
			t.Fatalf("candidateOnto = %q, want [main]", git.candidateOnto)
		}
	})

	t.Run("falls back to default branch when no bookmark above default", func(t *testing.T) {
		client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{
			Pipelines: []spindle.Pipeline{{ID: "p-main", Commit: mainOID}},
		}}}
		git := &testGit{repoKind: gitutil.RepoKindJJ, candidateBranches: []string{}}
		service := testService(&testPDS{}, git, &testKnot{gitRefs: &knot.GitRefs{DefaultBranch: "main", Refs: refs}})
		service.Appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot: "knot.example", Spindle: backend.OptionalString("spindle.example"), RepoDid: backend.OptionalString("did:plc:repo"),
		}}}
		service.Spindle = testSpindleFactory{client: client}

		status, err := service.PipelineStatus(context.Background(), backend.Target{Handle: "owner.test", Repo: "example"}, backend.PipelineStatusOptions{UseCurrentBranch: true})
		if err != nil || status.Pipeline.ID != "p-main" {
			t.Fatalf("status = %+v, err = %v", status, err)
		}
	})

	t.Run("unpushed jj bookmark returns push hint", func(t *testing.T) {
		git := &testGit{repoKind: gitutil.RepoKindJJ, candidateBranches: []string{"local-only"}}
		service := testService(&testPDS{}, git, &testKnot{gitRefs: &knot.GitRefs{DefaultBranch: "main", Refs: refs}})
		service.Appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot: "knot.example", Spindle: backend.OptionalString("spindle.example"), RepoDid: backend.OptionalString("did:plc:repo"),
		}}}
		service.Spindle = testSpindleFactory{client: &testPipelineClient{}}

		_, err := service.PipelineStatus(context.Background(), backend.Target{Handle: "owner.test", Repo: "example"}, backend.PipelineStatusOptions{UseCurrentBranch: true})
		if err == nil || !strings.Contains(err.Error(), "jj git push --bookmark local-only") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("surfaces local bookmark detection error instead of falling back", func(t *testing.T) {
		git := &testGit{repoKind: gitutil.RepoKindJJ, candidateErr: errors.New("jj is not installed")}
		service := testService(&testPDS{}, git, &testKnot{gitRefs: &knot.GitRefs{DefaultBranch: "main", Refs: refs}})
		service.Appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot: "knot.example", Spindle: backend.OptionalString("spindle.example"), RepoDid: backend.OptionalString("did:plc:repo"),
		}}}
		service.Spindle = testSpindleFactory{client: &testPipelineClient{}}

		_, err := service.PipelineStatus(context.Background(), backend.Target{Handle: "owner.test", Repo: "example"}, backend.PipelineStatusOptions{UseCurrentBranch: true})
		if err == nil || !strings.Contains(err.Error(), "jj is not installed") {
			t.Fatalf("error = %v, want candidate error", err)
		}
	})

	t.Run("explicit --branch queries requested branch", func(t *testing.T) {
		client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{
			Pipelines: []spindle.Pipeline{{ID: "p-feat", Commit: featOID}},
		}}}
		service := testService(&testPDS{}, &testGit{}, &testKnot{gitRefs: &knot.GitRefs{DefaultBranch: "main", Refs: refs}})
		service.Appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot: "knot.example", Spindle: backend.OptionalString("spindle.example"), RepoDid: backend.OptionalString("did:plc:repo"),
		}}}
		service.Spindle = testSpindleFactory{client: client}

		status, err := service.PipelineStatus(context.Background(), backend.Target{Handle: "owner.test", Repo: "example"}, backend.PipelineStatusOptions{Branch: "feat"})
		if err != nil || status.Pipeline.ID != "p-feat" {
			t.Fatalf("status = %+v, err = %v", status, err)
		}
	})
}

func TestListPipelinesRevisionsAndTriggerPipelineJJ(t *testing.T) {
	featOID := strings.Repeat("a", 40)
	remoteOID := strings.Repeat("b", 40)

	t.Run("ListPipelines resolves local jj revision and remote branch fallback", func(t *testing.T) {
		client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{
			Pipelines: []spindle.Pipeline{{ID: "p1", Commit: featOID}},
		}}}
		git := &testGit{
			repoKind: gitutil.RepoKindJJ,
			commits:  map[string]string{"@-": featOID},
		}
		service := testService(&testPDS{}, git, &testKnot{gitRefs: &knot.GitRefs{
			DefaultBranch: "main",
			Refs:          map[string]string{"refs/heads/main": remoteOID},
		}})
		service.Appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot: "knot.example", Spindle: backend.OptionalString("spindle.example"), RepoDid: backend.OptionalString("did:plc:repo"),
		}}}
		service.Spindle = testSpindleFactory{client: client}

		_, err := service.ListPipelines(context.Background(), backend.Target{Handle: "owner.test", Repo: "example"}, backend.PipelineListOptions{
			Revisions:   []string{"@-", "main"},
			UseLocalGit: true,
		})
		if err != nil {
			t.Fatalf("ListPipelines() error = %v", err)
		}
		if len(client.queryInputs) != 1 || !slices.Equal(client.queryInputs[0].Commits, []string{featOID, remoteOID}) {
			t.Fatalf("queryInputs = %+v", client.queryInputs)
		}
	})

	t.Run("ListPipelines surfaces remote ref error when local revision fails", func(t *testing.T) {
		git := &testGit{commits: map[string]string{}}
		service := testService(&testPDS{}, git, &testKnot{gitRefsErr: errors.New("knot auth denied")})
		service.Appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot: "knot.example", Spindle: backend.OptionalString("spindle.example"), RepoDid: backend.OptionalString("did:plc:repo"),
		}}}
		service.Spindle = testSpindleFactory{client: &testPipelineClient{}}

		_, err := service.ListPipelines(context.Background(), backend.Target{Handle: "owner.test", Repo: "example"}, backend.PipelineListOptions{
			Revisions:   []string{"main"},
			UseLocalGit: true,
		})
		if err == nil || !strings.Contains(err.Error(), "knot auth denied") {
			t.Fatalf("ListPipelines() error = %v, want remote ref error", err)
		}
	})

	t.Run("TriggerPipeline in jj sets ref for bookmark/HEAD and omits ref for change ID", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			revision string
			wantRef  string
		}{
			{name: "HEAD with matching bookmark", revision: "HEAD", wantRef: "refs/heads/feat"},
			{name: "@- with matching bookmark", revision: "@-", wantRef: "refs/heads/feat"},
			{name: "local bookmark name", revision: "feat", wantRef: "refs/heads/feat"},
			{name: "change ID omits ref", revision: "kxyz", wantRef: ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				client := &testPipelineClient{triggerOutput: &spindle.TriggerPipelineOutput{Pipelines: []string{"p1"}}}
				git := &testGit{
					repoKind:          gitutil.RepoKindJJ,
					candidateBranches: []string{"feat"},
					commits:           map[string]string{"HEAD": featOID, "@-": featOID, "feat": featOID, "kxyz": featOID},
					pullBases:         map[string]gitutil.PullBase{"feat": {Branch: "feat", Revision: featOID}},
				}
				service := testService(&testPDS{}, git, &testKnot{})
				service.Appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
					Knot: "knot.example", Spindle: backend.OptionalString("spindle.example"), RepoDid: backend.OptionalString("did:plc:repo"),
				}}}
				service.Spindle = testSpindleFactory{client: client}

				_, err := service.TriggerPipeline(context.Background(), backend.Target{Handle: "owner.test", Repo: "example"}, tc.revision, nil)
				if err != nil {
					t.Fatalf("TriggerPipeline(%q) error = %v", tc.revision, err)
				}
				if client.triggerInput.Event.SHA != featOID || client.triggerInput.Event.Ref != tc.wantRef {
					t.Fatalf("event = %+v, want SHA=%s Ref=%q", client.triggerInput.Event, featOID, tc.wantRef)
				}
			})
		}
	})
}
