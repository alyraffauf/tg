package scenarios

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/gitutil"
	"github.com/alyraffauf/tg/tangled"
)

func seedCommentRecord(origin *testKnot, rkey string, value map[string]any) {
	if origin.records == nil {
		origin.records = map[string]*atproto.GetRecordOutput{}
	}
	origin.records[tangled.FeedCommentCollection+"/"+rkey] = &atproto.GetRecordOutput{
		URI:   "at://did:plc:repo/" + tangled.FeedCommentCollection + "/" + rkey,
		CID:   cidPointer(),
		Value: value,
	}
}

func seedTicketRecord(origin *testKnot, rkey string, ticket tangled.Ticket) {
	if origin.records == nil {
		origin.records = map[string]*atproto.GetRecordOutput{}
	}
	raw, err := json.Marshal(ticket)
	if err != nil {
		panic(err)
	}
	var value map[string]any
	if err := json.Unmarshal(raw, &value); err != nil {
		panic(err)
	}
	origin.records[tangled.IssueCollection+"/"+rkey] = &atproto.GetRecordOutput{
		URI:   "at://did:plc:repo/" + tangled.IssueCollection + "/" + rkey,
		CID:   cidPointer(),
		Value: value,
	}
}

func baseCommentRecord(ticketRkey, body string) map[string]any {
	return map[string]any{
		"$type": tangled.FeedCommentCollection,
		"subject": map[string]any{
			"uri": "at://did:plc:repo/" + tangled.IssueCollection + "/" + ticketRkey,
			"cid": testCID,
		},
		"body": map[string]any{
			"$type": "org.tangled.markup.markdown",
			"text":  body,
		},
		"createdAt":         "2026-10-02T00:00:00Z",
		app.KnotEditorField: "did:plc:alice",
	}
}

func TestViewCommentReadsFromKnotAndEnrichesTicketMetadata(t *testing.T) {
	service, _, origin := migrationService(t)
	record := baseCommentRecord("7", "Looks good on this commit.")
	record["replyTo"] = map[string]any{
		"uri": "at://did:plc:repo/" + tangled.FeedCommentCollection + "/parent1",
		"cid": testCID,
	}
	commitSHA := strings.Repeat("c", 40)
	record["embed"] = map[string]any{
		"$type":  app.CommitEmbedType,
		"repo":   "did:plc:repo",
		"commit": map[string]any{"$type": app.GitOIDType, "oid": commitSHA},
	}
	seedCommentRecord(origin, "c1", record)

	prRaw, err := json.Marshal(app.TicketRecord("Add feature", "PR body", "main"))
	if err != nil {
		t.Fatal(err)
	}
	view := service.Appview.(testAppview)
	view.ticket = &tangled.ListItem{
		URI:    "at://did:plc:repo/" + tangled.IssueCollection + "/7",
		CID:    testCID,
		Value:  prRaw,
		Author: "did:plc:owner",
		State:  "open",
	}
	service.Appview = view

	got, err := service.ViewComment(context.Background(), backend.Target{}, "at://did:plc:repo/"+tangled.FeedCommentCollection+"/c1")
	if err != nil {
		t.Fatalf("ViewComment() error = %v", err)
	}
	if got.Rkey != "c1" || got.CID != testCID || got.Body != "Looks good on this commit." {
		t.Fatalf("unexpected comment view: %+v", got)
	}
	if got.Author.DID != "did:plc:alice" || got.SubjectKind != "pull" || got.SubjectTitle != "Add feature" || got.SubjectRkey != "7" {
		t.Fatalf("unexpected metadata: %+v", got)
	}
	if got.ReplyTo != "at://did:plc:repo/"+tangled.FeedCommentCollection+"/parent1" || got.Commit != commitSHA {
		t.Fatalf("unexpected reply/commit: %+v", got)
	}
}

func TestViewCommentDirectKnotModeAndConflictingRepo(t *testing.T) {
	service, _, origin := migrationService(t)
	if err := service.SetReadVia("knot"); err != nil {
		t.Fatal(err)
	}
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.RepoCollection + "/self": {
			URI:   "at://did:plc:repo/" + tangled.RepoCollection + "/self",
			CID:   cidPointer(),
			Value: manifestValue(),
		},
	}
	seedCommentRecord(origin, "c2", baseCommentRecord("12", "Direct knot read"))
	seedTicketRecord(origin, "12", app.TicketRecord("Bug report", "Details", ""))

	got, err := service.ViewComment(context.Background(), backend.Target{RepoDID: "did:plc:repo"}, "c2")
	if err != nil {
		t.Fatalf("ViewComment(--via knot) error = %v", err)
	}
	if got.SubjectKind != "issue" || got.SubjectTitle != "Bug report" || got.Body != "Direct knot read" {
		t.Fatalf("unexpected direct view: %+v", got)
	}

	// Matching web URL with --via knot and explicit repo DID must succeed.
	gotURL, err := service.ViewComment(context.Background(), backend.Target{RepoDID: "did:plc:repo"}, "https://tangled.org/owner.test/example/pulls/12/latest#comment-c2")
	if err != nil {
		t.Fatalf("ViewComment(--via knot matching web URL) error = %v", err)
	}
	if gotURL.Rkey != "c2" {
		t.Fatalf("gotURL = %+v", gotURL)
	}

	// Mismatched web URL with --via knot and explicit repo DID must fail.
	_, err = service.ViewComment(context.Background(), backend.Target{RepoDID: "did:plc:repo"}, "https://tangled.org/owner.test/other/issues/12#comment-c2")
	if err == nil || !strings.Contains(err.Error(), "belongs to repository") {
		t.Fatalf("expected direct web URL mismatch error, got %v", err)
	}

	_, err = service.ViewComment(context.Background(), backend.Target{RepoDID: "did:plc:repo"}, "at://did:plc:other/"+tangled.FeedCommentCollection+"/c2")
	if err == nil || !strings.Contains(err.Error(), "belongs to repository") {
		t.Fatalf("expected repo mismatch error, got %v", err)
	}
}

func TestEditCommentUpdatesBodyNormalizesSubjectAndPreservesFields(t *testing.T) {
	service, pds, origin := migrationService(t)
	record := baseCommentRecord("12", "Old text")
	record["replyTo"] = map[string]any{
		"uri": "at://did:plc:repo/" + tangled.FeedCommentCollection + "/parent1",
		"cid": testCID,
	}
	seedCommentRecord(origin, "c1", record)

	newBody := "Updated text"
	result, err := service.EditComment(context.Background(), app.EditCommentInput{
		Target:      migrationTarget(),
		Comment:     "c1",
		Body:        &newBody,
		ExpectedCID: testCID,
	})
	if err != nil {
		t.Fatalf("EditComment() error = %v", err)
	}
	if result.Rkey != "c1" || result.CID != testCID {
		t.Fatalf("result = %+v", result)
	}
	if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.putRecord" {
		t.Fatalf("methods = %v", origin.procedureMethods)
	}
	input := origin.procedureInputs[0]
	if input["collection"] != tangled.FeedCommentCollection || input["rkey"] != "c1" || input["swapRecord"] != testCID {
		t.Fatalf("putRecord input = %+v", input)
	}
	saved := input["record"].(map[string]any)
	if _, hasEditor := saved[app.KnotEditorField]; hasEditor {
		t.Fatalf("x-tngl-editor should be stripped before putRecord: %+v", saved)
	}
	subject := saved["subject"].(map[string]any)
	if subject["$type"] != "com.atproto.repo.strongRef" {
		t.Fatalf("subject not normalized: %+v", subject)
	}
	if saved["replyTo"] == nil || saved["createdAt"] != "2026-10-02T00:00:00Z" {
		t.Fatalf("untouched fields lost: %+v", saved)
	}
	body := saved["body"].(map[string]any)
	if body["text"] != "Updated text" || body["$type"] != "org.tangled.markup.markdown" {
		t.Fatalf("body = %+v", body)
	}
	if len(pds.puts) != 1 || pds.puts[0].Collection != tangled.AttestationCollection {
		t.Fatalf("expected attestation write, got %+v", pds.puts)
	}
}

