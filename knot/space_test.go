package knot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCreateRepoPrivateAndExternalSource(t *testing.T) {
	var gotBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xrpc/org.tangled.repo.createRepo" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer token" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"did":"did:plc:privrepo"}`)
	}))
	defer server.Close()

	client := NewWithClient("ignored", "token", server.Client())
	client.Host = server.URL
	did, err := client.CreateRepo(context.Background(), CreateRepoInput{
		Name:           "Secret",
		Private:        true,
		ExternalSource: "https://knot.a.example/did:plc:src",
	})
	if err != nil || did != "did:plc:privrepo" {
		t.Fatalf("CreateRepo() = %q, %v", did, err)
	}
	if private, ok := gotBody["private"].(bool); !ok || !private {
		t.Fatalf("private = %#v, want true", gotBody["private"])
	}
	src, _ := gotBody["source"].(map[string]any)
	if src["$type"] != "org.tangled.repo.defs#sourceExternal" || src["uri"] != "https://knot.a.example/did:plc:src" {
		t.Fatalf("source = %#v", src)
	}
	if _, ok := gotBody["website"]; ok {
		t.Fatalf("unexpected website in body: %#v", gotBody["website"])
	}
	if _, ok := gotBody["topics"]; ok {
		t.Fatalf("unexpected topics in body: %#v", gotBody["topics"])
	}
}

func TestCreateRepoWebsiteAndTopics(t *testing.T) {
	var gotBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xrpc/org.tangled.repo.createRepo" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"did":"did:plc:metarepo"}`)
	}))
	defer server.Close()

	client := NewWithClient("ignored", "token", server.Client())
	client.Host = server.URL
	did, err := client.CreateRepo(context.Background(), CreateRepoInput{
		Name:    "Meta",
		Website: "https://example.com/meta",
		Topics:  []string{"go", "atproto"},
	})
	if err != nil || did != "did:plc:metarepo" {
		t.Fatalf("CreateRepo() = %q, %v", did, err)
	}
	if gotBody["website"] != "https://example.com/meta" {
		t.Fatalf("website = %#v", gotBody["website"])
	}
	topics, _ := gotBody["topics"].([]any)
	if len(topics) != 2 || topics[0] != "go" || topics[1] != "atproto" {
		t.Fatalf("topics = %#v", gotBody["topics"])
	}
}

func TestSpaceLeaseListAndMintLink(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer token" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/xrpc/org.tangled.space.refreshLease":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["repo"] != "did:plc:priv" {
				t.Errorf("repo = %#v", body["repo"])
			}
			_, _ = fmt.Fprint(w, `{"leases":[{"indexer":"did:web:api.tangled.org","expiresAt":"2026-12-10T00:00:00Z","leaseSeconds":86400}]}`)
		case "/xrpc/org.tangled.repo.mintLink":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["repo"] != "did:plc:priv" || body["method"] != "org.tangled.git.uploadPack" {
				t.Errorf("mintLink body = %#v", body)
			}
			_, _ = fmt.Fprint(w, `{"url":"https://tok@knot.example/did:plc:priv","expiresAt":"2026-12-03T19:05:00Z"}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := NewWithClient("ignored", "token", server.Client())
	client.Host = server.URL
	leases, err := client.RefreshLease(context.Background(), "did:plc:priv")
	if err != nil || len(leases) != 1 || leases[0].Indexer != "did:web:api.tangled.org" || leases[0].LeaseSeconds != 86400 {
		t.Fatalf("RefreshLease() = %+v, %v", leases, err)
	}
	link, err := client.MintLink(context.Background(), "did:plc:priv", "org.tangled.git.uploadPack", nil)
	if err != nil || link.URL != "https://tok@knot.example/did:plc:priv" {
		t.Fatalf("MintLink() = %+v, %v", link, err)
	}
}

func TestDescriptionHasCapability(t *testing.T) {
	var nilDesc *Description
	if nilDesc.HasCapability(CapabilityPrivateRepos) {
		t.Fatalf("nil Description reported capability")
	}
	desc := &Description{Capabilities: []string{CapabilitySocialWrites, CapabilityPrivateRepos}}
	if !desc.HasCapability(CapabilityPrivateRepos) || desc.HasCapability("nonexistent") {
		t.Fatalf("HasCapability mismatch for %+v", desc.Capabilities)
	}
}

func TestNewConfiguresDefaultHTTPClient(t *testing.T) {
	client := New("knot.example", "token")
	if client.Host != "https://knot.example" || client.Client != http.DefaultClient {
		t.Fatalf("New() = %+v", client)
	}
}
