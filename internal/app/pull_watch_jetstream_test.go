package app

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

type fakeJetstream struct {
	mu      sync.Mutex
	calls   []tangled.JetstreamOptions
	handler func(context.Context, tangled.JetstreamOptions, func(tangled.JetstreamEvent) error) error
}

func (f *fakeJetstream) Subscribe(ctx context.Context, opts tangled.JetstreamOptions, onEvent func(tangled.JetstreamEvent) error) error {
	f.mu.Lock()
	f.calls = append(f.calls, opts)
	handler := f.handler
	f.mu.Unlock()
	if handler == nil {
		<-ctx.Done()
		return ctx.Err()
	}
	return handler(ctx, opts, onEvent)
}

func TestWatchPullStreamsJetstreamEventsAndPersistsCursor(t *testing.T) {
	service, _, _, input := newWatchFixture(t)
	uri := ticketList(true).Items[0].URI
	rkey := extractRKey(uri)
	ticketCID := ticketList(true).Items[0].CID

	js := &fakeJetstream{}
	service.jetstreamURL = "wss://jetstream.example/subscribe"
	service.jetstream = js

	first, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Events) == 0 || first.Events[0].Type != "snapshot" {
		t.Fatalf("first = %+v", first)
	}
	if len(js.calls) != 0 {
		t.Fatalf("expected initial snapshot before Jetstream, got %d calls", len(js.calls))
	}

	roundURI := "at://did:plc:repo/org.tangled.review.patch/r2"
	commentURI := "at://did:plc:repo/org.tangled.feed.comment/c1"
	roundCommentURI := "at://did:plc:repo/org.tangled.feed.comment/c2"
	baseUS := time.Now().Add(time.Minute).UnixMicro()

	js.handler = func(ctx context.Context, opts tangled.JetstreamOptions, onEvent func(tangled.JetstreamEvent) error) error {
		if opts.OnConnect != nil {
			opts.OnConnect()
		}
		stream := []tangled.JetstreamEvent{
			// Duplicate replay of already-snapshotted ticket CID must be ignored.
			{
				DID: "did:plc:repo", TimeUS: baseUS + 1, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "create", Collection: tangled.IssueCollection, RKey: rkey, CID: ticketCID, Record: json.RawMessage(`{"title":{"text":"same"}}`)},
			},
			// Unrelated PR event must advance cursor without emitting.
			{
				DID: "did:plc:other", TimeUS: baseUS + 2, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "create", Collection: tangled.IssueCollection, RKey: "999", CID: "bafyother", Record: json.RawMessage(`{"title":{"text":"other"}}`)},
			},
			// New patch round for this PR.
			{
				DID: "did:plc:repo", TimeUS: baseUS + 3, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "create", Collection: tangled.PatchCollection, RKey: "r2", CID: "bafyround2", Record: json.RawMessage(`{"ticket":"` + rkey + `","head":{"oid":"abc"}}`)},
			},
			// Comment on the PR.
			{
				DID: "did:plc:repo", TimeUS: baseUS + 4, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "create", Collection: tangled.FeedCommentCollection, RKey: "c1", CID: "bafyc1", Record: json.RawMessage(`{"subject":{"uri":"` + uri + `"},"body":{"text":"hi"}}`)},
			},
			// Comment on the newly discovered patch round.
			{
				DID: "did:plc:repo", TimeUS: baseUS + 5, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "create", Collection: tangled.FeedCommentCollection, RKey: "c2", CID: "bafyc2", Record: json.RawMessage(`{"subject":{"uri":"` + roundURI + `"},"body":{"text":"on round"}}`)},
			},
			// Update & delete of the first comment.
			{
				DID: "did:plc:repo", TimeUS: baseUS + 6, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "update", Collection: tangled.FeedCommentCollection, RKey: "c1", CID: "bafyc1v2", Record: json.RawMessage(`{"subject":{"uri":"` + uri + `"},"body":{"text":"edited"}}`)},
			},
			{
				DID: "did:plc:repo", TimeUS: baseUS + 7, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "delete", Collection: tangled.FeedCommentCollection, RKey: "c1"},
			},
			// Reaction & attestation on the PR.
			{
				DID: "did:plc:alice", TimeUS: baseUS + 8, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "create", Collection: tangled.FeedReactionCollection, RKey: "rx1", CID: "bafyrx1", Record: json.RawMessage(`{"subject":{"uri":"` + uri + `"},"reaction":"+1"}`)},
			},
			{
				DID: "did:plc:alice", TimeUS: baseUS + 9, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "create", Collection: tangled.AttestationCollection, RKey: "att1", CID: "bafyatt1", Record: json.RawMessage(`{"subject":{"uri":"` + uri + `"}}`)},
			},
		}
		for _, ev := range stream {
			if sendErr := onEvent(ev); sendErr != nil {
				return sendErr
			}
		}
		<-ctx.Done()
		return ctx.Err()
	}

	input.Cursor = first.Cursor
	second, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if second.Coverage["jetstream"] != "streaming" {
		t.Fatalf("coverage = %v", second.Coverage)
	}

	gotTypes := map[string]int{}
	for _, ev := range second.Events {
		if ev.Source != "jetstream" {
			t.Fatalf("unexpected source %q for %s", ev.Source, ev.Type)
		}
		if ev.OccurredAt == "" {
			t.Fatalf("missing occurredAt for %+v", ev)
		}
		gotTypes[ev.Type]++
	}
	if len(gotTypes) < 6 {
		input.Cursor = second.Cursor
		input.Timeout = 200 * time.Millisecond
		js.handler = func(ctx context.Context, opts tangled.JetstreamOptions, _ func(tangled.JetstreamEvent) error) error {
			if opts.OnConnect != nil {
				opts.OnConnect()
			}
			// Replay all events; duplicates must be skipped and cursor must have advanced.
			if opts.Cursor < baseUS+3 {
				t.Errorf("cursor did not advance: %d", opts.Cursor)
			}
			<-ctx.Done()
			return ctx.Err()
		}
		more, moreErr := service.WatchPullBatch(context.Background(), input)
		if moreErr != nil {
			t.Fatal(moreErr)
		}
		for _, ev := range more.Events {
			gotTypes[ev.Type]++
		}
	}
	if gotTypes["round.discovered"] != 1 {
		t.Fatalf("types = %v (roundURI=%s commentURI=%s roundCommentURI=%s)", gotTypes, roundURI, commentURI, roundCommentURI)
	}

	// Next call resumes from persisted JetstreamCursor.
	js.handler = func(ctx context.Context, opts tangled.JetstreamOptions, _ func(tangled.JetstreamEvent) error) error {
		if opts.OnConnect != nil {
			opts.OnConnect()
		}
		<-ctx.Done()
		return ctx.Err()
	}
	input.Cursor = second.Cursor
	input.Timeout = 30 * time.Millisecond
	third, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if third.StopReason != "timeout" {
		t.Fatalf("third = %+v", third)
	}
	js.mu.Lock()
	defer js.mu.Unlock()
	if len(js.calls) < 2 || js.calls[0].Cursor <= 0 || js.calls[1].Cursor < baseUS+3 {
		t.Fatalf("jetstream calls = %+v", js.calls)
	}
}

