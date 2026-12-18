package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/atproto"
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
		"createdAt":     "2026-10-02T00:00:00Z",
		knotEditorField: "did:plc:alice",
	}
}

func TestParseCommentRef(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		wantRkey   string
		wantTarget *Target
		wantErr    bool
	}{
		{
			name:     "bare record key",
			input:    "3mqpvxpmhny22",
			wantRkey: "3mqpvxpmhny22",
		},
		{
			name:       "AT-URI",
			input:      "at://did:plc:repo/org.tangled.feed.comment/3mqpvxpmhny22",
			wantRkey:   "3mqpvxpmhny22",
			wantTarget: &Target{RepoDID: "did:plc:repo"},
		},
		{
			name:       "issue web URL",
			input:      "https://tangled.org/alice.example/core/issues/42#comment-3mqpvxpmhny22",
			wantRkey:   "3mqpvxpmhny22",
			wantTarget: &Target{Handle: "alice.example", Repo: "core"},
		},
		{
			name:       "pull web URL with leading at-sign",
			input:      "https://tangled.org/@alice.example/core/pulls/7#comment-3mqpvxpmhny22",
			wantRkey:   "3mqpvxpmhny22",
			wantTarget: &Target{Handle: "alice.example", Repo: "core"},
		},
		{
			name:       "pull web URL with latest suffix",
			input:      "https://tangled.org/tangled.org/core/pulls/4938/latest#comment-3mqpvxpmhny22",
			wantRkey:   "3mqpvxpmhny22",
			wantTarget: &Target{Handle: "tangled.org", Repo: "core"},
		},
		{name: "empty", input: "   ", wantErr: true},
		{name: "wrong collection AT-URI", input: "at://did:plc:repo/org.tangled.track.ticket/42", wantErr: true},
		{name: "handle authority AT-URI", input: "at://alice.example/org.tangled.feed.comment/c1", wantErr: true},
		{name: "URL missing fragment", input: "https://tangled.org/alice.example/core/issues/42", wantErr: true},
		{name: "URL wrong path", input: "https://tangled.org/alice.example/core/commits/abc#comment-c1", wantErr: true},
		{name: "invalid rkey with slash", input: "foo/bar", wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := ParseCommentRef(test.input)
			if (err != nil) != test.wantErr {
				t.Fatalf("ParseCommentRef(%q) err = %v, wantErr %v", test.input, err, test.wantErr)
			}
			if test.wantErr {
				return
			}
			if got.Rkey != test.wantRkey {
				t.Fatalf("Rkey = %q, want %q", got.Rkey, test.wantRkey)
			}
			if (got.Target == nil) != (test.wantTarget == nil) {
				t.Fatalf("Target = %+v, want %+v", got.Target, test.wantTarget)
			}
			if got.Target != nil && *got.Target != *test.wantTarget {
				t.Fatalf("Target = %+v, want %+v", *got.Target, *test.wantTarget)
			}
		})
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
		"$type":  commitEmbedType,
		"repo":   "did:plc:repo",
		"commit": map[string]any{"$type": gitOIDType, "oid": commitSHA},
	}
	seedCommentRecord(origin, "c1", record)

	prRaw, err := json.Marshal(ticketRecord("Add feature", "PR body", "main"))
	if err != nil {
		t.Fatal(err)
	}
	view := service.appview.(testAppview)
	view.ticket = &tangled.ListItem{
		URI:    "at://did:plc:repo/" + tangled.IssueCollection + "/7",
		CID:    testCID,
		Value:  prRaw,
		Author: "did:plc:owner",
		State:  "open",
	}
	service.appview = view

	got, err := service.ViewComment(context.Background(), Target{}, "at://did:plc:repo/"+tangled.FeedCommentCollection+"/c1")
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
	seedTicketRecord(origin, "12", ticketRecord("Bug report", "Details", ""))

	got, err := service.ViewComment(context.Background(), Target{RepoDID: "did:plc:repo"}, "c2")
	if err != nil {
		t.Fatalf("ViewComment(--via knot) error = %v", err)
	}
	if got.SubjectKind != "issue" || got.SubjectTitle != "Bug report" || got.Body != "Direct knot read" {
		t.Fatalf("unexpected direct view: %+v", got)
	}

	// Matching web URL with --via knot and explicit repo DID must succeed.
	gotURL, err := service.ViewComment(context.Background(), Target{RepoDID: "did:plc:repo"}, "https://tangled.org/owner.test/example/pulls/12/latest#comment-c2")
	if err != nil {
		t.Fatalf("ViewComment(--via knot matching web URL) error = %v", err)
	}
	if gotURL.Rkey != "c2" {
		t.Fatalf("gotURL = %+v", gotURL)
	}

	// Mismatched web URL with --via knot and explicit repo DID must fail.
	_, err = service.ViewComment(context.Background(), Target{RepoDID: "did:plc:repo"}, "https://tangled.org/owner.test/other/issues/12#comment-c2")
	if err == nil || !strings.Contains(err.Error(), "belongs to repository") {
		t.Fatalf("expected direct web URL mismatch error, got %v", err)
	}

	_, err = service.ViewComment(context.Background(), Target{RepoDID: "did:plc:repo"}, "at://did:plc:other/"+tangled.FeedCommentCollection+"/c2")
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
	result, err := service.EditComment(context.Background(), EditCommentInput{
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
	if _, hasEditor := saved[knotEditorField]; hasEditor {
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
	_, err := service.EditComment(context.Background(), EditCommentInput{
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
	if _, err := service.EditComment(context.Background(), EditCommentInput{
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
	if _, err := service.EditComment(context.Background(), EditCommentInput{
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
	if _, err := service.EditComment(context.Background(), EditCommentInput{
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
	if _, err := service.EditComment(context.Background(), EditCommentInput{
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
		"$type":  markdownMentionUserType,
		"handle": "alice.example",
		"did":    "did:plc:alice",
	}
	recordMention := map[string]any{
		"$type": markdownMentionRecType,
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
	if _, err := service.EditComment(context.Background(), EditCommentInput{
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
	if _, err := service.EditComment(context.Background(), EditCommentInput{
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
	if _, err := service.EditComment(context.Background(), EditCommentInput{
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
	nearLimit := strings.Repeat("a", maxMarkdownTextGraphemes-5)
	if _, err := service.EditComment(context.Background(), EditCommentInput{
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

	if _, err := service.EditComment(context.Background(), EditCommentInput{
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

	if _, err := service.EditComment(context.Background(), EditCommentInput{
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
	seedTicketRecord(origin, "7", ticketRecord("PR", "Body", "main"))

	commitSHA := strings.Repeat("d", 40)
	if _, err := service.EditComment(context.Background(), EditCommentInput{
		Target:   migrationTarget(),
		Comment:  "c1",
		Revision: commitSHA,
	}); err != nil {
		t.Fatalf("EditComment(--revision) error = %v", err)
	}
	saved := origin.procedureInputs[0]["record"].(map[string]any)
	embed := saved["embed"].(map[string]any)
	if embed["$type"] != commitEmbedType || embed["repo"] != "did:plc:repo" {
		t.Fatalf("unexpected embed: %+v", embed)
	}
	if embed["commit"].(map[string]any)["oid"] != commitSHA {
		t.Fatalf("unexpected commit oid: %+v", embed["commit"])
	}

	// Now unpin.
	pinned := baseCommentRecord("7", "Review note")
	pinned["embed"] = embed
	seedCommentRecord(origin, "c1", pinned)
	if _, err := service.EditComment(context.Background(), EditCommentInput{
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
	if _, err := service.EditComment(context.Background(), EditCommentInput{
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
	if _, err := service.EditComment(context.Background(), EditCommentInput{
		Target:  migrationTarget(),
		Comment: "c-other",
		Unpin:   true,
	}); err == nil || !strings.Contains(err.Error(), "non-commit embed") {
		t.Fatalf("expected non-commit embed error on --unpin, got %v", err)
	}
	if _, err := service.EditComment(context.Background(), EditCommentInput{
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
	seedTicketRecord(origin, "12", ticketRecord("Issue", "Body", ""))

	if _, err := service.EditComment(context.Background(), EditCommentInput{
		Target:   migrationTarget(),
		Comment:  "c1",
		Revision: strings.Repeat("e", 40),
	}); err == nil || !strings.Contains(err.Error(), "pull request") {
		t.Fatalf("expected issue pin rejection, got %v", err)
	}

	sameBody := "Issue comment"
	if _, err := service.EditComment(context.Background(), EditCommentInput{
		Target:      migrationTarget(),
		Comment:     "c1",
		Body:        &sameBody,
		ExpectedCID: "bafkreihdwdcefgh4dqkjv67uzcmw7ojee6xedzdetojuzjevtenxquvyku",
	}); err == nil || !strings.Contains(err.Error(), "expected CID") {
		t.Fatalf("expected CID mismatch error, got %v", err)
	}

	// No-op edit skips putRecord.
	res, err := service.EditComment(context.Background(), EditCommentInput{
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
	view := service.appview.(testAppview)
	view.awaitErr = errors.New("NotSettled")
	service.appview = view

	result, err := service.DeleteComment(context.Background(), DeleteCommentInput{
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
	if _, err := service.DeleteComment(context.Background(), DeleteCommentInput{
		Target:      migrationTarget(),
		Comment:     "c1",
		ExpectedCID: "bafkreihdwdcefgh4dqkjv67uzcmw7ojee6xedzdetojuzjevtenxquvyku",
	}); err == nil || !strings.Contains(err.Error(), "expected CID") {
		t.Fatalf("expected CID mismatch error, got %v", err)
	}
}
