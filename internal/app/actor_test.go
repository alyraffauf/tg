package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/tangled"
)

type actorResolver struct {
	byHandle map[string]*identity.Identity
	byDID    map[string]*identity.Identity
}

func (r actorResolver) ResolveHandle(_ context.Context, handle string) (*identity.Identity, error) {
	if id, ok := r.byHandle[handle]; ok {
		return id, nil
	}
	return nil, errors.New("not found")
}

func (r actorResolver) ResolveDID(_ context.Context, did string) (*identity.Identity, error) {
	if id, ok := r.byDID[did]; ok {
		return id, nil
	}
	return nil, errors.New("not found")
}

func (r actorResolver) ResolvePDS(_ context.Context, did string) (string, error) {
	if id, ok := r.byDID[did]; ok {
		return pdsURLFromIdentity(id), nil
	}
	return "", errors.New("not found")
}

func TestActorProfileActivityAndSearch(t *testing.T) {
	const did = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"
	ident := &identity.Identity{
		DID:    syntax.DID(did),
		Handle: syntax.Handle("alice.test"),
		Services: map[string]identity.ServiceEndpoint{
			"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: "https://pds.example"},
		},
	}

	service, _, _ := migrationService(t)
	service.resolver = actorResolver{
		byHandle: map[string]*identity.Identity{"alice.test": ident},
		byDID:    map[string]*identity.Identity{did: ident},
	}
	view := service.appview.(testAppview)
	view.profile = &tangled.ActorProfileRecord{
		URI: "at://" + did + "/org.tangled.actor.profile/self",
		CID: testCID,
		Value: tangled.ActorProfileValue{
			Description: "Builder",
			Location:    "NYC",
			Pronouns:    "she/her",
			Links:       []string{"https://example.com"},
		},
	}
	view.profileActivity = &tangled.ProfileActivityOutput{
		Months: []tangled.ActivityMonth{{
			Start:           "2026-10-01T00:00:00Z",
			Commits:         7,
			CommitRepoCount: 1,
		}},
	}
	view.actorMatches = []tangled.ActorMatch{{DID: did, Handle: "alice.test", URI: view.profile.URI}}
	service.appview = view

	profile, err := service.ActorProfile(context.Background(), "@alice.test")
	if err != nil {
		t.Fatalf("ActorProfile() error = %v", err)
	}
	if !profile.HasProfile || profile.DID != did || profile.Handle != "alice.test" || profile.Description != "Builder" {
		t.Fatalf("profile = %+v", profile)
	}

	activity, err := service.ActorActivity(context.Background(), did, 6)
	if err != nil {
		t.Fatalf("ActorActivity() error = %v", err)
	}
	if len(activity.Months) != 1 || activity.Months[0].Commits != 7 {
		t.Fatalf("activity = %+v", activity)
	}
	if _, badErr := service.ActorActivity(context.Background(), did, 13); badErr == nil {
		t.Fatal("accepted months > 12")
	}

	search, err := service.SearchActors(context.Background(), "ali", 10)
	if err != nil {
		t.Fatalf("SearchActors() error = %v", err)
	}
	if len(search.Actors) != 1 || search.Actors[0].Handle != "alice.test" {
		t.Fatalf("search = %+v", search)
	}
	if _, badErr := service.SearchActors(context.Background(), "", 10); badErr == nil {
		t.Fatal("accepted empty search prefix")
	}
}

