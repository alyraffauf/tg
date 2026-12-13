package tangled

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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
			_, _ = fmt.Fprint(w, `{"uri":"at://`+did+`/org.tangled.actor.profile/self","cid":"bafyprof","value":{"description":"Builder","location":"NYC","pronouns":"she/her","links":["https://example.com"],"pinnedRepositories":["did:plc:repo1"],"preferredHandle":"alice.test","stats":["repository-count"],"isOrganization":false}}`)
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
