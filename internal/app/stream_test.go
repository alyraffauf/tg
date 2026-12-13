package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/tangled"
)

type stubJetstream struct {
	events   []tangled.JetstreamEvent
	lastOpts tangled.JetstreamOptions
}

func (j *stubJetstream) Subscribe(_ context.Context, opts tangled.JetstreamOptions, onEvent func(tangled.JetstreamEvent) error) error {
	j.lastOpts = opts
	for _, ev := range j.events {
		if err := onEvent(ev); err != nil {
			if errors.Is(err, tangled.ErrJetstreamStop) {
				return nil
			}
			return err
		}
	}
	return nil
}

type streamResolver struct {
	byHandle map[string]*identity.Identity
	byDID    map[string]*identity.Identity
}

func (r streamResolver) ResolveHandle(_ context.Context, h string) (*identity.Identity, error) {
	if id, ok := r.byHandle[h]; ok {
		return id, nil
	}
	return nil, errors.New("not found")
}

func (r streamResolver) ResolveDID(_ context.Context, did string) (*identity.Identity, error) {
	if id, ok := r.byDID[did]; ok {
		return id, nil
	}
	return nil, errors.New("not found")
}

func (r streamResolver) ResolvePDS(context.Context, string) (string, error) {
	return "https://pds.example", nil
}

