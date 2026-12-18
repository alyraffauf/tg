package app

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/tangled"
)

func TestCommentPullPinsCommitOnCreation(t *testing.T) {
	sha1Upper := "AE47ABD582BB137CFBD234AB33332E4064EFC98D"
	sha1Lower := strings.ToLower(sha1Upper)
	sha256 := strings.Repeat("c", 64)

	t.Run("full SHA-1 needs no checkout and lowercases", func(t *testing.T) {
		service, _, origin := migrationService(t)
		item := ticketList(true).Items[0]
		view := service.appview.(testAppview)
		view.ticket = &item
		service.appview = view

		if _, err := service.CommentPull(context.Background(), migrationTarget(), extractRKey(item.URI), "Pinned comment", CommentOptions{
			Revision: sha1Upper,
		}); err != nil {
			t.Fatalf("CommentPull() error = %v", err)
		}
		if len(origin.procedureInputs) != 1 {
			t.Fatalf("writes = %d, want 1", len(origin.procedureInputs))
		}
		record := origin.procedureInputs[0]["record"].(map[string]any)
		wantEmbed := map[string]any{
			"$type": "org.tangled.embed.commit",
			"repo":  "did:plc:repo",
			"commit": map[string]any{
				"$type": "org.tangled.git.oid",
				"oid":   sha1Lower,
			},
		}
		if !reflect.DeepEqual(record["embed"], wantEmbed) {
			t.Fatalf("embed = %#v, want %#v", record["embed"], wantEmbed)
		}
	})

	t.Run("full SHA-256 accepted", func(t *testing.T) {
		service, _, origin := migrationService(t)
		item := ticketList(true).Items[0]
		view := service.appview.(testAppview)
		view.ticket = &item
		service.appview = view

		if _, err := service.CommentPull(context.Background(), migrationTarget(), extractRKey(item.URI), "SHA-256 comment", CommentOptions{
			Revision: sha256,
		}); err != nil {
			t.Fatalf("CommentPull() error = %v", err)
		}
		record := origin.procedureInputs[0]["record"].(map[string]any)
		embed := record["embed"].(map[string]any)
		commit := embed["commit"].(map[string]any)
		if commit["oid"] != sha256 {
			t.Fatalf("commit.oid = %q, want %q", commit["oid"], sha256)
		}
	})

	t.Run("local git revision resolved via RepoDir", func(t *testing.T) {
		service, _, origin := migrationService(t)
		item := ticketList(true).Items[0]
		view := service.appview.(testAppview)
		view.ticket = &item
		service.appview = view

		if _, err := service.CommentPull(context.Background(), migrationTarget(), extractRKey(item.URI), "HEAD comment", CommentOptions{
			Revision: "HEAD",
			RepoDir:  "/repo",
		}); err != nil {
			t.Fatalf("CommentPull() error = %v", err)
		}
		record := origin.procedureInputs[0]["record"].(map[string]any)
		embed := record["embed"].(map[string]any)
		commit := embed["commit"].(map[string]any)
		if commit["oid"] != strings.Repeat("a", 40) {
			t.Fatalf("commit.oid = %q, want %q", commit["oid"], strings.Repeat("a", 40))
		}
	})

	t.Run("invalid revisions and issue targets fail without writing", func(t *testing.T) {
		service, _, origin := migrationService(t)
		item := ticketList(true).Items[0]
		view := service.appview.(testAppview)
		view.ticket = &item
		service.appview = view
		git := service.git.(*testGit)
		git.commits = map[string]string{}

		for _, opts := range []CommentOptions{
			{Revision: "   "},
			{Revision: "--all", RepoDir: "/repo"},
			{Revision: "HEAD"},
			{Revision: "HEAD~99", RepoDir: "/repo"},
		} {
			if _, err := service.CommentPull(context.Background(), migrationTarget(), extractRKey(item.URI), "Bad pin", opts); err == nil {
				t.Fatalf("CommentPull(%+v) succeeded, want error", opts)
			}
		}
		if _, err := service.CommentIssue(context.Background(), migrationTarget(), "12", "Issue comment", CommentOptions{Revision: sha1Lower}); err == nil || !strings.Contains(err.Error(), "pull request") {
			t.Fatalf("CommentIssue(revision) error = %v", err)
		}
		if len(origin.procedureInputs) != 0 {
			t.Fatalf("unexpected writes: %d", len(origin.procedureInputs))
		}
	})
}

