package scenarios

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/gitutil"
	"github.com/alyraffauf/tg/tangled"
)

func TestCreateReactionOnTicketAndComment(t *testing.T) {
	service, _, origin := migrationService(t)
	ticketURI := "at://did:plc:repo/" + tangled.IssueCollection + "/42"
	commentURI := "at://did:plc:repo/" + tangled.FeedCommentCollection + "/3mzcomment222"
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.IssueCollection + "/42": {
			URI:   ticketURI,
			CID:   cidPointer(),
			Value: map[string]any{"$type": tangled.IssueCollection, "state": "open"},
		},
		tangled.FeedCommentCollection + "/3mzcomment222": {
			URI: commentURI,
			CID: cidPointer(),
			Value: map[string]any{
				"$type":   tangled.FeedCommentCollection,
				"subject": map[string]any{"uri": ticketURI, "cid": testCID},
				"body":    map[string]any{"text": "hi"},
			},
		},
	}

	ticketRes, err := service.CreateReaction(context.Background(), migrationTarget(), app.CreateReactionInput{
		Reaction: "rocket",
		Ticket:   "42",
	})
	if err != nil {
		t.Fatalf("CreateReaction(ticket) error = %v", err)
	}
	if ticketRes.Reaction != "🚀" || ticketRes.Subject != ticketURI || ticketRes.Rkey == "" || ticketRes.CID != testCID {
		t.Fatalf("ticketRes = %+v", ticketRes)
	}
	if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.createRecord" {
		t.Fatalf("methods = %v", origin.procedureMethods)
	}
	rec, ok := origin.procedureInputs[0]["record"].(map[string]any)
	if !ok {
		t.Fatalf("record = %#v", origin.procedureInputs[0]["record"])
	}
	if rec["$type"] != tangled.FeedReactionCollection || rec["reaction"] != "🚀" {
		t.Fatalf("record = %#v", rec)
	}
	rawSubject, err := json.Marshal(rec["subject"])
	if err != nil {
		t.Fatal(err)
	}
	var gotSubject map[string]any
	if err = json.Unmarshal(rawSubject, &gotSubject); err != nil {
		t.Fatal(err)
	}
	wantSubject := map[string]any{
		"$type": "com.atproto.repo.strongRef",
		"uri":   ticketURI,
		"cid":   testCID,
	}
	if !reflect.DeepEqual(gotSubject, wantSubject) {
		t.Fatalf("subject = %#v, want %#v", gotSubject, wantSubject)
	}

	commentRes, err := service.CreateReaction(context.Background(), backend.Target{}, app.CreateReactionInput{
		Reaction: "❤",
		Comment:  "https://tangled.org/@alice.test/example/issues/42#comment-3mzcomment222",
	})
	if err != nil {
		t.Fatalf("CreateReaction(comment URL) error = %v", err)
	}
	if commentRes.Reaction != "❤️" || commentRes.Subject != commentURI {
		t.Fatalf("commentRes = %+v", commentRes)
	}
}

func TestCreateReactionAcceptsATURIAndPullURLWithoutExplicitTarget(t *testing.T) {
	service, _, origin := migrationService(t)
	ticketURI := "at://did:plc:repo/" + tangled.IssueCollection + "/7"
	commentURI := "at://did:plc:repo/" + tangled.FeedCommentCollection + "/c1"
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.IssueCollection + "/7": {
			URI:   ticketURI,
			CID:   cidPointer(),
			Value: map[string]any{"$type": tangled.IssueCollection},
		},
		tangled.FeedCommentCollection + "/c1": {
			URI: commentURI,
			CID: cidPointer(),
			Value: map[string]any{
				"$type":   tangled.FeedCommentCollection,
				"subject": map[string]any{"uri": ticketURI, "cid": testCID},
			},
		},
	}

	if _, err := service.CreateReaction(context.Background(), backend.Target{}, app.CreateReactionInput{
		Reaction: "thumbs_up",
		Ticket:   ticketURI,
	}); err != nil {
		t.Fatalf("CreateReaction(ticket AT-URI) error = %v", err)
	}
	if _, err := service.CreateReaction(context.Background(), backend.Target{}, app.CreateReactionInput{
		Reaction: "eyes",
		Ticket:   "https://tangled.org/alice.test/example/pulls/7",
	}); err != nil {
		t.Fatalf("CreateReaction(pull URL) error = %v", err)
	}
	if _, err := service.CreateReaction(context.Background(), backend.Target{}, app.CreateReactionInput{
		Reaction: "hooray",
		Comment:  commentURI,
	}); err != nil {
		t.Fatalf("CreateReaction(comment AT-URI) error = %v", err)
	}
}

