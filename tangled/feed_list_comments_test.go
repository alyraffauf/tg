package tangled

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
)

func TestListCommentsPagesAndPreservesReplyAndEditor(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/xrpc/org.tangled.feed.listComments" || r.URL.Query().Get("subject") != "subject" || r.URL.Query().Get("order") != "asc" {
			t.Errorf("request=%s", r.URL)
		}
		if r.URL.Query().Get("cursor") == "" {
			_, _ = fmt.Fprint(w, `{"items":[{"uri":"comment","cid":"cid","subject":{"uri":"subject","cid":"subject-cid"},"replyTo":{"uri":"parent","cid":"parent-cid"},"body":{"text":"reply"},"editor":"did:plc:writer"}],"cursor":"next"}`)
		} else {
			_, _ = fmt.Fprint(w, `{"items":[]}`)
		}
	}))
	defer server.Close()
	client := Tangled{Client: &atclient.APIClient{Host: server.URL, Client: server.Client()}}
	items, err := client.ListComments(context.Background(), "subject")
	if err != nil || requests != 2 || len(items) != 1 || items[0].Editor != "did:plc:writer" || items[0].ReplyTo.URI != "parent" {
		t.Fatalf("items=%+v requests=%d err=%v", items, requests, err)
	}
}

func TestListCommentsRejectsIncompletePagination(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(w, `{"items":[],"cursor":"loop"}`) }))
	defer server.Close()
	client := Tangled{Client: &atclient.APIClient{Host: server.URL, Client: server.Client()}}
	if _, err := client.ListComments(context.Background(), "subject"); err == nil {
		t.Fatal("accepted looping pagination")
	}
}