func TestWatchPullJetstreamFallsBackToPollingOnErrorAndRecovers(t *testing.T) {
	service, view, _, input := newWatchFixture(t)
	uri := ticketList(true).Items[0].URI
	js := &fakeJetstream{}
	service.jetstreamURL = "wss://jetstream.example/subscribe"
	service.jetstream = js

	first, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate Jetstream outage while a new comment appears via Bobbin polling.
	js.handler = func(context.Context, tangled.JetstreamOptions, func(tangled.JetstreamEvent) error) error {
		return errors.New("dial failed")
	}
	view.comments[uri] = []tangled.CommentView{{
		URI:     "at://did:plc:repo/org.tangled.feed.comment/polled",
		CID:     "bafypolled",
		Subject: tangled.StrongRef{URI: uri},
	}}
	input.Cursor = first.Cursor
	fallback, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if fallback.Coverage["jetstream"] != "degraded" {
		t.Fatalf("coverage = %v", fallback.Coverage)
	}
	sawError, sawComment := false, false
	for _, ev := range fallback.Events {
		if ev.Type == "source.error" && ev.Source == "jetstream" {
			sawError = true
		}
		if ev.Type == "comment.discovered" && ev.Source == "bobbin" {
			sawComment = true
		}
	}
	if !sawError || !sawComment {
		t.Fatalf("events = %+v", fallback.Events)
	}

	// Now Jetstream recovers and reconnects cleanly.
	js.handler = func(ctx context.Context, opts tangled.JetstreamOptions, _ func(tangled.JetstreamEvent) error) error {
		if opts.OnConnect != nil {
			opts.OnConnect()
		}
		<-ctx.Done()
		return ctx.Err()
	}
	input.Cursor = fallback.Cursor
	recovered, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Coverage["jetstream"] != "streaming" {
		t.Fatalf("coverage = %v", recovered.Coverage)
	}
	if len(recovered.Events) != 1 || recovered.Events[0].Type != "source.recovered" || recovered.Events[0].Source != "jetstream" {
		t.Fatalf("recovered events = %+v", recovered.Events)
	}
}