func TestPinPullCommentPinMoveUnpinAndGuards(t *testing.T) {
	sha1 := strings.Repeat("1", 40)
	sha2 := strings.Repeat("2", 40)
	ticketURI := "at://did:plc:repo/" + tangled.IssueCollection + "/7"
	issueURI := "at://did:plc:repo/" + tangled.IssueCollection + "/8"
	patchURI := "at://did:plc:repo/" + tangled.PatchCollection + "/p1"
	commentURI := "at://did:plc:repo/" + tangled.FeedCommentCollection + "/c1"

	makeComment := func(subjectURI string, embed any) map[string]any {
		record := map[string]any{
			"$type": tangled.FeedCommentCollection,
			"subject": map[string]any{
				"$type": "com.atproto.repo.strongRef",
				"uri":   subjectURI,
				"cid":   testCID,
			},
			"body": map[string]any{
				"$type": "org.tangled.markup.markdown",
				"text":  "Review note",
			},
			"createdAt": "2026-10-02T00:00:00Z",
		}
		if embed != nil {
			record["embed"] = embed
		}
		return record
	}

	setup := func(t *testing.T, subjectURI string, embed any, isPR bool) (*Service, *testKnot) {
		t.Helper()
		service, _, origin := migrationService(t)
		branch := ""
		if isPR {
			branch = "main"
		}
		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.FeedCommentCollection + "/c1": {
				URI:   commentURI,
				CID:   cidPointer(),
				Value: makeComment(subjectURI, embed),
			},
			tangled.IssueCollection + "/7": {
				URI:   ticketURI,
				CID:   cidPointer(),
				Value: ticketRecord("PR", "Body", branch),
			},
			tangled.IssueCollection + "/8": {
				URI:   issueURI,
				CID:   cidPointer(),
				Value: ticketRecord("Issue", "Body", ""),
			},
		}
		return service, origin
	}

	t.Run("pin unpinned PR comment preserves body and writes embed", func(t *testing.T) {
		service, origin := setup(t, ticketURI, nil, true)
		result, err := service.PinPullComment(context.Background(), PinPullCommentInput{
			Target:   migrationTarget(),
			Comment:  "c1",
			Revision: sha1,
		})
		if err != nil {
			t.Fatalf("PinPullComment() error = %v", err)
		}
		if result.Rkey != "c1" || len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.putRecord" {
			t.Fatalf("result=%+v methods=%v", result, origin.procedureMethods)
		}
		input := origin.procedureInputs[0]
		if input["swapRecord"] != testCID || input["rkey"] != "c1" || input["collection"] != tangled.FeedCommentCollection {
			t.Fatalf("putRecord input = %#v", input)
		}
		record := input["record"].(map[string]any)
		body := record["body"].(map[string]any)
		if body["text"] != "Review note" {
			t.Fatalf("body changed: %#v", body)
		}
		if !reflect.DeepEqual(record["embed"], commitPinEmbed("did:plc:repo", sha1)) {
			t.Fatalf("embed = %#v", record["embed"])
		}
	})

	t.Run("move existing pin to another commit", func(t *testing.T) {
		service, origin := setup(t, ticketURI, commitPinEmbed("did:plc:repo", sha1), true)
		if _, err := service.PinPullComment(context.Background(), PinPullCommentInput{
			Target:   migrationTarget(),
			Comment:  "c1",
			Revision: sha2,
		}); err != nil {
			t.Fatalf("PinPullComment(move) error = %v", err)
		}
		if len(origin.procedureMethods) != 1 {
			t.Fatalf("writes = %d, want 1", len(origin.procedureMethods))
		}
		record := origin.procedureInputs[0]["record"].(map[string]any)
		if !reflect.DeepEqual(record["embed"], commitPinEmbed("did:plc:repo", sha2)) {
			t.Fatalf("embed = %#v", record["embed"])
		}
	})

	t.Run("pinning to same commit is idempotent no-op", func(t *testing.T) {
		service, origin := setup(t, ticketURI, commitPinEmbed("did:plc:repo", sha1), true)
		result, err := service.PinPullComment(context.Background(), PinPullCommentInput{
			Target:   migrationTarget(),
			Comment:  "c1",
			Revision: sha1,
		})
		if err != nil {
			t.Fatalf("PinPullComment(same) error = %v", err)
		}
		if result.CID != testCID || len(origin.procedureMethods) != 0 {
			t.Fatalf("result=%+v writes=%d", result, len(origin.procedureMethods))
		}
	})

	t.Run("unpin removes embed", func(t *testing.T) {
		service, origin := setup(t, ticketURI, commitPinEmbed("did:plc:repo", sha1), true)
		if _, err := service.PinPullComment(context.Background(), PinPullCommentInput{
			Target:  migrationTarget(),
			Comment: "c1",
			Unpin:   true,
		}); err != nil {
			t.Fatalf("PinPullComment(unpin) error = %v", err)
		}
		if len(origin.procedureMethods) != 1 {
			t.Fatalf("writes = %d, want 1", len(origin.procedureMethods))
		}
		record := origin.procedureInputs[0]["record"].(map[string]any)
		if _, hasEmbed := record["embed"]; hasEmbed {
			t.Fatalf("embed still present after unpin: %#v", record["embed"])
		}
	})

	t.Run("unpinning already unpinned PR comment is idempotent no-op", func(t *testing.T) {
		service, origin := setup(t, ticketURI, nil, true)
		result, err := service.PinPullComment(context.Background(), PinPullCommentInput{
			Target:  migrationTarget(),
			Comment: "c1",
			Unpin:   true,
		})
		if err != nil {
			t.Fatalf("PinPullComment(unpin noop) error = %v", err)
		}
		if result.CID != testCID || len(origin.procedureMethods) != 0 {
			t.Fatalf("result=%+v writes=%d", result, len(origin.procedureMethods))
		}
	})

	t.Run("patch subject comment allows pinning", func(t *testing.T) {
		service, origin := setup(t, patchURI, nil, true)
		if _, err := service.PinPullComment(context.Background(), PinPullCommentInput{
			Comment:  commentURI,
			Revision: sha1,
		}); err != nil {
			t.Fatalf("PinPullComment(patch URI) error = %v", err)
		}
		if len(origin.procedureMethods) != 1 {
			t.Fatalf("writes = %d, want 1", len(origin.procedureMethods))
		}
	})

	t.Run("normalizes linked CID strongRefs on subject and replyTo", func(t *testing.T) {
		service, origin := setup(t, ticketURI, nil, true)
		parentURI := "at://did:plc:repo/" + tangled.FeedCommentCollection + "/parent1"
		origin.records[tangled.FeedCommentCollection+"/c1"].Value = map[string]any{
			"$type": tangled.FeedCommentCollection,
			"subject": map[string]any{
				"uri": ticketURI,
				"cid": map[string]any{"$link": testCID},
			},
			"replyTo": map[string]any{
				"uri": parentURI,
				"cid": map[string]any{"$link": testCID},
			},
			"body": map[string]any{
				"text": "Linked ref comment",
			},
			"createdAt": "2026-10-02T00:00:00Z",
		}
		if _, err := service.PinPullComment(context.Background(), PinPullCommentInput{
			Target:   migrationTarget(),
			Comment:  "c1",
			Revision: sha1,
		}); err != nil {
			t.Fatalf("PinPullComment(linked CIDs) error = %v", err)
		}
		if len(origin.procedureInputs) != 1 {
			t.Fatalf("writes = %d, want 1", len(origin.procedureInputs))
		}
		record := origin.procedureInputs[0]["record"].(map[string]any)
		subject := record["subject"].(map[string]any)
		replyTo := record["replyTo"].(map[string]any)
		if subject["cid"] != testCID || subject["$type"] != "com.atproto.repo.strongRef" {
			t.Fatalf("normalized subject = %#v", subject)
		}
		if replyTo["cid"] != testCID || replyTo["uri"] != parentURI || replyTo["$type"] != "com.atproto.repo.strongRef" {
			t.Fatalf("normalized replyTo = %#v", replyTo)
		}
	})

	t.Run("rejects issue comments, stale CID, unknown embeds, and invalid inputs", func(t *testing.T) {
		service, origin := setup(t, issueURI, nil, false)
		if _, err := service.PinPullComment(context.Background(), PinPullCommentInput{
			Target:   migrationTarget(),
			Comment:  "c1",
			Revision: sha1,
		}); err == nil || !strings.Contains(err.Error(), "issue") {
			t.Fatalf("issue pin error = %v", err)
		}
		if _, err := service.PinPullComment(context.Background(), PinPullCommentInput{
			Target:  migrationTarget(),
			Comment: "c1",
			Unpin:   true,
		}); err == nil || !strings.Contains(err.Error(), "issue") {
			t.Fatalf("issue unpin error = %v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected writes on issue: %d", len(origin.procedureMethods))
		}

		prService, prOrigin := setup(t, ticketURI, commitPinEmbed("did:plc:repo", sha1), true)
		if _, err := prService.PinPullComment(context.Background(), PinPullCommentInput{
			Target:      migrationTarget(),
			Comment:     "c1",
			Revision:    sha1,
			ExpectedCID: "bafywrong",
		}); err == nil || !strings.Contains(err.Error(), "expected CID") {
			t.Fatalf("stale CID error = %v", err)
		}

		unknownEmbedService, _ := setup(t, ticketURI, map[string]any{"$type": "org.tangled.embed.other"}, true)
		if _, err := unknownEmbedService.PinPullComment(context.Background(), PinPullCommentInput{
			Target:  migrationTarget(),
			Comment: "c1",
			Unpin:   true,
		}); err == nil || !strings.Contains(err.Error(), "non-commit embed") {
			t.Fatalf("unknown embed error = %v", err)
		}

		untypedEmbedService, _ := setup(t, ticketURI, map[string]any{"commit": sha1}, true)
		if _, err := untypedEmbedService.PinPullComment(context.Background(), PinPullCommentInput{
			Target:  migrationTarget(),
			Comment: "c1",
			Unpin:   true,
		}); err == nil || !strings.Contains(err.Error(), "non-commit embed") {
			t.Fatalf("untyped embed error = %v", err)
		}

		for _, bad := range []PinPullCommentInput{
			{Target: migrationTarget(), Comment: "c1"},
			{Target: migrationTarget(), Comment: "c1", Revision: sha1, Unpin: true},
			{Target: migrationTarget(), Comment: "at://did:plc:other/" + tangled.FeedCommentCollection + "/c1", Unpin: true},
			{Target: migrationTarget(), Comment: "at://did:plc:repo/" + tangled.IssueCollection + "/7", Unpin: true},
		} {
			if _, err := prService.PinPullComment(context.Background(), bad); err == nil {
				t.Fatalf("PinPullComment(%+v) succeeded, want error", bad)
			}
		}
		if len(prOrigin.procedureMethods) != 0 {
			t.Fatalf("unexpected writes on rejected inputs: %d", len(prOrigin.procedureMethods))
		}
	})
}