func TestCreateReactionValidationErrors(t *testing.T) {
	service, _, origin := migrationService(t)
	ticketURI := "at://did:plc:repo/" + tangled.IssueCollection + "/42"
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.IssueCollection + "/badtype": {
			URI:   "at://did:plc:repo/" + tangled.IssueCollection + "/badtype",
			CID:   cidPointer(),
			Value: map[string]any{"$type": tangled.FeedCommentCollection},
		},
		tangled.IssueCollection + "/nocid": {
			URI:   "at://did:plc:repo/" + tangled.IssueCollection + "/nocid",
			Value: map[string]any{"$type": tangled.IssueCollection},
		},
		tangled.FeedCommentCollection + "/c1": {
			URI: "at://did:plc:repo/" + tangled.FeedCommentCollection + "/c1",
			CID: cidPointer(),
			Value: map[string]any{
				"$type":   tangled.FeedCommentCollection,
				"subject": map[string]any{"uri": ticketURI, "cid": testCID},
			},
		},
	}

	tests := []struct {
		name    string
		target  backend.Target
		input   app.CreateReactionInput
		wantErr string
	}{
		{
			name:    "unsupported emoji",
			target:  migrationTarget(),
			input:   app.CreateReactionInput{Reaction: "🔥", Ticket: "42"},
			wantErr: "unsupported reaction",
		},
		{
			name:    "neither target flag",
			target:  migrationTarget(),
			input:   app.CreateReactionInput{Reaction: "rocket"},
			wantErr: "--on",
		},
		{
			name:    "blank ticket target",
			target:  migrationTarget(),
			input:   app.CreateReactionInput{Reaction: "rocket", Ticket: "   "},
			wantErr: "--on must not be empty",
		},
		{
			name:    "both target flags",
			target:  migrationTarget(),
			input:   app.CreateReactionInput{Reaction: "rocket", Ticket: "42", Comment: "c1"},
			wantErr: "only one",
		},
		{
			name:    "collection-only ticket AT-URI",
			target:  backend.Target{},
			input:   app.CreateReactionInput{Reaction: "rocket", Ticket: "at://did:plc:repo/" + tangled.IssueCollection},
			wantErr: "must include a record key",
		},
		{
			name:    "collection-only comment AT-URI",
			target:  backend.Target{},
			input:   app.CreateReactionInput{Reaction: "rocket", Comment: "at://did:plc:repo/" + tangled.FeedCommentCollection},
			wantErr: "must include a record key",
		},
		{
			name:    "comment AT-URI passed to ticket",
			target:  backend.Target{},
			input:   app.CreateReactionInput{Reaction: "rocket", Ticket: "at://did:plc:repo/" + tangled.FeedCommentCollection + "/c1"},
			wantErr: "--on-comment",
		},
		{
			name:    "ticket AT-URI passed to comment",
			target:  backend.Target{},
			input:   app.CreateReactionInput{Reaction: "rocket", Comment: "at://did:plc:repo/" + tangled.IssueCollection + "/42"},
			wantErr: "use --on",
		},
		{
			name:    "unsupported URL host",
			target:  backend.Target{},
			input:   app.CreateReactionInput{Reaction: "rocket", Ticket: "https://example.com/alice.test/example/issues/42"},
			wantErr: "https://tangled.org",
		},
		{
			name:    "non-HTTPS tangled URL",
			target:  backend.Target{},
			input:   app.CreateReactionInput{Reaction: "rocket", Ticket: "http://tangled.org/alice.test/example/issues/42"},
			wantErr: "https://tangled.org",
		},
		{
			name:    "comment URL with wrong parent ticket",
			target:  backend.Target{},
			input:   app.CreateReactionInput{Reaction: "rocket", Comment: "https://tangled.org/alice.test/example/issues/999#comment-c1"},
			wantErr: "does not belong to ticket",
		},
		{
			name:    "comment URL passed to ticket",
			target:  backend.Target{},
			input:   app.CreateReactionInput{Reaction: "rocket", Ticket: "https://tangled.org/alice.test/example/issues/42#comment-c1"},
			wantErr: "--on-comment",
		},
		{
			name:    "ticket URL without fragment passed to comment",
			target:  backend.Target{},
			input:   app.CreateReactionInput{Reaction: "rocket", Comment: "https://tangled.org/alice.test/example/issues/42"},
			wantErr: "#comment-",
		},
		{
			name:    "mismatched repo and subject AT-URI",
			target:  migrationTarget(),
			input:   app.CreateReactionInput{Reaction: "rocket", Ticket: "at://did:plc:other/" + tangled.IssueCollection + "/42"},
			wantErr: "does not match",
		},
		{
			name:    "missing target for bare rkey",
			target:  backend.Target{},
			input:   app.CreateReactionInput{Reaction: "rocket", Ticket: "42"},
			wantErr: "target repository is required",
		},
		{
			name:    "wrong standing record type",
			target:  migrationTarget(),
			input:   app.CreateReactionInput{Reaction: "rocket", Ticket: "badtype"},
			wantErr: "record is not a",
		},
		{
			name:    "missing standing record CID",
			target:  migrationTarget(),
			input:   app.CreateReactionInput{Reaction: "rocket", Ticket: "nocid"},
			wantErr: "omitted record CID",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := service.CreateReaction(context.Background(), test.target, test.input)
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("CreateReaction() error = %v, want substring %q", err, test.wantErr)
			}
		})
	}
	if len(origin.procedureMethods) != 0 {
		t.Fatalf("expected zero mutations on validation failures, got %v", origin.procedureMethods)
	}
}

func TestDeleteReactionByRkeyAndATURI(t *testing.T) {
	service, _, origin := migrationService(t)
	rxURI := "at://did:plc:repo/" + tangled.FeedReactionCollection + "/3n4vbmtwbkkuy"
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.FeedReactionCollection + "/3n4vbmtwbkkuy": {
			URI:   rxURI,
			CID:   cidPointer(),
			Value: map[string]any{"$type": tangled.FeedReactionCollection, "reaction": "🚀"},
		},
	}

	res, err := service.DeleteReaction(context.Background(), migrationTarget(), app.DeleteReactionInput{
		Reaction: "3n4vbmtwbkkuy",
	})
	if err != nil {
		t.Fatalf("DeleteReaction(rkey) error = %v", err)
	}
	if res.Rkey != "3n4vbmtwbkkuy" || res.URI != rxURI || len(res.Warnings) != 0 {
		t.Fatalf("res = %+v", res)
	}
	if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.deleteRecord" {
		t.Fatalf("methods = %v", origin.procedureMethods)
	}
	gotInput := origin.procedureInputs[0]
	wantInput := map[string]any{
		"repo":       "did:plc:repo",
		"collection": tangled.FeedReactionCollection,
		"rkey":       "3n4vbmtwbkkuy",
		"swapRecord": testCID,
	}
	if !reflect.DeepEqual(gotInput, wantInput) {
		t.Fatalf("deleteRecord input = %#v, want %#v", gotInput, wantInput)
	}

	// Delete by AT-URI without explicit Target, and verify Bobbin await warning is preserved.
	view := service.Appview.(testAppview)
	view.awaitErr = errors.New("timeout")
	service.Appview = view

	res2, err := service.DeleteReaction(context.Background(), backend.Target{}, app.DeleteReactionInput{
		Reaction: rxURI,
	})
	if err != nil {
		t.Fatalf("DeleteReaction(AT-URI) error = %v", err)
	}
	if res2.Rkey != "3n4vbmtwbkkuy" || res2.URI != rxURI || len(res2.Warnings) != 1 || !strings.Contains(res2.Warnings[0], "Bobbin") {
		t.Fatalf("res2 = %+v", res2)
	}
}

