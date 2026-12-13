package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/alyraffauf/tg/knot"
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
	baseUS := time.Now().Add(time.Minute).UnixMicro()
	allStream := []tangled.JetstreamEvent{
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

	// Fake Jetstream honors opts.Cursor inclusively (matching real Jetstream replay).
	js.handler = func(ctx context.Context, opts tangled.JetstreamOptions, onEvent func(tangled.JetstreamEvent) error) error {
		if opts.OnConnect != nil {
			opts.OnConnect()
		}
		for _, ev := range allStream {
			if ev.TimeUS < opts.Cursor {
				continue
			}
			if sendErr := onEvent(ev); sendErr != nil {
				return sendErr
			}
		}
		<-ctx.Done()
		return ctx.Err()
	}

	wantOrder := []string{
		"round.discovered",
		"comment.discovered",
		"comment.discovered",
		"comment.updated",
		"comment.deleted",
		"reaction.discovered",
		"attestation.discovered",
	}
	var gotOrder []string
	cursor := first.Cursor
	for len(gotOrder) < len(wantOrder) {
		input.Cursor = cursor
		input.Timeout = 200 * time.Millisecond
		batch, batchErr := service.WatchPullBatch(context.Background(), input)
		if batchErr != nil {
			t.Fatal(batchErr)
		}
		if batch.Coverage["jetstream"] != "streaming" {
			t.Fatalf("coverage = %v", batch.Coverage)
		}
		if len(batch.Events) == 0 {
			t.Fatalf("stalled after %v, want %v", gotOrder, wantOrder)
		}
		for _, ev := range batch.Events {
			if ev.Source != "jetstream" || ev.OccurredAt == "" {
				t.Fatalf("unexpected event metadata: %+v", ev)
			}
			gotOrder = append(gotOrder, ev.Type)
		}
		cursor = batch.Cursor
	}
	if !slices.Equal(gotOrder, wantOrder) {
		t.Fatalf("gotOrder = %v, want %v", gotOrder, wantOrder)
	}

	// Next call resumes from the latest persisted cursor and times out with no duplicates.
	input.Cursor = cursor
	input.Timeout = 30 * time.Millisecond
	tail, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if tail.StopReason != "timeout" || len(tail.Events) != 0 {
		t.Fatalf("tail = %+v", tail)
	}
	js.mu.Lock()
	defer js.mu.Unlock()
	lastCall := js.calls[len(js.calls)-1]
	if lastCall.Cursor != baseUS+9 {
		t.Fatalf("last cursor = %d, want %d", lastCall.Cursor, baseUS+9)
	}
}

