package tangled

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
)

func TestActorProfileActivityAndTypeahead(t *testing.T) {
	const did = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/xrpc/org.tangled.actor.getProfile":
			if got := r.URL.Query().Get("actor"); got != "at://"+did+"/org.tangled.actor.profile/self" {
				t.Errorf("actor param = %q", got)
			}
			_, _ = fmt.Fprint(w, `{"uri":"at://`+did+`/org.tangled.actor.profile/self","cid":"bafyprof","value":{"labels":{"$type":"com.atproto.label.defs#selfLabels","values":[{"val":"bot"},{"val":"custom-label"}]},"description":"Builder","location":"NYC","pronouns":"she/her","links":["https://example.com"],"pinnedRepositories":["did:plc:repo1"],"preferredHandle":"alice.test","stats":["repository-count"],"isOrganization":false}}`)
		case "/xrpc/org.tangled.actor.getProfileActivity":
			if got := r.URL.Query().Get("actor"); got != did {
				t.Errorf("activity actor = %q", got)
			}
			if got := r.URL.Query().Get("months"); got != "6" {
				t.Errorf("months = %q", got)
			}
			_, _ = fmt.Fprint(w, `{"months":[{"start":"2026-10-01T00:00:00Z","commits":12,"commitRepoCount":1,"commitRepos":[{"commits":12,"recent":[{"sha":"abc","subject":"init"}],"repo":{"did":"did:plc:repo1","name":"demo","ownerDid":"`+did+`","ownerHandle":"alice.test","uri":"at://did:plc:repo1/org.tangled.repo.manifest/self"}}],"issues":[],"pulls":[],"repos":[]}],"truncated":false}`)
		case "/xrpc/org.tangled.actor.searchActorsTypeahead":
			if got := r.URL.Query().Get("q"); got != "ali" {
				t.Errorf("q = %q", got)
			}
			if got := r.URL.Query().Get("limit"); got != "5" {
				t.Errorf("limit = %q", got)
			}
			_, _ = fmt.Fprint(w, `{"actors":[{"did":"`+did+`","handle":"alice.test","uri":"at://`+did+`/org.tangled.actor.profile/self"}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := &Tangled{Client: &atclient.APIClient{Client: server.Client(), Host: server.URL}}

	profile, err := client.GetProfile(context.Background(), did)
	if err != nil {
		t.Fatalf("GetProfile() error = %v", err)
	}
	if profile == nil || profile.Value.Description != "Builder" || profile.Value.Location != "NYC" || len(profile.Value.Links) != 1 {
		t.Fatalf("profile = %+v", profile)
	}

	if profile.Value.Labels == nil || profile.Value.Labels.Type != "com.atproto.label.defs#selfLabels" || len(profile.Value.Labels.Values) != 2 || profile.Value.Labels.Values[0].Val != "bot" || profile.Value.Labels.Values[1].Val != "custom-label" {
		t.Fatalf("profile labels = %+v", profile.Value.Labels)
	}

	activity, err := client.GetProfileActivity(context.Background(), did, 6)
	if err != nil {
		t.Fatalf("GetProfileActivity() error = %v", err)
	}
	if len(activity.Months) != 1 || activity.Months[0].Commits != 12 || activity.Months[0].CommitRepos[0].Repo.Name != "demo" {
		t.Fatalf("activity = %+v", activity)
	}

	matches, err := client.SearchActorsTypeahead(context.Background(), "ali", 5)
	if err != nil {
		t.Fatalf("SearchActorsTypeahead() error = %v", err)
	}
	if len(matches) != 1 || matches[0].Handle != "alice.test" {
		t.Fatalf("matches = %+v", matches)
	}
}

func TestGetProfileReturnsNilOnNotFound(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"error":"RecordNotFound","message":"missing"}`)
	}))
	defer server.Close()

	client := &Tangled{Client: &atclient.APIClient{Client: server.Client(), Host: server.URL}}
	profile, err := client.GetProfile(context.Background(), "did:plc:ewvi7nxzyoun6zhxrhs64oiz")
	if !errors.Is(err, ErrProfileNotFound) || profile != nil {
		t.Fatalf("profile=%+v err=%v, want nil, ErrProfileNotFound", profile, err)
	}
}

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
