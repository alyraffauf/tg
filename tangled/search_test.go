package tangled

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
)

func TestRepositorySearchFiltersBeforeLimitAndFollowsCursor(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/xrpc/org.tangled.search.query" || r.URL.Query().Get("nsid") != RepoCollection || r.URL.Query().Get("limit") != "2" {
			t.Errorf("request=%s", r.URL)
		}
		if calls == 1 {
			_, _ = fmt.Fprint(w, `{"hits":[{"uri":"first"}],"cursor":"next"}`)
		} else {
			if r.URL.Query().Get("cursor") != "next" {
				t.Errorf("cursor=%s", r.URL)
			}
			_, _ = fmt.Fprint(w, `{"hits":[{"uri":"second"},{"uri":"third"}]}`)
		}
	}))
	defer server.Close()
	client := Tangled{Client: &atclient.APIClient{Host: server.URL, Client: server.Client()}}
	result, err := client.Search(context.Background(), "forge", 2)
	if err != nil || calls != 2 || len(result.Hits) != 2 || result.Hits[1].URI != "second" {
		t.Fatalf("result=%+v calls=%d err=%v", result, calls, err)
	}
}

func TestSearchTicketsSendsFacetsAndCapturesTotalsAndStateCounts(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/xrpc/org.tangled.search.query" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if q.Get("repo") != "did:plc:repo" || q.Get("nsid") != IssueCollection || q.Get("kind") != "pull" {
			t.Errorf("base params = %s", r.URL.RawQuery)
		}
		if q.Get("q") != "is:merged jetstream" || q.Get("author") != "did:plc:alice" || q.Get("sort") != "relevance" {
			t.Errorf("query params = %s", r.URL.RawQuery)
		}
		if q.Get("since") != "2026-01-01T00:00:00Z" || q.Get("until") != "2026-12-31T23:59:59Z" {
			t.Errorf("time params = %s", r.URL.RawQuery)
		}
		if !slices.Equal(q["label"], []string{"bug", "ci"}) {
			t.Errorf("labels = %v", q["label"])
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{
			"hits": [{
				"uri": "at://did:plc:repo/org.tangled.track.ticket/42",
				"cid": "bafyreihdwdcefgh4dqkjv67uzcmw7ojee6xedzdetojuzjevtenxquvyku",
				"nsid": "org.tangled.track.ticket",
				"score": 1.5,
				"state": "completed",
				"author": "did:plc:alice",
				"commentCount": 3,
				"value": {
					"$type": "org.tangled.track.ticket",
					"title": {"$type": "org.tangled.markup.markdown#inline", "text": "Jetstream watcher"},
					"state": "completed",
					"targetBranch": "master",
					"createdAt": "2026-06-01T00:00:00Z"
				}
			}],
			"total": 7,
			"stateCounts": {"open": 2, "closed": 1, "completed": 4}
		}`)
	}))
	defer server.Close()

	client := Tangled{Client: &atclient.APIClient{Host: server.URL, Client: server.Client()}}
	result, err := client.SearchTickets(context.Background(), "did:plc:repo", TicketSearchOpts{
		Query:  "jetstream",
		State:  "merged",
		Author: "did:plc:alice",
		Labels: []string{"bug", "ci"},
		Since:  "2026-01-01T00:00:00Z",
		Until:  "2026-12-31T23:59:59Z",
		Sort:   "relevance",
	}, true)
	if err != nil {
		t.Fatalf("SearchTickets() error = %v", err)
	}
	if len(result.Items) != 1 || result.Items[0].State != "merged" || result.Items[0].CommentCount != 3 {
		t.Fatalf("items = %+v", result.Items)
	}
	if result.Total == nil || *result.Total != 7 {
		t.Fatalf("total = %v, want 7", result.Total)
	}
	if result.StateCounts == nil || result.StateCounts.Open != 2 || result.StateCounts.Closed != 1 || result.StateCounts.Completed != 4 {
		t.Fatalf("stateCounts = %+v", result.StateCounts)
	}
}