func TestLatestCommitRoutesAccountToPDSAndRepoToKnot(t *testing.T) {
	const accountDID = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"
	const repoDID = "did:plc:g5uweck3xar3m745g43giuhr"

	pds := &testPDS{latestCommit: &atproto.LatestCommit{CID: testCID, Rev: "3m7k6x2abc222", Time: "2026-10-01T00:00:00Z"}}
	knotClient := &testKnot{latestCommit: &atproto.LatestCommit{CID: testCID, Rev: "3m7k6x2def222", Time: "2026-10-02T00:00:00Z"}}
	service := testService(pds, &testGit{}, knotClient)

	accountIdent := &identity.Identity{
		DID:    syntax.DID(accountDID),
		Handle: syntax.Handle("alice.test"),
		Services: map[string]identity.ServiceEndpoint{
			"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: "https://pds.example"},
		},
	}
	repoIdent := &identity.Identity{
		DID: syntax.DID(repoDID),
		Services: map[string]identity.ServiceEndpoint{
			"tangled_knot": {Type: "TangledKnot", URL: "https://knot.example"},
		},
	}
	service.resolver = actorResolver{
		byHandle: map[string]*identity.Identity{"alice.test": accountIdent},
		byDID: map[string]*identity.Identity{
			accountDID: accountIdent,
			repoDID:    repoIdent,
		},
	}

	acctCommit, err := service.LatestCommit(context.Background(), "alice.test")
	if err != nil {
		t.Fatalf("LatestCommit(account) error = %v", err)
	}
	if acctCommit.HostKind != "pds" || acctCommit.Rev != "3m7k6x2abc222" {
		t.Fatalf("acctCommit = %+v", acctCommit)
	}

	repoCommit, err := service.LatestCommit(context.Background(), repoDID)
	if err != nil {
		t.Fatalf("LatestCommit(repoDID) error = %v", err)
	}
	if repoCommit.HostKind != "knot" || repoCommit.Rev != "3m7k6x2def222" {
		t.Fatalf("repoCommit = %+v", repoCommit)
	}

	// Bare legacy repo DID (advertises only atproto_pds, no tangled_knot) routes to knot via Bobbin.
	const legacyRepoDID = "did:plc:legacyrepodid1234567890"
	legacyIdent := &identity.Identity{
		DID: syntax.DID(legacyRepoDID),
		Services: map[string]identity.ServiceEndpoint{
			"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: "https://knot.example"},
		},
	}
	service.resolver = actorResolver{
		byHandle: map[string]*identity.Identity{"alice.test": accountIdent},
		byDID: map[string]*identity.Identity{
			accountDID:    accountIdent,
			repoDID:       repoIdent,
			legacyRepoDID: legacyIdent,
		},
	}
	name := "legacy"
	legacyDIDCopy := legacyRepoDID
	service.appview = testAppview{
		repoByDID: &tangled.Repo{
			OwnerDID: accountDID,
			Value:    tangled.RepoMetadata{Name: &name, Knot: "knot.example", RepoDid: &legacyDIDCopy},
		},
	}
	legacyCommit, err := service.LatestCommit(context.Background(), legacyRepoDID)
	if err != nil {
		t.Fatalf("LatestCommit(legacyRepoDID) error = %v", err)
	}
	if legacyCommit.HostKind != "knot" || legacyCommit.Host != "https://knot.example" {
		t.Fatalf("legacyCommit = %+v, want hostKind=knot", legacyCommit)
	}

	// Bare account DID falls back to PDS when Bobbin returns 404 for getRepoByRepoDid.
	service.appview = testAppview{
		repoByDIDErr: &atclient.APIError{StatusCode: http.StatusNotFound, Name: "NotFound"},
	}
	bareAcctCommit, err := service.LatestCommit(context.Background(), accountDID)
	if err != nil {
		t.Fatalf("LatestCommit(bare accountDID) error = %v", err)
	}
	if bareAcctCommit.HostKind != "pds" || bareAcctCommit.Rev != "3m7k6x2abc222" {
		t.Fatalf("bareAcctCommit = %+v, want hostKind=pds", bareAcctCommit)
	}

	// PublicOnly blocks loopback/private endpoints even when advertised in a DID doc.
	hit := false
	localServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer localServer.Close()
	localIdent := &identity.Identity{
		DID: syntax.DID(repoDID),
		Services: map[string]identity.ServiceEndpoint{
			"tangled_knot": {Type: "TangledKnot", URL: localServer.URL},
		},
	}
	service.resolver = actorResolver{byDID: map[string]*identity.Identity{repoDID: localIdent}}
	_, err = service.LatestCommit(context.Background(), repoDID, LatestCommitOptions{PublicOnly: true})
	if err == nil {
		t.Fatal("LatestCommit(PublicOnly=true) reached loopback server")
	}
	if hit {
		t.Fatal("PublicOnly request hit loopback TLS server")
	}
	if !strings.Contains(err.Error(), "unsafe network address") {
		t.Fatalf("LatestCommit(PublicOnly=true) error = %v, want dial-policy rejection", err)
	}
}