func TestDeleteReactionByEmojiAndTarget(t *testing.T) {
	service, _, origin := migrationService(t)
	ticketURI := "at://did:plc:repo/" + tangled.IssueCollection + "/42"
	commentURI := "at://did:plc:repo/" + tangled.FeedCommentCollection + "/c1"
	myTicketRxURI := "at://did:plc:repo/" + tangled.FeedReactionCollection + "/myrx1"
	myCommentRxURI := "at://did:plc:repo/" + tangled.FeedReactionCollection + "/myrx2"
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.FeedCommentCollection + "/c1": {
			URI: commentURI,
			CID: cidPointer(),
			Value: map[string]any{
				"$type":   tangled.FeedCommentCollection,
				"subject": map[string]any{"uri": ticketURI, "cid": testCID},
			},
		},
		tangled.FeedReactionCollection + "/myrx1": {
			URI: myTicketRxURI,
			CID: cidPointer(),
			Value: map[string]any{
				"$type":         tangled.FeedReactionCollection,
				"subject":       map[string]any{"uri": ticketURI, "cid": testCID},
				"reaction":      "👍",
				"x-tngl-editor": "did:plc:owner",
			},
		},
		tangled.FeedReactionCollection + "/myrx2": {
			URI: myCommentRxURI,
			CID: cidPointer(),
			Value: map[string]any{
				"$type":         tangled.FeedReactionCollection,
				"subject":       map[string]any{"uri": commentURI, "cid": testCID},
				"reaction":      "🚀",
				"x-tngl-editor": "did:plc:owner",
			},
		},
	}

	view := service.Appview.(testAppview)
	view.reactions = []tangled.ReactionView{
		{
			URI: "at://did:plc:repo/" + tangled.FeedReactionCollection + "/otheruser",
			CID: testCID,
			Value: tangled.ReactionValue{
				Type:     tangled.FeedReactionCollection,
				Subject:  tangled.StrongRef{URI: ticketURI, CID: testCID},
				Reaction: "👍",
				Editor:   "did:plc:other",
			},
		},
		{
			URI: "at://did:plc:repo/" + tangled.FeedReactionCollection + "/otheremoji",
			CID: testCID,
			Value: tangled.ReactionValue{
				Type:     tangled.FeedReactionCollection,
				Subject:  tangled.StrongRef{URI: ticketURI, CID: testCID},
				Reaction: "👀",
				Editor:   "did:plc:owner",
			},
		},
		{
			URI: myTicketRxURI,
			CID: testCID,
			Value: tangled.ReactionValue{
				Type:     tangled.FeedReactionCollection,
				Subject:  tangled.StrongRef{URI: ticketURI, CID: testCID},
				Reaction: "👍",
				Editor:   "did:plc:owner",
			},
		},
		{
			URI: myCommentRxURI,
			CID: testCID,
			Value: tangled.ReactionValue{
				Type:     tangled.FeedReactionCollection,
				Subject:  tangled.StrongRef{URI: commentURI, CID: testCID},
				Reaction: "🚀",
				Editor:   "did:plc:owner",
			},
		},
	}
	service.Appview = view

	res, err := service.DeleteReaction(context.Background(), migrationTarget(), app.DeleteReactionInput{
		Reaction: "thumbs_up",
		Ticket:   "42",
	})
	if err != nil {
		t.Fatalf("DeleteReaction(emoji on ticket) error = %v", err)
	}
	if res.Rkey != "myrx1" || res.URI != myTicketRxURI {
		t.Fatalf("res = %+v", res)
	}

	res2, err := service.DeleteReaction(context.Background(), backend.Target{}, app.DeleteReactionInput{
		Reaction: "rocket",
		Comment:  "https://tangled.org/alice.test/example/issues/42#comment-c1",
	})
	if err != nil {
		t.Fatalf("DeleteReaction(emoji on comment URL) error = %v", err)
	}
	if res2.Rkey != "myrx2" || res2.URI != myCommentRxURI {
		t.Fatalf("res2 = %+v", res2)
	}

	// Comment URL pointing to the wrong parent ticket is rejected before deletion.
	if _, err := service.DeleteReaction(context.Background(), backend.Target{}, app.DeleteReactionInput{
		Reaction: "rocket",
		Comment:  "https://tangled.org/alice.test/example/issues/999#comment-c1",
	}); err == nil || !strings.Contains(err.Error(), "does not belong to ticket") {
		t.Fatalf("wrong parent ticket error = %v", err)
	}

	// Non-matching emoji fails clearly.
	if _, err := service.DeleteReaction(context.Background(), migrationTarget(), app.DeleteReactionInput{
		Reaction: "heart",
		Ticket:   ticketURI,
	}); err == nil || !strings.Contains(err.Error(), "no ❤️ reaction by did:plc:owner") {
		t.Fatalf("missing reaction error = %v", err)
	}
}

