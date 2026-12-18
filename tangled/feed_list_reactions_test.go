package tangled

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
)

func TestListReactionsPagesAndPreservesFields(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/xrpc/org.tangled.feed.listReactions" || r.URL.Query().Get("subject") != "subject" || r.URL.Query().Get("order") != "asc" {
			t.Errorf("request=%s", r.URL)
		}
		if r.URL.Query().Get("cursor") == "" {
			_, _ = fmt.Fprint(w, `{"items":[{"uri":"at://did:plc:repo/org.tangled.feed.reaction/r1","cid":"bafycid1","value":{"$type":"org.tangled.feed.reaction","subject":{"uri":"subject","cid":"subject-cid"},"reaction":"🚀","createdAt":"2026-12-17T00:00:00Z","x-tngl-editor":"did:plc:writer"}}],"cursor":"next"}`)
		} else {
			_, _ = fmt.Fprint(w, `{"items":[]}`)
		}
	}))
	defer server.Close()

	client := Tangled{Client: &atclient.APIClient{Host: server.URL, Client: server.Client()}}
	items, err := client.ListReactions(context.Background(), "subject")
	if err != nil || requests != 2 || len(items) != 1 {
		t.Fatalf("items=%+v requests=%d err=%v", items, requests, err)
	}
	got := items[0]
	if got.URI != "at://did:plc:repo/org.tangled.feed.reaction/r1" || got.CID != "bafycid1" || got.Value.Reaction != "🚀" || got.Value.Editor != "did:plc:writer" || got.Value.Subject.URI != "subject" {
		t.Fatalf("reaction=%+v", got)
	}
}

func TestListReactionsRejectsIncompletePagination(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"items":[],"cursor":"loop"}`)
	}))
	defer server.Close()

	client := Tangled{Client: &atclient.APIClient{Host: server.URL, Client: server.Client()}}
	if _, err := client.ListReactions(context.Background(), "subject"); err == nil {
		t.Fatal("accepted looping pagination")
	}
}