func TestEditCommentAttachmentsInlineExplicitVideoAndExistingBlobs(t *testing.T) {
	service, _, origin := migrationService(t)
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "shot.png")
	mp4Path := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(pngPath, []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Minimal ftyp box recognized as video/mp4 by http.DetectContentType.
	if err := os.WriteFile(mp4Path, []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom"), 0o600); err != nil {
		t.Fatal(err)
	}

	const keepCID = "bafkreigh2akiscaildcqabsyg3dfr6chu3fgpregiymsck7e7aqa4s52zy"
	const dropCID = "bafkreihdwdcefgh4dqkjv67uzcmw7ojee6xedzdetojuzjevtenxquvyku"
	const imgUploadCID = "bafkreigaknpexyvxt76zgkitavbwx6ejgfheup5oybpm77f3pxzrvwpfdi"
	const vidUploadCID = "bafkreihkoviema7g3gxyt6la7vd5ho32ictqbilu3wnlo3rs7ewhnp7lly"
	origin.uploadCIDs = []string{imgUploadCID, vidUploadCID}

	record := baseCommentRecord("12", "Before ![keep](https://tangled.org/blob/did:plc:repo/"+keepCID+") ![drop](https://tangled.org/blob/did:plc:repo/"+dropCID+")")
	record["body"].(map[string]any)["blobs"] = []any{
		map[string]any{
			"$type": tangled.ImageEmbedType,
			"image": map[string]any{"$type": "blob", "ref": map[string]any{"$link": keepCID}, "mimeType": "image/png", "size": 12},
		},
		map[string]any{
			"$type": tangled.ImageEmbedType,
			"image": map[string]any{"$type": "blob", "ref": map[string]any{"$link": dropCID}, "mimeType": "image/png", "size": 12},
		},
	}
	seedCommentRecord(origin, "c1", record)

	// Reference shot.png inline AND pass it via --attach (should upload once, not duplicate),
	// and pass clip.mp4 via --attach only (should append <video> tag).
	newBody := "Keep ![keep](https://tangled.org/blob/did:plc:repo/" + keepCID + ") and ![new](shot.png)"
	_, err := service.EditComment(context.Background(), app.EditCommentInput{
		Target:      migrationTarget(),
		Comment:     "c1",
		Body:        &newBody,
		ImageDir:    dir,
		Attachments: []string{pngPath, mp4Path},
	})
	if err != nil {
		t.Fatalf("EditComment(attachments) error = %v", err)
	}
	if origin.uploadCalls != 2 {
		t.Fatalf("uploadCalls = %d, want 2", origin.uploadCalls)
	}
	savedBody := origin.procedureInputs[0]["record"].(map[string]any)["body"].(map[string]any)
	text := savedBody["text"].(string)
	if !strings.Contains(text, keepCID) || strings.Contains(text, dropCID) {
		t.Fatalf("unexpected existing CID retention in text: %q", text)
	}
	if strings.Count(text, "![new](https://tangled.org/blob/did:plc:repo/"+imgUploadCID+")") != 1 {
		t.Fatalf("expected inline image replacement once, got: %q", text)
	}
	if strings.Contains(text, "![shot.png](") {
		t.Fatalf("inline-referenced attachment should not be appended again: %q", text)
	}
	if !strings.Contains(text, `<video src="https://tangled.org/blob/did:plc:repo/`+vidUploadCID+`" controls></video>`) {
		t.Fatalf("expected appended video tag, got: %q", text)
	}
	blobs := savedBody["blobs"].([]any)
	if len(blobs) != 3 {
		t.Fatalf("expected 3 distinct blobs (kept image + uploaded image + uploaded video), got %+v", blobs)
	}
	types := map[string]int{}
	for _, b := range blobs {
		switch entry := b.(type) {
		case map[string]any:
			types[entry["$type"].(string)]++
		case tangled.MediaEmbed:
			types[entry.Type]++
		default:
			t.Fatalf("unexpected blob entry type %T: %+v", b, b)
		}
	}
	if types[tangled.ImageEmbedType] != 2 || types[tangled.VideoEmbedType] != 1 {
		t.Fatalf("unexpected blob embed types: %+v", types)
	}
}

func TestEditCommentInlineMP4WithBracketsInAltRendersVideoTag(t *testing.T) {
	service, _, origin := migrationService(t)
	dir := t.TempDir()
	mp4Path := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(mp4Path, []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom"), 0o600); err != nil {
		t.Fatal(err)
	}
	seedCommentRecord(origin, "c1", baseCommentRecord("12", "Old"))

	body := `Before ![demo \[1\]](clip.mp4) after`
	if _, err := service.EditComment(context.Background(), app.EditCommentInput{
		Target:      migrationTarget(),
		Comment:     "c1",
		Body:        &body,
		ImageDir:    dir,
		Attachments: []string{mp4Path},
	}); err != nil {
		t.Fatalf("EditComment(inline mp4) error = %v", err)
	}
	savedText := origin.procedureInputs[0]["record"].(map[string]any)["body"].(map[string]any)["text"].(string)
	want := `Before <video src="https://tangled.org/blob/did:plc:repo/` + testCID + `" controls></video> after`
	if savedText != want {
		t.Fatalf("savedText = %q, want %q", savedText, want)
	}

	// Nested image inside an outer MP4 must render the outer MP4 as a video tag
	// without reading, validating, or uploading the discarded inner image (even when missing).
	origin.uploadCalls = 0
	nestedBody := `Before ![preview ![icon](missing-icon.png)](clip.mp4) after`
	if _, err := service.EditComment(context.Background(), app.EditCommentInput{
		Target:      migrationTarget(),
		Comment:     "c1",
		Body:        &nestedBody,
		ImageDir:    dir,
		Attachments: []string{mp4Path},
	}); err != nil {
		t.Fatalf("EditComment(nested inline mp4 with missing inner image) error = %v", err)
	}
	if origin.uploadCalls != 1 {
		t.Fatalf("nested inline mp4 uploadCalls = %d, want 1", origin.uploadCalls)
	}
	nestedSaved := origin.procedureInputs[1]["record"].(map[string]any)["body"].(map[string]any)["text"].(string)
	if nestedSaved != want {
		t.Fatalf("nestedSaved = %q, want %q", nestedSaved, want)
	}
}

