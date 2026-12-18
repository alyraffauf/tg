package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

type watchAppview struct {
	appviewClient

	patches    []tangled.Patch
	comments   map[string][]tangled.CommentView
	commentErr error
	subjects   []string
}

func (view *watchAppview) ListPatches(context.Context, string) ([]tangled.Patch, error) {
	return view.patches, nil
}

func (view *watchAppview) ListComments(_ context.Context, subject string) ([]tangled.CommentView, error) {
	view.subjects = append(view.subjects, subject)
	return view.comments[subject], view.commentErr
}

func (view *watchAppview) ListReactions(context.Context, string) ([]tangled.ReactionView, error) {
	return []tangled.ReactionView{}, nil
}

type watchHistory struct {
	knotClient

	pages     map[string]*knot.RecordVersions
	values    map[string]json.RawMessage
	failedCID string
	err       error
}

func (history *watchHistory) ListRecordVersions(_ context.Context, uri, cursor string) (*knot.RecordVersions, error) {
	if history.err != nil {
		return nil, history.err
	}
	if page, ok := history.pages[uri+cursor]; ok {
		return page, nil
	}
	return &knot.RecordVersions{URI: uri}, nil
}

func (history *watchHistory) GetRecordVersion(_ context.Context, _, cid string) (json.RawMessage, error) {
	if cid == history.failedCID {
		return nil, errors.New("block unavailable")
	}
	value, ok := history.values[cid]
	if !ok {
		return nil, errors.New("missing fixture")
	}
	return value, nil
}

func newWatchFixture(t *testing.T) (*Service, *watchAppview, *watchHistory, PullWatchInput) {
	t.Helper()
	service, _, _ := migrationService(t)
	view := service.appview.(testAppview)
	item := ticketList(true).Items[0]
	view.ticket = &item
	appview := &watchAppview{appviewClient: view, comments: map[string][]tangled.CommentView{}}
	service.appview = appview
	service.watchDirectory = t.TempDir()
	clock := time.Now()
	service.watchNow = func() time.Time { clock = clock.Add(2 * time.Second); return clock }
	history := &watchHistory{knotClient: &testKnot{}, pages: map[string]*knot.RecordVersions{}, values: map[string]json.RawMessage{}}
	service.knot = &testKnotFactory{client: history}
	return service, appview, history, PullWatchInput{Target: migrationTarget(), Rkey: extractRKey(item.URI), Timeout: 30 * time.Second, Interval: time.Second, MaxEvents: 100, MaxBytes: 1 << 20}
}

func TestWatchBatchReplaysRetainedEventsWithoutSkippingTail(t *testing.T) {
	service, _, _, input := newWatchFixture(t)
	input.MaxEvents = 1
	first, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Events) != 1 || first.Events[0].Type != "snapshot" {
		t.Fatalf("first=%+v", first)
	}
	input.Cursor = first.Cursor
	second, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(second, replay) || second.Events[0].Type != "ticket.discovered" {
		t.Fatalf("second=%+v replay=%+v", second, replay)
	}
	// Reopen through another Service, as MCP does for each subprocess invocation.
	restored, _, _, _ := newWatchFixture(t)
	restored.watchDirectory = service.watchDirectory
	input.Cursor = second.Cursor
	tail, err := restored.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if tail.Events[0].Type != "snapshot.complete" {
		t.Fatalf("tail=%+v", tail)
	}
}