func TestWatchPullJetstreamReconcilesOverlapHeadWithoutRollback(t *testing.T) {
	service, _, _, input := newWatchFixture(t)
	uri := ticketList(true).Items[0].URI
	rkey := extractRKey(uri)
	headCID := ticketList(true).Items[0].CID // Snapshot is at head B.

	now := time.Now()
	service.watchNow = func() time.Time { return now }

	js := &fakeJetstream{}
	service.jetstreamURL = "wss://jetstream.example/subscribe"
	service.jetstream = js

	first, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}

	// Jetstream replays A (older, inside overlap), B (matches snapshot head), then C (post-snapshot).
	js.handler = func(ctx context.Context, opts tangled.JetstreamOptions, onEvent func(tangled.JetstreamEvent) error) error {
		if opts.OnConnect != nil {
			opts.OnConnect()
		}
		events := []tangled.JetstreamEvent{
			{
				DID: "did:plc:repo", TimeUS: now.Add(-2 * time.Second).UnixMicro(), Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "create", Collection: tangled.IssueCollection, RKey: rkey, CID: "bafy-A", Record: json.RawMessage(`{"title":{"text":"A"}}`)},
			},
			{
				DID: "did:plc:repo", TimeUS: now.Add(-1 * time.Second).UnixMicro(), Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "update", Collection: tangled.IssueCollection, RKey: rkey, CID: headCID, Record: json.RawMessage(`{"title":{"text":"B"}}`)},
			},
			{
				DID: "did:plc:repo", TimeUS: now.Add(time.Second).UnixMicro(), Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "update", Collection: tangled.IssueCollection, RKey: rkey, CID: "bafy-C", Record: json.RawMessage(`{"title":{"text":"C"}}`)},
			},
		}
		for _, ev := range events {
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
	if len(second.Events) != 1 || second.Events[0].Type != "ticket.updated" {
		t.Fatalf("expected only post-snapshot update C, got %+v", second.Events)
	}
	var payload pullRecordEvent
	if err := json.Unmarshal(second.Events[0].Data, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.CID != "bafy-C" {
		t.Fatalf("payload CID = %q, want bafy-C", payload.CID)
	}
}

func TestWatchPullJetstreamDoesNotReemitStreamedMutationsOnKnotFallback(t *testing.T) {
	service, _, history, input := newWatchFixture(t)
	uri := ticketList(true).Items[0].URI
	rkey := extractRKey(uri)
	valA := json.RawMessage(`{"title":{"text":"A"}}`)
	valB := json.RawMessage(`{"title":{"text":"B"}}`)
	valD := json.RawMessage(`{"title":{"text":"D"}}`)
	history.values = map[string]json.RawMessage{"cidA": valA, "cidB": valB, "cidD": valD}
	history.pages[uri] = &knot.RecordVersions{URI: uri, Versions: []knot.RecordVersion{{ChangeID: "c1", CID: "cidA"}}}

	js := &fakeJetstream{}
	service.jetstreamURL = "wss://jetstream.example/subscribe"
	service.jetstream = js

	first, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}

	// Stream A -> B -> A over Jetstream.
	baseUS := time.Now().Add(time.Minute).UnixMicro()
	streamed := []tangled.JetstreamEvent{
		{
			DID: "did:plc:repo", TimeUS: baseUS + 1, Kind: "commit",
			Commit: &tangled.JetstreamCommit{Operation: "update", Collection: tangled.IssueCollection, RKey: rkey, CID: "cidB", Record: valB},
		},
		{
			DID: "did:plc:repo", TimeUS: baseUS + 2, Kind: "commit",
			Commit: &tangled.JetstreamCommit{Operation: "update", Collection: tangled.IssueCollection, RKey: rkey, CID: "cidA", Record: valA},
		},
	}
	js.handler = func(ctx context.Context, opts tangled.JetstreamOptions, onEvent func(tangled.JetstreamEvent) error) error {
		if opts.OnConnect != nil {
			opts.OnConnect()
		}
		for _, ev := range streamed {
			if ev.TimeUS < opts.Cursor {
				continue
			}
			if sendErr := onEvent(ev); sendErr != nil {
				return sendErr
			}
		}
		<-ctx.Done()
		return ctx.Err()
	}

	cursor := first.Cursor
	var streamedCIDs []string
	for len(streamedCIDs) < 2 {
		input.Cursor = cursor
		batch, batchErr := service.WatchPullBatch(context.Background(), input)
		if batchErr != nil {
			t.Fatal(batchErr)
		}
		for _, ev := range batch.Events {
			if ev.Type == "ticket.updated" {
				var p pullRecordEvent
				_ = json.Unmarshal(ev.Data, &p)
				streamedCIDs = append(streamedCIDs, p.CID)
			}
		}
		cursor = batch.Cursor
	}
	if !slices.Equal(streamedCIDs, []string{"cidB", "cidA"}) {
		t.Fatalf("streamedCIDs = %v, want [cidB cidA]", streamedCIDs)
	}

	// Jetstream drops; Knot fallback reports c2(cidB), c3(cidA), AND a new c4(cidD).
	// Only c4(cidD) should be emitted!
	js.handler = func(context.Context, tangled.JetstreamOptions, func(tangled.JetstreamEvent) error) error {
		return errors.New("stream down")
	}
	history.pages[uri] = &knot.RecordVersions{
		URI: uri,
		Versions: []knot.RecordVersion{
			{ChangeID: "c4", CID: "cidD"},
			{ChangeID: "c3", CID: "cidA"},
			{ChangeID: "c2", CID: "cidB"},
			{ChangeID: "c1", CID: "cidA"},
		},
	}
	input.Cursor = cursor
	fallback, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	var fallbackUpdated []pullRecordEvent
	for _, ev := range fallback.Events {
		if ev.Type == "ticket.updated" {
			var p pullRecordEvent
			_ = json.Unmarshal(ev.Data, &p)
			fallbackUpdated = append(fallbackUpdated, p)
		}
	}
	if len(fallbackUpdated) != 1 || fallbackUpdated[0].ChangeID != "c4" || fallbackUpdated[0].CID != "cidD" {
		t.Fatalf("fallbackUpdated = %+v, want only c4/cidD", fallbackUpdated)
	}
}

type paginatedCommentsAppview struct {
	*watchAppview

	pages map[string]*tangled.CommentPage
}