func TestViewPullCommentsDecodeCommitEmbed(t *testing.T) {
	service, _, _ := migrationService(t)
	ticketURI := "at://did:plc:repo/" + tangled.IssueCollection + "/7"
	prItem := ticketList(true).Items[0]
	prItem.URI = ticketURI
	sha1 := strings.Repeat("a", 40)
	sha2 := strings.Repeat("b", 40)

	view := service.appview.(testAppview)
	view.ticket = &prItem
	view.comments = []tangled.CommentView{
		{
			URI:       "at://did:plc:repo/" + tangled.FeedCommentCollection + "/c1",
			CID:       testCID,
			Subject:   tangled.StrongRef{URI: ticketURI, CID: testCID},
			Body:      tangled.Markdown{Text: "Bobbin view embed"},
			Editor:    "did:plc:alice",
			Embed:     json.RawMessage(`{"$type":"org.tangled.embed.commit#view","repo":"did:plc:repo","commit":"` + sha1 + `","change":"qpvuntsmwlqt"}`),
			CreatedAt: "2026-10-02T00:00:00Z",
		},
		{
			URI:       "at://did:plc:repo/" + tangled.FeedCommentCollection + "/c2",
			CID:       testCID,
			Subject:   tangled.StrongRef{URI: ticketURI, CID: testCID},
			Body:      tangled.Markdown{Text: "Raw commit embed"},
			Editor:    "did:plc:bob",
			Embed:     json.RawMessage(`{"$type":"org.tangled.embed.commit","repo":"did:plc:repo","commit":{"$type":"org.tangled.git.oid","oid":"` + sha2 + `"}}`),
			CreatedAt: "2026-10-03T00:00:00Z",
		},
		{
			URI:       "at://did:plc:repo/" + tangled.FeedCommentCollection + "/c3",
			CID:       testCID,
			Subject:   tangled.StrongRef{URI: ticketURI, CID: testCID},
			Body:      tangled.Markdown{Text: "Unknown embed"},
			Editor:    "did:plc:bob",
			Embed:     json.RawMessage(`{"$type":"org.tangled.embed.future","foo":"bar"}`),
			CreatedAt: "2026-10-04T00:00:00Z",
		},
	}
	service.appview = view

	result, err := service.ViewPull(context.Background(), migrationTarget(), "7", ViewOptions{Comments: true})
	if err != nil {
		t.Fatalf("ViewPull() error = %v", err)
	}
	if len(result.Comments) != 3 {
		t.Fatalf("comments = %+v", result.Comments)
	}
	wantFirst := &CommentCommit{Repo: "did:plc:repo", OID: sha1, Change: "qpvuntsmwlqt"}
	if !reflect.DeepEqual(result.Comments[0].Commit, wantFirst) {
		t.Fatalf("comment[0].Commit = %#v, want %#v", result.Comments[0].Commit, wantFirst)
	}
	wantSecond := &CommentCommit{Repo: "did:plc:repo", OID: sha2}
	if !reflect.DeepEqual(result.Comments[1].Commit, wantSecond) {
		t.Fatalf("comment[1].Commit = %#v, want %#v", result.Comments[1].Commit, wantSecond)
	}
	if result.Comments[2].Commit != nil {
		t.Fatalf("comment[2].Commit = %#v, want nil", result.Comments[2].Commit)
	}
}
