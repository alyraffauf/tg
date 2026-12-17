package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/internal/gitutil"
	"github.com/alyraffauf/tg/tangled"
)

type stubJetstream struct {
	events   []tangled.JetstreamEvent
	lastOpts tangled.JetstreamOptions
	onSub    func(context.Context, tangled.JetstreamOptions, func(tangled.JetstreamEvent) error) error
}

func (j *stubJetstream) Subscribe(ctx context.Context, opts tangled.JetstreamOptions, onEvent func(tangled.JetstreamEvent) error) error {
	j.lastOpts = opts
	if j.onSub != nil {
		return j.onSub(ctx, opts, onEvent)
	}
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

func TestStreamEventsCollectionShorthandsAndNoReconnect(t *testing.T) {
	js := &stubJetstream{}
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.jetstream = js

	if err := service.StreamEvents(context.Background(), StreamOptions{
		Collections: []string{
			"refs,ticket,comment",
			"Reaction, artifact, patch",
			"org.tangled.track.ticket",
			"org.tangled.key.sshKey",
			"org.tangled.graph.*",
		},
		NoReconnect: true,
	}, func(StreamEvent) error { return nil }); err != nil {
		t.Fatalf("StreamEvents() error = %v", err)
	}
	want := []string{
		tangled.RefsCollection,
		tangled.IssueCollection,
		tangled.FeedCommentCollection,
		tangled.FeedReactionCollection,
		tangled.ArtifactCollection,
		tangled.PatchCollection,
		tangled.SSHKeyCollection,
		"org.tangled.graph.*",
	}
	if !slices.Equal(js.lastOpts.Collections, want) {
		t.Fatalf("collections = %v, want %v", js.lastOpts.Collections, want)
	}
	if !js.lastOpts.NoReconnect {
		t.Fatal("NoReconnect = false, want true")
	}

	for _, bad := range [][]string{
		{""},
		{"ticket,"},
		{",comment"},
		{"unknown"},
		{"refs,bogus"},
	} {
		if err := service.StreamEvents(context.Background(), StreamOptions{Collections: bad}, func(StreamEvent) error { return nil }); err == nil {
			t.Errorf("StreamEvents(Collections=%v) succeeded, want error", bad)
		}
	}
}

func TestStreamEventsTicketForwardsNoReconnectAndShorthands(t *testing.T) {
	const repoDID = "did:plc:g5uweck3xar3m745g43giuhr"
	const ownerDID = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"
	name := "demo"
	repoDIDCopy := repoDID
	repo := &tangled.Repo{
		OwnerDID: ownerDID,
		Value:    tangled.RepoMetadata{Name: &name, Knot: "knot.example", RepoDid: &repoDIDCopy},
	}

	js := &stubJetstream{}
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
	if err := service.StreamEvents(context.Background(), StreamOptions{
		Target:      &target,
		TicketRKey:  "42",
		Collections: []string{"comment,reaction"},
		NoReconnect: true,
	}, func(StreamEvent) error { return nil }); err != nil {
		t.Fatalf("StreamEvents(ticket) error = %v", err)
	}
	want := []string{tangled.FeedCommentCollection, tangled.FeedReactionCollection}
	if !slices.Equal(js.lastOpts.Collections, want) {
		t.Fatalf("ticket collections = %v, want %v", js.lastOpts.Collections, want)
	}
	if !js.lastOpts.NoReconnect {
		t.Fatal("ticket NoReconnect = false, want true")
	}
}

type blockingStreamResolver struct {
	streamResolver
}

func (blockingStreamResolver) ResolveDID(ctx context.Context, _ string) (*identity.Identity, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestStreamEventsTimeout(t *testing.T) {
	service := testService(&testPDS{}, &testGit{}, &testKnot{})

	t.Run("rejects negative timeout", func(t *testing.T) {
		service.jetstream = &stubJetstream{}
		err := service.StreamEvents(context.Background(), StreamOptions{Timeout: -time.Second}, func(StreamEvent) error { return nil })
		if err == nil {
			t.Fatal("expected error for negative timeout")
		}
	})

	t.Run("returns ErrStreamTimeout on expiration", func(t *testing.T) {
		service.jetstream = &stubJetstream{
			onSub: func(ctx context.Context, _ tangled.JetstreamOptions, _ func(tangled.JetstreamEvent) error) error {
				<-ctx.Done()
				return ctx.Err()
			},
		}
		err := service.StreamEvents(context.Background(), StreamOptions{Timeout: 20 * time.Millisecond}, func(StreamEvent) error { return nil })
		if !errors.Is(err, ErrStreamTimeout) {
			t.Fatalf("error = %v, want ErrStreamTimeout", err)
		}
	})

	t.Run("limit reached before timeout succeeds", func(t *testing.T) {
		service.jetstream = &stubJetstream{
			events: []tangled.JetstreamEvent{
				{
					DID:    "did:plc:ewvi7nxzyoun6zhxrhs64oiz",
					TimeUS: 100,
					Kind:   "identity",
					Identity: &tangled.JetstreamIdentity{
						Handle: "alice.test",
					},
				},
			},
		}
		var count int
		err := service.StreamEvents(context.Background(), StreamOptions{
			Limit:   1,
			Timeout: time.Second,
		}, func(StreamEvent) error {
			count++
			return nil
		})
		if err != nil {
			t.Fatalf("StreamEvents() error = %v", err)
		}
		if count != 1 {
			t.Fatalf("count = %d, want 1", count)
		}
	})

	t.Run("parent cancel does not report ErrStreamTimeout", func(t *testing.T) {
		service.jetstream = &stubJetstream{
			onSub: func(ctx context.Context, _ tangled.JetstreamOptions, _ func(tangled.JetstreamEvent) error) error {
				<-ctx.Done()
				return ctx.Err()
			},
		}
		parentCtx, cancel := context.WithCancel(context.Background())
		cancel()
		err := service.StreamEvents(parentCtx, StreamOptions{Timeout: time.Second}, func(StreamEvent) error { return nil })
		if !errors.Is(err, context.Canceled) || errors.Is(err, ErrStreamTimeout) {
			t.Fatalf("error = %v, want context.Canceled (not ErrStreamTimeout)", err)
		}
	})

	t.Run("shorter parent deadline does not report ErrStreamTimeout", func(t *testing.T) {
		service.jetstream = &stubJetstream{
			onSub: func(ctx context.Context, _ tangled.JetstreamOptions, _ func(tangled.JetstreamEvent) error) error {
				<-ctx.Done()
				return ctx.Err()
			},
		}
		parentCtx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
		defer cancel()
		err := service.StreamEvents(parentCtx, StreamOptions{Timeout: time.Second}, func(StreamEvent) error { return nil })
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrStreamTimeout) {
			t.Fatalf("error = %v, want context.DeadlineExceeded (not ErrStreamTimeout)", err)
		}
	})

	t.Run("callback error is not masked as timeout", func(t *testing.T) {
		writeErr := errors.New("disk full")
		service.jetstream = &stubJetstream{
			events: []tangled.JetstreamEvent{
				{
					DID:    "did:plc:ewvi7nxzyoun6zhxrhs64oiz",
					TimeUS: 100,
					Kind:   "identity",
				},
			},
		}
		err := service.StreamEvents(context.Background(), StreamOptions{Timeout: time.Second}, func(StreamEvent) error {
			return writeErr
		})
		if !errors.Is(err, writeErr) || errors.Is(err, ErrStreamTimeout) {
			t.Fatalf("error = %v, want %v", err, writeErr)
		}
	})

	t.Run("callback DeadlineExceeded after stream deadline is not masked as timeout", func(t *testing.T) {
		service.jetstream = &stubJetstream{
			events: []tangled.JetstreamEvent{
				{
					DID:    "did:plc:ewvi7nxzyoun6zhxrhs64oiz",
					TimeUS: 100,
					Kind:   "identity",
				},
			},
		}
		err := service.StreamEvents(context.Background(), StreamOptions{Timeout: 10 * time.Millisecond}, func(StreamEvent) error {
			time.Sleep(25 * time.Millisecond)
			return context.DeadlineExceeded
		})
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrStreamTimeout) {
			t.Fatalf("error = %v, want context.DeadlineExceeded (not ErrStreamTimeout)", err)
		}
	})

	t.Run("DetectTarget CWD resolution obeys stream timeout", func(t *testing.T) {
		const repoDID = "did:plc:g5uweck3xar3m745g43giuhr"
		const ownerDID = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"
		name := "demo"
		repoDIDCopy := repoDID
		repo := &tangled.Repo{
			OwnerDID: ownerDID,
			Value:    tangled.RepoMetadata{Name: &name, Knot: "knot.example", RepoDid: &repoDIDCopy},
		}
		detectService := testService(&testPDS{}, &testGit{
			repoCandidates: []gitutil.RepoContext{{RepoDID: repoDID, KnotHost: "knot.example"}},
		}, &testKnot{})
		detectService.jetstream = &stubJetstream{}
		detectService.appview = testAppview{repo: repo}
		detectService.resolver = blockingStreamResolver{}

		err := detectService.StreamEvents(context.Background(), StreamOptions{
			DetectTarget: true,
			TicketRKey:   "42",
			Timeout:      20 * time.Millisecond,
		}, func(StreamEvent) error { return nil })
		if !errors.Is(err, ErrStreamTimeout) {
			t.Fatalf("error = %v, want ErrStreamTimeout", err)
		}
	})
}
