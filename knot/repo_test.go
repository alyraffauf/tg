package knot

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
)

func TestDeleteRepoPostsRepositoryDID(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/xrpc/org.tangled.repo.deleteRepo" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		if body["repo"] != "did:plc:repository" {
			t.Errorf("repo = %v, want repository DID", body["repo"])
		}
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := NewWithClient(strings.TrimPrefix(server.URL, "https://"), "token", server.Client())
	err := client.DeleteRepo(context.Background(), DeleteRepoInput{
		Repo: "did:plc:repository",
	})
	if err != nil {
		t.Fatalf("DeleteRepo() error = %v", err)
	}
}

func TestImportStatusContract(t *testing.T) {
	for _, status := range []string{"fetching", "present", "partial", "failed", "", "unrecognized"} {
		t.Run(status, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != http.MethodGet || r.URL.Path != "/xrpc/org.tangled.repo.getImportStatus" || r.URL.Query().Get("repo") != "did:plc:repo" {
					t.Errorf("unexpected request %s", r.URL)
				}
				_, _ = fmt.Fprintf(w, `{"status":%q,"reason":"missing LFS objects"}`, status)
			}))
			defer server.Close()
			client := &Client{APIClient: &atclient.APIClient{Host: server.URL, Client: server.Client()}}
			out, err := client.GetImportStatus(context.Background(), "did:plc:repo")
			if status == "unrecognized" {
				if err == nil {
					t.Fatal("unknown status accepted")
				}
				return
			}
			if err != nil || out.Status != status || calls != 1 {
				t.Fatalf("%+v %v calls=%d", out, err, calls)
			}
		})
	}
}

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