func TestWatchHistoryRetainsEditsRevertsAndPartialProgress(t *testing.T) {
	service, _, history, input := newWatchFixture(t)
	uri := ticketList(true).Items[0].URI
	original := json.RawMessage(`{"title":"A","state":"open"}`)
	edited := json.RawMessage(`{"title":"B","state":"closed"}`)
	history.values = map[string]json.RawMessage{"a": original, "b": edited}
	history.pages[uri] = &knot.RecordVersions{URI: uri, Versions: []knot.RecordVersion{{ChangeID: "one", CID: "a", Editor: "did:plc:alice"}}}
	first, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	input.Cursor = first.Cursor
	// Multiple versions between polls, including a revert to the same CID.
	history.pages[uri] = &knot.RecordVersions{URI: uri, Versions: []knot.RecordVersion{{ChangeID: "three", CID: "a", Editor: "did:plc:bob"}, {ChangeID: "two", CID: "b", Editor: "did:plc:bob"}}, Cursor: "older"}
	history.pages[uri+"older"] = &knot.RecordVersions{URI: uri, Versions: []knot.RecordVersion{{ChangeID: "one", CID: "a"}}}
	history.failedCID = "a"
	second, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	var changes []pullRecordEvent
	for _, event := range second.Events {
		if event.Type == "ticket.updated" {
			var change pullRecordEvent
			if err = json.Unmarshal(event.Data, &change); err != nil {
				t.Fatal(err)
			}
			changes = append(changes, change)
		}
	}
	if len(changes) != 1 || changes[0].ChangeID != "two" {
		t.Fatalf("changes=%+v", changes)
	}
	// The failed block did not advance the checkpoint. Recovery delivers the revert.
	history.failedCID = ""
	input.Cursor = second.Cursor
	third, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, event := range third.Events {
		if event.Type == "ticket.updated" {
			var change pullRecordEvent
			_ = json.Unmarshal(event.Data, &change)
			if change.ChangeID != "three" || event.Actor != "did:plc:bob" {
				t.Fatalf("event=%+v change=%+v", event, change)
			}
			found = true
		}
	}
	if !found {
		t.Fatalf("no recovered revision: %+v", third)
	}
}

func TestWatchCommentsIncludeOldRoundsAndDoNotInferDeletions(t *testing.T) {
	service, view, _, input := newWatchFixture(t)
	uri := ticketList(true).Items[0].URI
	for _, name := range []string{"old", "new"} {
		patch := tangled.Patch{URI: "at://did:plc:repo/org.tangled.review.patch/" + name}
		patch.Value.Ticket = extractRKey(uri)
		patch.Value.Head.OID = "same-head"
		view.patches = append(view.patches, patch)
	}
	old := view.patches[0].URI
	view.comments[old] = []tangled.CommentView{{URI: "at://did:plc:repo/org.tangled.feed.comment/reply", CID: "comment", Subject: tangled.StrongRef{URI: old}, ReplyTo: &tangled.StrongRef{URI: "at://did:plc:repo/org.tangled.feed.comment/parent"}}}
	result, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	rounds, comments := 0, 0
	for _, event := range result.Events {
		if event.Type == "round.discovered" {
			rounds++
		}
		if event.Type == "comment.discovered" {
			comments++
		}
	}
	if rounds != 2 || comments != 1 || len(view.subjects) != 3 {
		t.Fatalf("result=%+v subjects=%v", result, view.subjects)
	}
	view.comments = map[string][]tangled.CommentView{}
	view.commentErr = errors.New("page failed")
	input.Cursor = result.Cursor
	next, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range next.Events {
		if event.Type == "comment.deleted" {
			t.Fatal("inferred deletion from failed page")
		}
	}
	if next.Coverage["comments"] != "degraded" {
		t.Fatalf("coverage=%v", next.Coverage)
	}
}

func TestWatchAuthoritativeRemovalAndMissingCheckpoint(t *testing.T) {
	session := &watchSession{ID: "session", PR: "pr", Records: map[string]watchRecord{"uri": {Kind: "comment", Value: json.RawMessage(`{"body":"old"}`), ChangeID: "one", HistoryReady: true, HistoryAttempted: true}}}
	history := &watchHistory{pages: map[string]*knot.RecordVersions{"uri": {URI: "uri", Versions: []knot.RecordVersion{{ChangeID: "removed"}, {ChangeID: "one", CID: "old"}}}}}
	if err := session.recordHistory(context.Background(), history.ListRecordVersions, history.GetRecordVersion, "uri"); err != nil {
		t.Fatal(err)
	}
	if len(session.Events) != 1 || session.Events[0].Type != "comment.deleted" {
		t.Fatalf("events=%+v", session.Events)
	}
	history.pages["uri"] = &knot.RecordVersions{URI: "uri", Versions: []knot.RecordVersion{{ChangeID: "unknown", CID: "other"}}}
	if err := session.recordHistory(context.Background(), history.ListRecordVersions, history.GetRecordVersion, "uri"); err == nil {
		t.Fatal("accepted missing checkpoint")
	}
	if session.Records["uri"].ChangeID != "removed" {
		t.Fatal("advanced checkpoint on incomplete history")
	}
}

