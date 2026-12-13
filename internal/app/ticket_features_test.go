package app

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

func TestViewIssueLoadsCommentsWhenRequested(t *testing.T) {
	service, _, _ := migrationService(t)
	ticketURI := "at://did:plc:repo/" + tangled.IssueCollection + "/12"
	item := listedTicket(t, "12")
	item.URI = ticketURI
	view := service.appview.(testAppview)
	view.ticket = &item
	view.comments = []tangled.CommentView{
		{
			URI:       "at://did:plc:repo/" + tangled.FeedCommentCollection + "/c1",
			CID:       testCID,
			Subject:   tangled.StrongRef{URI: ticketURI, CID: testCID},
			Body:      tangled.Markdown{Text: "First comment"},
			Editor:    "did:plc:alice",
			CreatedAt: "2026-10-02T00:00:00Z",
		},
		{
			URI:       "at://did:plc:repo/" + tangled.FeedCommentCollection + "/c2",
			CID:       testCID,
			Subject:   tangled.StrongRef{URI: ticketURI, CID: testCID},
			ReplyTo:   &tangled.StrongRef{URI: "at://did:plc:repo/" + tangled.FeedCommentCollection + "/c1", CID: testCID},
			Body:      tangled.Markdown{Text: "Threaded reply"},
			Editor:    "did:plc:bob",
			CreatedAt: "2026-10-03T00:00:00Z",
		},
	}
	service.appview = view

	withoutComments, err := service.ViewIssue(context.Background(), migrationTarget(), "12")
	if err != nil {
		t.Fatalf("ViewIssue() error = %v", err)
	}
	if withoutComments.Comments != nil {
		t.Fatalf("comments should be nil when not requested: %+v", withoutComments.Comments)
	}

	withComments, err := service.ViewIssue(context.Background(), migrationTarget(), "12", ViewOptions{Comments: true})
	if err != nil {
		t.Fatalf("ViewIssue(comments) error = %v", err)
	}
	if len(withComments.Comments) != 2 {
		t.Fatalf("comments = %+v", withComments.Comments)
	}
	if withComments.Comments[0].Rkey != "c1" || withComments.Comments[0].Body != "First comment" {
		t.Fatalf("comment[0] = %+v", withComments.Comments[0])
	}
	if withComments.Comments[1].ReplyTo != "at://did:plc:repo/"+tangled.FeedCommentCollection+"/c1" {
		t.Fatalf("comment[1].ReplyTo = %q", withComments.Comments[1].ReplyTo)
	}
}

func TestCommentIssueReplyToResolvesParentStrongRef(t *testing.T) {
	service, _, origin := migrationService(t)
	ticketURI := "at://did:plc:repo/" + tangled.IssueCollection + "/12"
	parentURI := "at://did:plc:repo/" + tangled.FeedCommentCollection + "/parent1"
	item := listedTicket(t, "12")
	item.URI = ticketURI
	item.CID = testCID
	view := service.appview.(testAppview)
	view.ticket = &item
	view.comments = []tangled.CommentView{{
		URI:       parentURI,
		CID:       testCID,
		Subject:   tangled.StrongRef{URI: ticketURI, CID: testCID},
		Body:      tangled.Markdown{Text: "Parent"},
		CreatedAt: "2026-10-02T00:00:00Z",
	}}
	service.appview = view

	if _, err := service.CommentIssue(context.Background(), migrationTarget(), "12", "Reply body", CommentOptions{ReplyTo: "parent1"}); err != nil {
		t.Fatalf("CommentIssue(replyTo) error = %v", err)
	}
	if len(origin.procedureInputs) != 1 {
		t.Fatalf("writes = %d, want 1", len(origin.procedureInputs))
	}
	record := origin.procedureInputs[0]["record"].(map[string]any)
	raw, err := json.Marshal(record["replyTo"])
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"$type": "com.atproto.repo.strongRef", "uri": parentURI, "cid": testCID}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("replyTo = %#v, want %#v", got, want)
	}

	if _, err := service.CommentIssue(context.Background(), migrationTarget(), "12", "Reply", CommentOptions{ReplyTo: "missing"}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing parent error = %v", err)
	}
}