func TestStreamEventsDefaultAndActorFilter(t *testing.T) {
	const actorDID = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"
	js := &stubJetstream{
		events: []tangled.JetstreamEvent{
			{
				DID:    actorDID,
				TimeUS: 1_760_000_000_000_000,
				Kind:   "commit",
				Commit: &tangled.JetstreamCommit{
					Operation:  "create",
					Collection: tangled.FeedCommentCollection,
					RKey:       "3m7k",
					CID:        testCID,
					Record:     json.RawMessage(`{"body":{"text":"hi"}}`),
				},
			},
			{
				DID:      actorDID,
				TimeUS:   1_760_000_001_000_000,
				Kind:     "identity",
				Identity: &tangled.JetstreamIdentity{Handle: "alice.test"},
			},
			{
				DID:     actorDID,
				TimeUS:  1_760_000_002_000_000,
				Kind:    "account",
				Account: &tangled.JetstreamAccount{Active: true, Status: "active"},
			},
		},
	}

	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.jetstream = js
	service.resolver = streamResolver{
		byHandle: map[string]*identity.Identity{
			"alice.test": {DID: syntax.DID(actorDID), Handle: syntax.Handle("alice.test")},
		},
	}

	// Default stream with no filters subscribes to org.tangled.*.
	var got []StreamEvent
	if err := service.StreamEvents(context.Background(), StreamOptions{Limit: 2}, func(ev StreamEvent) error {
		got = append(got, ev)
		return nil
	}); err != nil {
		t.Fatalf("StreamEvents(default) error = %v", err)
	}
	if !slices.Equal(js.lastOpts.Collections, []string{"org.tangled.*"}) {
		t.Fatalf("default collections = %v, want [org.tangled.*]", js.lastOpts.Collections)
	}
	if len(got) != 2 || got[0].Kind != "commit" || got[1].Kind != "identity" || got[1].Handle != "alice.test" {
		t.Fatalf("got = %+v", got)
	}

	// Actor + RFC3339 --since filter.
	got = nil
	err := service.StreamEvents(context.Background(), StreamOptions{
		Actors: []string{"@alice.test"},
		Since:  "2026-10-01T00:00:00Z",
	}, func(ev StreamEvent) error {
		got = append(got, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("StreamEvents(actor) error = %v", err)
	}
	if !slices.Equal(js.lastOpts.DIDs, []string{actorDID}) || js.lastOpts.Cursor == 0 {
		t.Fatalf("opts = %+v", js.lastOpts)
	}
	if len(got) != 3 || got[2].Active == nil || !*got[2].Active || got[2].Status != "active" {
		t.Fatalf("account event = %+v", got)
	}
}

func TestStreamEventsTicketScopingAndPrivateRepoRejection(t *testing.T) {
	const repoDID = "did:plc:g5uweck3xar3m745g43giuhr"
	const ownerDID = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"
	const editorDID = "did:plc:editor111111111111111111"
	ticketURI := "at://" + repoDID + "/" + tangled.IssueCollection + "/42"
	otherURI := "at://" + repoDID + "/" + tangled.IssueCollection + "/99"
	patchURI := "at://" + repoDID + "/" + tangled.PatchCollection + "/p1"
	patchCommentURI := "at://" + repoDID + "/" + tangled.FeedCommentCollection + "/pc1"

	js := &stubJetstream{
		events: []tangled.JetstreamEvent{
			// Matching ticket edit.
			{
				DID: repoDID, TimeUS: 100, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "update", Collection: tangled.IssueCollection, RKey: "42", CID: testCID},
			},
			// Duplicate replay at same cursor (e.g. reconnect) must be skipped and not counted toward --limit.
			{
				DID: repoDID, TimeUS: 100, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "update", Collection: tangled.IssueCollection, RKey: "42", CID: testCID},
			},
			// Unrelated ticket edit (filtered out).
			{
				DID: repoDID, TimeUS: 101, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "update", Collection: tangled.IssueCollection, RKey: "99", CID: testCID},
			},
			// Matching patch by rkey.
			{
				DID: repoDID, TimeUS: 102, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "create", Collection: tangled.PatchCollection, RKey: "p1", CID: testCID, Record: json.RawMessage(`{"ticket":"42"}`)},
			},
			// Comment targeting the patch round URI (not ticketURI directly).
			{
				DID: repoDID, TimeUS: 103, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "create", Collection: tangled.FeedCommentCollection, RKey: "pc1", CID: testCID, Record: json.RawMessage(`{"subject":{"uri":"` + patchURI + `"}}`)},
			},
			// Recordless delete of that patch comment.
			{
				DID: repoDID, TimeUS: 104, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "delete", Collection: tangled.FeedCommentCollection, RKey: "pc1"},
			},
			// Matching attestation on editor's PDS DID (NOT repoDID).
			{
				DID: editorDID, TimeUS: 105, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "create", Collection: tangled.AttestationCollection, RKey: "a1", CID: testCID, Record: json.RawMessage(`{"subject":{"uri":"` + ticketURI + `"}}`)},
			},
			// Unrelated comment (filtered out).
			{
				DID: repoDID, TimeUS: 106, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "create", Collection: tangled.FeedCommentCollection, RKey: "c1", CID: testCID, Record: json.RawMessage(`{"subject":{"uri":"` + otherURI + `"}}`)},
			},
		},
	}

	name := "demo"
	repoDIDCopy := repoDID
	repo := &tangled.Repo{
		OwnerDID: ownerDID,
		Value:    tangled.RepoMetadata{Name: &name, Knot: "knot.example", RepoDid: &repoDIDCopy},
	}
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.jetstream = js
	service.appview = testAppview{repo: repo}
	service.resolver = streamResolver{
		byHandle: map[string]*identity.Identity{"alice.test": {DID: syntax.DID(ownerDID), Handle: syntax.Handle("alice.test")}},
		byDID: map[string]*identity.Identity{
			repoDID: {
				DID:      syntax.DID(repoDID),
				Services: map[string]identity.ServiceEndpoint{"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: "https://knot.example"}},
			},
		},
	}

	target := Target{Handle: "alice.test", Repo: "demo"}
	var matched []StreamEvent
	if err := service.StreamEvents(context.Background(), StreamOptions{
		Target:     &target,
		TicketRKey: "42",
	}, func(ev StreamEvent) error {
		matched = append(matched, ev)
		return nil
	}); err != nil {
		t.Fatalf("StreamEvents(ticket) error = %v", err)
	}
	if len(js.lastOpts.DIDs) != 0 {
		t.Fatalf("ticket stream should not restrict wantedDids to repoDID alone, got %v", js.lastOpts.DIDs)
	}
	if len(matched) != 5 {
		t.Fatalf("matched = %d (%+v), want 5 (deduped ticket edit, patch, patch comment, comment delete, attestation)", len(matched), matched)
	}
	if matched[2].URI != patchCommentURI || matched[3].URI != patchCommentURI || matched[3].Operation != "delete" {
		t.Fatalf("patch comment + delete events = %+v", matched)
	}

	// Reconnect replay at same cursor must not consume --limit.
	var limited []StreamEvent
	if err := service.StreamEvents(context.Background(), StreamOptions{
		Target:     &target,
		TicketRKey: "42",
		Limit:      2,
	}, func(ev StreamEvent) error {
		limited = append(limited, ev)
		return nil
	}); err != nil {
		t.Fatalf("StreamEvents(limit=2) error = %v", err)
	}
	if len(limited) != 2 || limited[0].URI != ticketURI || limited[1].URI != patchURI {
		t.Fatalf("limited = %+v, want distinct ticket edit then patch", limited)
	}

	// Private repositories are rejected.
	privateRepo := *repo
	privateRepo.Manifest.Visibility = "private"
	service.appview = testAppview{repo: &privateRepo}
	if err := service.StreamEvents(context.Background(), StreamOptions{Target: &target}, func(StreamEvent) error { return nil }); err == nil {
		t.Fatal("StreamEvents(private repo) succeeded, want error")
	}
}