func TestWatchLimitsExpiryMismatchAndLocking(t *testing.T) {
	service, _, _, input := newWatchFixture(t)
	input.MaxBytes = 1
	first, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Events) != 0 || first.Errors[0].Code != "event_too_large" {
		t.Fatalf("first=%+v", first)
	}
	id, sequence, err := parseWatchCursor(first.Cursor)
	if err != nil || sequence != 0 {
		t.Fatalf("cursor %s: %v", first.Cursor, err)
	}
	input.Cursor = first.Cursor
	input.MaxBytes = 1 << 20
	next, err := service.WatchPullBatch(context.Background(), input)
	if err != nil || len(next.Events) == 0 {
		t.Fatalf("retry=%+v err=%v", next, err)
	}
	path := filepath.Join(service.watchDirectory, id+".json")
	//nolint:gosec // test reads session file inside t.TempDir().
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var session watchSession
	if err = json.Unmarshal(raw, &session); err != nil {
		t.Fatal(err)
	}
	_, _, lock, err := openWatchSession(service.watchDirectory, first.Cursor, session.PR, session.Scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = openWatchSession(service.watchDirectory, first.Cursor, session.PR, session.Scope); err == nil {
		t.Fatal("concurrent session lock accepted")
	}
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = openWatchSession(service.watchDirectory, first.Cursor, "another PR", session.Scope); err == nil {
		t.Fatal("accepted cursor on another PR")
	}
	session.CreatedAt = time.Now().Add(-watchSessionTTL - time.Hour)
	if err = saveWatchSession(service.watchDirectory, &session); err != nil {
		t.Fatal(err)
	}
	if _, err = service.WatchPullBatch(context.Background(), input); err == nil || err.Error() != "cursor_expired" {
		t.Fatalf("expiry: %v", err)
	}
}

func TestWatchPipelineAssociationAndWorkflowChanges(t *testing.T) {
	service, _, _, _ := newWatchFixture(t)
	repo, err := service.resolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	host := "spindle.example"
	repo.Value.Spindle = &host
	// pipelineTarget resolves separately; give it the same metadata.
	view := service.appview.(*watchAppview)
	base := view.appviewClient.(testAppview)
	base.repo = repo
	view.appviewClient = base
	uri := ticketList(true).Items[0].URI
	associated := spindle.Pipeline{ID: "old-round", Repo: "did:plc:repo", SourceRepo: "did:plc:fork", Commit: "same", Trigger: map[string]any{"$type": "org.tangled.event.pullRequest", "pull": uri}, Workflows: []spindle.Workflow{{ID: "build", Status: "blocked"}}}
	unrelated := associated
	unrelated.ID = "other-pr"
	unrelated.Trigger = map[string]any{"$type": "org.tangled.event.pullRequest", "pull": "other"}
	manual := associated
	manual.ID = "manual"
	manual.Trigger = map[string]any{"$type": "org.tangled.ci.trigger.manual"}
	client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{Pipelines: []spindle.Pipeline{associated, unrelated, manual}}}}
	service.spindle = testSpindleFactory{client: client}
	session := &watchSession{ID: "session", PR: uri, Pipelines: map[string]Pipeline{}, Errors: map[string]string{}, Coverage: map[string]string{}}
	service.observePullPipelines(context.Background(), migrationTarget(), repo, session)
	if len(session.Pipelines) != 1 || len(session.Events) != 1 {
		t.Fatalf("session=%+v", session)
	}
	associated.Workflows = []spindle.Workflow{{ID: "build", Status: "success"}}
	client.pipeline = &associated
	client.responses = []*spindle.QueryPipelinesOutput{{Pipelines: []spindle.Pipeline{associated}}}
	service.observePullPipelines(context.Background(), migrationTarget(), repo, session)
	if len(session.Events) != 2 || session.Events[1].Type != "workflow.updated" {
		t.Fatalf("events=%+v", session.Events)
	}
	// A retry remains associated even if its trigger action repeats 'opened'.
	retry := associated
	retry.ID = "retry"
	client.responses = []*spindle.QueryPipelinesOutput{{Pipelines: []spindle.Pipeline{retry, associated}}}
	service.observePullPipelines(context.Background(), migrationTarget(), repo, session)
	if len(session.Pipelines) != 2 || session.Events[len(session.Events)-1].Type != "pipeline.discovered" {
		t.Fatalf("events=%+v", session.Events)
	}
}