func TestEditCommentPreservesPreexistingLocalPathsAndRespectsExplicitOnly(t *testing.T) {
	service, _, origin := migrationService(t)
	dir := t.TempDir()
	localPath := filepath.Join(dir, "secret.png")
	if err := os.WriteFile(localPath, []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Editing prose on a comment that already contains a local-looking link must not upload or fail.
	seedCommentRecord(origin, "c1", baseCommentRecord("12", "Old prose ![doc](secret.png)"))
	editedProse := "Updated prose ![doc](secret.png)"
	if _, err := service.EditComment(context.Background(), app.EditCommentInput{
		Target:   migrationTarget(),
		Comment:  "c1",
		Body:     &editedProse,
		ImageDir: dir,
	}); err != nil {
		t.Fatalf("prose-only edit error = %v", err)
	}
	if origin.uploadCalls != 0 {
		t.Fatalf("pre-existing local link triggered %d uploads", origin.uploadCalls)
	}

	// ExplicitAttachmentsOnly (MCP mode) must never upload unattached local paths even when newly added.
	newBody := "Added ![leaked](secret.png)"
	if _, err := service.EditComment(context.Background(), app.EditCommentInput{
		Target:                  migrationTarget(),
		Comment:                 "c1",
		Body:                    &newBody,
		ImageDir:                dir,
		ExplicitAttachmentsOnly: true,
	}); err != nil {
		t.Fatalf("explicit-only edit error = %v", err)
	}
	if origin.uploadCalls != 0 {
		t.Fatalf("explicit-only mode triggered %d uploads", origin.uploadCalls)
	}
}

func TestEditCommentPreservesMentionsOnAttachAndBodyEdits(t *testing.T) {
	service, _, origin := migrationService(t)
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(pngPath, []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
		t.Fatal(err)
	}
	userMention := map[string]any{
		"$type":  app.MarkdownMentionUserType,
		"handle": "alice.example",
		"did":    "did:plc:alice",
	}
	recordMention := map[string]any{
		"$type": app.MarkdownMentionRecType,
		"label": "42",
		"record": map[string]any{
			"uri": "at://did:plc:repo/" + tangled.IssueCollection + "/42",
			"cid": testCID,
		},
	}
	record := baseCommentRecord("12", "cc @alice.example on #42")
	record["body"].(map[string]any)["mentions"] = []any{userMention, recordMention}
	seedCommentRecord(origin, "c1", record)

	// Attach-only edit preserves all mentions.
	if _, err := service.EditComment(context.Background(), app.EditCommentInput{
		Target:      migrationTarget(),
		Comment:     "c1",
		Attachments: []string{pngPath},
	}); err != nil {
		t.Fatalf("attach-only edit error = %v", err)
	}
	mentions := origin.procedureInputs[0]["record"].(map[string]any)["body"].(map[string]any)["mentions"].([]any)
	if len(mentions) != 2 {
		t.Fatalf("attach-only mentions = %+v, want 2", mentions)
	}

	// Body edit keeps still-referenced mentions and drops removed ones (including prefix-only matches like #420 or @alice.example.net).
	body := "Thanks @alice.example. Also see #420."
	if _, err := service.EditComment(context.Background(), app.EditCommentInput{
		Target:  migrationTarget(),
		Comment: "c1",
		Body:    &body,
	}); err != nil {
		t.Fatalf("body edit error = %v", err)
	}
	kept := origin.procedureInputs[1]["record"].(map[string]any)["body"].(map[string]any)["mentions"].([]any)
	if len(kept) != 1 || kept[0].(map[string]any)["handle"] != "alice.example" {
		t.Fatalf("kept mentions = %+v", kept)
	}

	prefixOnly := "Now mentioning @alice.example.net and #420 only."
	if _, err := service.EditComment(context.Background(), app.EditCommentInput{
		Target:  migrationTarget(),
		Comment: "c1",
		Body:    &prefixOnly,
	}); err != nil {
		t.Fatalf("prefix-only mention edit error = %v", err)
	}
	if _, hasMentions := origin.procedureInputs[2]["record"].(map[string]any)["body"].(map[string]any)["mentions"]; hasMentions {
		t.Fatalf("prefix-only matches should drop old mentions")
	}
}

func TestEditCommentOversizedBodyFailsBeforeUploadingAttachments(t *testing.T) {
	service, _, origin := migrationService(t)
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(pngPath, []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
		t.Fatal(err)
	}
	seedCommentRecord(origin, "c1", baseCommentRecord("12", "Old"))

	// Body just under maxMarkdownTextGraphemes, pushed over the limit once the attachment is appended.
	nearLimit := strings.Repeat("a", app.MaxMarkdownTextGraphemes-5)
	if _, err := service.EditComment(context.Background(), app.EditCommentInput{
		Target:      migrationTarget(),
		Comment:     "c1",
		Body:        &nearLimit,
		Attachments: []string{pngPath},
	}); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("expected oversized body error, got %v", err)
	}
	if origin.uploadCalls != 0 || len(origin.procedureMethods) != 0 {
		t.Fatalf("oversized body performed writes: uploads=%d methods=%v", origin.uploadCalls, origin.procedureMethods)
	}
}

func TestEditCommentAttachOnlyAppendsWithoutScanningExistingBody(t *testing.T) {
	service, _, origin := migrationService(t)
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "extra.png")
	if err := os.WriteFile(pngPath, []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Existing body mentions a non-existent relative image; attach-only must NOT fail trying to read it.
	seedCommentRecord(origin, "c1", baseCommentRecord("12", "Original text with ![example](does-not-exist.png)"))

	if _, err := service.EditComment(context.Background(), app.EditCommentInput{
		Target:      migrationTarget(),
		Comment:     "c1",
		Attachments: []string{pngPath},
	}); err != nil {
		t.Fatalf("EditComment(attach-only) error = %v", err)
	}
	savedText := origin.procedureInputs[0]["record"].(map[string]any)["body"].(map[string]any)["text"].(string)
	if !strings.HasPrefix(savedText, "Original text with ![example](does-not-exist.png)\n\n![extra.png](https://tangled.org/blob/did:plc:repo/") {
		t.Fatalf("unexpected attach-only body: %q", savedText)
	}
}

func TestEditCommentAttachmentValidationPrecedesUploads(t *testing.T) {
	service, _, origin := migrationService(t)
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "ok.png")
	badPath := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(pngPath, []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badPath, []byte("plain text"), 0o600); err != nil {
		t.Fatal(err)
	}
	seedCommentRecord(origin, "c1", baseCommentRecord("12", "Old"))

	if _, err := service.EditComment(context.Background(), app.EditCommentInput{
		Target:      migrationTarget(),
		Comment:     "c1",
		Attachments: []string{pngPath, badPath},
	}); err == nil || !strings.Contains(err.Error(), "unsupported media content type") {
		t.Fatalf("expected unsupported attachment error, got %v", err)
	}
	if origin.uploadCalls != 0 || len(origin.procedureMethods) != 0 {
		t.Fatalf("validation failure performed writes: uploads=%d methods=%v", origin.uploadCalls, origin.procedureMethods)
	}
}

