package tangled

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
)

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
