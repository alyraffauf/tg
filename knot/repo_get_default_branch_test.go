package knot

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
)

func TestGetDefaultBranchParsesAllRefs(t *testing.T) {
	rawRefs := "1111111111111111111111111111111111111111 refs/heads/main\n" +
		"2222222222222222222222222222222222222222 refs/heads/feat/jj\n" +
		"3333333333333333333333333333333333333333 refs/tags/v1.0.0\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xrpc/com.atproto.repo.getRecord" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"uri": "at://did:plc:repo/org.tangled.git.refs/self",
			"cid": "bafyreicid",
			"value": map[string]any{
				"defaultBranch": "main",
				"refs":          map[string]any{"$bytes": base64.RawStdEncoding.EncodeToString([]byte(rawRefs))},
			},
		})
	}))
	defer server.Close()

	client := &Client{APIClient: &atclient.APIClient{Host: server.URL, Client: server.Client()}}
	got, err := client.GetGitRefs(context.Background(), "did:plc:repo")
	if err != nil {
		t.Fatalf("GetGitRefs() error = %v", err)
	}
	if got.DefaultBranch != "main" {
		t.Fatalf("GetGitRefs() = %+v", got)
	}
	if hash, ok := got.BranchHash("main"); !ok || hash != "1111111111111111111111111111111111111111" {
		t.Fatalf("BranchHash(main) = %q, %v", hash, ok)
	}
	if got.Refs["refs/heads/feat/jj"] != "2222222222222222222222222222222222222222" {
		t.Fatalf("Refs[feat/jj] = %q", got.Refs["refs/heads/feat/jj"])
	}
	if got.Refs["refs/tags/v1.0.0"] != "3333333333333333333333333333333333333333" {
		t.Fatalf("Refs[v1.0.0] = %q", got.Refs["refs/tags/v1.0.0"])
	}
}