func TestEditCommentCommitPinAndUnpin(t *testing.T) {
	service, _, origin := migrationService(t)
	seedCommentRecord(origin, "c1", baseCommentRecord("7", "Review note"))
	seedTicketRecord(origin, "7", app.TicketRecord("PR", "Body", "main"))

	commitSHA := strings.Repeat("d", 40)
	if _, err := service.EditComment(context.Background(), app.EditCommentInput{
		Target:   migrationTarget(),
		Comment:  "c1",
		Revision: commitSHA,
	}); err != nil {
		t.Fatalf("EditComment(--revision) error = %v", err)
	}
	saved := origin.procedureInputs[0]["record"].(map[string]any)
	embed := saved["embed"].(map[string]any)
	if embed["$type"] != app.CommitEmbedType || embed["repo"] != "did:plc:repo" {
		t.Fatalf("unexpected embed: %+v", embed)
	}
	if embed["commit"].(map[string]any)["oid"] != commitSHA {
		t.Fatalf("unexpected commit oid: %+v", embed["commit"])
	}

	// Now unpin.
	pinned := baseCommentRecord("7", "Review note")
	pinned["embed"] = embed
	seedCommentRecord(origin, "c1", pinned)
	if _, err := service.EditComment(context.Background(), app.EditCommentInput{
		Target:  migrationTarget(),
		Comment: "c1",
		Unpin:   true,
	}); err != nil {
		t.Fatalf("EditComment(--unpin) error = %v", err)
	}
	if _, hasEmbed := origin.procedureInputs[1]["record"].(map[string]any)["embed"]; hasEmbed {
		t.Fatalf("expected embed removed on --unpin")
	}
	// Patch-subject PR comments also support pinning and unpinning.
	patchComment := baseCommentRecord("7", "Patch note")
	patchComment["subject"] = map[string]any{
		"$type": "com.atproto.repo.strongRef",
		"uri":   "at://did:plc:repo/" + tangled.PatchCollection + "/p1",
		"cid":   "bafkreihdwdcefgh4dqkjv67uzcmw7ojee6xedzdetojuzjevtenxquvyku",
	}
	seedCommentRecord(origin, "c-patch", patchComment)
	if _, err := service.EditComment(context.Background(), app.EditCommentInput{
		Target:   migrationTarget(),
		Comment:  "c-patch",
		Revision: commitSHA,
	}); err != nil {
		t.Fatalf("EditComment(--revision on patch subject) error = %v", err)
	}
	patchSaved := origin.procedureInputs[2]["record"].(map[string]any)
	if patchSaved["embed"].(map[string]any)["commit"].(map[string]any)["oid"] != commitSHA {
		t.Fatalf("unexpected patch comment embed: %+v", patchSaved["embed"])
	}

	// Non-commit embeds are preserved rather than deleted or overwritten.
	otherEmbed := baseCommentRecord("7", "Review note")
	otherEmbed["embed"] = map[string]any{"$type": "org.tangled.embed.other", "ref": "keep"}
	seedCommentRecord(origin, "c-other", otherEmbed)
	if _, err := service.EditComment(context.Background(), app.EditCommentInput{
		Target:  migrationTarget(),
		Comment: "c-other",
		Unpin:   true,
	}); err == nil || !strings.Contains(err.Error(), "non-commit embed") {
		t.Fatalf("expected non-commit embed error on --unpin, got %v", err)
	}
	if _, err := service.EditComment(context.Background(), app.EditCommentInput{
		Target:   migrationTarget(),
		Comment:  "c-other",
		Revision: commitSHA,
	}); err == nil || !strings.Contains(err.Error(), "non-commit embed") {
		t.Fatalf("expected non-commit embed error on --revision, got %v", err)
	}
	if len(origin.procedureInputs) != 3 {
		t.Fatalf("expected no writes after non-commit embed rejections, got %d", len(origin.procedureInputs))
	}
}

func TestEditCommentRejectsPinOnIssueExpectedCIDMismatchAndNoOp(t *testing.T) {
	service, _, origin := migrationService(t)
	seedCommentRecord(origin, "c1", baseCommentRecord("12", "Issue comment"))
	seedTicketRecord(origin, "12", app.TicketRecord("Issue", "Body", ""))

	if _, err := service.EditComment(context.Background(), app.EditCommentInput{
		Target:   migrationTarget(),
		Comment:  "c1",
		Revision: strings.Repeat("e", 40),
	}); err == nil || !strings.Contains(err.Error(), "pull request") {
		t.Fatalf("expected issue pin rejection, got %v", err)
	}

	sameBody := "Issue comment"
	if _, err := service.EditComment(context.Background(), app.EditCommentInput{
		Target:      migrationTarget(),
		Comment:     "c1",
		Body:        &sameBody,
		ExpectedCID: "bafkreihdwdcefgh4dqkjv67uzcmw7ojee6xedzdetojuzjevtenxquvyku",
	}); err == nil || !strings.Contains(err.Error(), "expected CID") {
		t.Fatalf("expected CID mismatch error, got %v", err)
	}

	// No-op edit skips putRecord.
	res, err := service.EditComment(context.Background(), app.EditCommentInput{
		Target:  migrationTarget(),
		Comment: "c1",
		Body:    &sameBody,
	})
	if err != nil {
		t.Fatalf("no-op EditComment() error = %v", err)
	}
	if res.CID != testCID || len(origin.procedureMethods) != 0 {
		t.Fatalf("expected no-op without write, got res=%+v methods=%v", res, origin.procedureMethods)
	}
}

func TestDeleteCommentDeletesWithSwapRecordAndReportsAwaitWarning(t *testing.T) {
	service, pds, origin := migrationService(t)
	seedCommentRecord(origin, "c1", baseCommentRecord("12", "Remove me"))
	view := service.Appview.(testAppview)
	view.awaitErr = errors.New("NotSettled")
	service.Appview = view

	result, err := service.DeleteComment(context.Background(), app.DeleteCommentInput{
		Target:      migrationTarget(),
		Comment:     "c1",
		ExpectedCID: testCID,
	})
	if err != nil {
		t.Fatalf("DeleteComment() error = %v", err)
	}
	if result.Rkey != "c1" || result.URI != "at://did:plc:repo/"+tangled.FeedCommentCollection+"/c1" {
		t.Fatalf("result = %+v", result)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "NotSettled") {
		t.Fatalf("warnings = %v", result.Warnings)
	}
	if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.deleteRecord" {
		t.Fatalf("methods = %v", origin.procedureMethods)
	}
	input := origin.procedureInputs[0]
	if input["collection"] != tangled.FeedCommentCollection || input["rkey"] != "c1" || input["swapRecord"] != testCID {
		t.Fatalf("deleteRecord input = %+v", input)
	}
	if pds.serviceAuthLexiconMethods[0] != "com.atproto.repo.deleteRecord" || len(pds.puts) != 0 {
		t.Fatalf("unexpected PDS calls: methods=%v puts=%v", pds.serviceAuthLexiconMethods, pds.puts)
	}

	// Expected CID mismatch blocks delete.
	if _, err := service.DeleteComment(context.Background(), app.DeleteCommentInput{
		Target:      migrationTarget(),
		Comment:     "c1",
		ExpectedCID: "bafkreihdwdcefgh4dqkjv67uzcmw7ojee6xedzdetojuzjevtenxquvyku",
	}); err == nil || !strings.Contains(err.Error(), "expected CID") {
		t.Fatalf("expected CID mismatch error, got %v", err)
	}
}

