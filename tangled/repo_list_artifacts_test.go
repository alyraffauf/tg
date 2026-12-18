package tangled

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
)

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