func TestWatchIdleTimeoutPreservesCursorAndSkipsEarlyPoll(t *testing.T) {
	service, view, _, input := newWatchFixture(t)
	now := time.Now()
	service.watchNow = func() time.Time { return now }
	first, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	calls := len(view.subjects)
	input.Cursor = first.Cursor
	input.Timeout = time.Millisecond
	result, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if result.Cursor != first.Cursor || len(result.Events) != 0 || result.StopReason != "timeout" || len(view.subjects) != calls {
		t.Fatalf("result=%+v calls=%d", result, len(view.subjects))
	}
}

type failingPipelineDiscovery struct{ pipelineClient }

func (client failingPipelineDiscovery) QueryPipelines(context.Context, string, string, ...string) (*spindle.QueryPipelinesOutput, error) {
	return nil, errors.New("discovery unavailable")
}

func TestWatchRefreshesOldActivePipelineWhenDiscoveryFails(t *testing.T) {
	service, _, _, _ := newWatchFixture(t)
	repo, err := service.resolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	host := "spindle.example"
	repo.Value.Spindle = &host
	view := service.appview.(*watchAppview)
	base := view.appviewClient.(testAppview)
	base.repo = repo
	view.appviewClient = base
	uri := ticketList(true).Items[0].URI
	active := Pipeline{ID: "old", Repo: "did:plc:repo", Trigger: map[string]any{"$type": "org.tangled.event.pullRequest", "pull": uri}, Workflows: []PipelineWorkflow{{ID: "build", Status: "running"}}}
	finished := &spindle.Pipeline{ID: "old", Repo: active.Repo, Trigger: active.Trigger, Workflows: []spindle.Workflow{{ID: "build", Status: "success"}}}
	service.spindle = testSpindleFactory{client: failingPipelineDiscovery{&testPipelineClient{pipeline: finished}}}
	session := &watchSession{ID: "session", PR: uri, Pipelines: map[string]Pipeline{"old": active}, Errors: map[string]string{}, Coverage: map[string]string{}}
	service.observePullPipelines(context.Background(), migrationTarget(), repo, session)
	if session.Pipelines["old"].Workflows[0].Status != "success" || session.Coverage["spindle"] != "degraded" {
		t.Fatalf("session=%+v", session)
	}
	if session.Events[0].Type != "workflow.updated" {
		t.Fatalf("events=%+v", session.Events)
	}
}

func (view *watchAppview) ListCommentsPage(ctx context.Context, subject, cursor string) (*tangled.CommentPage, error) {
	items, err := view.ListComments(ctx, subject)
	return &tangled.CommentPage{Items: items}, err
}

type offlineWatchRepo struct {
	appviewClient

	calls int
}

func (view *offlineWatchRepo) GetRepo(context.Context, string) (*tangled.Repo, error) {
	view.calls++
	return nil, errors.New("repo lookup offline")
}

func (view *offlineWatchRepo) GetRepoByDID(context.Context, string) (*tangled.Repo, error) {
	view.calls++
	return nil, errors.New("repo lookup offline")
}

func TestWatchReplaysLocallyDuringRepositoryOutage(t *testing.T) {
	service, _, _, input := newWatchFixture(t)
	input.MaxEvents = 1
	first, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	offline := &offlineWatchRepo{appviewClient: service.appview}
	service.appview = offline
	input.Cursor = first.Cursor
	result, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Events) != 1 || result.Events[0].Type != "ticket.discovered" || offline.calls != 0 {
		t.Fatalf("result=%+v lookups=%d", result, offline.calls)
	}
	input.Target.Repo = "different"
	if _, err := service.WatchPullBatch(context.Background(), input); err == nil {
		t.Fatal("offline replay accepted another repository")
	}
}

type interruptedWatchHistory struct {
	*watchHistory

	cursors     []string
	interrupted bool
}

func (history *interruptedWatchHistory) ListRecordVersions(ctx context.Context, uri, cursor string) (*knot.RecordVersions, error) {
	history.cursors = append(history.cursors, cursor)
	if cursor == "older" && !history.interrupted {
		history.interrupted = true
		return nil, context.DeadlineExceeded
	}
	return history.watchHistory.ListRecordVersions(ctx, uri, cursor)
}