func TestCommentPullPinsCommitOnCreation(t *testing.T) {
	sha1Upper := "AE47ABD582BB137CFBD234AB33332E4064EFC98D"
	sha1Lower := strings.ToLower(sha1Upper)
	sha256 := strings.Repeat("c", 64)

	t.Run("full SHA-1 needs no checkout and lowercases", func(t *testing.T) {
		service, _, origin := migrationService(t)
		item := ticketList(true).Items[0]
		view := service.Appview.(testAppview)
		view.ticket = &item
		service.Appview = view

		if _, err := service.CommentPull(context.Background(), migrationTarget(), backend.ExtractRKey(item.URI), "Pinned comment", app.CommentOptions{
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
		view := service.Appview.(testAppview)
		view.ticket = &item
		service.Appview = view

		if _, err := service.CommentPull(context.Background(), migrationTarget(), backend.ExtractRKey(item.URI), "SHA-256 comment", app.CommentOptions{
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
		view := service.Appview.(testAppview)
		view.ticket = &item
		service.Appview = view

		if _, err := service.CommentPull(context.Background(), migrationTarget(), backend.ExtractRKey(item.URI), "HEAD comment", app.CommentOptions{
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
		view := service.Appview.(testAppview)
		view.ticket = &item
		service.Appview = view
		git := service.Git.(*testGit)
		git.commits = map[string]string{}

		for _, opts := range []app.CommentOptions{
			{Revision: "   "},
			{Revision: "--all", RepoDir: "/repo"},
			{Revision: "HEAD"},
			{Revision: "HEAD~99", RepoDir: "/repo"},
		} {
			if _, err := service.CommentPull(context.Background(), migrationTarget(), backend.ExtractRKey(item.URI), "Bad pin", opts); err == nil {
				t.Fatalf("CommentPull(%+v) succeeded, want error", opts)
			}
		}
		if _, err := service.CommentIssue(context.Background(), migrationTarget(), "12", "Issue comment", app.CommentOptions{Revision: sha1Lower}); err == nil || !strings.Contains(err.Error(), "pull request") {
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

	setup := func(t *testing.T, subjectURI string, embed any, isPR bool) (*app.Service, *testKnot) {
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
				Value: app.TicketRecord("PR", "Body", branch),
			},
			tangled.IssueCollection + "/8": {
				URI:   issueURI,
				CID:   cidPointer(),
				Value: app.TicketRecord("Issue", "Body", ""),
			},
		}
		return service, origin
	}

	t.Run("pin unpinned PR comment preserves body and writes embed", func(t *testing.T) {
		service, origin := setup(t, ticketURI, nil, true)
		result, err := service.PinPullComment(context.Background(), app.PinPullCommentInput{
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
		if !reflect.DeepEqual(record["embed"], app.CommitPinEmbed("did:plc:repo", sha1)) {
			t.Fatalf("embed = %#v", record["embed"])
		}
	})

	t.Run("move existing pin to another commit", func(t *testing.T) {
		service, origin := setup(t, ticketURI, app.CommitPinEmbed("did:plc:repo", sha1), true)
		if _, err := service.PinPullComment(context.Background(), app.PinPullCommentInput{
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
		if !reflect.DeepEqual(record["embed"], app.CommitPinEmbed("did:plc:repo", sha2)) {
			t.Fatalf("embed = %#v", record["embed"])
		}
	})

	t.Run("pinning to same commit is idempotent no-op", func(t *testing.T) {
		service, origin := setup(t, ticketURI, app.CommitPinEmbed("did:plc:repo", sha1), true)
		result, err := service.PinPullComment(context.Background(), app.PinPullCommentInput{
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
		service, origin := setup(t, ticketURI, app.CommitPinEmbed("did:plc:repo", sha1), true)
		if _, err := service.PinPullComment(context.Background(), app.PinPullCommentInput{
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
		result, err := service.PinPullComment(context.Background(), app.PinPullCommentInput{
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
		if _, err := service.PinPullComment(context.Background(), app.PinPullCommentInput{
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
		if _, err := service.PinPullComment(context.Background(), app.PinPullCommentInput{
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
		if _, err := service.PinPullComment(context.Background(), app.PinPullCommentInput{
			Target:   migrationTarget(),
			Comment:  "c1",
			Revision: sha1,
		}); err == nil || !strings.Contains(err.Error(), "issue") {
			t.Fatalf("issue pin error = %v", err)
		}
		if _, err := service.PinPullComment(context.Background(), app.PinPullCommentInput{
			Target:  migrationTarget(),
			Comment: "c1",
			Unpin:   true,
		}); err == nil || !strings.Contains(err.Error(), "issue") {
			t.Fatalf("issue unpin error = %v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected writes on issue: %d", len(origin.procedureMethods))
		}

		prService, prOrigin := setup(t, ticketURI, app.CommitPinEmbed("did:plc:repo", sha1), true)
		if _, err := prService.PinPullComment(context.Background(), app.PinPullCommentInput{
			Target:      migrationTarget(),
			Comment:     "c1",
			Revision:    sha1,
			ExpectedCID: "bafywrong",
		}); err == nil || !strings.Contains(err.Error(), "expected CID") {
			t.Fatalf("stale CID error = %v", err)
		}

		unknownEmbedService, _ := setup(t, ticketURI, map[string]any{"$type": "org.tangled.embed.other"}, true)
		if _, err := unknownEmbedService.PinPullComment(context.Background(), app.PinPullCommentInput{
			Target:  migrationTarget(),
			Comment: "c1",
			Unpin:   true,
		}); err == nil || !strings.Contains(err.Error(), "non-commit embed") {
			t.Fatalf("unknown embed error = %v", err)
		}

		untypedEmbedService, _ := setup(t, ticketURI, map[string]any{"commit": sha1}, true)
		if _, err := untypedEmbedService.PinPullComment(context.Background(), app.PinPullCommentInput{
			Target:  migrationTarget(),
			Comment: "c1",
			Unpin:   true,
		}); err == nil || !strings.Contains(err.Error(), "non-commit embed") {
			t.Fatalf("untyped embed error = %v", err)
		}

		for _, bad := range []app.PinPullCommentInput{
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

	view := service.Appview.(testAppview)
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
	service.Appview = view

	result, err := service.ViewPull(context.Background(), migrationTarget(), "7", app.ViewOptions{Comments: true})
	if err != nil {
		t.Fatalf("ViewPull() error = %v", err)
	}
	if len(result.Comments) != 3 {
		t.Fatalf("comments = %+v", result.Comments)
	}
	wantFirst := &backend.CommentCommit{Repo: "did:plc:repo", OID: sha1, Change: "qpvuntsmwlqt"}
	if !reflect.DeepEqual(result.Comments[0].Commit, wantFirst) {
		t.Fatalf("comment[0].Commit = %#v, want %#v", result.Comments[0].Commit, wantFirst)
	}
	wantSecond := &backend.CommentCommit{Repo: "did:plc:repo", OID: sha2}
	if !reflect.DeepEqual(result.Comments[1].Commit, wantSecond) {
		t.Fatalf("comment[1].Commit = %#v, want %#v", result.Comments[1].Commit, wantSecond)
	}
	if result.Comments[2].Commit != nil {
		t.Fatalf("comment[2].Commit = %#v, want nil", result.Comments[2].Commit)
	}
}

func testPatch(rkey, base, head, sourceRepo, sourceBranch string) tangled.Patch {
	patch := tangled.Patch{
		URI: "at://did:plc:repo/" + tangled.PatchCollection + "/" + rkey,
		CID: testCID,
	}
	patch.Value.Ticket = "3m2zq4c6pmk2a"
	patch.Value.Base.OID = base
	patch.Value.Head.OID = head
	patch.Value.CreatedAt = "2026-10-01T00:00:00Z"
	if sourceRepo != "" || sourceBranch != "" {
		patch.Value.Source = &struct {
			Repo   string `json:"repo"`
			Branch string `json:"branch"`
		}{
			Repo:   sourceRepo,
			Branch: sourceBranch,
		}
	}
	return patch
}

func pullUpdateService(t *testing.T, patches []tangled.Patch) (*app.Service, *testKnot) {
	t.Helper()
	service, _, origin := migrationService(t)
	view := service.Appview.(testAppview)
	view.ticket = &ticketList(true).Items[0]
	view.patches = patches
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.IssueCollection + "/3m2zq4c6pmk2a": {
			URI:   view.ticket.URI,
			CID:   cidPointer(),
			Value: app.TicketRecord("Example", "Body", "main"),
		},
	}
	service.Appview = view
	return service, origin
}

func TestUpdatePullRoundAfterGuard(t *testing.T) {
	base := strings.Repeat("b", 40)
	head0 := strings.Repeat("1", 40)
	head1 := strings.Repeat("2", 40)
	head2 := strings.Repeat("3", 40)

	t.Run("matches version 0", func(t *testing.T) {
		service, origin := pullUpdateService(t, []tangled.Patch{
			testPatch("p0", base, head0, "did:plc:repo", "feature"),
		})
		view := service.Appview.(testAppview)
		view.refs = map[string]map[string]string{
			"did:plc:repo": {"refs/heads/main": base, "refs/heads/feature": head1},
		}
		service.Appview = view
		after := 0
		res, err := service.UpdatePullRound(t.Context(), app.UpdatePullRoundInput{
			Target: migrationTarget(),
			Rkey:   "3m2zq4c6pmk2a",
			After:  &after,
		})
		if err != nil {
			t.Fatalf("UpdatePullRound() error = %v", err)
		}
		if res.Version != 1 {
			t.Fatalf("Version = %d, want 1", res.Version)
		}
		if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "org.tangled.review.submitPatch" {
			t.Fatalf("writes = %v", origin.procedureMethods)
		}
	})

	t.Run("matches version 1", func(t *testing.T) {
		service, _ := pullUpdateService(t, []tangled.Patch{
			testPatch("p0", base, head0, "did:plc:repo", "feature"),
			testPatch("p1", base, head1, "did:plc:repo", "feature"),
		})
		view := service.Appview.(testAppview)
		view.refs = map[string]map[string]string{
			"did:plc:repo": {"refs/heads/main": base, "refs/heads/feature": head2},
		}
		service.Appview = view
		after := 1
		res, err := service.UpdatePullRound(t.Context(), app.UpdatePullRoundInput{
			Target: migrationTarget(),
			Rkey:   "3m2zq4c6pmk2a",
			After:  &after,
		})
		if err != nil {
			t.Fatalf("UpdatePullRound() error = %v", err)
		}
		if res.Version != 2 {
			t.Fatalf("Version = %d, want 2", res.Version)
		}
	})

	t.Run("rejects stale version without writing", func(t *testing.T) {
		service, origin := pullUpdateService(t, []tangled.Patch{
			testPatch("p0", base, head0, "did:plc:repo", "feature"),
			testPatch("p1", base, head1, "did:plc:repo", "feature"),
		})
		after := 0
		_, err := service.UpdatePullRound(t.Context(), app.UpdatePullRoundInput{
			Target: migrationTarget(),
			Rkey:   "3m2zq4c6pmk2a",
			Head:   head2,
			After:  &after,
		})
		var conflict *app.PullRoundConflictError
		if !errors.As(err, &conflict) || !conflict.HasLatest || conflict.Latest != 1 || conflict.Expected != 0 {
			t.Fatalf("err = %v, want PullRoundConflictError(latest=1, expected=0)", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected writes: %v", origin.procedureMethods)
		}
	})

	t.Run("rejects after when no patches exist", func(t *testing.T) {
		service, origin := pullUpdateService(t, []tangled.Patch{})
		after := 0
		_, err := service.UpdatePullRound(t.Context(), app.UpdatePullRoundInput{
			Target: migrationTarget(),
			Rkey:   "3m2zq4c6pmk2a",
			Head:   head0,
			After:  &after,
		})
		var conflict *app.PullRoundConflictError
		if !errors.As(err, &conflict) || conflict.HasLatest || conflict.Expected != 0 {
			t.Fatalf("err = %v, want PullRoundConflictError(hasLatest=false, expected=0)", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected writes: %v", origin.procedureMethods)
		}
	})

	t.Run("rejects negative after", func(t *testing.T) {
		service, origin := pullUpdateService(t, []tangled.Patch{})
		after := -1
		if _, err := service.UpdatePullRound(t.Context(), app.UpdatePullRoundInput{
			Target: migrationTarget(),
			Rkey:   "3m2zq4c6pmk2a",
			After:  &after,
		}); err == nil || !strings.Contains(err.Error(), "--after") {
			t.Fatalf("err = %v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected writes: %v", origin.procedureMethods)
		}
	})
}

func TestUpdatePullRoundExplicitRevisionsWithoutCheckout(t *testing.T) {
	for _, tc := range []struct {
		name string
		base string
		head string
	}{
		{
			name: "sha1 uppercase normalized",
			base: strings.Repeat("A", 40),
			head: strings.Repeat("F", 40),
		},
		{
			name: "sha256 full hashes",
			base: strings.Repeat("1", 64),
			head: strings.Repeat("2", 64),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, origin := pullUpdateService(t, []tangled.Patch{
				testPatch("p0", strings.Repeat("0", len(tc.base)), strings.Repeat("9", len(tc.head)), "did:plc:repo", "fix-crash"),
			})
			// Ensure no local git calls are attempted for full hashes.
			service.Git = nil
			view := service.Appview.(testAppview)
			view.mergeBaseHook = func([]string, string, string) {
				t.Fatal("GetMergeBase called despite explicit --base")
			}
			service.Appview = view

			res, err := service.UpdatePullRound(t.Context(), app.UpdatePullRoundInput{
				Target: migrationTarget(),
				Rkey:   "3m2zq4c6pmk2a",
				Base:   tc.base,
				Head:   tc.head,
			})
			if err != nil {
				t.Fatalf("UpdatePullRound() error = %v", err)
			}
			if res.Version != 1 {
				t.Fatalf("Version = %d, want 1", res.Version)
			}
			patch := origin.procedureInputs[0]["patch"].(map[string]any)
			if patch["base"].(map[string]any)["oid"] != strings.ToLower(tc.base) {
				t.Fatalf("base = %+v", patch["base"])
			}
			if patch["head"].(map[string]any)["oid"] != strings.ToLower(tc.head) {
				t.Fatalf("head = %+v", patch["head"])
			}
			if patch["sourceBranch"] != "fix-crash" {
				t.Fatalf("sourceBranch = %v, want fix-crash", patch["sourceBranch"])
			}
		})
	}
}

func TestUpdatePullRoundLocalGitRevisionsAndSourceBranch(t *testing.T) {
	dir, targetTip, head := forkPullHistory(t)
	service, origin := pullUpdateService(t, []tangled.Patch{
		testPatch("p0", strings.Repeat("0", 40), strings.Repeat("9", 40), "did:plc:repo", "old-branch"),
	})
	service.Git = gitutil.NewClient(io.Discard, io.Discard)
	view := service.Appview.(testAppview)
	view.formatHook = func(repo, from, to string) {
		if repo != "did:plc:repo" || from != targetTip || to != head {
			t.Fatalf("formatPatch = (%s, %s, %s), want (did:plc:repo, %s, %s)", repo, from, to, targetTip, head)
		}
	}
	service.Appview = view

	_, err := service.UpdatePullRound(t.Context(), app.UpdatePullRoundInput{
		Target:       migrationTarget(),
		RepoDir:      dir,
		Rkey:         "3m2zq4c6pmk2a",
		Base:         "HEAD~1",
		Head:         "HEAD",
		SourceBranch: "refs/heads/new-branch",
	})
	if err != nil {
		t.Fatalf("UpdatePullRound() error = %v", err)
	}
	patch := origin.procedureInputs[0]["patch"].(map[string]any)
	if patch["base"].(map[string]any)["oid"] != targetTip || patch["head"].(map[string]any)["oid"] != head {
		t.Fatalf("range = %+v", patch)
	}
	if patch["sourceBranch"] != "new-branch" {
		t.Fatalf("sourceBranch = %v, want new-branch", patch["sourceBranch"])
	}
}

func TestUpdatePullRoundSourceRepoWithoutSourceBranchOmitsBranch(t *testing.T) {
	service, origin, source := publishedForkService(t)
	base := strings.Repeat("b", 40)
	head := strings.Repeat("d", 40)
	view := service.Appview.(testAppview)
	view.patches = []tangled.Patch{
		testPatch("p0", base, strings.Repeat("a", 40), "did:plc:repo", "original-branch"),
	}
	view.refs = map[string]map[string]string{
		"did:plc:repo": {"refs/heads/main": base},
	}
	var gotRepos []string
	view.mergeBaseHook = func(repos []string, _, _ string) {
		gotRepos = repos
	}
	service.Appview = view

	_, err := service.UpdatePullRound(t.Context(), app.UpdatePullRoundInput{
		Target: migrationTarget(),
		Source: &source,
		Rkey:   "3m2zq4c6pmk2a",
		Head:   head,
	})
	if err != nil {
		t.Fatalf("UpdatePullRound() error = %v", err)
	}
	if len(gotRepos) != 2 || gotRepos[0] != "did:plc:fork" || gotRepos[1] != "did:plc:repo" {
		t.Fatalf("mergeBase repos = %v", gotRepos)
	}
	patch := origin.procedureInputs[0]["patch"].(map[string]any)
	if _, hasBranch := patch["sourceBranch"]; hasBranch {
		t.Fatalf("expected sourceBranch to be omitted when switching source repo without --source-branch: %+v", patch)
	}
	if patch["sourceRepo"] != "did:plc:fork" {
		t.Fatalf("sourceRepo = %v", patch["sourceRepo"])
	}
}

func TestUpdatePullRoundRejectsClosedMergedUnchangedAndMissingBranch(t *testing.T) {
	base := strings.Repeat("b", 40)
	head := strings.Repeat("a", 40)

	for _, state := range []string{"closed", "completed"} {
		t.Run("rejects "+state+" pull request", func(t *testing.T) {
			service, origin := pullUpdateService(t, []tangled.Patch{
				testPatch("p0", base, head, "did:plc:repo", "feature"),
			})
			ticket := app.TicketRecord("PR", "", "main")
			ticket.State = state
			raw, err := json.Marshal(ticket)
			if err != nil {
				t.Fatal(err)
			}
			view := service.Appview.(testAppview)
			item := ticketList(true).Items[0]
			item.Value = raw
			item.State = state
			view.ticket = &item
			service.Appview = view

			_, err = service.UpdatePullRound(t.Context(), app.UpdatePullRoundInput{
				Target: migrationTarget(),
				Rkey:   "3m2zq4c6pmk2a",
				Head:   strings.Repeat("c", 40),
			})
			if err == nil || !strings.Contains(err.Error(), "only open pull requests") {
				t.Fatalf("err = %v", err)
			}
			if len(origin.procedureMethods) != 0 {
				t.Fatalf("unexpected writes: %v", origin.procedureMethods)
			}
		})

		t.Run("rejects stale open bobbin snapshot when knot is "+state, func(t *testing.T) {
			service, origin := pullUpdateService(t, []tangled.Patch{
				testPatch("p0", base, head, "did:plc:repo", "feature"),
			})
			authoritative := app.TicketRecord("PR", "", "main")
			authoritative.State = state
			origin.records[tangled.IssueCollection+"/3m2zq4c6pmk2a"] = &atproto.GetRecordOutput{
				URI:   ticketList(true).Items[0].URI,
				CID:   cidPointer(),
				Value: authoritative,
			}

			_, err := service.UpdatePullRound(t.Context(), app.UpdatePullRoundInput{
				Target: migrationTarget(),
				Rkey:   "3m2zq4c6pmk2a",
				Head:   strings.Repeat("c", 40),
			})
			if err == nil || !strings.Contains(err.Error(), "only open pull requests") {
				t.Fatalf("err = %v", err)
			}
			if len(origin.procedureMethods) != 0 {
				t.Fatalf("unexpected writes: %v", origin.procedureMethods)
			}
		})
	}

	t.Run("rejects unchanged patch with implicit head hint", func(t *testing.T) {
		service, origin := pullUpdateService(t, []tangled.Patch{
			testPatch("p0", base, head, "did:plc:repo", "feature"),
		})
		view := service.Appview.(testAppview)
		view.refs = map[string]map[string]string{
			"did:plc:repo": {"refs/heads/main": base, "refs/heads/feature": head},
		}
		service.Appview = view

		_, err := service.UpdatePullRound(t.Context(), app.UpdatePullRoundInput{
			Target: migrationTarget(),
			Rkey:   "3m2zq4c6pmk2a",
		})
		var unchanged *app.PullRoundUnchangedError
		if !errors.As(err, &unchanged) || unchanged.Version != 0 || unchanged.HeadExplicit {
			t.Fatalf("err = %v, want PullRoundUnchangedError(version=0, explicit=false)", err)
		}
		if !strings.Contains(err.Error(), "--head") || len(origin.procedureMethods) != 0 {
			t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
		}
	})

	t.Run("allows source branch change with same commits", func(t *testing.T) {
		service, origin := pullUpdateService(t, []tangled.Patch{
			testPatch("p0", base, head, "did:plc:repo", "feature"),
		})
		view := service.Appview.(testAppview)
		view.refs = map[string]map[string]string{
			"did:plc:repo": {"refs/heads/main": base, "refs/heads/feature-v2": head},
		}
		service.Appview = view

		if _, err := service.UpdatePullRound(t.Context(), app.UpdatePullRoundInput{
			Target:       migrationTarget(),
			Rkey:         "3m2zq4c6pmk2a",
			SourceBranch: "feature-v2",
		}); err != nil {
			t.Fatalf("UpdatePullRound() error = %v", err)
		}
		if len(origin.procedureMethods) != 1 {
			t.Fatalf("writes = %v", origin.procedureMethods)
		}
	})

	t.Run("rejects missing source branch when head omitted", func(t *testing.T) {
		service, origin := pullUpdateService(t, []tangled.Patch{
			testPatch("p0", base, head, "", ""),
		})
		_, err := service.UpdatePullRound(t.Context(), app.UpdatePullRoundInput{
			Target: migrationTarget(),
			Rkey:   "3m2zq4c6pmk2a",
		})
		if err == nil || !strings.Contains(err.Error(), "--head or --source-branch") {
			t.Fatalf("err = %v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected writes: %v", origin.procedureMethods)
		}
	})

	t.Run("rejects empty base equals head range", func(t *testing.T) {
		service, origin := pullUpdateService(t, []tangled.Patch{
			testPatch("p0", base, head, "did:plc:repo", "feature"),
		})
		_, err := service.UpdatePullRound(t.Context(), app.UpdatePullRoundInput{
			Target: migrationTarget(),
			Rkey:   "3m2zq4c6pmk2a",
			Base:   base,
			Head:   base,
		})
		if err == nil || !strings.Contains(err.Error(), "no commits to propose") {
			t.Fatalf("err = %v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected writes: %v", origin.procedureMethods)
		}
	})

	t.Run("rejects empty formatPatch response for distinct commits", func(t *testing.T) {
		service, origin := pullUpdateService(t, []tangled.Patch{
			testPatch("p0", base, head, "did:plc:repo", "feature"),
		})
		view := service.Appview.(testAppview)
		view.formatBodySet = true
		view.formatBody = nil
		service.Appview = view

		_, err := service.UpdatePullRound(t.Context(), app.UpdatePullRoundInput{
			Target: migrationTarget(),
			Rkey:   "3m2zq4c6pmk2a",
			Base:   strings.Repeat("c", 40),
			Head:   strings.Repeat("d", 40),
		})
		if err == nil || !strings.Contains(err.Error(), "no commits to propose") {
			t.Fatalf("err = %v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected writes: %v", origin.procedureMethods)
		}
	})

	t.Run("explains mirror lag on getMergeBase RevisionNotFound", func(t *testing.T) {
		service, origin := pullUpdateService(t, []tangled.Patch{
			testPatch("p0", base, head, "did:plc:repo", "feature"),
		})
		view := service.Appview.(testAppview)
		view.mergeBaseErr = &atclient.APIError{StatusCode: 404, Name: "RevisionNotFound"}
		service.Appview = view
		_, err := service.UpdatePullRound(t.Context(), app.UpdatePullRoundInput{
			Target: migrationTarget(),
			Rkey:   "3m2zq4c6pmk2a",
			Head:   strings.Repeat("d", 40),
		})
		if err == nil || !strings.Contains(err.Error(), "mirror has not caught up") {
			t.Fatalf("err = %v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected writes: %v", origin.procedureMethods)
		}
	})
}

func TestUpdatePullRoundViaKnotUsesKnotPatchListForAfter(t *testing.T) {
	service, origin := pullUpdateService(t, nil)
	if err := service.SetReadVia("knot"); err != nil {
		t.Fatal(err)
	}
	base := strings.Repeat("b", 40)
	head0 := strings.Repeat("1", 40)
	head1 := strings.Repeat("2", 40)
	ticketRec := app.TicketRecord("PR", "", "main")
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.RepoCollection + "/self": {
			URI:   "at://did:plc:repo/" + tangled.RepoCollection + "/self",
			Value: manifestValue(),
		},
		tangled.IssueCollection + "/3m2zq4c6pmk2a": {
			URI:   "at://did:plc:repo/" + tangled.IssueCollection + "/3m2zq4c6pmk2a",
			CID:   cidPointer(),
			Value: ticketRec,
		},
	}
	origin.listRecordsByCollection = map[string][]atproto.RecordItem{
		tangled.PatchCollection: {
			{
				URI: "at://did:plc:repo/" + tangled.PatchCollection + "/p0",
				CID: testCID,
				Value: map[string]any{
					"$type":     tangled.PatchCollection,
					"ticket":    "3m2zq4c6pmk2a",
					"base":      map[string]any{"oid": base},
					"head":      map[string]any{"oid": head0},
					"source":    map[string]any{"repo": "did:plc:repo", "branch": "feature"},
					"createdAt": "2026-10-01T00:00:00Z",
				},
			},
		},
	}
	after := 0
	res, err := service.UpdatePullRound(context.Background(), app.UpdatePullRoundInput{
		Target: backend.Target{RepoDID: "did:plc:repo"},
		Rkey:   "3m2zq4c6pmk2a",
		Base:   base,
		Head:   head1,
		After:  &after,
	})
	if err != nil {
		t.Fatalf("UpdatePullRound() error = %v", err)
	}
	if res.Version != 1 {
		t.Fatalf("Version = %d, want 1", res.Version)
	}
}

func TestUpdatePullRoundConfirmsCreatedPatchVersionAfterConcurrentInsert(t *testing.T) {
	base := strings.Repeat("b", 40)
	head0 := strings.Repeat("1", 40)
	headConcurrent := strings.Repeat("2", 40)
	headOurs := strings.Repeat("3", 40)

	service, origin := pullUpdateService(t, nil)
	calls := 0
	view := service.Appview.(testAppview)
	view.listPatchesHook = func(string) ([]tangled.Patch, error) {
		calls++
		p0 := testPatch("p0", base, head0, "did:plc:repo", "feature")
		if calls == 1 {
			return []tangled.Patch{p0}, nil
		}
		pConcurrent := testPatch("p1", base, headConcurrent, "did:plc:repo", "feature")
		pOurs := testPatch("3m2zq4c6pmk2a", base, headOurs, "did:plc:repo", "feature")
		return []tangled.Patch{p0, pConcurrent, pOurs}, nil
	}
	service.Appview = view

	after := 0
	res, err := service.UpdatePullRound(t.Context(), app.UpdatePullRoundInput{
		Target: migrationTarget(),
		Rkey:   "3m2zq4c6pmk2a",
		Base:   base,
		Head:   headOurs,
		After:  &after,
	})
	if err != nil {
		t.Fatalf("UpdatePullRound() error = %v", err)
	}
	if len(origin.procedureMethods) != 1 || calls != 2 {
		t.Fatalf("writes=%v listCalls=%d", origin.procedureMethods, calls)
	}
	if res.Version != 2 {
		t.Fatalf("Version = %d, want 2 (actual post-write position)", res.Version)
	}
}
