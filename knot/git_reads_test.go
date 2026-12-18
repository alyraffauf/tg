package knot

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
)

func TestKnotGitReads(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/xrpc/org.tangled.git.getTree":
			if r.URL.Query().Get("ref") != "HEAD" || r.URL.Query().Get("path") != "cmd" {
				t.Errorf("unexpected getTree query: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(GitTree{
				Entries: []GitTreeEntry{{Name: "tg", Mode: "0040000", Size: 0}},
			})
		case "/xrpc/org.tangled.git.listCommits":
			if r.URL.Query().Get("ref") != "master" || r.URL.Query().Get("path") != "README.md" {
				t.Errorf("unexpected listCommits query: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(GitCommitList{
				Commits: []GitCommit{{OID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Message: "feat: knot commit"}},
			})
		case "/xrpc/org.tangled.git.listBranches":
			_ = json.NewEncoder(w).Encode(GitBranchList{
				DefaultBranch: "master",
				Total:         1,
				Branches:      []GitBranch{{Name: "master", OID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}},
			})
		case "/xrpc/org.tangled.git.listTags":
			if r.URL.Query().Get("cursor") != "2" {
				t.Errorf("unexpected listTags query: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(GitTagList{
				Total: 1,
				Tags:  []GitTag{{Name: "v0.1.0", OID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}},
			})
		case "/xrpc/org.tangled.git.getArchive":
			if r.URL.Query().Get("format") != "zip" || r.URL.Query().Get("prefix") != "tg-master" {
				t.Errorf("unexpected getArchive query: %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte("zip-bytes"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := &Client{APIClient: &atclient.APIClient{Client: server.Client(), Host: server.URL}}

	tree, err := client.GetTree(context.Background(), "did:plc:repo", "", "cmd")
	if err != nil || len(tree.Entries) != 1 || tree.Entries[0].Name != "tg" {
		t.Fatalf("GetTree() = (%+v, %v)", tree, err)
	}
	commits, err := client.ListCommits(context.Background(), "did:plc:repo", "master", "README.md", 5)
	if err != nil || len(commits.Commits) != 1 || commits.Commits[0].OID != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" {
		t.Fatalf("ListCommits() = (%+v, %v)", commits, err)
	}
	branches, err := client.ListBranches(context.Background(), "did:plc:repo", 10)
	if err != nil || branches.DefaultBranch != "master" {
		t.Fatalf("ListBranches() = (%+v, %v)", branches, err)
	}
	tags, err := client.ListTags(context.Background(), "did:plc:repo", 50, "2")
	if err != nil || len(tags.Tags) != 1 || tags.Tags[0].Name != "v0.1.0" {
		t.Fatalf("ListTags() = (%+v, %v)", tags, err)
	}
	archive, err := client.GetArchive(context.Background(), "did:plc:repo", "master", "zip", "tg-master")
	if err != nil {
		t.Fatalf("GetArchive() error = %v", err)
	}
	defer func() { _ = archive.Close() }()
	raw, _ := io.ReadAll(archive)
	if string(raw) != "zip-bytes" {
		t.Fatalf("archive = %q, want zip-bytes", string(raw))
	}
}