func TestViewPullExposesAllRoundsAndChecks(t *testing.T) {
	service, _, _ := migrationService(t)
	ticketURI := "at://did:plc:repo/" + tangled.IssueCollection + "/7"
	prRecord := ticketRecord("Feature", "Body", "master")
	rawPR, err := json.Marshal(prRecord)
	if err != nil {
		t.Fatal(err)
	}
	view := service.appview.(testAppview)
	view.repo = &tangled.Repo{Value: tangled.RepoMetadata{
		Knot:    "knot.example",
		Spindle: optionalString("spindle.example"),
		RepoDid: optionalString("did:plc:repo"),
		Name:    optionalString("example"),
	}}
	view.ticket = &tangled.ListItem{URI: ticketURI, CID: testCID, Value: rawPR, Author: "did:plc:alice", State: "open"}
	var p1, p2 tangled.Patch
	p1.URI = "at://did:plc:repo/org.tangled.review.patch/r1"
	p1.CID = testCID
	p1.Value.Base.OID = "1111111111111111111111111111111111111111"
	p1.Value.Head.OID = "2222222222222222222222222222222222222222"
	p1.Value.CreatedAt = "2026-10-01T00:00:00Z"
	p2.URI = "at://did:plc:repo/org.tangled.review.patch/r2"
	p2.CID = testCID
	p2.Value.Base.OID = "1111111111111111111111111111111111111111"
	p2.Value.Head.OID = "3333333333333333333333333333333333333333"
	p2.Value.Editor = "did:plc:alice"
	p2.Value.CreatedAt = "2026-10-02T00:00:00Z"
	view.patches = []tangled.Patch{p1, p2}
	service.appview = view

	pipelineClient := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{
		Pipelines: []spindle.Pipeline{
			{ID: "unattributed", Commit: p2.Value.Head.OID, CreatedAt: "2026-10-02T03:00:00Z", Trigger: map[string]any{"$type": "org.tangled.event.pullRequest"}},
			{ID: "other-pr", Commit: p2.Value.Head.OID, CreatedAt: "2026-10-02T02:00:00Z", Trigger: map[string]any{"$type": "org.tangled.event.pullRequest", "pull": "at://did:plc:repo/org.tangled.track.ticket/999"}},
			{ID: "pipe-new", Commit: p2.Value.Head.OID, CreatedAt: "2026-10-02T01:00:00.5Z", Trigger: map[string]any{"$type": "org.tangled.event.pullRequest", "pull": ticketURI}},
			{ID: "pipe-old", Commit: p1.Value.Head.OID, CreatedAt: "2026-10-02T01:00:00Z", Trigger: map[string]any{"$type": "org.tangled.event.pullRequest", "pull": ticketURI}},
		},
	}}}
	service.spindle = testSpindleFactory{client: pipelineClient}

	result, err := service.ViewPull(context.Background(), migrationTarget(), "7", ViewOptions{Checks: true})
	if err != nil {
		t.Fatalf("ViewPull() error = %v", err)
	}
	if len(result.Rounds) != 2 || result.Rounds[0].Rkey != "r1" || result.Rounds[1].Rkey != "r2" || result.Rounds[1].Editor == nil {
		t.Fatalf("rounds = %+v", result.Rounds)
	}
	if len(result.Pipelines) != 2 || result.Pipelines[0].ID != "pipe-new" || result.Pipelines[1].ID != "pipe-old" {
		t.Fatalf("pipelines = %+v", result.Pipelines)
	}
}

func TestListIssuesRoutesSearchAndPreservesTotals(t *testing.T) {
	service, _, _ := migrationService(t)
	total := int64(14)
	view := service.appview.(testAppview)
	var captured tangled.TicketSearchOpts
	view.searchTicketsHook = func(_ string, opts tangled.TicketSearchOpts, pull bool) (*tangled.List, error) {
		if pull {
			t.Fatal("expected pull=false")
		}
		captured = opts
		return &tangled.List{
			Items:       []tangled.ListItem{listedTicket(t, "1")},
			Total:       &total,
			StateCounts: &tangled.StateCounts{Open: 5, Closed: 6, Completed: 3},
		}, nil
	}
	service.appview = view

	result, err := service.ListIssues(context.Background(), migrationTarget(), ListOptions{
		Query: "timeout",
		Since: "2026-01-01",
		Until: "2026-01-31",
		Sort:  "relevance",
		State: "open",
	})
	if err != nil {
		t.Fatalf("ListIssues() error = %v", err)
	}
	if captured.Query != "timeout" || captured.Sort != "relevance" || captured.Since != "2026-01-01T00:00:00Z" || captured.Until != "2026-01-31T23:59:59.999999999Z" {
		t.Fatalf("captured = %+v", captured)
	}
	if _, err := service.ListIssues(context.Background(), migrationTarget(), ListOptions{
		Since: "2026-01-01T00:00:00.500Z",
		Until: "2026-01-01T00:00:00.750Z",
	}); err != nil {
		t.Fatalf("fractional ListIssues() error = %v", err)
	}
	if captured.Since != "2026-01-01T00:00:00.5Z" || captured.Until != "2026-01-01T00:00:00.75Z" {
		t.Fatalf("fractional captured = %+v", captured)
	}
	if result.Total == nil || *result.Total != 14 {
		t.Fatalf("total = %v", result.Total)
	}
	if result.StateCounts == nil || result.StateCounts.Open != 5 || result.StateCounts.Closed != 6 || result.StateCounts.Completed != 3 {
		t.Fatalf("stateCounts = %+v", result.StateCounts)
	}

	for _, invalid := range []ListOptions{
		{Sort: "relevance", Order: "asc"},
		{Sort: "bogus"},
		{Since: "not-a-date"},
		{Since: "2026-05-01", Until: "2026-04-01"},
	} {
		if _, err := service.ListIssues(context.Background(), migrationTarget(), invalid); err == nil {
			t.Fatalf("ListIssues(%+v) succeeded, want error", invalid)
		}
	}
}
