package scenarios

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

type watchAppview struct {
	backend.AppviewClient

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
	backend.KnotClient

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

func newWatchFixture(t *testing.T) (*app.Service, *watchAppview, *watchHistory, backend.PullWatchInput) {
	t.Helper()
	service, _, _ := migrationService(t)
	view := service.Appview.(testAppview)
	item := ticketList(true).Items[0]
	view.ticket = &item
	appview := &watchAppview{AppviewClient: view, comments: map[string][]tangled.CommentView{}}
	service.Appview = appview
	service.WatchDirectory = t.TempDir()
	clock := time.Unix(1_700_000_000, 0).UTC()
	service.WatchNow = func() time.Time { clock = clock.Add(2 * time.Second); return clock }
	history := &watchHistory{KnotClient: &testKnot{}, pages: map[string]*knot.RecordVersions{}, values: map[string]json.RawMessage{}}
	service.Knot = &testKnotFactory{client: history}
	return service, appview, history, backend.PullWatchInput{Target: migrationTarget(), Rkey: backend.ExtractRKey(item.URI), Timeout: 30 * time.Second, Interval: time.Second, MaxEvents: 100, MaxBytes: 1 << 20}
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
	restored.WatchDirectory = service.WatchDirectory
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
	var changes []app.PullRecordEvent
	for _, event := range second.Events {
		if event.Type == "ticket.updated" {
			var change app.PullRecordEvent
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
			var change app.PullRecordEvent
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
		patch.Value.Ticket = backend.ExtractRKey(uri)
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
	session := &app.WatchSession{ID: "session", PR: "pr", Records: map[string]app.WatchRecord{"uri": {Kind: "comment", Value: json.RawMessage(`{"body":"old"}`), ChangeID: "one", HistoryReady: true, HistoryAttempted: true}}}
	history := &watchHistory{pages: map[string]*knot.RecordVersions{"uri": {URI: "uri", Versions: []knot.RecordVersion{{ChangeID: "removed"}, {ChangeID: "one", CID: "old"}}}}}
	if err := session.RecordHistory(context.Background(), history.ListRecordVersions, history.GetRecordVersion, "uri"); err != nil {
		t.Fatal(err)
	}
	if len(session.Events) != 1 || session.Events[0].Type != "comment.deleted" {
		t.Fatalf("events=%+v", session.Events)
	}
	history.pages["uri"] = &knot.RecordVersions{URI: "uri", Versions: []knot.RecordVersion{{ChangeID: "unknown", CID: "other"}}}
	if err := session.RecordHistory(context.Background(), history.ListRecordVersions, history.GetRecordVersion, "uri"); err == nil {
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
	id, sequence, err := app.ParseWatchCursor(first.Cursor)
	if err != nil || sequence != 0 {
		t.Fatalf("cursor %s: %v", first.Cursor, err)
	}
	input.Cursor = first.Cursor
	input.MaxBytes = 1 << 20
	next, err := service.WatchPullBatch(context.Background(), input)
	if err != nil || len(next.Events) == 0 {
		t.Fatalf("retry=%+v err=%v", next, err)
	}
	path := filepath.Join(service.WatchDirectory, id+".json")
	//nolint:gosec // test reads session file inside t.TempDir().
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var session app.WatchSession
	if err = json.Unmarshal(raw, &session); err != nil {
		t.Fatal(err)
	}
	_, _, lock, err := app.OpenWatchSession(service.WatchDirectory, first.Cursor, session.PR, session.Scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = app.OpenWatchSession(service.WatchDirectory, first.Cursor, session.PR, session.Scope); err == nil {
		t.Fatal("concurrent session lock accepted")
	}
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = app.OpenWatchSession(service.WatchDirectory, first.Cursor, "another PR", session.Scope); err == nil {
		t.Fatal("accepted cursor on another PR")
	}
	session.CreatedAt = session.CreatedAt.Add(-app.WatchSessionTTL - time.Hour)
	if err = app.SaveWatchSession(service.WatchDirectory, &session); err != nil {
		t.Fatal(err)
	}
	if _, err = service.WatchPullBatch(context.Background(), input); err == nil || err.Error() != "cursor_expired" {
		t.Fatalf("expiry: %v", err)
	}
}

func TestWatchPipelineAssociationAndWorkflowChanges(t *testing.T) {
	service, _, _, _ := newWatchFixture(t)
	repo, err := service.ResolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	host := "spindle.example"
	repo.Value.Spindle = &host
	// pipelineTarget resolves separately; give it the same metadata.
	view := service.Appview.(*watchAppview)
	base := view.AppviewClient.(testAppview)
	base.repo = repo
	view.AppviewClient = base
	uri := ticketList(true).Items[0].URI
	associated := spindle.Pipeline{ID: "old-round", Repo: "did:plc:repo", SourceRepo: "did:plc:fork", Commit: "same", Trigger: map[string]any{"$type": "org.tangled.event.pullRequest", "pull": uri}, Workflows: []spindle.Workflow{{ID: "build", Status: "blocked"}}}
	unrelated := associated
	unrelated.ID = "other-pr"
	unrelated.Trigger = map[string]any{"$type": "org.tangled.event.pullRequest", "pull": "other"}
	manual := associated
	manual.ID = "manual"
	manual.Trigger = map[string]any{"$type": "org.tangled.ci.trigger.manual"}
	client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{Pipelines: []spindle.Pipeline{associated, unrelated, manual}}}}
	service.Spindle = testSpindleFactory{client: client}
	session := &app.WatchSession{ID: "session", PR: uri, Pipelines: map[string]backend.Pipeline{}, Errors: map[string]string{}, Coverage: map[string]string{}}
	service.ObservePullPipelines(context.Background(), migrationTarget(), repo, session)
	if len(session.Pipelines) != 1 || len(session.Events) != 1 {
		t.Fatalf("session=%+v", session)
	}
	associated.Workflows = []spindle.Workflow{{ID: "build", Status: "success"}}
	client.pipeline = &associated
	client.responses = []*spindle.QueryPipelinesOutput{{Pipelines: []spindle.Pipeline{associated}}}
	service.ObservePullPipelines(context.Background(), migrationTarget(), repo, session)
	if len(session.Events) != 2 || session.Events[1].Type != "workflow.updated" {
		t.Fatalf("events=%+v", session.Events)
	}
	// A retry remains associated even if its trigger action repeats 'opened'.
	retry := associated
	retry.ID = "retry"
	client.responses = []*spindle.QueryPipelinesOutput{{Pipelines: []spindle.Pipeline{retry, associated}}}
	service.ObservePullPipelines(context.Background(), migrationTarget(), repo, session)
	if len(session.Pipelines) != 2 || session.Events[len(session.Events)-1].Type != "pipeline.discovered" {
		t.Fatalf("events=%+v", session.Events)
	}
}

func TestWatchIdleTimeoutPreservesCursorAndSkipsEarlyPoll(t *testing.T) {
	service, view, _, input := newWatchFixture(t)
	now := time.Unix(1_700_000_000, 0).UTC()
	service.WatchNow = func() time.Time { return now }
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

type failingPipelineDiscovery struct{ backend.PipelineClient }

func (client failingPipelineDiscovery) QueryPipelines(context.Context, string, string, ...string) (*spindle.QueryPipelinesOutput, error) {
	return nil, errors.New("discovery unavailable")
}

func TestWatchRefreshesOldActivePipelineWhenDiscoveryFails(t *testing.T) {
	service, _, _, _ := newWatchFixture(t)
	repo, err := service.ResolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	host := "spindle.example"
	repo.Value.Spindle = &host
	view := service.Appview.(*watchAppview)
	base := view.AppviewClient.(testAppview)
	base.repo = repo
	view.AppviewClient = base
	uri := ticketList(true).Items[0].URI
	active := backend.Pipeline{ID: "old", Repo: "did:plc:repo", Trigger: map[string]any{"$type": "org.tangled.event.pullRequest", "pull": uri}, Workflows: []backend.PipelineWorkflow{{ID: "build", Status: "running"}}}
	finished := &spindle.Pipeline{ID: "old", Repo: active.Repo, Trigger: active.Trigger, Workflows: []spindle.Workflow{{ID: "build", Status: "success"}}}
	service.Spindle = testSpindleFactory{client: failingPipelineDiscovery{&testPipelineClient{pipeline: finished}}}
	session := &app.WatchSession{ID: "session", PR: uri, Pipelines: map[string]backend.Pipeline{"old": active}, Errors: map[string]string{}, Coverage: map[string]string{}}
	service.ObservePullPipelines(context.Background(), migrationTarget(), repo, session)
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
	backend.AppviewClient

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
	offline := &offlineWatchRepo{AppviewClient: service.Appview}
	service.Appview = offline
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
	session := &app.WatchSession{ID: "session", PR: uri, Records: map[string]app.WatchRecord{uri: {Kind: "ticket", ChangeID: "one", HistoryAttempted: true, HistoryReady: true, Value: json.RawMessage(`{"title":"A"}`)}}}
	history := &interruptedWatchHistory{watchHistory: &watchHistory{pages: map[string]*knot.RecordVersions{
		uri:           {URI: uri, Versions: []knot.RecordVersion{{ChangeID: "three", CID: "three"}}, Cursor: "older"},
		uri + "older": {URI: uri, Versions: []knot.RecordVersion{{ChangeID: "two", CID: "two"}, {ChangeID: "one", CID: "one"}}},
	}, values: map[string]json.RawMessage{"two": json.RawMessage(`{"title":"B"}`), "three": json.RawMessage(`{"title":"A"}`)}}}
	if err := session.RecordHistory(context.Background(), history.ListRecordVersions, history.GetRecordVersion, uri); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("first scan: %v", err)
	}
	if len(session.Events) != 0 || session.Records[uri].ChangeID != "one" {
		t.Fatal("advanced before finding checkpoint")
	}
	raw, err := json.Marshal(session)
	if err != nil {
		t.Fatal(err)
	}
	var restored app.WatchSession
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	if err := restored.RecordHistory(context.Background(), history.ListRecordVersions, history.GetRecordVersion, uri); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(history.cursors, []string{"", "older", "older"}) {
		t.Fatalf("restarted scan: %v", history.cursors)
	}
	if len(restored.Events) != 2 || restored.Records[uri].ChangeID != "three" {
		t.Fatalf("restored=%+v", restored)
	}
	var change app.PullRecordEvent
	_ = json.Unmarshal(restored.Events[0].Data, &change)
	if change.ChangeID != "two" {
		t.Fatalf("out of order: %+v", change)
	}
}

type slowWatchTicket struct{ backend.AppviewClient }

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
	service.Appview = slowWatchTicket{service.Appview}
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
	backend.PipelineClient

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
	repo, err := service.ResolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	host := "spindle.example"
	repo.Value.Spindle = &host
	uri := ticketList(true).Items[0].URI
	trigger := map[string]any{"$type": "org.tangled.event.pullRequest", "pull": uri}
	active := func(id string) backend.Pipeline {
		return backend.Pipeline{ID: id, Repo: "did:plc:repo", Trigger: trigger, Workflows: []backend.PipelineWorkflow{{ID: "build", Status: "running"}}}
	}
	fast := &spindle.Pipeline{ID: "b-fast", Repo: "did:plc:repo", Trigger: trigger, Workflows: []spindle.Workflow{{ID: "build", Status: "success"}}}
	client := &slowWatchPipeline{fast: fast, discovered: spindle.Pipeline{ID: "new", Repo: "did:plc:repo", Trigger: trigger}}
	service.Spindle = testSpindleFactory{client: client}
	session := &app.WatchSession{ID: "session", PR: uri, Pipelines: map[string]backend.Pipeline{"a-slow": active("a-slow"), "b-fast": active("b-fast")}, Errors: map[string]string{}, Coverage: map[string]string{}}
	for range 2 {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		service.ObservePullPipelines(ctx, migrationTarget(), repo, session)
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
	clock := service.WatchNow
	service.WatchNow = func() time.Time {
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
	service.WatchNow = clock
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
	id, _, _ := app.ParseWatchCursor(first.Cursor)
	//nolint:gosec // test reads session file inside t.TempDir().
	state, err := os.ReadFile(filepath.Join(service.WatchDirectory, id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var metadata app.WatchSession
	if err = json.Unmarshal(state, &metadata); err != nil {
		t.Fatal(err)
	}
	session, _, lock, err := app.OpenWatchSession(service.WatchDirectory, first.Cursor, metadata.PR, metadata.Scope)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Repeat("<\u0301", 65536)
	raw, err := json.Marshal(map[string]string{"body": body, "state": "open"})
	if err != nil {
		t.Fatal(err)
	}
	session.Emit("ticket.updated", "knot", app.PullRecordEvent{URI: "uri", Previous: raw, Value: raw}, "", "")
	if err = app.SaveWatchSession(service.WatchDirectory, session); err != nil {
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
	input.MaxBytes = app.WatchSessionBytes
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
	id, _, _ := app.ParseWatchCursor(first.Cursor)
	//nolint:gosec // test reads session file inside t.TempDir().
	raw, err := os.ReadFile(filepath.Join(service.WatchDirectory, id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var stored app.WatchSession
	if err = json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	session, _, lock, err := app.OpenWatchSession(service.WatchDirectory, first.Cursor, stored.PR, stored.Scope)
	if err != nil {
		t.Fatal(err)
	}
	active := filepath.Join(service.WatchDirectory, id+".pending")
	orphan := filepath.Join(service.WatchDirectory, strings.Repeat("f", 32)+".pending")
	legacy := filepath.Join(service.WatchDirectory, ".watch-old")
	if err = os.WriteFile(legacy, []byte("abandoned"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := session.CreatedAt.Add(-app.WatchSessionTTL - time.Hour)
	if err = os.Chtimes(legacy, old, old); err != nil {
		t.Fatal(err)
	}

	if err = os.WriteFile(active, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(orphan, []byte("orphan"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, otherLock, err := app.OpenWatchSession(service.WatchDirectory, "", stored.PR, stored.Scope)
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
	if err = app.SaveWatchSession(service.WatchDirectory, session); err != nil {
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
		service.Spindle = testSpindleFactory{client: client}
		session := &app.WatchSession{ID: "session", PR: ticketList(true).Items[0].URI, Pipelines: map[string]backend.Pipeline{}, Errors: map[string]string{}, Coverage: map[string]string{"spindle": "observed_transitions"}}

		parentCtx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			spindleCtx, cancelSpindle, clipped := app.WatchSourceContextWithBudget(parentCtx)
			defer cancelSpindle()
			service.ObservePullPipelinesWithParent(parentCtx, spindleCtx, clipped, migrationTarget(), repo, session)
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
		service.Spindle = testSpindleFactory{client: client}
		session := &app.WatchSession{ID: "session", PR: ticketList(true).Items[0].URI, Pipelines: map[string]backend.Pipeline{}, Errors: map[string]string{}, Coverage: map[string]string{"spindle": "observed_transitions"}}

		// Parent has 120ms remaining -> watchSourceContextWithBudget clips spindle to 30ms.
		parentCtx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
		defer cancel()
		spindleCtx, cancelSpindle, clipped := app.WatchSourceContextWithBudget(parentCtx)
		defer cancelSpindle()
		if !clipped {
			t.Fatal("expected watchSourceContextWithBudget to clip budget")
		}
		service.ObservePullPipelinesWithParent(parentCtx, spindleCtx, clipped, migrationTarget(), repo, session)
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
	rkey := backend.ExtractRKey(uri)
	ticketCID := ticketList(true).Items[0].CID

	js := &fakeJetstream{}
	service.JetstreamURL = "wss://jetstream.example/subscribe"
	service.Jetstream = js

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
	baseUS := service.WatchTime().Add(time.Minute).UnixMicro()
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
	rkey := backend.ExtractRKey(uri)
	headCID := ticketList(true).Items[0].CID // Snapshot is at head B.

	now := service.WatchTime()
	service.WatchNow = func() time.Time { return now }

	js := &fakeJetstream{}
	service.JetstreamURL = "wss://jetstream.example/subscribe"
	service.Jetstream = js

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
	var payload app.PullRecordEvent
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
	rkey := backend.ExtractRKey(uri)
	valA := json.RawMessage(`{"title":{"text":"A"}}`)
	valB := json.RawMessage(`{"title":{"text":"B"}}`)
	valD := json.RawMessage(`{"title":{"text":"D"}}`)
	history.values = map[string]json.RawMessage{"cidA": valA, "cidB": valB, "cidD": valD}
	history.pages[uri] = &knot.RecordVersions{URI: uri, Versions: []knot.RecordVersion{{ChangeID: "c1", CID: "cidA"}}}

	js := &fakeJetstream{}
	service.JetstreamURL = "wss://jetstream.example/subscribe"
	service.Jetstream = js

	first, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}

	// Stream A -> B -> A over Jetstream.
	baseUS := service.WatchTime().Add(time.Minute).UnixMicro()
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
				var p app.PullRecordEvent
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
	var fallbackUpdated []app.PullRecordEvent
	for _, ev := range fallback.Events {
		if ev.Type == "ticket.updated" {
			var p app.PullRecordEvent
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
	service.Appview = &paginatedCommentsAppview{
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
	service.JetstreamURL = "wss://jetstream.example/subscribe"
	service.Jetstream = js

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
			DID: "did:plc:repo", TimeUS: service.WatchTime().Add(time.Minute).UnixMicro(), Kind: "commit",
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
	upgraded.WatchDirectory = legacyService.WatchDirectory
	js := &fakeJetstream{}
	upgraded.JetstreamURL = tangled.DefaultJetstream + "/subscribe"
	upgraded.Jetstream = js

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
		if slices.ContainsFunc(res.Events, func(e backend.PullWatchEvent) bool { return e.Type == "snapshot.complete" }) {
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
	if !slices.ContainsFunc(polled.Events, func(e backend.PullWatchEvent) bool { return e.Type == "comment.discovered" && e.Source == "bobbin" }) {
		t.Fatalf("polled events = %+v", polled.Events)
	}
}

func TestWatchPullJetstreamFallsBackToPollingOnErrorAndRecovers(t *testing.T) {
	service, view, _, input := newWatchFixture(t)
	uri := ticketList(true).Items[0].URI
	js := &fakeJetstream{}
	service.JetstreamURL = "wss://jetstream.example/subscribe"
	service.Jetstream = js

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
	base := view.AppviewClient.(testAppview)
	repoCopy := *base.repo
	repoCopy.Manifest.Visibility = "private"
	base.repo = &repoCopy
	view.AppviewClient = base

	js := &fakeJetstream{}
	service.JetstreamURL = "wss://jetstream.example/subscribe"
	service.Jetstream = js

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
	base := view.AppviewClient.(testAppview)
	repoCopy := *base.repo
	host := "spindle.example"
	repoCopy.Value.Spindle = &host
	base.repo = &repoCopy
	view.AppviewClient = base

	uri := ticketList(true).Items[0].URI
	pipelineClient := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{}}}
	service.Spindle = testSpindleFactory{client: pipelineClient}

	js := &fakeJetstream{}
	service.JetstreamURL = "wss://jetstream.example/subscribe"
	service.Jetstream = js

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
	service.JetstreamURL = "wss://jetstream.example/subscribe"
	service.Jetstream = js

	first, err := service.WatchPullBatch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}

	targetUS := service.WatchTime().Add(time.Minute).UnixMicro()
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
