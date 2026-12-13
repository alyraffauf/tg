package tangled

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
)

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