func TestDeleteReactionByEmojiVerifiesStandingRecordAndAmbiguity(t *testing.T) {
	service, _, origin := migrationService(t)
	ticketURI := "at://did:plc:repo/" + tangled.IssueCollection + "/42"
	otherTicketURI := "at://did:plc:repo/" + tangled.IssueCollection + "/99"

	// 1. Bobbin row with wrong subject OR standing Knot record with wrong subject/emoji/editor must NEVER be deleted.
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.FeedReactionCollection + "/knotsubject": {
			URI: "at://did:plc:repo/" + tangled.FeedReactionCollection + "/knotsubject",
			CID: cidPointer(),
			Value: map[string]any{
				"$type":         tangled.FeedReactionCollection,
				"subject":       map[string]any{"uri": otherTicketURI, "cid": testCID},
				"reaction":      "👍",
				"x-tngl-editor": "did:plc:owner",
			},
		},
		tangled.FeedReactionCollection + "/knotemoji": {
			URI: "at://did:plc:repo/" + tangled.FeedReactionCollection + "/knotemoji",
			CID: cidPointer(),
			Value: map[string]any{
				"$type":         tangled.FeedReactionCollection,
				"subject":       map[string]any{"uri": ticketURI, "cid": testCID},
				"reaction":      "👀",
				"x-tngl-editor": "did:plc:owner",
			},
		},
		tangled.FeedReactionCollection + "/knoteditor": {
			URI: "at://did:plc:repo/" + tangled.FeedReactionCollection + "/knoteditor",
			CID: cidPointer(),
			Value: map[string]any{
				"$type":         tangled.FeedReactionCollection,
				"subject":       map[string]any{"uri": ticketURI, "cid": testCID},
				"reaction":      "👍",
				"x-tngl-editor": "did:plc:other",
			},
		},
	}
	view := service.Appview.(testAppview)
	view.reactions = []tangled.ReactionView{
		{
			URI: "at://did:plc:repo/" + tangled.FeedReactionCollection + "/bobbinsubject",
			CID: testCID,
			Value: tangled.ReactionValue{
				Type:     tangled.FeedReactionCollection,
				Subject:  tangled.StrongRef{URI: otherTicketURI, CID: testCID},
				Reaction: "👍",
				Editor:   "did:plc:owner",
			},
		},
		{
			URI: "at://did:plc:repo/" + tangled.FeedReactionCollection, // collection-only AT-URI
			CID: testCID,
			Value: tangled.ReactionValue{
				Type:     tangled.FeedReactionCollection,
				Subject:  tangled.StrongRef{URI: ticketURI, CID: testCID},
				Reaction: "👍",
				Editor:   "did:plc:owner",
			},
		},
		{
			URI: "at://did:plc:repo/" + tangled.FeedReactionCollection + "/knotsubject",
			CID: testCID,
			Value: tangled.ReactionValue{
				Type:     tangled.FeedReactionCollection,
				Subject:  tangled.StrongRef{URI: ticketURI, CID: testCID},
				Reaction: "👍",
				Editor:   "did:plc:owner",
			},
		},
		{
			URI: "at://did:plc:repo/" + tangled.FeedReactionCollection + "/knotemoji",
			CID: testCID,
			Value: tangled.ReactionValue{
				Type:     tangled.FeedReactionCollection,
				Subject:  tangled.StrongRef{URI: ticketURI, CID: testCID},
				Reaction: "👍",
				Editor:   "did:plc:owner",
			},
		},
		{
			URI: "at://did:plc:repo/" + tangled.FeedReactionCollection + "/knoteditor",
			CID: testCID,
			Value: tangled.ReactionValue{
				Type:     tangled.FeedReactionCollection,
				Subject:  tangled.StrongRef{URI: ticketURI, CID: testCID},
				Reaction: "👍",
				Editor:   "did:plc:owner",
			},
		},
	}
	service.Appview = view

	if _, err := service.DeleteReaction(context.Background(), migrationTarget(), app.DeleteReactionInput{
		Reaction: "👍",
		Ticket:   "42",
	}); err == nil || !strings.Contains(err.Error(), "no 👍 reaction") {
		t.Fatalf("mismatched candidates error = %v", err)
	}
	if len(origin.procedureMethods) != 0 {
		t.Fatalf("expected zero deleteRecord calls for mismatched candidates, got %v", origin.procedureMethods)
	}

	// 2. Multiple distinct matching live reactions require an explicit reaction URI/rkey.
	for _, key := range []string{"dup1", "dup2"} {
		origin.records[tangled.FeedReactionCollection+"/"+key] = &atproto.GetRecordOutput{
			URI: "at://did:plc:repo/" + tangled.FeedReactionCollection + "/" + key,
			CID: cidPointer(),
			Value: map[string]any{
				"$type":         tangled.FeedReactionCollection,
				"subject":       map[string]any{"uri": ticketURI, "cid": testCID},
				"reaction":      "👍",
				"x-tngl-editor": "did:plc:owner",
			},
		}
	}
	view.reactions = []tangled.ReactionView{
		{
			URI: "at://did:plc:repo/" + tangled.FeedReactionCollection + "/dup1",
			CID: testCID,
			Value: tangled.ReactionValue{
				Type:     tangled.FeedReactionCollection,
				Subject:  tangled.StrongRef{URI: ticketURI, CID: testCID},
				Reaction: "👍",
				Editor:   "did:plc:owner",
			},
		},
		{
			URI: "at://did:plc:repo/" + tangled.FeedReactionCollection + "/dup2",
			CID: testCID,
			Value: tangled.ReactionValue{
				Type:     tangled.FeedReactionCollection,
				Subject:  tangled.StrongRef{URI: ticketURI, CID: testCID},
				Reaction: "👍",
				Editor:   "did:plc:owner",
			},
		},
	}
	service.Appview = view

	if _, err := service.DeleteReaction(context.Background(), migrationTarget(), app.DeleteReactionInput{
		Reaction: "👍",
		Ticket:   "42",
	}); err == nil || !strings.Contains(err.Error(), "multiple 👍 reactions") {
		t.Fatalf("ambiguous reactions error = %v", err)
	}
	if len(origin.procedureMethods) != 0 {
		t.Fatalf("expected zero deleteRecord calls on ambiguity, got %v", origin.procedureMethods)
	}
}