func TestWatchHistoryResumesScanAfterDeadlineAndSerialization(t *testing.T) {
	uri := "at://did:plc:repo/org.tangled.track.ticket/99"
	session := &watchSession{ID: "session", PR: uri, Records: map[string]watchRecord{uri: {Kind: "ticket", ChangeID: "one", HistoryAttempted: true, HistoryReady: true, Value: json.RawMessage(`{"title":"A"}`)}}}
	history := &interruptedWatchHistory{watchHistory: &watchHistory{pages: map[string]*knot.RecordVersions{
		uri:           {URI: uri, Versions: []knot.RecordVersion{{ChangeID: "three", CID: "three"}}, Cursor: "older"},
		uri + "older": {URI: uri, Versions: []knot.RecordVersion{{ChangeID: "two", CID: "two"}, {ChangeID: "one", CID: "one"}}},
	}, values: map[string]json.RawMessage{"two": json.RawMessage(`{"title":"B"}`), "three": json.RawMessage(`{"title":"A"}`)}}}
	if err := session.recordHistory(context.Background(), history.ListRecordVersions, history.GetRecordVersion, uri); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("first scan: %v", err)
	}
	if len(session.Events) != 0 || session.Records[uri].ChangeID != "one" {
		t.Fatal("advanced before finding checkpoint")
	}
	raw, err := json.Marshal(session)
	if err != nil {
		t.Fatal(err)
	}
	var restored watchSession
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	if err := restored.recordHistory(context.Background(), history.ListRecordVersions, history.GetRecordVersion, uri); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(history.cursors, []string{"", "older", "older"}) {
		t.Fatalf("restarted scan: %v", history.cursors)
	}
	if len(restored.Events) != 2 || restored.Records[uri].ChangeID != "three" {
		t.Fatalf("restored=%+v", restored)
	}
	var change pullRecordEvent
	_ = json.Unmarshal(restored.Events[0].Data, &change)
	if change.ChangeID != "two" {
		t.Fatalf("out of order: %+v", change)
	}
}

type slowWatchTicket struct{ appviewClient }

