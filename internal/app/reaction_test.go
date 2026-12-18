package app

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/tangled"
)

func TestParseReaction(t *testing.T) {
	tests := []struct {
		input string
		want  string
		ok    bool
	}{
		{"👍", "👍", true},
		{"thumbs_up", "👍", true},
		{"THUMBS_UP", "👍", true},
		{"thumbs-up", "👍", true},
		{"+1", "👍", true},
		{"👎", "👎", true},
		{"thumbs_down", "👎", true},
		{"thumbs-down", "👎", true},
		{"-1", "👎", true},
		{"😆", "😆", true},
		{"laugh", "😆", true},
		{"🎉", "🎉", true},
		{"hooray", "🎉", true},
		{"tada", "🎉", true},
		{"🫤", "🫤", true},
		{"confused", "🫤", true},
		{"❤️", "❤️", true},
		{"❤", "❤️", true},
		{" heart ", "❤️", true},
		{"🚀", "🚀", true},
		{"rocket", "🚀", true},
		{"👀", "👀", true},
		{"eyes", "👀", true},
		{"", "", false},
		{"🔥", "", false},
		{"🚀🚀", "", false},
		{"party", "", false},
	}

	for _, test := range tests {
		got, err := ParseReaction(test.input)
		if (err == nil) != test.ok {
			t.Errorf("ParseReaction(%q) err = %v, want ok=%v", test.input, err, test.ok)
			continue
		}
		if got != test.want {
			t.Errorf("ParseReaction(%q) = %q, want %q", test.input, got, test.want)
		}
	}
}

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

	ticketRes, err := service.CreateReaction(context.Background(), migrationTarget(), CreateReactionInput{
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

	commentRes, err := service.CreateReaction(context.Background(), Target{}, CreateReactionInput{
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

	if _, err := service.CreateReaction(context.Background(), Target{}, CreateReactionInput{
		Reaction: "thumbs_up",
		Ticket:   ticketURI,
	}); err != nil {
		t.Fatalf("CreateReaction(ticket AT-URI) error = %v", err)
	}
	if _, err := service.CreateReaction(context.Background(), Target{}, CreateReactionInput{
		Reaction: "eyes",
		Ticket:   "https://tangled.org/alice.test/example/pulls/7",
	}); err != nil {
		t.Fatalf("CreateReaction(pull URL) error = %v", err)
	}
	if _, err := service.CreateReaction(context.Background(), Target{}, CreateReactionInput{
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
		target  Target
		input   CreateReactionInput
		wantErr string
	}{
		{
			name:    "unsupported emoji",
			target:  migrationTarget(),
			input:   CreateReactionInput{Reaction: "🔥", Ticket: "42"},
			wantErr: "unsupported reaction",
		},
		{
			name:    "neither target flag",
			target:  migrationTarget(),
			input:   CreateReactionInput{Reaction: "rocket"},
			wantErr: "--on",
		},
		{
			name:    "blank ticket target",
			target:  migrationTarget(),
			input:   CreateReactionInput{Reaction: "rocket", Ticket: "   "},
			wantErr: "--on must not be empty",
		},
		{
			name:    "both target flags",
			target:  migrationTarget(),
			input:   CreateReactionInput{Reaction: "rocket", Ticket: "42", Comment: "c1"},
			wantErr: "only one",
		},
		{
			name:    "collection-only ticket AT-URI",
			target:  Target{},
			input:   CreateReactionInput{Reaction: "rocket", Ticket: "at://did:plc:repo/" + tangled.IssueCollection},
			wantErr: "must include a record key",
		},
		{
			name:    "collection-only comment AT-URI",
			target:  Target{},
			input:   CreateReactionInput{Reaction: "rocket", Comment: "at://did:plc:repo/" + tangled.FeedCommentCollection},
			wantErr: "must include a record key",
		},
		{
			name:    "comment AT-URI passed to ticket",
			target:  Target{},
			input:   CreateReactionInput{Reaction: "rocket", Ticket: "at://did:plc:repo/" + tangled.FeedCommentCollection + "/c1"},
			wantErr: "--on-comment",
		},
		{
			name:    "ticket AT-URI passed to comment",
			target:  Target{},
			input:   CreateReactionInput{Reaction: "rocket", Comment: "at://did:plc:repo/" + tangled.IssueCollection + "/42"},
			wantErr: "use --on",
		},
		{
			name:    "unsupported URL host",
			target:  Target{},
			input:   CreateReactionInput{Reaction: "rocket", Ticket: "https://example.com/alice.test/example/issues/42"},
			wantErr: "https://tangled.org",
		},
		{
			name:    "non-HTTPS tangled URL",
			target:  Target{},
			input:   CreateReactionInput{Reaction: "rocket", Ticket: "http://tangled.org/alice.test/example/issues/42"},
			wantErr: "https://tangled.org",
		},
		{
			name:    "comment URL with wrong parent ticket",
			target:  Target{},
			input:   CreateReactionInput{Reaction: "rocket", Comment: "https://tangled.org/alice.test/example/issues/999#comment-c1"},
			wantErr: "does not belong to ticket",
		},
		{
			name:    "comment URL passed to ticket",
			target:  Target{},
			input:   CreateReactionInput{Reaction: "rocket", Ticket: "https://tangled.org/alice.test/example/issues/42#comment-c1"},
			wantErr: "--on-comment",
		},
		{
			name:    "ticket URL without fragment passed to comment",
			target:  Target{},
			input:   CreateReactionInput{Reaction: "rocket", Comment: "https://tangled.org/alice.test/example/issues/42"},
			wantErr: "#comment-",
		},
		{
			name:    "mismatched repo and subject AT-URI",
			target:  migrationTarget(),
			input:   CreateReactionInput{Reaction: "rocket", Ticket: "at://did:plc:other/" + tangled.IssueCollection + "/42"},
			wantErr: "does not match",
		},
		{
			name:    "missing target for bare rkey",
			target:  Target{},
			input:   CreateReactionInput{Reaction: "rocket", Ticket: "42"},
			wantErr: "target repository is required",
		},
		{
			name:    "wrong standing record type",
			target:  migrationTarget(),
			input:   CreateReactionInput{Reaction: "rocket", Ticket: "badtype"},
			wantErr: "record is not a",
		},
		{
			name:    "missing standing record CID",
			target:  migrationTarget(),
			input:   CreateReactionInput{Reaction: "rocket", Ticket: "nocid"},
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

	res, err := service.DeleteReaction(context.Background(), migrationTarget(), DeleteReactionInput{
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
	view := service.appview.(testAppview)
	view.awaitErr = errors.New("timeout")
	service.appview = view

	res2, err := service.DeleteReaction(context.Background(), Target{}, DeleteReactionInput{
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

	view := service.appview.(testAppview)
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
	service.appview = view

	res, err := service.DeleteReaction(context.Background(), migrationTarget(), DeleteReactionInput{
		Reaction: "thumbs_up",
		Ticket:   "42",
	})
	if err != nil {
		t.Fatalf("DeleteReaction(emoji on ticket) error = %v", err)
	}
	if res.Rkey != "myrx1" || res.URI != myTicketRxURI {
		t.Fatalf("res = %+v", res)
	}

	res2, err := service.DeleteReaction(context.Background(), Target{}, DeleteReactionInput{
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
	if _, err := service.DeleteReaction(context.Background(), Target{}, DeleteReactionInput{
		Reaction: "rocket",
		Comment:  "https://tangled.org/alice.test/example/issues/999#comment-c1",
	}); err == nil || !strings.Contains(err.Error(), "does not belong to ticket") {
		t.Fatalf("wrong parent ticket error = %v", err)
	}

	// Non-matching emoji fails clearly.
	if _, err := service.DeleteReaction(context.Background(), migrationTarget(), DeleteReactionInput{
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
	view := service.appview.(testAppview)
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
	service.appview = view

	if _, err := service.DeleteReaction(context.Background(), migrationTarget(), DeleteReactionInput{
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
	service.appview = view

	if _, err := service.DeleteReaction(context.Background(), migrationTarget(), DeleteReactionInput{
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
	view := service.appview.(testAppview)
	privateRepo := *view.repo
	privateRepo.Manifest.Visibility = "private"
	view.repo = &privateRepo
	view.pocket = map[string]json.RawMessage{
		tangled.DeclarationCollection + "/example": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-10-01T00:00:00Z"}`),
	}
	service.appview = view

	// Unauthenticated Bobbin read mode fails explicitly on private repos.
	if err := service.SetReadAuth("none"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.DeleteReaction(context.Background(), migrationTarget(), DeleteReactionInput{
		Reaction: "rocket",
		Ticket:   "42",
	}); err == nil || !strings.Contains(err.Error(), "authenticated Bobbin reads") {
		t.Fatalf("private read-auth=none error = %v", err)
	}

	// Authenticated read mode with empty Bobbin index gives direct-delete guidance.
	if err := service.SetReadAuth("viewer"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.DeleteReaction(context.Background(), migrationTarget(), DeleteReactionInput{
		Reaction: "rocket",
		Ticket:   "42",
	}); err == nil || !strings.Contains(err.Error(), "private repositories") {
		t.Fatalf("private empty Bobbin error = %v", err)
	}

	// Direct delete by reaction record key still works on private repos.
	res, err := service.DeleteReaction(context.Background(), migrationTarget(), DeleteReactionInput{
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

	if _, err := service.DeleteReaction(context.Background(), migrationTarget(), DeleteReactionInput{
		Reaction: "rx1",
		Ticket:   "   ",
	}); err == nil || !strings.Contains(err.Error(), "--on must not be empty") {
		t.Fatalf("blank --on error = %v", err)
	}

	if _, err := service.DeleteReaction(context.Background(), migrationTarget(), DeleteReactionInput{
		Reaction: "rx1",
		Comment:  "   ",
	}); err == nil || !strings.Contains(err.Error(), "--on-comment must not be empty") {
		t.Fatalf("blank --on-comment error = %v", err)
	}

	if _, err := service.DeleteReaction(context.Background(), Target{}, DeleteReactionInput{
		Reaction: "at://did:plc:repo/" + tangled.FeedReactionCollection,
	}); err == nil || !strings.Contains(err.Error(), "must include a record key") {
		t.Fatalf("collection-only reaction AT-URI error = %v", err)
	}

	if _, err := service.DeleteReaction(context.Background(), migrationTarget(), DeleteReactionInput{
		Reaction: "👍",
	}); err == nil || !strings.Contains(err.Error(), "--on") {
		t.Fatalf("emoji without target error = %v", err)
	}

	if _, err := service.DeleteReaction(context.Background(), migrationTarget(), DeleteReactionInput{
		Reaction: "rocket",
		Ticket:   "42",
		Comment:  "c1",
	}); err == nil || !strings.Contains(err.Error(), "only one") {
		t.Fatalf("both flags error = %v", err)
	}

	if err := service.SetReadVia("knot"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.DeleteReaction(context.Background(), migrationTarget(), DeleteReactionInput{
		Reaction: "rocket",
		Ticket:   "42",
	}); err == nil || !strings.Contains(err.Error(), "requires Bobbin") {
		t.Fatalf("knot mode emoji delete error = %v", err)
	}

	if len(origin.procedureMethods) != 0 {
		t.Fatalf("expected zero mutations on validation failures, got %v", origin.procedureMethods)
	}
}