func TestWatchPullSkipsJetstreamForPrivateRepos(t *testing.T) {
	service, view, _, input := newWatchFixture(t)
	base := view.appviewClient.(testAppview)
	repoCopy := *base.repo
	repoCopy.Manifest.Visibility = "private"
	base.repo = &repoCopy
	view.appviewClient = base

	js := &fakeJetstream{}
	service.jetstreamURL = "wss://jetstream.example/subscribe"
	service.jetstream = js

	first, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if first.Coverage["jetstream"] != "unsupported_private" {
		t.Fatalf("coverage = %v", first.Coverage)
	}
	if len(js.calls) != 0 {
		t.Fatalf("private repo called Jetstream: %+v", js.calls)
	}
}

func TestWatchPullStreamsJetstreamWhilePollingSpindle(t *testing.T) {
	service, view, _, input := newWatchFixture(t)
	base := view.appviewClient.(testAppview)
	repoCopy := *base.repo
	host := "spindle.example"
	repoCopy.Value.Spindle = &host
	base.repo = &repoCopy
	view.appviewClient = base

	uri := ticketList(true).Items[0].URI
	pipelineClient := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{}}}
	service.spindle = testSpindleFactory{client: pipelineClient}

	js := &fakeJetstream{}
	service.jetstreamURL = "wss://jetstream.example/subscribe"
	service.jetstream = js

	first, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}

	// Next poll discovers a Spindle pipeline while Jetstream stays quiet.
	pipelineClient.responses = []*spindle.QueryPipelinesOutput{{
		Pipelines: []spindle.Pipeline{{
			ID:      "p1",
			Repo:    "did:plc:repo",
			Trigger: map[string]any{"$type": "org.tangled.event.pullRequest", "pull": uri},
		}},
	}}
	js.handler = func(ctx context.Context, opts tangled.JetstreamOptions, _ func(tangled.JetstreamEvent) error) error {
		if opts.OnConnect != nil {
			opts.OnConnect()
		}
		<-ctx.Done()
		return ctx.Err()
	}

	input.Cursor = first.Cursor
	second, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range second.Events {
		if ev.Type == "pipeline.discovered" && ev.Source == "spindle" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected spindle pipeline event while Jetstream quiet, got %+v", second.Events)
	}
}

func TestWatchPullJetstreamUnrelatedTrafficAdvancesCursorOnTimeout(t *testing.T) {
	service, _, _, input := newWatchFixture(t)
	js := &fakeJetstream{}
	service.jetstreamURL = "wss://jetstream.example/subscribe"
	service.jetstream = js

	first, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}

	targetUS := time.Now().Add(time.Minute).UnixMicro()
	js.handler = func(ctx context.Context, opts tangled.JetstreamOptions, onEvent func(tangled.JetstreamEvent) error) error {
		if opts.OnConnect != nil {
			opts.OnConnect()
		}
		_ = onEvent(tangled.JetstreamEvent{
			DID: "did:plc:someoneelse", TimeUS: targetUS, Kind: "commit",
			Commit: &tangled.JetstreamCommit{Operation: "create", Collection: tangled.IssueCollection, RKey: "1", CID: "bafy1", Record: json.RawMessage(`{}`)},
		})
		<-ctx.Done()
		return ctx.Err()
	}
	input.Cursor = first.Cursor
	input.Timeout = 40 * time.Millisecond
	timedOut, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if timedOut.StopReason != "timeout" || len(timedOut.Events) != 0 {
		t.Fatalf("timedOut = %+v", timedOut)
	}

	js.handler = func(ctx context.Context, opts tangled.JetstreamOptions, _ func(tangled.JetstreamEvent) error) error {
		<-ctx.Done()
		return ctx.Err()
	}
	input.Cursor = timedOut.Cursor
	input.Timeout = 20 * time.Millisecond
	if _, err := service.WatchPullBatch(context.Background(), input); err != nil {
		t.Fatal(err)
	}
	js.mu.Lock()
	defer js.mu.Unlock()
	if len(js.calls) != 2 || js.calls[1].Cursor != targetUS {
		t.Fatalf("calls = %+v", js.calls)
	}
}