func (view slowWatchTicket) GetTicket(ctx context.Context, _ string) (*tangled.ListItem, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestWatchSlowTicketDoesNotStarveHistory(t *testing.T) {
	service, _, history, input := newWatchFixture(t)
	uri := ticketList(true).Items[0].URI
	history.pages[uri] = &knot.RecordVersions{URI: uri, Versions: []knot.RecordVersion{{ChangeID: "one", CID: "one"}}}
	history.values["one"] = json.RawMessage(`{"title":"A"}`)
	first, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	service.appview = slowWatchTicket{service.appview}
	history.pages[uri] = &knot.RecordVersions{URI: uri, Versions: []knot.RecordVersion{{ChangeID: "two", CID: "two"}, {ChangeID: "one", CID: "one"}}}
	history.values["two"] = json.RawMessage(`{"title":"B"}`)
	input.Cursor = first.Cursor
	input.Timeout = 100 * time.Millisecond
	result, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, event := range result.Events {
		if event.Type == "ticket.updated" {
			found = true
		}
	}
	if !found || result.Coverage["ticket"] != "degraded" {
		t.Fatalf("result=%+v", result)
	}
}

type slowWatchPipeline struct {
	pipelineClient

	fast       *spindle.Pipeline
	discovered spindle.Pipeline
	calls      []string
}

func (client *slowWatchPipeline) GetPipeline(ctx context.Context, id string, _ ...string) (*spindle.Pipeline, error) {
	client.calls = append(client.calls, id)
	if id == "a-slow" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return client.fast, nil
}

func (client *slowWatchPipeline) QueryPipelines(ctx context.Context, _, _ string, _ ...string) (*spindle.QueryPipelinesOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &spindle.QueryPipelinesOutput{Pipelines: []spindle.Pipeline{client.discovered}}, nil
}

func TestWatchSlowPipelineReservesDiscoveryAndRotatesRefresh(t *testing.T) {
	service, _, _, _ := newWatchFixture(t)
	repo, err := service.resolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	host := "spindle.example"
	repo.Value.Spindle = &host
	uri := ticketList(true).Items[0].URI
	trigger := map[string]any{"$type": "org.tangled.event.pullRequest", "pull": uri}
	active := func(id string) Pipeline {
		return Pipeline{ID: id, Repo: "did:plc:repo", Trigger: trigger, Workflows: []PipelineWorkflow{{ID: "build", Status: "running"}}}
	}
	fast := &spindle.Pipeline{ID: "b-fast", Repo: "did:plc:repo", Trigger: trigger, Workflows: []spindle.Workflow{{ID: "build", Status: "success"}}}
	client := &slowWatchPipeline{fast: fast, discovered: spindle.Pipeline{ID: "new", Repo: "did:plc:repo", Trigger: trigger}}
	service.spindle = testSpindleFactory{client: client}
	session := &watchSession{ID: "session", PR: uri, Pipelines: map[string]Pipeline{"a-slow": active("a-slow"), "b-fast": active("b-fast")}, Errors: map[string]string{}, Coverage: map[string]string{}}
	for range 2 {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		service.observePullPipelines(ctx, migrationTarget(), repo, session)
		cancel()
		if _, ok := session.Pipelines["new"]; !ok {
			t.Fatal("slow refresh starved discovery")
		}
	}
	if session.Pipelines["b-fast"].Workflows[0].Status != "success" {
		t.Fatalf("fast pipeline starved: calls=%v", client.calls)
	}
}

func TestWatchInitialTimeoutCanResume(t *testing.T) {
	service, _, _, input := newWatchFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	clock := service.watchNow
	service.watchNow = func() time.Time {
		cancel()
		return clock()
	}
	first, err := service.WatchPullBatch(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if first.StopReason != "timeout" {
		t.Fatalf("stop reason = %q", first.StopReason)
	}
	service.watchNow = clock
	input.Cursor = first.Cursor
	resumed, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if len(resumed.Events) == 0 || resumed.Events[0].Type != "snapshot" {
		t.Fatalf("resumed events = %+v", resumed.Events)
	}
}

func TestWatchLargeRevisionCanBeDeliveredWithRaisedLimit(t *testing.T) {
	service, _, _, input := newWatchFixture(t)
	first, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	id, _, _ := parseWatchCursor(first.Cursor)
	//nolint:gosec // test reads session file inside t.TempDir().
	state, err := os.ReadFile(filepath.Join(service.watchDirectory, id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var metadata watchSession
	if err = json.Unmarshal(state, &metadata); err != nil {
		t.Fatal(err)
	}
	session, _, lock, err := openWatchSession(service.watchDirectory, first.Cursor, metadata.PR, metadata.Scope)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Repeat("<\u0301", 65536)
	raw, err := json.Marshal(map[string]string{"body": body, "state": "open"})
	if err != nil {
		t.Fatal(err)
	}
	session.emit("ticket.updated", "knot", pullRecordEvent{URI: "uri", Previous: raw, Value: raw}, "", "")
	if err = saveWatchSession(service.watchDirectory, session); err != nil {
		t.Fatal(err)
	}
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	input.Cursor = first.Cursor
	limited, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if len(limited.Events) != 0 || limited.Errors[0].Code != "event_too_large" {
		t.Fatalf("limited=%+v", limited)
	}
	input.MaxBytes = watchSessionBytes
	delivered, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if len(delivered.Events) != 1 || delivered.Cursor == limited.Cursor {
		t.Fatal("could not recover oversized event")
	}
}

func TestWatchStagingRecoveryDoesNotRemoveActiveSave(t *testing.T) {
	service, _, _, input := newWatchFixture(t)
	first, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	id, _, _ := parseWatchCursor(first.Cursor)
	//nolint:gosec // test reads session file inside t.TempDir().
	raw, err := os.ReadFile(filepath.Join(service.watchDirectory, id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var stored watchSession
	if err = json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	session, _, lock, err := openWatchSession(service.watchDirectory, first.Cursor, stored.PR, stored.Scope)
	if err != nil {
		t.Fatal(err)
	}
	active := filepath.Join(service.watchDirectory, id+".pending")
	orphan := filepath.Join(service.watchDirectory, strings.Repeat("f", 32)+".pending")
	legacy := filepath.Join(service.watchDirectory, ".watch-old")
	if err = os.WriteFile(legacy, []byte("abandoned"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-watchSessionTTL - time.Hour)
	if err = os.Chtimes(legacy, old, old); err != nil {
		t.Fatal(err)
	}

	if err = os.WriteFile(active, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(orphan, []byte("orphan"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, otherLock, err := openWatchSession(service.watchDirectory, "", stored.PR, stored.Scope)
	if err != nil {
		t.Fatal(err)
	}
	if err = otherLock.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(legacy); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("legacy staging file not reclaimed")
	}
	if _, err = os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("orphan staging file not reclaimed")
	}
	if _, err = os.Stat(active); err != nil {
		t.Fatal("active staging file removed")
	}
	if err = saveWatchSession(service.watchDirectory, session); err != nil {
		t.Fatal(err)
	}
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(active); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("staging file left after recovery")
	}
}

type blockingPipelineClient struct {
	*testPipelineClient

	started chan struct{}
}

func (c *blockingPipelineClient) QueryPipelines(ctx context.Context, _, _ string, _ ...string) (*spindle.QueryPipelinesOutput, error) {
	select {
	case c.started <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestObservePullPipelinesIgnoresInFlightParentAndClippedBatchTimeouts(t *testing.T) {
	repoDID := "did:plc:repo"
	spindleHost := "spindle.example"
	repo := &tangled.Repo{Value: tangled.RepoMetadata{RepoDid: &repoDID, Spindle: &spindleHost}}

	t.Run("parent batch cancels in-flight request", func(t *testing.T) {
		service, _, _, _ := newWatchFixture(t)
		client := &blockingPipelineClient{testPipelineClient: &testPipelineClient{}, started: make(chan struct{}, 1)}
		service.spindle = testSpindleFactory{client: client}
		session := &watchSession{ID: "session", PR: ticketList(true).Items[0].URI, Pipelines: map[string]Pipeline{}, Errors: map[string]string{}, Coverage: map[string]string{"spindle": "observed_transitions"}}

		parentCtx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			spindleCtx, cancelSpindle, clipped := watchSourceContextWithBudget(parentCtx)
			defer cancelSpindle()
			service.observePullPipelinesWithParent(parentCtx, spindleCtx, clipped, migrationTarget(), repo, session)
		}()
		select {
		case <-client.started:
		case <-done:
			t.Fatalf("QueryPipelines was never called; errors=%+v", session.Errors)
		}
		cancel()
		<-done

		if len(session.Events) != 0 || len(session.Errors) != 0 || session.Coverage["spindle"] != "observed_transitions" {
			t.Fatalf("parent cancel degraded spindle: events=%+v errors=%+v coverage=%+v", session.Events, session.Errors, session.Coverage)
		}
	})

	t.Run("batch-clipped spindle deadline expires before parent", func(t *testing.T) {
		service, _, _, _ := newWatchFixture(t)
		client := &blockingPipelineClient{testPipelineClient: &testPipelineClient{}, started: make(chan struct{}, 1)}
		service.spindle = testSpindleFactory{client: client}
		session := &watchSession{ID: "session", PR: ticketList(true).Items[0].URI, Pipelines: map[string]Pipeline{}, Errors: map[string]string{}, Coverage: map[string]string{"spindle": "observed_transitions"}}

		// Parent has 120ms remaining -> watchSourceContextWithBudget clips spindle to 30ms.
		parentCtx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
		defer cancel()
		spindleCtx, cancelSpindle, clipped := watchSourceContextWithBudget(parentCtx)
		defer cancelSpindle()
		if !clipped {
			t.Fatal("expected watchSourceContextWithBudget to clip budget")
		}
		service.observePullPipelinesWithParent(parentCtx, spindleCtx, clipped, migrationTarget(), repo, session)
		select {
		case <-client.started:
		default:
			t.Fatalf("QueryPipelines was never called; errors=%+v", session.Errors)
		}
		if parentCtx.Err() != nil {
			t.Fatalf("parentCtx expired unexpectedly: %v", parentCtx.Err())
		}
		if len(session.Events) != 0 || len(session.Errors) != 0 || session.Coverage["spindle"] != "observed_transitions" {
			t.Fatalf("clipped deadline degraded spindle: events=%+v errors=%+v coverage=%+v", session.Events, session.Errors, session.Coverage)
		}
	})
}