func TestDeleteReactionPrivateRepoGuidance(t *testing.T) {
	service, _, origin := migrationService(t)
	ticketURI := "at://did:plc:repo/" + tangled.IssueCollection + "/42"
	rxURI := "at://did:plc:repo/" + tangled.FeedReactionCollection + "/priv1"
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.FeedReactionCollection + "/priv1": {
			URI: rxURI,
			CID: cidPointer(),
			Value: map[string]any{
				"$type":         tangled.FeedReactionCollection,
				"subject":       map[string]any{"uri": ticketURI, "cid": testCID},
				"reaction":      "🚀",
				"x-tngl-editor": "did:plc:owner",
			},
		},
	}
	view := service.Appview.(testAppview)
	privateRepo := *view.repo
	privateRepo.Manifest.Visibility = "private"
	view.repo = &privateRepo
	view.pocket = map[string]json.RawMessage{
		tangled.DeclarationCollection + "/example": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-10-01T00:00:00Z"}`),
	}
	service.Appview = view

	// Unauthenticated Bobbin read mode fails explicitly on private repos.
	if err := service.SetReadAuth("none"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.DeleteReaction(context.Background(), migrationTarget(), app.DeleteReactionInput{
		Reaction: "rocket",
		Ticket:   "42",
	}); err == nil || !strings.Contains(err.Error(), "authenticated Bobbin reads") {
		t.Fatalf("private read-auth=none error = %v", err)
	}

	// Authenticated read mode with empty Bobbin index gives direct-delete guidance.
	if err := service.SetReadAuth("viewer"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.DeleteReaction(context.Background(), migrationTarget(), app.DeleteReactionInput{
		Reaction: "rocket",
		Ticket:   "42",
	}); err == nil || !strings.Contains(err.Error(), "private repositories") {
		t.Fatalf("private empty Bobbin error = %v", err)
	}

	// Direct delete by reaction record key still works on private repos.
	res, err := service.DeleteReaction(context.Background(), migrationTarget(), app.DeleteReactionInput{
		Reaction: "priv1",
	})
	if err != nil {
		t.Fatalf("private direct DeleteReaction() error = %v", err)
	}
	if res.Rkey != "priv1" || res.URI != rxURI {
		t.Fatalf("res = %+v", res)
	}
}

func TestDeleteReactionValidationErrors(t *testing.T) {
	service, _, origin := migrationService(t)

	if _, err := service.DeleteReaction(context.Background(), migrationTarget(), app.DeleteReactionInput{
		Reaction: "rx1",
		Ticket:   "   ",
	}); err == nil || !strings.Contains(err.Error(), "--on must not be empty") {
		t.Fatalf("blank --on error = %v", err)
	}

	if _, err := service.DeleteReaction(context.Background(), migrationTarget(), app.DeleteReactionInput{
		Reaction: "rx1",
		Comment:  "   ",
	}); err == nil || !strings.Contains(err.Error(), "--on-comment must not be empty") {
		t.Fatalf("blank --on-comment error = %v", err)
	}

	if _, err := service.DeleteReaction(context.Background(), backend.Target{}, app.DeleteReactionInput{
		Reaction: "at://did:plc:repo/" + tangled.FeedReactionCollection,
	}); err == nil || !strings.Contains(err.Error(), "must include a record key") {
		t.Fatalf("collection-only reaction AT-URI error = %v", err)
	}

	if _, err := service.DeleteReaction(context.Background(), migrationTarget(), app.DeleteReactionInput{
		Reaction: "👍",
	}); err == nil || !strings.Contains(err.Error(), "--on") {
		t.Fatalf("emoji without target error = %v", err)
	}

	if _, err := service.DeleteReaction(context.Background(), migrationTarget(), app.DeleteReactionInput{
		Reaction: "rocket",
		Ticket:   "42",
		Comment:  "c1",
	}); err == nil || !strings.Contains(err.Error(), "only one") {
		t.Fatalf("both flags error = %v", err)
	}

	if err := service.SetReadVia("knot"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.DeleteReaction(context.Background(), migrationTarget(), app.DeleteReactionInput{
		Reaction: "rocket",
		Ticket:   "42",
	}); err == nil || !strings.Contains(err.Error(), "requires Bobbin") {
		t.Fatalf("knot mode emoji delete error = %v", err)
	}

	if len(origin.procedureMethods) != 0 {
		t.Fatalf("expected zero mutations on validation failures, got %v", origin.procedureMethods)
	}
}

type assigneeTestResolver struct {
	base     backend.IdentityResolver
	byHandle map[string]string
	byDID    map[string]string
}

func (r assigneeTestResolver) ResolveHandle(ctx context.Context, handle string) (*identity.Identity, error) {
	if did, ok := r.byHandle[handle]; ok {
		return &identity.Identity{DID: syntax.DID(did), Handle: syntax.Handle(handle)}, nil
	}
	return r.base.ResolveHandle(ctx, handle)
}

func (r assigneeTestResolver) ResolveDID(ctx context.Context, did string) (*identity.Identity, error) {
	if handle := r.byDID[did]; handle != "" {
		return &identity.Identity{DID: syntax.DID(did), Handle: syntax.Handle(handle)}, nil
	}
	return r.base.ResolveDID(ctx, did)
}

func (r assigneeTestResolver) ResolvePDS(ctx context.Context, did string) (string, error) {
	return r.base.ResolvePDS(ctx, did)
}

func assigneeService(t *testing.T, ticket map[string]any) (*app.Service, *testKnot) {
	t.Helper()
	service, _, origin := migrationService(t)
	service.Resolver = assigneeTestResolver{
		base: service.Resolver,
		byHandle: map[string]string{
			"owner.test": "did:plc:owner",
			"alice.test": "did:plc:alice",
			"bob.test":   "did:plc:bob",
			"carol.test": "did:plc:carol",
		},
		byDID: map[string]string{
			"did:plc:owner": "owner.test",
			"did:plc:alice": "alice.test",
			"did:plc:bob":   "bob.test",
			"did:plc:carol": "carol.test",
		},
	}
	if ticket != nil {
		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.IssueCollection + "/" + labelTicketKey: {
				URI:   "at://did:plc:repo/" + tangled.IssueCollection + "/" + labelTicketKey,
				CID:   cidPointer(),
				Value: ticket,
			},
		}
	}
	return service, origin
}

func TestAssignIssueAndPullMutations(t *testing.T) {
	for _, pull := range []bool{false, true} {
		kind := "issue"
		if pull {
			kind = "pull"
		}
		t.Run(kind+"/add-me-handle-did-and-dedup", func(t *testing.T) {
			ticket := storedTicket(map[string]any{"key": "bug"})
			ticket["title"] = "Legacy title"
			if pull {
				ticket["targetBranch"] = "main"
			}
			service, origin := assigneeService(t, ticket)

			assign := service.AssignIssue
			if pull {
				assign = service.AssignPull
			}
			result, err := assign(context.Background(), app.AssignTicketInput{
				Target: migrationTarget(),
				Rkey:   labelTicketKey,
				Assignees: app.AssigneeEditInput{
					Add: []string{"me", "@bob.test", "did:plc:owner", "did:plc:carol", "bob.test"},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			saved := savedRecord(t, origin)
			wantStored := []any{"did:plc:alice", "did:plc:owner", "did:plc:bob", "did:plc:carol"}
			if !reflect.DeepEqual(saved["assignees"], wantStored) {
				t.Fatalf("saved assignees = %v, want %v", saved["assignees"], wantStored)
			}
			if !reflect.DeepEqual(saved["tangledLabels"], []any{labelToken("bug")}) {
				t.Fatalf("tangledLabels = %v", saved["tangledLabels"])
			}
			wantAuthors := []backend.Author{
				{DID: "did:plc:alice", Handle: "alice.test"},
				{DID: "did:plc:owner", Handle: "owner.test"},
				{DID: "did:plc:bob", Handle: "bob.test"},
				{DID: "did:plc:carol", Handle: "carol.test"},
			}
			if !reflect.DeepEqual(result.Assignees, wantAuthors) {
				t.Fatalf("result.Assignees = %+v, want %+v", result.Assignees, wantAuthors)
			}
		})

		t.Run(kind+"/remove-and-add", func(t *testing.T) {
			ticket := storedTicket()
			ticket["assignees"] = []any{"did:plc:alice", "did:plc:owner"}
			if pull {
				ticket["targetBranch"] = "main"
			}
			service, origin := assigneeService(t, ticket)

			assign := service.AssignIssue
			if pull {
				assign = service.AssignPull
			}
			result, err := assign(context.Background(), app.AssignTicketInput{
				Target: migrationTarget(),
				Rkey:   labelTicketKey,
				Assignees: app.AssigneeEditInput{
					Add:    []string{"bob.test"},
					Remove: []string{"me"},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			saved := savedRecord(t, origin)
			if !reflect.DeepEqual(saved["assignees"], []any{"did:plc:alice", "did:plc:bob"}) {
				t.Fatalf("saved assignees = %v", saved["assignees"])
			}
			want := []backend.Author{
				{DID: "did:plc:alice", Handle: "alice.test"},
				{DID: "did:plc:bob", Handle: "bob.test"},
			}
			if !reflect.DeepEqual(result.Assignees, want) {
				t.Fatalf("result.Assignees = %+v, want %+v", result.Assignees, want)
			}
		})

		t.Run(kind+"/remove-last-omits-field", func(t *testing.T) {
			ticket := storedTicket()
			if pull {
				ticket["targetBranch"] = "main"
			}
			service, origin := assigneeService(t, ticket)

			assign := service.AssignIssue
			if pull {
				assign = service.AssignPull
			}
			result, err := assign(context.Background(), app.AssignTicketInput{
				Target:    migrationTarget(),
				Rkey:      labelTicketKey,
				Assignees: app.AssigneeEditInput{Remove: []string{"alice.test"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			saved := savedRecord(t, origin)
			if _, present := saved["assignees"]; present {
				t.Fatalf("assignees should be omitted when empty: %+v", saved["assignees"])
			}
			if result.Assignees == nil || len(result.Assignees) != 0 {
				t.Fatalf("result.Assignees = %#v, want empty non-nil slice", result.Assignees)
			}
		})

		t.Run(kind+"/clear-alone-and-clear-with-add", func(t *testing.T) {
			ticket := storedTicket()
			ticket["assignees"] = []any{"did:plc:alice", "did:plc:bob"}
			if pull {
				ticket["targetBranch"] = "main"
			}
			service, origin := assigneeService(t, ticket)

			assign := service.AssignIssue
			if pull {
				assign = service.AssignPull
			}
			cleared, err := assign(context.Background(), app.AssignTicketInput{
				Target:    migrationTarget(),
				Rkey:      labelTicketKey,
				Assignees: app.AssigneeEditInput{Clear: true},
			})
			if err != nil {
				t.Fatal(err)
			}
			saved := savedRecord(t, origin)
			if _, present := saved["assignees"]; present {
				t.Fatalf("assignees should be omitted after clear: %+v", saved["assignees"])
			}
			if len(cleared.Assignees) != 0 {
				t.Fatalf("cleared.Assignees = %+v", cleared.Assignees)
			}

			// Clear and replace in one operation.
			ticket2 := storedTicket()
			ticket2["assignees"] = []any{"did:plc:alice", "did:plc:bob"}
			if pull {
				ticket2["targetBranch"] = "main"
			}
			service2, origin2 := assigneeService(t, ticket2)
			assign2 := service2.AssignIssue
			if pull {
				assign2 = service2.AssignPull
			}
			replaced, err := assign2(context.Background(), app.AssignTicketInput{
				Target:    migrationTarget(),
				Rkey:      labelTicketKey,
				Assignees: app.AssigneeEditInput{Clear: true, Add: []string{"carol.test"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			saved2 := savedRecord(t, origin2)
			if !reflect.DeepEqual(saved2["assignees"], []any{"did:plc:carol"}) {
				t.Fatalf("saved2 assignees = %v", saved2["assignees"])
			}
			if !reflect.DeepEqual(replaced.Assignees, []backend.Author{{DID: "did:plc:carol", Handle: "carol.test"}}) {
				t.Fatalf("replaced.Assignees = %+v", replaced.Assignees)
			}
		})
	}
}

func TestAssignTicketNoOpDoesNotWrite(t *testing.T) {
	tests := []struct {
		name      string
		stored    any
		edit      app.AssigneeEditInput
		wantCount int
	}{
		{
			name:      "adding existing assignee",
			stored:    []any{"did:plc:alice"},
			edit:      app.AssigneeEditInput{Add: []string{"alice.test"}},
			wantCount: 1,
		},
		{
			name:      "removing absent assignee",
			stored:    []any{"did:plc:alice"},
			edit:      app.AssigneeEditInput{Remove: []string{"bob.test"}},
			wantCount: 1,
		},
		{
			name:      "clearing already unassigned ticket",
			stored:    nil,
			edit:      app.AssigneeEditInput{Clear: true},
			wantCount: 0,
		},
		{
			name:      "clearing and re-adding identical ordered list",
			stored:    []any{"did:plc:alice", "did:plc:bob"},
			edit:      app.AssigneeEditInput{Clear: true, Add: []string{"alice.test", "bob.test"}},
			wantCount: 2,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ticket := storedTicket()
			if test.stored == nil {
				delete(ticket, "assignees")
			} else {
				ticket["assignees"] = test.stored
			}
			service, origin := assigneeService(t, ticket)
			result, err := service.AssignIssue(context.Background(), app.AssignTicketInput{
				Target:    migrationTarget(),
				Rkey:      labelTicketKey,
				Assignees: test.edit,
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(origin.procedureMethods) != 0 {
				t.Fatalf("no-op assign wrote to knot: %v", origin.procedureMethods)
			}
			if result.CID != testCID || result.Rkey != labelTicketKey || len(result.Assignees) != test.wantCount {
				t.Fatalf("result = %+v", result)
			}
		})
	}
}

func TestAssignTicketValidationRejectsBeforeWrite(t *testing.T) {
	tests := []struct {
		name    string
		edit    app.AssigneeEditInput
		wantErr error
		unauth  bool
	}{
		{name: "empty edit", edit: app.AssigneeEditInput{}},
		{name: "clear with remove", edit: app.AssigneeEditInput{Clear: true, Remove: []string{"alice.test"}}, wantErr: app.ErrConflictingAssigneeFlags},
		{name: "invalid did", edit: app.AssigneeEditInput{Add: []string{"did:nope"}}, wantErr: app.ErrInvalidAssignee},
		{name: "blank assignee", edit: app.AssigneeEditInput{Add: []string{"   "}}, wantErr: app.ErrInvalidAssignee},
		{name: "bare at sign", edit: app.AssigneeEditInput{Add: []string{"@"}}, wantErr: app.ErrInvalidAssignee},
		{name: "unauthenticated me", edit: app.AssigneeEditInput{Add: []string{"me"}}, wantErr: backend.ErrNotAuthenticated, unauth: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			service, origin := assigneeService(t, storedTicket())
			if test.unauth {
				service.Sessions = customDIDSessions{err: backend.ErrNotAuthenticated}
			}
			_, err := service.AssignIssue(context.Background(), app.AssignTicketInput{
				Target:    migrationTarget(),
				Rkey:      labelTicketKey,
				Assignees: test.edit,
			})
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if test.wantErr != nil && !errors.Is(err, test.wantErr) {
				t.Fatalf("err = %v, want %v", err, test.wantErr)
			}
			if len(origin.procedureMethods) != 0 {
				t.Fatalf("rejected assign wrote: %v", origin.procedureMethods)
			}
		})
	}
}

func TestAssignTicketKindAndExpectedCIDGuards(t *testing.T) {
	service, origin := assigneeService(t, storedTicket())
	if _, err := service.AssignPull(context.Background(), app.AssignTicketInput{
		Target:    migrationTarget(),
		Rkey:      labelTicketKey,
		Assignees: app.AssigneeEditInput{Add: []string{"bob.test"}},
	}); err == nil {
		t.Fatal("AssignPull accepted an issue ticket")
	}
	if _, err := service.AssignIssue(context.Background(), app.AssignTicketInput{
		Target:      migrationTarget(),
		Rkey:        labelTicketKey,
		ExpectedCID: "stale-cid",
		Assignees:   app.AssigneeEditInput{Add: []string{"bob.test"}},
	}); err == nil {
		t.Fatal("AssignIssue accepted stale ExpectedCID")
	}
	if len(origin.procedureMethods) != 0 {
		t.Fatalf("guarded calls wrote: %v", origin.procedureMethods)
	}
}

func TestCreateIssueWithAssignees(t *testing.T) {
	service, origin := assigneeService(t, nil)
	_, err := service.CreateIssueWithInput(context.Background(), app.CreateIssueInput{
		Target:    migrationTarget(),
		Title:     "Assigned issue",
		Body:      "Details",
		Assignees: []string{"me", "@alice.test", "did:plc:owner"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.createRecord" {
		t.Fatalf("writes = %v", origin.procedureMethods)
	}
	record := origin.procedureInputs[0]["record"].(map[string]any)
	want := []any{"did:plc:owner", "did:plc:alice"}
	if !reflect.DeepEqual(record["assignees"], want) {
		t.Fatalf("record.assignees = %v, want %v", record["assignees"], want)
	}

	// Invalid assignee rejects before writing.
	service2, origin2 := assigneeService(t, nil)
	_, err = service2.CreateIssueWithInput(context.Background(), app.CreateIssueInput{
		Target:    migrationTarget(),
		Title:     "Bad assignee",
		Assignees: []string{"did:bad"},
	})
	if !errors.Is(err, app.ErrInvalidAssignee) {
		t.Fatalf("err = %v, want %v", err, app.ErrInvalidAssignee)
	}
	if len(origin2.procedureMethods) != 0 {
		t.Fatalf("invalid create wrote: %v", origin2.procedureMethods)
	}
}

func TestCreatePullWithAssignees(t *testing.T) {
	dir, targetTip, head := forkPullHistory(t)
	service, origin := assigneeService(t, nil)
	service.Git = gitutil.NewClient(io.Discard, io.Discard)
	view := service.Appview.(testAppview)
	view.refs = map[string]map[string]string{
		"did:plc:repo": {
			"refs/heads/main":    targetTip,
			"refs/heads/feature": head,
		},
	}
	service.Appview = view

	_, err := service.CreatePull(context.Background(), app.CreatePullInput{
		RepoDir:   dir,
		Target:    migrationTarget(),
		Title:     "Assigned PR",
		Body:      "Details",
		Base:      "upstream/main",
		Head:      "feature",
		Assignees: []string{"me", "bob.test", "did:plc:owner"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(origin.procedureMethods) != 2 || origin.procedureMethods[0] != "com.atproto.repo.createRecord" {
		t.Fatalf("writes = %v", origin.procedureMethods)
	}
	record := origin.procedureInputs[0]["record"].(map[string]any)
	want := []any{"did:plc:owner", "did:plc:bob"}
	if !reflect.DeepEqual(record["assignees"], want) {
		t.Fatalf("record.assignees = %v, want %v", record["assignees"], want)
	}

	// Fill + Assignees populates commit text and assigns without scanning commit body for local images.
	serviceFill, originFill := assigneeService(t, nil)
	serviceFill.Git = gitutil.NewClient(io.Discard, io.Discard)
	serviceFill.Appview = view
	createdFill, err := serviceFill.CreatePull(context.Background(), app.CreatePullInput{
		RepoDir:   dir,
		Target:    migrationTarget(),
		Fill:      true,
		Base:      "upstream/main",
		Head:      "feature",
		Assignees: []string{"me", "bob.test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if createdFill.Title != "proposal" {
		t.Fatalf("filled title = %q, want %q", createdFill.Title, "proposal")
	}
	fillRecord := originFill.procedureInputs[0]["record"].(map[string]any)
	if !reflect.DeepEqual(fillRecord["assignees"], want) {
		t.Fatalf("filled record.assignees = %v, want %v", fillRecord["assignees"], want)
	}

	// Invalid assignee rejects before creating ticket or submitting patch.
	service2, origin2 := assigneeService(t, nil)
	service2.Git = gitutil.NewClient(io.Discard, io.Discard)
	service2.Appview = view
	_, err = service2.CreatePull(context.Background(), app.CreatePullInput{
		RepoDir:   dir,
		Target:    migrationTarget(),
		Title:     "Bad assignee PR",
		Base:      "upstream/main",
		Head:      "feature",
		Assignees: []string{"did:bad"},
	})
	if !errors.Is(err, app.ErrInvalidAssignee) {
		t.Fatalf("err = %v, want %v", err, app.ErrInvalidAssignee)
	}
	if len(origin2.procedureMethods) != 0 {
		t.Fatalf("invalid create pull wrote: %v", origin2.procedureMethods)
	}
}

func TestViewAndListPopulateAssignees(t *testing.T) {
	service, _ := assigneeService(t, nil)
	assignedRecord := app.TicketRecord("Assigned", "Body", "")
	assignedRecord.Assignees = []string{"did:plc:alice", "did:plc:bob"}
	assignedData, err := json.Marshal(assignedRecord)
	if err != nil {
		t.Fatal(err)
	}
	unassignedRecord := app.TicketRecord("Unassigned", "", "")
	unassignedData, err := json.Marshal(unassignedRecord)
	if err != nil {
		t.Fatal(err)
	}

	view := service.Appview.(testAppview)
	view.ticket = &tangled.ListItem{
		URI:    "at://did:plc:repo/" + tangled.IssueCollection + "/" + labelTicketKey,
		CID:    testCID,
		Value:  assignedData,
		Author: "did:plc:owner",
		State:  "open",
	}
	view.issues = &tangled.List{
		Items: []tangled.ListItem{
			*view.ticket,
			{
				URI:    "at://did:plc:repo/" + tangled.IssueCollection + "/unassigned",
				CID:    testCID,
				Value:  unassignedData,
				Author: "did:plc:owner",
				State:  "open",
			},
		},
	}
	service.Appview = view

	viewed, err := service.ViewIssue(context.Background(), migrationTarget(), labelTicketKey)
	if err != nil {
		t.Fatal(err)
	}
	wantAssignees := []backend.Author{
		{DID: "did:plc:alice", Handle: "alice.test"},
		{DID: "did:plc:bob", Handle: "bob.test"},
	}
	if !reflect.DeepEqual(viewed.Assignees, wantAssignees) {
		t.Fatalf("viewed.Assignees = %+v, want %+v", viewed.Assignees, wantAssignees)
	}

	listed, err := service.ListIssues(context.Background(), migrationTarget(), app.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 2 {
		t.Fatalf("items = %+v", listed.Items)
	}
	if !reflect.DeepEqual(listed.Items[0].Assignees, wantAssignees) {
		t.Fatalf("listed assigned = %+v, want %+v", listed.Items[0].Assignees, wantAssignees)
	}
	encoded, err := json.Marshal(listed.Items[1])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"assignees":[]`) {
		t.Fatalf("unassigned item JSON = %s", encoded)
	}
}

func TestAssignOverlapRemovalWinsLikeTangled010(t *testing.T) {
	t.Run("removes existing account named in both add and remove", func(t *testing.T) {
		ticket := storedTicket()
		ticket["assignees"] = []any{"did:plc:owner", "did:plc:alice"}
		service, origin := assigneeService(t, ticket)

		result, err := service.AssignIssue(context.Background(), app.AssignTicketInput{
			Target: migrationTarget(),
			Rkey:   labelTicketKey,
			Assignees: app.AssigneeEditInput{
				Add:    []string{"me", "bob.test"},
				Remove: []string{"owner.test"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		saved := savedRecord(t, origin)
		if !reflect.DeepEqual(saved["assignees"], []any{"did:plc:alice", "did:plc:bob"}) {
			t.Fatalf("saved assignees = %v", saved["assignees"])
		}
		want := []backend.Author{
			{DID: "did:plc:alice", Handle: "alice.test"},
			{DID: "did:plc:bob", Handle: "bob.test"},
		}
		if !reflect.DeepEqual(result.Assignees, want) {
			t.Fatalf("result.Assignees = %+v, want %+v", result.Assignees, want)
		}
	})

	t.Run("adding and removing an absent account is a no-op", func(t *testing.T) {
		ticket := storedTicket()
		delete(ticket, "assignees")
		service, origin := assigneeService(t, ticket)

		result, err := service.AssignIssue(context.Background(), app.AssignTicketInput{
			Target: migrationTarget(),
			Rkey:   labelTicketKey,
			Assignees: app.AssigneeEditInput{
				Add:    []string{"me"},
				Remove: []string{"did:plc:owner"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("no-op overlap wrote: %v", origin.procedureMethods)
		}
		if len(result.Assignees) != 0 {
			t.Fatalf("result.Assignees = %+v", result.Assignees)
		}
	})
}

type blockingDIDResolver struct {
	backend.IdentityResolver

	blockedDID string
}

func (r blockingDIDResolver) ResolveDID(ctx context.Context, did string) (*identity.Identity, error) {
	if did == r.blockedDID {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return r.IdentityResolver.ResolveDID(ctx, did)
}

func TestAssignFallsBackToDIDWhenPostWriteHandleLookupTimesOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ticket := storedTicket()
		ticket["assignees"] = []any{"did:plc:slow"}
		service, _ := assigneeService(t, ticket)
		service.HTTPClient = &http.Client{Timeout: 50 * time.Millisecond}
		service.Resolver = blockingDIDResolver{
			IdentityResolver: service.Resolver,
			blockedDID:       "did:plc:slow",
		}

		start := time.Now()
		result, err := service.AssignIssue(context.Background(), app.AssignTicketInput{
			Target:    migrationTarget(),
			Rkey:      labelTicketKey,
			Assignees: app.AssigneeEditInput{Add: []string{"bob.test"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("AssignIssue blocked for %v waiting on handle lookup", elapsed)
		}
		want := []backend.Author{
			{DID: "did:plc:slow", Handle: "did:plc:slow"},
			{DID: "did:plc:bob", Handle: "bob.test"},
		}
		if !reflect.DeepEqual(result.Assignees, want) {
			t.Fatalf("result.Assignees = %+v, want %+v", result.Assignees, want)
		}
	})
}

func TestAssignRoutingDirectViaKnotAndNonNativeRepo(t *testing.T) {
	t.Run("direct via knot resolves repo by DID and writes", func(t *testing.T) {
		ticket := storedTicket()
		service, origin := assigneeService(t, ticket)
		if err := service.SetReadVia("knot"); err != nil {
			t.Fatal(err)
		}
		origin.records[tangled.RepoCollection+"/self"] = &atproto.GetRecordOutput{
			URI: "at://did:plc:repo/" + tangled.RepoCollection + "/self",
			CID: cidPointer(),
			Value: map[string]any{
				"$type": tangled.RepoCollection,
				"declaration": map[string]any{
					"owner": "did:plc:owner",
					"name":  "repo",
				},
				"createdAt": "2026-10-01T00:00:00Z",
			},
		}

		result, err := service.AssignIssue(context.Background(), app.AssignTicketInput{
			Target:    backend.Target{RepoDID: "did:plc:repo"},
			Rkey:      labelTicketKey,
			Assignees: app.AssigneeEditInput{Add: []string{"bob.test"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		saved := savedRecord(t, origin)
		if !reflect.DeepEqual(saved["assignees"], []any{"did:plc:alice", "did:plc:bob"}) {
			t.Fatalf("saved assignees = %v", saved["assignees"])
		}
		if result.CID == "" {
			t.Fatalf("missing CID in result: %+v", result)
		}
	})

	t.Run("rejects fostered repository without native social writes", func(t *testing.T) {
		service, origin := assigneeService(t, storedTicket())
		origin.capabilities = []string{}
		if err := service.SetFosterKnot("foster.example"); err != nil {
			t.Fatal(err)
		}
		if _, err := service.AssignIssue(context.Background(), app.AssignTicketInput{
			Target:    migrationTarget(),
			Rkey:      labelTicketKey,
			Assignees: app.AssigneeEditInput{Add: []string{"bob.test"}},
		}); err == nil || !strings.Contains(err.Error(), "social writes") {
			t.Fatalf("err = %v, want social writes error", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("non-native assign wrote: %v", origin.procedureMethods)
		}
	})
}
