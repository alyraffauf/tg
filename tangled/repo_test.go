package tangled

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
)

func TestGetRepoByDID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/xrpc/org.tangled.repo.getRepoByRepoDid" {
			t.Fatalf("request path = %q", request.URL.Path)
		}
		if got := request.URL.Query().Get("repoDid"); got != "did:plc:repository" {
			t.Fatalf("repoDid = %q", got)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"uri":"at://did:plc:repository/org.tangled.repo.manifest/self","knot":"knot.example","value":{"$type":"org.tangled.repo.manifest","declaration":{"owner":"did:plc:owner","name":"Example"},"createdAt":"2026-08-27T00:00:00Z"}}`))
	}))
	defer server.Close()

	client := Tangled{Client: &atclient.APIClient{Client: server.Client(), Host: server.URL}}
	repo, err := client.GetRepoByDID(context.Background(), "did:plc:repository")
	if err != nil {
		t.Fatalf("GetRepoByDID() error = %v", err)
	}
	if repo.URI != "at://did:plc:repository/org.tangled.repo.manifest/self" || repo.Value.RepoDid == nil || *repo.Value.RepoDid != "did:plc:repository" {
		t.Fatalf("GetRepoByDID() = %+v", repo)
	}
}

func TestListCollaboratorsPaginatesAndSkipsMalformedRows(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/xrpc/org.tangled.repo.listCollaborators" || r.URL.Query().Get("subject") != "did:plc:repo" {
			t.Errorf("request = %s", r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			_, _ = fmt.Fprint(w, `{
				"items": [
					{"subject":"did:plc:alice","addedBy":"did:plc:owner","createdAt":"2026-01-01T00:00:00Z","verifiedAt":"2026-01-02T00:00:00Z","effectiveSince":"2026-01-02T00:00:00Z"},
					{"subject":"not-a-did","addedBy":"did:plc:owner","createdAt":"2026-01-01T00:00:00Z","effectiveSince":"2026-01-01T00:00:00Z"}
				],
				"total": 2,
				"cursor": "page2"
			}`)
			return
		}
		_, _ = fmt.Fprint(w, `{
			"items": [
				{"subject":"did:plc:bob","addedBy":"did:plc:owner","createdAt":"2026-01-03T00:00:00Z","effectiveSince":"2026-01-03T00:00:00Z"}
			]
		}`)
	}))
	defer server.Close()

	client := Tangled{Client: &atclient.APIClient{Host: server.URL, Client: server.Client()}}
	got, err := client.ListCollaborators(context.Background(), "did:plc:repo")
	if err != nil {
		t.Fatalf("ListCollaborators() error = %v", err)
	}
	if calls != 2 || len(got.Items) != 2 || len(got.Warnings) != 1 {
		t.Fatalf("calls=%d items=%+v warnings=%+v", calls, got.Items, got.Warnings)
	}
	if got.Total == nil || *got.Total != 2 {
		t.Fatalf("total = %v", got.Total)
	}
	if got.Items[0].Subject != "did:plc:alice" || got.Items[0].VerifiedAt != "2026-01-02T00:00:00Z" || got.Items[1].Subject != "did:plc:bob" {
		t.Fatalf("items = %+v", got.Items)
	}
}

func TestManifestUnmarshalsSourceUnion(t *testing.T) {
	raw := `{
		"uri": "at://did:plc:repo/org.tangled.repo.manifest/self",
		"knot": "knot1.tangled.sh",
		"value": {
			"$type": "org.tangled.repo.manifest",
			"declaration": {"owner": "did:plc:owner", "name": "fork"},
			"source": {"$type": "org.tangled.repo.defs#sourceTangled", "did": "did:plc:upstream"},
			"website": "https://example.com",
			"topics": ["go", "atproto"],
			"contributionPolicy": "members",
			"createdAt": "2026-01-01T00:00:00Z"
		}
	}`
	var repo Repo
	if err := json.Unmarshal([]byte(raw), &repo); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if repo.Manifest.Source == nil || repo.Manifest.Source.Type != "org.tangled.repo.defs#sourceTangled" || repo.Manifest.Source.DID != "did:plc:upstream" {
		t.Fatalf("source = %+v", repo.Manifest.Source)
	}
}

func TestBobbinGitReads(t *testing.T) {
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Tangled-Viewer") != "" || r.Header.Get("Authorization") != "" {
			t.Errorf("archive mirror received auth headers: viewer=%q auth=%q", r.Header.Get("X-Tangled-Viewer"), r.Header.Get("Authorization"))
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("archive-bytes"))
	}))
	defer mirror.Close()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/xrpc/org.tangled.temp.git.getTree":
			if r.URL.Query().Get("ref") != "main" || r.URL.Query().Get("path") != "src" {
				t.Errorf("unexpected getTree query: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(GitTree{
				Entries: []GitTreeEntry{{Name: "main.go", Mode: "0100644", Size: 42}},
			})
		case "/xrpc/org.tangled.temp.git.getBlob":
			if r.URL.Query().Get("ref") != "main" || r.URL.Query().Get("path") != "README.md" {
				t.Errorf("unexpected getBlob query: %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte("hello blob"))
		case "/xrpc/org.tangled.temp.git.listCommitsByRef":
			if r.URL.Query().Get("ranges") != "main" {
				t.Errorf("unexpected listCommitsByRef query: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(GitCommitList{
				Commits: []GitCommit{{
					Hash:         "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
					Message:      "initial commit\n\nbody",
					ExtraHeaders: []GitExtraHeader{{Key: "change-id", Value: "kxyz"}},
				}},
			})
		case "/xrpc/org.tangled.temp.git.listBranches":
			_ = json.NewEncoder(w).Encode(GitBranchList{
				DefaultBranch: "main",
				Total:         1,
				Branches:      []GitBranch{{Name: "main", OID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}},
			})
		case "/xrpc/org.tangled.temp.git.listTags":
			if r.URL.Query().Get("cursor") != "next" {
				t.Errorf("unexpected listTags query: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(GitTagList{
				Total: 1,
				Tags:  []GitTag{{Name: "v1.0.0", OID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}},
			})
		case "/xrpc/org.tangled.temp.git.getArchive":
			http.Redirect(w, r, mirror.URL+"/dl.tar.gz", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := &Tangled{
		Client: &atclient.APIClient{
			Client: NewViewerHTTPClient(server.Client()),
			Host:   server.URL,
			Auth:   ViewerAuth{Token: func(context.Context) (string, error) { return "secret-viewer", nil }},
		},
	}

	tree, err := client.GetTree(context.Background(), "did:plc:repo", "main", "src")
	if err != nil || len(tree.Entries) != 1 || tree.Entries[0].Name != "main.go" {
		t.Fatalf("GetTree() = (%+v, %v)", tree, err)
	}
	blob, err := client.GetBlobAt(context.Background(), "did:plc:repo", "main", "README.md")
	if err != nil || string(blob) != "hello blob" {
		t.Fatalf("GetBlobAt() = (%q, %v)", string(blob), err)
	}
	commits, err := client.ListCommitsByRef(context.Background(), "did:plc:repo", "main", "", 10)
	if err != nil || len(commits.Commits) != 1 || commits.Commits[0].EffectiveOID() != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("ListCommitsByRef() = (%+v, %v)", commits, err)
	}
	branches, err := client.ListBranches(context.Background(), "did:plc:repo", 10)
	if err != nil || branches.DefaultBranch != "main" || len(branches.Branches) != 1 {
		t.Fatalf("ListBranches() = (%+v, %v)", branches, err)
	}
	tags, err := client.ListTags(context.Background(), "did:plc:repo", 50, "next")
	if err != nil || len(tags.Tags) != 1 || tags.Tags[0].Name != "v1.0.0" {
		t.Fatalf("ListTags() = (%+v, %v)", tags, err)
	}
	archive, err := client.GetArchive(context.Background(), "did:plc:repo", "main", "tar.gz", "repo-main")
	if err != nil {
		t.Fatalf("GetArchive() error = %v", err)
	}
	defer func() { _ = archive.Close() }()
	raw, _ := io.ReadAll(archive)
	if string(raw) != "archive-bytes" {
		t.Fatalf("archive = %q, want archive-bytes", string(raw))
	}
}

func TestArchiveHTTPClientBlocksHTTPSDowngradeOnAnyHop(t *testing.T) {
	client := newArchiveHTTPClient(nil)
	httpOrigin, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://origin.example/xrpc/org.tangled.temp.git.getArchive", http.NoBody)
	httpsHop, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://mirror.example/archive.tar.gz", http.NoBody)
	httpDowngrade, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://cdn.example/archive.tar.gz", http.NoBody)

	if err := client.CheckRedirect(httpDowngrade, []*http.Request{httpOrigin, httpsHop}); err == nil {
		t.Fatal("CheckRedirect allowed HTTPS -> HTTP downgrade on second hop")
	}
}

func TestListArtifactsPaginationAndOrder(t *testing.T) {
	total := int64(3)
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xrpc/org.tangled.repo.listArtifacts" {
			http.NotFound(w, r)
			return
		}
		requests = append(requests, r.URL.RawQuery)
		switch r.URL.Query().Get("cursor") {
		case "":
			cursor := "page-2"
			_ = json.NewEncoder(w).Encode(ArtifactList{
				Total:  &total,
				Cursor: &cursor,
				Items: []ArtifactListItem{
					{URI: "at://did:plc:repo/org.tangled.repo.artifact/1", CID: "cid1", Value: json.RawMessage(`{"name":"a.tar.gz"}`)},
					{URI: "at://did:plc:repo/org.tangled.repo.artifact/2", CID: "cid2", Value: json.RawMessage(`{"name":"b.tar.gz"}`)},
				},
			})
		case "page-2":
			_ = json.NewEncoder(w).Encode(ArtifactList{
				Items: []ArtifactListItem{
					{URI: "at://did:plc:repo/org.tangled.repo.artifact/3", CID: "cid3", Value: json.RawMessage(`{"name":"c.tar.gz"}`)},
				},
			})
		default:
			t.Fatalf("unexpected cursor %q", r.URL.Query().Get("cursor"))
		}
	}))
	defer server.Close()

	client := &Tangled{Client: &atclient.APIClient{Client: server.Client(), Host: server.URL}}

	list, err := client.ListArtifacts(context.Background(), "did:plc:repo", ArtifactListOpts{Order: "asc", Limit: 2})
	if err != nil {
		t.Fatalf("ListArtifacts() error = %v", err)
	}
	if len(list.Items) != 3 {
		t.Fatalf("len(Items) = %d, want 3", len(list.Items))
	}
	if list.Total == nil || *list.Total != 3 {
		t.Fatalf("Total = %v, want 3", list.Total)
	}
	if len(requests) != 2 {
		t.Fatalf("requests = %v, want 2 pages", requests)
	}

	capped, err := client.ListArtifacts(context.Background(), "did:plc:repo", ArtifactListOpts{MaxItems: 1})
	if err != nil {
		t.Fatalf("ListArtifacts(MaxItems=1) error = %v", err)
	}
	if len(capped.Items) != 1 || capped.Items[0].URI != "at://did:plc:repo/org.tangled.repo.artifact/1" {
		t.Fatalf("capped.Items = %+v", capped.Items)
	}
}