func (p *paginatedCommentsAppview) ListCommentsPage(_ context.Context, subject, cursor string) (*tangled.CommentPage, error) {
	if page, ok := p.pages[subject+"|"+cursor]; ok {
		return page, nil
	}
	return &tangled.CommentPage{}, nil
}

func TestWatchPullJetstreamCompletesPaginatedCommentDiscovery(t *testing.T) {
	service, view, _, input := newWatchFixture(t)
	uri := ticketList(true).Items[0].URI
	c1URI := "at://did:plc:repo/org.tangled.feed.comment/page1"
	c2URI := "at://did:plc:repo/org.tangled.feed.comment/page2"
	service.appview = &paginatedCommentsAppview{
		watchAppview: view,
		pages: map[string]*tangled.CommentPage{
			uri + "|": {
				Items:  []tangled.CommentView{{URI: c1URI, CID: "bafyp1", Subject: tangled.StrongRef{URI: uri}}},
				Cursor: "p2",
			},
			uri + "|p2": {
				Items: []tangled.CommentView{{URI: c2URI, CID: "bafyp2", Subject: tangled.StrongRef{URI: uri}}},
			},
		},
	}

	js := &fakeJetstream{}
	service.jetstreamURL = "wss://jetstream.example/subscribe"
	service.jetstream = js

	// Initial snapshot gets page 1 and records partial_scan.
	first, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if first.Coverage["comments"] != "partial_scan" {
		t.Fatalf("first coverage = %v, want comments=partial_scan", first.Coverage)
	}

	// While connected to Jetstream, maintenance discovery fetches page 2.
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
	if second.Coverage["comments"] != "current" {
		t.Fatalf("second coverage = %v, want comments=current", second.Coverage)
	}

	// Now a Jetstream delete for the page-2 comment matches and emits comment.deleted!
	js.handler = func(ctx context.Context, opts tangled.JetstreamOptions, onEvent func(tangled.JetstreamEvent) error) error {
		if opts.OnConnect != nil {
			opts.OnConnect()
		}
		_ = onEvent(tangled.JetstreamEvent{
			DID: "did:plc:repo", TimeUS: time.Now().Add(time.Minute).UnixMicro(), Kind: "commit",
			Commit: &tangled.JetstreamCommit{Operation: "delete", Collection: tangled.FeedCommentCollection, RKey: "page2"},
		})
		<-ctx.Done()
		return ctx.Err()
	}
	input.Cursor = second.Cursor
	third, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	foundDelete := false
	for _, ev := range third.Events {
		if ev.Type == "comment.deleted" && ev.Source == "jetstream" {
			foundDelete = true
		}
	}
	if !foundDelete {
		t.Fatalf("expected comment.deleted for page-2 comment, got %+v", third.Events)
	}
}

func TestWatchPullResumesLegacyCursorWithJetstreamEnabled(t *testing.T) {
	// Create a session without Jetstream (simulating a pre-upgrade stored cursor).
	legacyService, _, _, input := newWatchFixture(t)
	input.MaxEvents = 1
	first, err := legacyService.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}

	// Resume on a new Service with Jetstream enabled by default.
	upgraded, view, _, _ := newWatchFixture(t)
	upgraded.watchDirectory = legacyService.watchDirectory
	js := &fakeJetstream{}
	upgraded.jetstreamURL = tangled.DefaultJetstream + "/subscribe"
	upgraded.jetstream = js

	// Deliver retained snapshot events cleanly without cursor_mismatch.
	cursor := first.Cursor
	for {
		input.Cursor = cursor
		input.MaxEvents = 100
		res, resErr := upgraded.WatchPullBatch(context.Background(), input)
		if resErr != nil {
			t.Fatalf("resuming legacy cursor failed: %v", resErr)
		}
		cursor = res.Cursor
		if slices.ContainsFunc(res.Events, func(e PullWatchEvent) bool { return e.Type == "snapshot.complete" }) {
			break
		}
	}

	// Subsequent collection stays in polling mode and never dials Jetstream.
	uri := ticketList(true).Items[0].URI
	view.comments[uri] = []tangled.CommentView{{URI: "at://did:plc:repo/org.tangled.feed.comment/polled", CID: "bafypolled", Subject: tangled.StrongRef{URI: uri}}}
	input.Cursor = cursor
	polled, err := upgraded.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if len(js.calls) != 0 {
		t.Fatalf("legacy session dialed Jetstream: %+v", js.calls)
	}
	if !slices.ContainsFunc(polled.Events, func(e PullWatchEvent) bool { return e.Type == "comment.discovered" && e.Source == "bobbin" }) {
		t.Fatalf("polled events = %+v", polled.Events)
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
