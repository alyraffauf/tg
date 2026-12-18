package scenarios

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/tangled"
)

func TestUploadMarkdownImages(t *testing.T) {
	service, _, remote := migrationService(t)
	dir := t.TempDir()
	// DetectContentType recognizes this PNG signature.
	if err := os.WriteFile(filepath.Join(dir, "screen.png"), []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
		t.Fatal(err)
	}
	repo, err := service.ResolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	body := &tangled.Markdown{Type: "org.tangled.markup.markdown", Text: "Before ![screen](screen.png) between ![again](screen.png) after."}
	result, err := service.UploadMarkdownImages(context.Background(), repo, body, dir)
	if err != nil {
		t.Fatal(err)
	}
	if remote.uploadCalls != 1 || len(result.Blobs) != 1 || strings.Count(result.Text, "https://tangled.org/blob/") != 2 || !strings.HasPrefix(result.Text, "Before ![screen](https://") || !strings.HasSuffix(result.Text, ") after.") {
		t.Fatalf("result = %+v", result)
	}
	if body.Text != "Before ![screen](screen.png) between ![again](screen.png) after." {
		t.Fatal("original draft changed")
	}
}

func TestUploadMarkdownImagesUsesConfiguredWebURL(t *testing.T) {
	service, _, remote := migrationService(t)
	if err := service.SetWebURL("https://staging.tangled.example/forge/"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "screen.png"), []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
		t.Fatal(err)
	}
	repo, err := service.ResolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	body := &tangled.Markdown{Type: "org.tangled.markup.markdown", Text: "![screen](screen.png)"}
	result, err := service.UploadMarkdownImages(context.Background(), repo, body, dir)
	if err != nil {
		t.Fatal(err)
	}
	wantPrefix := "![screen](https://staging.tangled.example/forge/blob/did:plc:repo/"
	if remote.uploadCalls != 1 || !strings.HasPrefix(result.Text, wantPrefix) {
		t.Fatalf("result = %+v, want prefix %q", result, wantPrefix)
	}
}

func TestUploadMarkdownImagesEscapesParenthesesInWebURL(t *testing.T) {
	service, _, _ := migrationService(t)
	if err := service.SetWebURL("https://forge.example/team(a)b/"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "screen.png"), []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
		t.Fatal(err)
	}
	repo, err := service.ResolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	body := &tangled.Markdown{Type: "org.tangled.markup.markdown", Text: `![screen](screen.png "saved title")`}
	result, err := service.UploadMarkdownImages(context.Background(), repo, body, dir)
	if err != nil {
		t.Fatal(err)
	}

	doc := goldmark.DefaultParser().Parse(text.NewReader([]byte(result.Text)))
	var images []*ast.Image
	if err = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			if img, ok := n.(*ast.Image); ok {
				images = append(images, img)
			}
		}
		return ast.WalkContinue, nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(images) != 1 {
		t.Fatalf("parsed %d images from %q, want 1", len(images), result.Text)
	}
	wantPrefix := "https://forge.example/team%28a%29b/blob/did:plc:repo/"
	if got := string(images[0].Destination); !strings.HasPrefix(got, wantPrefix) {
		t.Fatalf("destination = %q, want prefix %q (markdown = %q)", got, wantPrefix, result.Text)
	}
	if got := string(images[0].Title); got != "saved title" {
		t.Fatalf("title = %q, want %q (markdown = %q)", got, "saved title", result.Text)
	}
}

func TestMarkdownImageValidationPrecedesUploadsAndTicketCreation(t *testing.T) {
	service, _, remote := migrationService(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "screen.png"), []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := service.CreateIssue(context.Background(), migrationTarget(), "Title", "![ok](screen.png) ![missing](missing.png)", dir)
	if err == nil {
		t.Fatal("expected missing image error")
	}
	if remote.uploadCalls != 0 || len(remote.procedureMethods) != 0 {
		t.Fatal("validation failure performed writes")
	}
}

func TestCreateTicketsIncludeUploadedMarkdownImages(t *testing.T) {
	for _, pull := range []bool{false, true} {
		t.Run(map[bool]string{false: "issue", true: "pull"}[pull], func(t *testing.T) {
			service, _, remote := migrationService(t)
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "image.png"), []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
				t.Fatal(err)
			}
			body := "Text ![image](image.png) text"
			var err error
			if pull {
				_, err = service.CreatePull(context.Background(), app.CreatePullInput{Target: migrationTarget(), Title: "Title", Body: body, ImageDir: dir})
			} else {
				_, err = service.CreateIssue(context.Background(), migrationTarget(), "Title", body, dir)
			}
			if err != nil {
				t.Fatal(err)
			}
			record := remote.procedureInputs[0]["record"].(map[string]any)
			markup := record["body"].(map[string]any)
			if !strings.Contains(markup["text"].(string), "https://tangled.org/blob/") || len(markup["blobs"].([]any)) != 1 {
				t.Fatalf("body = %+v", markup)
			}
		})
	}
}

func TestImageUploadFailureDoesNotCreateTicket(t *testing.T) {
	service, _, remote := migrationService(t)
	remote.uploadErr = errors.New("upload unavailable")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "image.png"), []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := service.CreateIssue(context.Background(), migrationTarget(), "Title", "![image](image.png)", dir)
	if !errors.Is(err, remote.uploadErr) {
		t.Fatalf("error = %v", err)
	}
	if len(remote.procedureMethods) != 0 {
		t.Fatal("upload failure created a ticket")
	}
}

func TestMarkdownImagesVerifyOwnershipBeforeUploading(t *testing.T) {
	service, pds, remote := migrationService(t)
	repo, err := service.ResolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	pds.claims = map[string]string{"example": "did:plc:someoneelse"}
	dir := t.TempDir()
	if err = os.WriteFile(filepath.Join(dir, "image.png"), []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = service.UploadMarkdownImages(context.Background(), repo, &tangled.Markdown{Text: "![x](image.png)"}, dir)
	if err == nil {
		t.Fatal("accepted invalid ownership claim")
	}
	if remote.uploadCalls != 0 {
		t.Fatal("uploaded before verifying ownership")
	}
}

const (
	testMediaCID1 = "bafkreigh2akiscaildcqabsyg3dfr6chu3fgpregiymsck7e7aqa4s52zy"
	testMediaCID2 = "bafkreibme22gw2h7y2h7tg2fhqotaqjucnbc24deqo72b6mkl2egezxhvy"
	testMediaCID3 = "bafkreihdwdcefgh4dqkjv67uzcmw7ojee6xedzdetojuzjevtenxquvyku"
)

var (
	testPNGBytes = []byte("\x89PNG\r\n\x1a\nimage-data")
	// Valid 24-byte ISO BMFF ftyp box followed by a 12-byte mdat box.
	testMP4Bytes = []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom\x00\x00\x00\x0cmdat\x00\x00\x00\x00")
)

func TestDetectMediaType(t *testing.T) {
	valid := []struct {
		name     string
		data     []byte
		wantKind app.MediaKind
		wantMime string
	}{
		{name: "png", data: testPNGBytes, wantKind: app.MediaImage, wantMime: "image/png"},
		{name: "jpeg", data: []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00}, wantKind: app.MediaImage, wantMime: "image/jpeg"},
		{name: "gif", data: []byte("GIF89a\x01\x00"), wantKind: app.MediaImage, wantMime: "image/gif"},
		{name: "webp", data: []byte("RIFF\x01\x02\x03\x04WEBP"), wantKind: app.MediaImage, wantMime: "image/webp"},
		{name: "bmp", data: []byte{'B', 'M', 1, 2, 3, 4}, wantKind: app.MediaImage, wantMime: "image/bmp"},
		{name: "svg", data: []byte("  <svg xmlns=\"http://www.w3.org/2000/svg\"/>"), wantKind: app.MediaImage, wantMime: "image/svg+xml"},
		{name: "svg with bom and xml decl", data: []byte("\xEF\xBB\xBF<?xml version=\"1.0\"?><svg/>"), wantKind: app.MediaImage, wantMime: "image/svg+xml"},
		{name: "avif", data: []byte("\x00\x00\x00\x14ftypmif1\x00\x00\x00\x00avif"), wantKind: app.MediaImage, wantMime: "image/avif"},
		{name: "heic", data: []byte("\x00\x00\x00\x10ftypheic\x00\x00\x00\x00"), wantKind: app.MediaImage, wantMime: "image/heic"},
		{name: "heif", data: []byte("\x00\x00\x00\x10ftypmif1\x00\x00\x00\x00"), wantKind: app.MediaImage, wantMime: "image/heif"},
		{name: "mp4 isom", data: []byte("\x00\x00\x00\x10ftypisom\x00\x00\x00\x00"), wantKind: app.MediaVideo, wantMime: "video/mp4"},
		{name: "mp4 mp42", data: testMP4Bytes, wantKind: app.MediaVideo, wantMime: "video/mp4"},
		{name: "mp4 iso5", data: []byte("\x00\x00\x00\x10ftypiso5\x00\x00\x00\x00"), wantKind: app.MediaVideo, wantMime: "video/mp4"},
		{name: "mp4 extended 64-bit box", data: []byte("\x00\x00\x00\x01ftyp\x00\x00\x00\x00\x00\x00\x00\x18mp42\x00\x00\x00\x00"), wantKind: app.MediaVideo, wantMime: "video/mp4"},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			kind, mimeType, err := app.DetectMediaType(tc.data)
			if err != nil {
				t.Fatalf("detectMediaType() error = %v", err)
			}
			if kind != tc.wantKind || mimeType != tc.wantMime {
				t.Fatalf("detectMediaType() = (%v, %q), want (%v, %q)", kind, mimeType, tc.wantKind, tc.wantMime)
			}
		})
	}

	invalid := []struct {
		name string
		data []byte
	}{
		{name: "empty", data: nil},
		{name: "plain text", data: []byte("plain words")},
		{name: "pdf", data: []byte("%PDF-1.7\n")},
		{name: "html", data: []byte("<html><body>nope</body></html>")},
		{name: "truncated mp4", data: []byte("\x00\x00\x00\x10ftypisom\x00\x00")},
		{name: "truncated declared ftyp box", data: []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42")},
		{name: "truncated extended ftyp box", data: []byte("\x00\x00\x00\x01ftyp\x00\x00\x00\x00\x00\x00\x00\x20mp42\x00\x00\x00\x00")},
		{name: "unknown bmff brand", data: []byte("\x00\x00\x00\x10ftypqt  \x00\x00\x00\x00")},
	}
	for _, tc := range invalid {
		t.Run("reject-"+tc.name, func(t *testing.T) {
			if _, _, err := app.DetectMediaType(tc.data); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestReadMarkdownMediaLimitsAndVideoPolicy(t *testing.T) {
	dir := t.TempDir()
	mp4Path := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(mp4Path, testMP4Bytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := app.ReadMarkdownMedia(mp4Path, false); err == nil || !strings.Contains(err.Error(), "--attach") {
		t.Fatalf("automatic video error = %v, want hint to use --attach", err)
	}
	media, err := app.ReadMarkdownMedia(mp4Path, true)
	if err != nil {
		t.Fatalf("readMarkdownMedia(mp4, true) error = %v", err)
	}
	if media.Kind != app.MediaVideo || media.MimeType != "video/mp4" {
		t.Fatalf("media = %+v", media)
	}

	// MP4 larger than image cap (1MB) but within video cap (5MB) must succeed.
	largeMP4 := make([]byte, app.MaxMarkdownImageBytes+1024)
	copy(largeMP4, testMP4Bytes)
	largeMP4Path := filepath.Join(dir, "large.mp4")
	if err := os.WriteFile(largeMP4Path, largeMP4, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := app.ReadMarkdownMedia(largeMP4Path, true); err != nil {
		t.Fatalf("readMarkdownMedia(1MB+ mp4) error = %v", err)
	}

	// Oversized image (> 1MB) fails even when explicit attachments allow video.
	oversizedPNG := make([]byte, app.MaxMarkdownImageBytes+1)
	copy(oversizedPNG, testPNGBytes)
	oversizedPNGPath := filepath.Join(dir, "big.png")
	if err := os.WriteFile(oversizedPNGPath, oversizedPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := app.ReadMarkdownMedia(oversizedPNGPath, true); err == nil || !strings.Contains(err.Error(), "image exceeds") {
		t.Fatalf("oversized image error = %v", err)
	}

	// Oversized video (> 5MB) fails.
	oversizedMP4 := make([]byte, app.MaxMarkdownVideoBytes+1)
	copy(oversizedMP4, testMP4Bytes)
	oversizedMP4Path := filepath.Join(dir, "huge.mp4")
	if err := os.WriteFile(oversizedMP4Path, oversizedMP4, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := app.ReadMarkdownMedia(oversizedMP4Path, true); err == nil || !strings.Contains(err.Error(), "video exceeds") {
		t.Fatalf("oversized video error = %v", err)
	}
}

func TestUploadMarkdownMediaExplicitAndAutomatic(t *testing.T) {
	service, _, remote := migrationService(t)
	remote.uploadCIDs = []string{testMediaCID1, testMediaCID2, testMediaCID3}
	dir := t.TempDir()
	autoPath := filepath.Join(dir, "auto.png")
	shotPath := filepath.Join(dir, "shot [1].png")
	clipPath := filepath.Join(dir, "clip.mp4")
	for path, content := range map[string][]byte{
		autoPath: testPNGBytes,
		shotPath: append(bytes.Clone(testPNGBytes), '2'),
		clipPath: testMP4Bytes,
	} {
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	repo, err := service.ResolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}

	body := &tangled.Markdown{
		Type: "org.tangled.markup.markdown",
		Text: "Auto ![auto](auto.png) and inline ![walkthrough][v] plus code `![](clip.mp4)`.\n\n[v]: clip.mp4",
	}
	result, err := service.UploadMarkdownMedia(context.Background(), repo, body, app.MarkdownMediaOptions{
		ImageDir:    dir,
		Attachments: []string{clipPath, shotPath, clipPath},
		AutoImages:  true,
	})
	if err != nil {
		t.Fatalf("uploadMarkdownMedia() error = %v", err)
	}
	if remote.uploadCalls != 3 {
		t.Fatalf("uploadCalls = %d, want 3", remote.uploadCalls)
	}
	wantText := "Auto ![auto](https://tangled.org/blob/did:plc:repo/" + testMediaCID1 + ")" +
		" and inline <video src=\"https://tangled.org/blob/did:plc:repo/" + testMediaCID2 + "\" controls></video>" +
		" plus code `![](clip.mp4)`.\n\n[v]: clip.mp4\n\n" +
		`![shot \[1\].png](https://tangled.org/blob/did:plc:repo/` + testMediaCID3 + ")"
	if result.Text != wantText {
		t.Fatalf("text =\n%q\nwant:\n%q", result.Text, wantText)
	}
	if len(result.Blobs) != 3 {
		t.Fatalf("blobs = %+v, want 3", result.Blobs)
	}
	if result.Blobs[0].Type != tangled.ImageEmbedType || result.Blobs[1].Type != tangled.VideoEmbedType || result.Blobs[2].Type != tangled.ImageEmbedType {
		t.Fatalf("blob types = %+v", result.Blobs)
	}
}

func TestUploadMarkdownMediaEmptyBodyAndNestedVideoAlt(t *testing.T) {
	service, _, remote := migrationService(t)
	remote.uploadCIDs = []string{testMediaCID1, testMediaCID2}
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "shot.png")
	vidPath := filepath.Join(dir, "demo.mp4")
	if err := os.WriteFile(imgPath, testPNGBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vidPath, testMP4Bytes, 0o600); err != nil {
		t.Fatal(err)
	}
	repo, err := service.ResolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}

	// Empty body appends attachments cleanly without leading blank lines.
	emptyRes, err := service.UploadMarkdownMedia(context.Background(), repo, nil, app.MarkdownMediaOptions{
		Attachments: []string{imgPath, vidPath},
		AutoImages:  true,
	})
	if err != nil {
		t.Fatalf("empty body upload error = %v", err)
	}
	wantEmpty := "![shot.png](https://tangled.org/blob/did:plc:repo/" + testMediaCID1 + ")\n\n" +
		`<video src="https://tangled.org/blob/did:plc:repo/` + testMediaCID2 + `" controls></video>`
	if emptyRes.Text != wantEmpty {
		t.Fatalf("empty body text = %q, want %q", emptyRes.Text, wantEmpty)
	}

	// Image nested inside an attached video's alt text is dropped cleanly without uploading missing inner image.
	remote.uploadCalls = 0
	remote.uploadCIDs = []string{testMediaCID2}
	nested, err := service.UploadMarkdownMedia(context.Background(), repo, &tangled.Markdown{
		Type: "org.tangled.markup.markdown",
		Text: "Before ![outer ![inner](missing.png)](demo.mp4) after",
	}, app.MarkdownMediaOptions{
		ImageDir:    dir,
		Attachments: []string{vidPath},
		AutoImages:  true,
	})
	if err != nil {
		t.Fatalf("nested video alt error = %v", err)
	}
	wantNested := `Before <video src="https://tangled.org/blob/did:plc:repo/` + testMediaCID2 + `" controls></video> after`
	if nested.Text != wantNested || remote.uploadCalls != 1 {
		t.Fatalf("nested = %q (uploads=%d), want %q", nested.Text, remote.uploadCalls, wantNested)
	}
}

func TestCreateIssueAndPullWithImageAndVideoAttachments(t *testing.T) {
	for _, pull := range []bool{false, true} {
		t.Run(map[bool]string{false: "issue", true: "pull"}[pull], func(t *testing.T) {
			service, _, remote := migrationService(t)
			remote.uploadCIDs = []string{testMediaCID1, testMediaCID2}
			dir := t.TempDir()
			imgPath := filepath.Join(dir, "before.png")
			vidPath := filepath.Join(dir, "demo.mp4")
			if err := os.WriteFile(imgPath, testPNGBytes, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(vidPath, testMP4Bytes, 0o600); err != nil {
				t.Fatal(err)
			}
			body := "See ![before](before.png) and ![demo](demo.mp4)"
			var err error
			if pull {
				_, err = service.CreatePull(context.Background(), app.CreatePullInput{
					Target:      migrationTarget(),
					Title:       "PR with media",
					Body:        body,
					ImageDir:    dir,
					Attachments: []string{vidPath},
				})
			} else {
				_, err = service.CreateIssueWithInput(context.Background(), app.CreateIssueInput{
					Target:      migrationTarget(),
					Title:       "Issue with media",
					Body:        body,
					ImageDir:    dir,
					Attachments: []string{vidPath},
				})
			}
			if err != nil {
				t.Fatalf("create error = %v", err)
			}
			record := remote.procedureInputs[0]["record"].(map[string]any)
			markup := record["body"].(map[string]any)
			text := markup["text"].(string)
			if !strings.Contains(text, "![before](https://tangled.org/blob/did:plc:repo/"+testMediaCID1+")") {
				t.Fatalf("missing image link in %q", text)
			}
			if !strings.Contains(text, `<video src="https://tangled.org/blob/did:plc:repo/`+testMediaCID2+`" controls></video>`) {
				t.Fatalf("missing video player in %q", text)
			}
			blobs := markup["blobs"].([]any)
			if len(blobs) != 2 {
				t.Fatalf("blobs = %#v, want 2", blobs)
			}
			wantMimes := []string{"image/png", "video/mp4"}
			if !reflect.DeepEqual(remote.uploadMimes, wantMimes) {
				t.Fatalf("uploadMimes = %v, want %v", remote.uploadMimes, wantMimes)
			}
		})
	}
}

func TestEditIssueAndPullWithAttachmentsPreservesExistingBlobs(t *testing.T) {
	for _, pull := range []bool{false, true} {
		t.Run(map[bool]string{false: "issue", true: "pull"}[pull], func(t *testing.T) {
			service, _, remote := migrationService(t)
			remote.uploadCIDs = []string{testMediaCID2}
			dir := t.TempDir()
			vidPath := filepath.Join(dir, "repro.mp4")
			if err := os.WriteFile(vidPath, testMP4Bytes, 0o600); err != nil {
				t.Fatal(err)
			}

			cidVal := syntax.CID(testCID)
			ticket := map[string]any{
				"$type":     tangled.IssueCollection,
				"title":     map[string]any{"$type": "org.tangled.markup.markdown#inline", "text": "Title"},
				"state":     "open",
				"createdAt": "2026-01-01T00:00:00Z",
				"body": map[string]any{
					"$type": "org.tangled.markup.markdown",
					// Includes an unrelated local-looking link that must NOT fail attach-only edits.
					"text": "Existing ![old](https://tangled.org/blob/did:plc:repo/" + testMediaCID1 + ") and ![unrelated](missing.png)",
					"blobs": []any{
						map[string]any{
							"$type": tangled.ImageEmbedType,
							"image": map[string]any{
								"$type":    "blob",
								"ref":      map[string]any{"$link": testMediaCID1},
								"mimeType": "image/png",
								"size":     len(testPNGBytes),
							},
						},
					},
				},
			}
			if pull {
				ticket["targetBranch"] = "main"
			}
			remote.records = map[string]*atproto.GetRecordOutput{
				tangled.IssueCollection + "/ticket": {
					URI:   "at://did:plc:repo/" + tangled.IssueCollection + "/ticket",
					CID:   &cidVal,
					Value: ticket,
				},
			}

			editInput := app.EditTicketInput{
				Target:      migrationTarget(),
				Rkey:        "ticket",
				Attachments: []string{vidPath},
			}
			var err error
			if pull {
				_, err = service.EditPull(context.Background(), editInput)
			} else {
				_, err = service.EditIssue(context.Background(), editInput)
			}
			if err != nil {
				t.Fatalf("edit error = %v", err)
			}
			written := remote.procedureInputs[0]["record"].(map[string]any)
			markup := written["body"].(map[string]any)
			text := markup["text"].(string)
			if !strings.HasSuffix(text, "\n\n"+`<video src="https://tangled.org/blob/did:plc:repo/`+testMediaCID2+`" controls></video>`) {
				t.Fatalf("text = %q", text)
			}
			blobs := markup["blobs"].([]any)
			if len(blobs) != 2 {
				t.Fatalf("blobs = %#v, want 2 (existing image + new video)", blobs)
			}
		})
	}
}

func TestEditIssueReplacesBodyDropsUnreferencedBlobsAndValidatesBeforeUpload(t *testing.T) {
	service, _, remote := migrationService(t)
	remote.uploadCIDs = []string{testMediaCID2}
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "new.png")
	if err := os.WriteFile(imgPath, testPNGBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	cidVal := syntax.CID(testCID)
	remote.records = map[string]*atproto.GetRecordOutput{
		tangled.IssueCollection + "/ticket": {
			URI: "at://did:plc:repo/" + tangled.IssueCollection + "/ticket",
			CID: &cidVal,
			Value: map[string]any{
				"$type":     tangled.IssueCollection,
				"title":     map[string]any{"$type": "org.tangled.markup.markdown#inline", "text": "Title"},
				"state":     "open",
				"createdAt": "2026-01-01T00:00:00Z",
				"body": map[string]any{
					"$type": "org.tangled.markup.markdown",
					"text":  "Old ![old](https://tangled.org/blob/did:plc:repo/" + testMediaCID1 + ")",
					"blobs": []any{
						map[string]any{
							"$type": tangled.ImageEmbedType,
							"image": map[string]any{
								"$type":    "blob",
								"ref":      map[string]any{"$link": testMediaCID1},
								"mimeType": "image/png",
								"size":     len(testPNGBytes),
							},
						},
					},
				},
			},
		},
	}

	// Mismatched expected CID must reject before uploading any blobs.
	_, err := service.EditIssue(context.Background(), app.EditTicketInput{
		Target:      migrationTarget(),
		Rkey:        "ticket",
		Attachments: []string{imgPath},
		ExpectedCID: testMediaCID3,
	})
	if err == nil {
		t.Fatal("expected CID mismatch error")
	}
	if remote.uploadCalls != 0 {
		t.Fatalf("uploaded %d blobs despite CID mismatch", remote.uploadCalls)
	}

	// Replacing body with an automatic Markdown image drops the unreferenced old blob.
	newBody := "Replaced ![fresh](new.png)"
	_, err = service.EditIssue(context.Background(), app.EditTicketInput{
		Target:   migrationTarget(),
		Rkey:     "ticket",
		Body:     &newBody,
		ImageDir: dir,
	})
	if err != nil {
		t.Fatalf("EditIssue() error = %v", err)
	}
	written := remote.procedureInputs[0]["record"].(map[string]any)
	markup := written["body"].(map[string]any)
	blobs := markup["blobs"].([]any)
	if len(blobs) != 1 {
		t.Fatalf("blobs = %#v, want 1 (old blob dropped)", blobs)
	}
	if strings.Contains(markup["text"].(string), testMediaCID1) || !strings.Contains(markup["text"].(string), testMediaCID2) {
		t.Fatalf("text = %q", markup["text"])
	}
}

func TestCommentAndReplyWithImageAndVideoAttachments(t *testing.T) {
	for _, pull := range []bool{false, true} {
		t.Run(map[bool]string{false: "issue", true: "pull"}[pull], func(t *testing.T) {
			service, _, remote := migrationService(t)
			remote.uploadCIDs = []string{testMediaCID1, testMediaCID2}
			view := service.Appview.(testAppview)
			parentURI := "at://did:plc:repo/org.tangled.feed.comment/parent1"
			ticketURI := "at://did:plc:repo/" + tangled.IssueCollection + "/3m2zq4c6pmk2a"
			item := listedTicket(t, "3m2zq4c6pmk2a")
			item.URI = ticketURI
			item.CID = testCID
			if pull {
				item.Value = json.RawMessage(`{"$type":"org.tangled.track.ticket","title":"PR","state":"open","targetBranch":"main","createdAt":"2026-01-01T00:00:00Z"}`)
			}
			view.ticket = &item
			view.comments = []tangled.CommentView{{
				URI:     parentURI,
				CID:     testCID,
				Subject: tangled.StrongRef{URI: ticketURI, CID: testCID},
			}}
			service.Appview = view

			dir := t.TempDir()
			imgPath := filepath.Join(dir, "shot.png")
			vidPath := filepath.Join(dir, "clip.mp4")
			if err := os.WriteFile(imgPath, testPNGBytes, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(vidPath, testMP4Bytes, 0o600); err != nil {
				t.Fatal(err)
			}

			// Invalid replyTo must fail BEFORE uploading any blobs.
			badOpts := app.CommentOptions{ReplyTo: "nonexistent", Attachments: []string{vidPath}}
			var err error
			if pull {
				_, err = service.CommentPull(context.Background(), migrationTarget(), "3m2zq4c6pmk2a", "", badOpts)
			} else {
				_, err = service.CommentIssue(context.Background(), migrationTarget(), "3m2zq4c6pmk2a", "", badOpts)
			}
			if err == nil {
				t.Fatal("expected missing parent comment error")
			}
			if remote.uploadCalls != 0 {
				t.Fatalf("uploaded %d blobs before replyTo validation", remote.uploadCalls)
			}

			// Attachment-only reply (empty text body, explicit image + video).
			opts := app.CommentOptions{ReplyTo: "parent1", Attachments: []string{imgPath, vidPath}}
			if pull {
				_, err = service.CommentPull(context.Background(), migrationTarget(), "3m2zq4c6pmk2a", "", opts)
			} else {
				_, err = service.CommentIssue(context.Background(), migrationTarget(), "3m2zq4c6pmk2a", "", opts)
			}
			if err != nil {
				t.Fatalf("reply with attachments error = %v", err)
			}
			record := remote.procedureInputs[0]["record"].(map[string]any)
			if record["replyTo"] == nil {
				t.Fatalf("missing replyTo on %#v", record)
			}
			markup := record["body"].(map[string]any)
			wantText := "![shot.png](https://tangled.org/blob/did:plc:repo/" + testMediaCID1 + ")\n\n" +
				`<video src="https://tangled.org/blob/did:plc:repo/` + testMediaCID2 + `" controls></video>`
			if markup["text"] != wantText {
				t.Fatalf("comment text = %q, want %q", markup["text"], wantText)
			}
			if len(markup["blobs"].([]any)) != 2 {
				t.Fatalf("comment blobs = %#v", markup["blobs"])
			}

			// Automatic Markdown image in comment body works without --attach.
			remote.uploadCalls = 0
			remote.uploadCIDs = []string{testMediaCID3}
			autoOpts := app.CommentOptions{ImageDir: dir}
			if pull {
				_, err = service.CommentPull(context.Background(), migrationTarget(), "3m2zq4c6pmk2a", "See ![shot](shot.png)", autoOpts)
			} else {
				_, err = service.CommentIssue(context.Background(), migrationTarget(), "3m2zq4c6pmk2a", "See ![shot](shot.png)", autoOpts)
			}
			if err != nil {
				t.Fatalf("comment with auto image error = %v", err)
			}
			autoRecord := remote.procedureInputs[1]["record"].(map[string]any)
			autoMarkup := autoRecord["body"].(map[string]any)
			if !strings.Contains(autoMarkup["text"].(string), testMediaCID3) || len(autoMarkup["blobs"].([]any)) != 1 {
				t.Fatalf("auto comment body = %#v", autoMarkup)
			}
		})
	}
}

func TestAttachmentValidationRejectsEmptyPathAndDoesNotWrite(t *testing.T) {
	service, _, remote := migrationService(t)
	_, err := service.CreateIssueWithInput(context.Background(), app.CreateIssueInput{
		Target:      migrationTarget(),
		Title:       "Title",
		Attachments: []string{" "},
	})
	if err == nil || !strings.Contains(err.Error(), "attachment path must not be empty") {
		t.Fatalf("error = %v", err)
	}
	if remote.uploadCalls != 0 || len(remote.procedureMethods) != 0 {
		t.Fatal("invalid attachment performed writes")
	}

	dir := t.TempDir()
	okPath := filepath.Join(dir, "ok.png")
	badPath := filepath.Join(dir, "notes.txt")
	if err = os.WriteFile(okPath, testPNGBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(badPath, []byte("not media"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = service.CreateIssueWithInput(context.Background(), app.CreateIssueInput{
		Target:      migrationTarget(),
		Title:       "Title",
		Attachments: []string{okPath, badPath},
	})
	if err == nil {
		t.Fatal("expected error for non-media attachment")
	}
	if remote.uploadCalls != 0 || len(remote.procedureMethods) != 0 {
		t.Fatal("validation failure performed uploads or writes")
	}
}

func TestUploadMarkdownMediaBodyFileMatchesCWDAttachment(t *testing.T) {
	service, _, remote := migrationService(t)
	remote.uploadCIDs = []string{testMediaCID1}
	root := t.TempDir()
	notesDir := filepath.Join(root, "notes")
	if err := os.Mkdir(notesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	clipPath := filepath.Join(root, "clip.mp4")
	if err := os.WriteFile(clipPath, testMP4Bytes, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	repo, err := service.ResolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.UploadMarkdownMedia(context.Background(), repo, &tangled.Markdown{
		Type: "org.tangled.markup.markdown",
		Text: "Watch ![demo](clip.mp4)",
	}, app.MarkdownMediaOptions{
		ImageDir:    notesDir,
		Attachments: []string{"clip.mp4"},
		AutoImages:  true,
	})
	if err != nil {
		t.Fatalf("uploadMarkdownMedia() error = %v", err)
	}
	want := `Watch <video src="https://tangled.org/blob/did:plc:repo/` + testMediaCID1 + `" controls></video>`
	if result.Text != want {
		t.Fatalf("text = %q, want %q", result.Text, want)
	}
}

func TestUploadMarkdownMediaDeduplicatesIdenticalContentCIDs(t *testing.T) {
	service, _, remote := migrationService(t)
	// Both distinct files return the same CID (identical content).
	remote.uploadCIDs = []string{testMediaCID1, testMediaCID1}
	dir := t.TempDir()
	first := filepath.Join(dir, "a.png")
	second := filepath.Join(dir, "b.png")
	if err := os.WriteFile(first, testPNGBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, testPNGBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	repo, err := service.ResolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.UploadMarkdownMedia(context.Background(), repo, nil, app.MarkdownMediaOptions{
		Attachments: []string{first, second},
		AutoImages:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Blobs) != 1 {
		t.Fatalf("blobs = %+v, want 1 deduplicated blob", result.Blobs)
	}
	if !strings.Contains(result.Text, "![a.png](") || !strings.Contains(result.Text, "![b.png](") {
		t.Fatalf("text = %q", result.Text)
	}
}

func TestUploadMarkdownMediaRejectsMismatchedServerMimeType(t *testing.T) {
	service, _, _ := migrationService(t)
	dir := t.TempDir()
	vidPath := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(vidPath, testMP4Bytes, 0o600); err != nil {
		t.Fatal(err)
	}
	repo, err := service.ResolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	badKnot := &mismatchMimeKnot{mimeType: "image/png"}
	service.Knot = &testKnotFactory{client: badKnot}
	_, err = service.UploadMarkdownMedia(context.Background(), repo, nil, app.MarkdownMediaOptions{
		Attachments: []string{vidPath},
		AutoImages:  true,
	})
	if err == nil || !strings.Contains(err.Error(), "inconsistent blob metadata") {
		t.Fatalf("error = %v, want inconsistent blob metadata", err)
	}
}

type mismatchMimeKnot struct {
	testKnot

	mimeType string
}

func (k *mismatchMimeKnot) UploadBlob(_ context.Context, data []byte, _ string) (*atproto.Blob, error) {
	if k.uploadErr != nil {
		return nil, k.uploadErr
	}
	return &atproto.Blob{
		Type:     "blob",
		Ref:      map[string]string{"$link": testMediaCID1},
		MimeType: k.mimeType,
		Size:     int64(len(data)),
	}, nil
}

func TestUploadMarkdownMediaFailsWhenUploadErrors(t *testing.T) {
	service, _, remote := migrationService(t)
	remote.uploadErr = errors.New("knot offline")
	dir := t.TempDir()
	vidPath := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(vidPath, testMP4Bytes, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := service.CreateIssueWithInput(context.Background(), app.CreateIssueInput{
		Target:      migrationTarget(),
		Title:       "Title",
		Attachments: []string{vidPath},
	})
	if !errors.Is(err, remote.uploadErr) {
		t.Fatalf("error = %v", err)
	}
	if len(remote.procedureMethods) != 0 {
		t.Fatal("upload error still created record")
	}
}

func TestUploadMarkdownMediaSymlinkParentTraversal(t *testing.T) {
	root := t.TempDir()
	cwd := filepath.Join(root, "work")
	other := filepath.Join(root, "other")
	sub := filepath.Join(other, "subdir")
	for _, dir := range []string{cwd, sub} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	wrongPNG := append(bytes.Clone(testPNGBytes), []byte("-wrong-cwd")...)
	rightPNG := append(bytes.Clone(testPNGBytes), []byte("-right-other-dir")...)
	if err := os.WriteFile(filepath.Join(cwd, "shot.png"), wrongPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "shot.png"), rightPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "only-cwd.png"), wrongPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sub, filepath.Join(cwd, "link")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	t.Chdir(cwd)

	service, _, remote := migrationService(t)
	remote.uploadCIDs = []string{testMediaCID1}
	repo, err := service.ResolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	res, err := service.UploadMarkdownMedia(context.Background(), repo, nil, app.MarkdownMediaOptions{
		Attachments: []string{"link/../shot.png"},
		AutoImages:  true,
	})
	if err != nil {
		t.Fatalf("symlink attachment upload error = %v", err)
	}
	if len(res.Blobs) != 1 || res.Blobs[0].Image.Size != int64(len(rightPNG)) {
		t.Fatalf("uploaded blob size = %+v, want %d (from symlink target parent, not CWD)", res.Blobs, len(rightPNG))
	}

	// Missing file via symlink/../only-cwd.png must fail rather than silently reading ./only-cwd.png.
	remote.uploadCalls = 0
	_, err = service.UploadMarkdownMedia(context.Background(), repo, nil, app.MarkdownMediaOptions{
		Attachments: []string{"link/../only-cwd.png"},
		AutoImages:  true,
	})
	if err == nil {
		t.Fatal("expected error for missing file through symlink parent traversal")
	}
	if remote.uploadCalls != 0 {
		t.Fatalf("uploaded %d blobs on missing symlink target", remote.uploadCalls)
	}
}

func TestUploadMarkdownMediaVideoNestedInsideImageAlt(t *testing.T) {
	dir := t.TempDir()
	outerPath := filepath.Join(dir, "outer.png")
	clipPath := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(outerPath, testPNGBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(clipPath, testMP4Bytes, 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("local outer image", func(t *testing.T) {
		service, _, remote := migrationService(t)
		remote.uploadCIDs = []string{testMediaCID1, testMediaCID2}
		repo, err := service.ResolveRepo(context.Background(), migrationTarget())
		if err != nil {
			t.Fatal(err)
		}
		res, err := service.UploadMarkdownMedia(context.Background(), repo, &tangled.Markdown{
			Type: "org.tangled.markup.markdown",
			Text: "![Outer ![clip](clip.mp4)](outer.png)",
		}, app.MarkdownMediaOptions{
			ImageDir:    dir,
			Attachments: []string{clipPath},
			AutoImages:  true,
		})
		if err != nil {
			t.Fatalf("uploadMarkdownMedia() error = %v", err)
		}
		want := "![Outer ![clip](clip.mp4)](https://tangled.org/blob/did:plc:repo/" + testMediaCID1 + ")\n\n" +
			`<video src="https://tangled.org/blob/did:plc:repo/` + testMediaCID2 + `" controls></video>`
		if res.Text != want {
			t.Fatalf("text = %q, want %q", res.Text, want)
		}
		if len(res.Blobs) != 2 {
			t.Fatalf("blobs = %+v, want 2", res.Blobs)
		}
	})

	t.Run("remote outer image", func(t *testing.T) {
		service, _, remote := migrationService(t)
		remote.uploadCIDs = []string{testMediaCID2}
		repo, err := service.ResolveRepo(context.Background(), migrationTarget())
		if err != nil {
			t.Fatal(err)
		}
		res, err := service.UploadMarkdownMedia(context.Background(), repo, &tangled.Markdown{
			Type: "org.tangled.markup.markdown",
			Text: "![Outer ![clip](clip.mp4)](https://example.com/outer.png)",
		}, app.MarkdownMediaOptions{
			ImageDir:    dir,
			Attachments: []string{clipPath},
			AutoImages:  true,
		})
		if err != nil {
			t.Fatalf("uploadMarkdownMedia() error = %v", err)
		}
		want := "![Outer ![clip](clip.mp4)](https://example.com/outer.png)\n\n" +
			`<video src="https://tangled.org/blob/did:plc:repo/` + testMediaCID2 + `" controls></video>`
		if res.Text != want {
			t.Fatalf("text = %q, want %q", res.Text, want)
		}
	})
}

func TestUploadMarkdownMediaPreflightsBodySizeBeforeUpload(t *testing.T) {
	service, _, remote := migrationService(t)
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(imgPath, testPNGBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	repo, err := service.ResolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	longBody := &tangled.Markdown{
		Type: "org.tangled.markup.markdown",
		Text: strings.Repeat("x", app.MaxMarkdownTextGraphemes),
	}
	_, err = service.UploadMarkdownMedia(context.Background(), repo, longBody, app.MarkdownMediaOptions{
		Attachments: []string{imgPath},
		AutoImages:  true,
	})
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("error = %v, want size limit error", err)
	}
	if remote.uploadCalls != 0 {
		t.Fatalf("uploaded %d blobs despite oversized rendered body", remote.uploadCalls)
	}
}

type uniqueTokenPDS struct {
	*testPDS
}

func (p *uniqueTokenPDS) GetServiceAuth(_ context.Context, audience, lexiconMethod string) (string, error) {
	p.serviceAuthCalls++
	p.serviceAuthAudiences = append(p.serviceAuthAudiences, audience)
	p.serviceAuthLexiconMethods = append(p.serviceAuthLexiconMethods, lexiconMethod)
	if p.serviceAuthErr != nil {
		return "", p.serviceAuthErr
	}
	return fmt.Sprintf("single-use-jwt-%d", p.serviceAuthCalls), nil
}

type singleUseTokenKnotFactory struct {
	base       *testKnot
	usedTokens map[string]bool
	seenTokens []string
}

func (f *singleUseTokenKnotFactory) New(_, token string) backend.KnotClient {
	return &singleUseTokenKnotClient{
		KnotClient: f.base,
		factory:    f,
		token:      token,
	}
}

func (f *singleUseTokenKnotFactory) NewPublic(string) backend.KnotClient { return f.base }

func (f *singleUseTokenKnotFactory) NewRestricted(string, bool) backend.KnotClient { return f.base }

type singleUseTokenKnotClient struct {
	backend.KnotClient

	factory *singleUseTokenKnotFactory
	token   string
}

func (c *singleUseTokenKnotClient) UploadBlob(ctx context.Context, data []byte, mimeType string) (*atproto.Blob, error) {
	if c.factory.usedTokens[c.token] {
		return nil, &atclient.APIError{
			StatusCode: http.StatusUnauthorized,
			Name:       "AuthError",
			Message:    "replayed service auth token",
		}
	}
	c.factory.usedTokens[c.token] = true
	c.factory.seenTokens = append(c.factory.seenTokens, c.token)
	return c.KnotClient.UploadBlob(ctx, data, mimeType)
}

func TestMultipleMediaUploadsMintFreshSingleUseServiceAuthTokens(t *testing.T) {
	dir := t.TempDir()
	redPath := filepath.Join(dir, "red.png")
	bluePath := filepath.Join(dir, "blue.mp4")
	if err := os.WriteFile(redPath, testPNGBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bluePath, testMP4Bytes, 0o600); err != nil {
		t.Fatal(err)
	}

	setup := func(t *testing.T) (*app.Service, *testKnot, *singleUseTokenKnotFactory) {
		t.Helper()
		service, basePDS, remote := migrationService(t)
		remote.uploadCIDs = []string{testMediaCID1, testMediaCID2}
		pds := &uniqueTokenPDS{testPDS: basePDS}
		service.Sessions = testSessions{pds: pds}
		factory := &singleUseTokenKnotFactory{base: remote, usedTokens: map[string]bool{}}
		service.Knot = factory
		return service, remote, factory
	}

	t.Run("issue create with repeated ref and two distinct attachments", func(t *testing.T) {
		service, remote, factory := setup(t)
		_, err := service.CreateIssueWithInput(context.Background(), app.CreateIssueInput{
			Target:      migrationTarget(),
			Title:       "Two attachments",
			Body:        "First ![r1](red.png) and again ![r2](red.png)",
			ImageDir:    dir,
			Attachments: []string{redPath, bluePath},
		})
		if err != nil {
			t.Fatalf("CreateIssueWithInput() error = %v", err)
		}
		if remote.uploadCalls != 2 || len(factory.seenTokens) != 2 {
			t.Fatalf("uploadCalls=%d seenTokens=%v, want 2 unique uploads", remote.uploadCalls, factory.seenTokens)
		}
		if factory.seenTokens[0] == factory.seenTokens[1] {
			t.Fatalf("reused service-auth token across uploads: %v", factory.seenTokens)
		}
	})

	t.Run("issue comment with two distinct attachments", func(t *testing.T) {
		service, remote, factory := setup(t)
		view := service.Appview.(testAppview)
		item := listedTicket(t, "3m2zq4c6pmk2a")
		item.URI = "at://did:plc:repo/" + tangled.IssueCollection + "/3m2zq4c6pmk2a"
		item.CID = testCID
		view.ticket = &item
		service.Appview = view

		_, err := service.CommentIssue(context.Background(), migrationTarget(), "3m2zq4c6pmk2a", "", app.CommentOptions{
			Attachments: []string{redPath, bluePath},
		})
		if err != nil {
			t.Fatalf("CommentIssue() error = %v", err)
		}
		if remote.uploadCalls != 2 || len(factory.seenTokens) != 2 {
			t.Fatalf("uploadCalls=%d seenTokens=%v, want 2 unique uploads", remote.uploadCalls, factory.seenTokens)
		}
		if factory.seenTokens[0] == factory.seenTokens[1] {
			t.Fatalf("reused service-auth token across uploads: %v", factory.seenTokens)
		}
	})
}

func TestCommentPullPinnedWithAttachments(t *testing.T) {
	service, _, remote := migrationService(t)
	view := service.Appview.(testAppview)
	parentURI := "at://did:plc:repo/org.tangled.feed.comment/parent1"
	ticketURI := "at://did:plc:repo/" + tangled.IssueCollection + "/3m2zq4c6pmk2a"
	item := listedTicket(t, "3m2zq4c6pmk2a")
	item.URI = ticketURI
	item.CID = testCID
	item.Value = json.RawMessage(`{"$type":"org.tangled.track.ticket","title":"PR","state":"open","targetBranch":"main","createdAt":"2026-01-01T00:00:00Z"}`)
	view.ticket = &item
	view.comments = []tangled.CommentView{{
		URI:     parentURI,
		CID:     testCID,
		Subject: tangled.StrongRef{URI: ticketURI, CID: testCID},
	}}
	service.Appview = view

	dir := t.TempDir()
	imgPath := filepath.Join(dir, "shot.png")
	vidPath := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(imgPath, testPNGBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vidPath, testMP4Bytes, 0o600); err != nil {
		t.Fatal(err)
	}

	// Invalid commit revision must fail before uploading any blobs.
	_, err := service.CommentPull(context.Background(), migrationTarget(), "3m2zq4c6pmk2a", "", app.CommentOptions{
		Revision:    "not-a-valid-rev",
		Attachments: []string{imgPath},
	})
	if err == nil {
		t.Fatal("expected invalid revision error")
	}
	if remote.uploadCalls != 0 {
		t.Fatalf("uploaded %d blobs before revision validation", remote.uploadCalls)
	}

	sha := "0123456789abcdef0123456789abcdef01234567"
	remote.uploadCIDs = []string{testMediaCID1, testMediaCID2}
	_, err = service.CommentPull(context.Background(), migrationTarget(), "3m2zq4c6pmk2a", "", app.CommentOptions{
		Revision:    sha,
		Attachments: []string{imgPath, vidPath},
	})
	if err != nil {
		t.Fatalf("pinned attachment-only CommentPull() error = %v", err)
	}
	record := remote.procedureInputs[0]["record"].(map[string]any)
	if !reflect.DeepEqual(record["embed"], app.CommitPinEmbed("did:plc:repo", sha)) {
		t.Fatalf("embed = %#v, want %#v", record["embed"], app.CommitPinEmbed("did:plc:repo", sha))
	}
	markup := record["body"].(map[string]any)
	wantText := "![shot.png](https://tangled.org/blob/did:plc:repo/" + testMediaCID1 + ")\n\n" +
		`<video src="https://tangled.org/blob/did:plc:repo/` + testMediaCID2 + `" controls></video>`
	if markup["text"] != wantText {
		t.Fatalf("comment text = %q, want %q", markup["text"], wantText)
	}
	if len(markup["blobs"].([]any)) != 2 {
		t.Fatalf("comment blobs = %#v, want 2", markup["blobs"])
	}

	// Combine commit pin, replyTo, inline attached video, and text body.
	remote.uploadCalls = 0
	remote.uploadCIDs = []string{testMediaCID3}
	_, err = service.CommentPull(context.Background(), migrationTarget(), "3m2zq4c6pmk2a", "Repro: ![clip](clip.mp4)", app.CommentOptions{
		ReplyTo:     "parent1",
		Revision:    sha,
		ImageDir:    dir,
		Attachments: []string{vidPath},
	})
	if err != nil {
		t.Fatalf("pinned reply with inline attachment error = %v", err)
	}
	replyRecord := remote.procedureInputs[1]["record"].(map[string]any)
	if replyRecord["replyTo"] == nil {
		t.Fatalf("missing replyTo on %#v", replyRecord)
	}
	if !reflect.DeepEqual(replyRecord["embed"], app.CommitPinEmbed("did:plc:repo", sha)) {
		t.Fatalf("reply embed = %#v, want %#v", replyRecord["embed"], app.CommitPinEmbed("did:plc:repo", sha))
	}
	replyMarkup := replyRecord["body"].(map[string]any)
	wantReplyText := `Repro: <video src="https://tangled.org/blob/did:plc:repo/` + testMediaCID3 + `" controls></video>`
	if replyMarkup["text"] != wantReplyText {
		t.Fatalf("reply text = %q, want %q", replyMarkup["text"], wantReplyText)
	}
	if len(replyMarkup["blobs"].([]any)) != 1 {
		t.Fatalf("reply blobs = %#v, want 1", replyMarkup["blobs"])
	}
}

func TestCreatePullFillWithExplicitAttachments(t *testing.T) {
	parentDir := t.TempDir()
	childDir := filepath.Join(parentDir, "nested")
	if err := os.Mkdir(childDir, 0o700); err != nil {
		t.Fatal(err)
	}
	secretPath := filepath.Join(parentDir, "secret.png")
	localPath := filepath.Join(childDir, "local.png")
	attachedImg := filepath.Join(childDir, "attached.png")
	attachedVid := filepath.Join(childDir, "clip.mp4")
	for _, item := range []struct {
		path string
		data []byte
	}{
		{secretPath, testPNGBytes},
		{localPath, testPNGBytes},
		{attachedImg, testPNGBytes},
		{attachedVid, testMP4Bytes},
	} {
		if err := os.WriteFile(item.path, item.data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	commitBody := fmt.Sprintf("Abs ![abs](%s)\nLocal ![local](local.png)\nAttached ![attached](attached.png)\nMissing ![missing](does-not-exist.png)", secretPath)
	commitMessage := "Untrusted commit\n\n" + commitBody + "\n"

	t.Run("commit-derived body never scans or auto-uploads commit refs even with explicit attachments", func(t *testing.T) {
		service, _, remote := migrationService(t)
		remote.uploadCIDs = []string{testMediaCID1, testMediaCID2}
		git := service.Git.(*testGit)
		git.commitMessage = commitMessage

		result, err := service.CreatePull(context.Background(), app.CreatePullInput{
			Target:      migrationTarget(),
			ImageDir:    childDir,
			Fill:        true,
			Attachments: []string{attachedImg, attachedVid},
		})
		if err != nil {
			t.Fatalf("CreatePull() error = %v", err)
		}
		if result.Title != "Untrusted commit" {
			t.Fatalf("title = %q, want %q", result.Title, "Untrusted commit")
		}
		if remote.uploadCalls != 2 {
			t.Fatalf("uploadCalls = %d, want 2 (only explicit attachments)", remote.uploadCalls)
		}
		record := remote.procedureInputs[0]["record"].(map[string]any)
		markup := record["body"].(map[string]any)
		wantText := commitBody + "\n\n" +
			"![attached.png](https://tangled.org/blob/did:plc:repo/" + testMediaCID1 + ")\n\n" +
			`<video src="https://tangled.org/blob/did:plc:repo/` + testMediaCID2 + `" controls></video>`
		if markup["text"] != wantText {
			t.Fatalf("record body = %q, want %q", markup["text"], wantText)
		}
		if len(markup["blobs"].([]any)) != 2 {
			t.Fatalf("record blobs = %#v, want 2", markup["blobs"])
		}
	})

	t.Run("explicit body with --fill still scans local images and applies explicit attachments", func(t *testing.T) {
		service, _, remote := migrationService(t)
		remote.uploadCIDs = []string{testMediaCID1, testMediaCID2}
		git := service.Git.(*testGit)
		git.commitMessage = commitMessage

		result, err := service.CreatePull(context.Background(), app.CreatePullInput{
			Target:      migrationTarget(),
			ImageDir:    childDir,
			Fill:        true,
			Body:        "Override ![local](local.png) and ![clip](clip.mp4)",
			BodySet:     true,
			Attachments: []string{attachedVid},
		})
		if err != nil {
			t.Fatalf("CreatePull() error = %v", err)
		}
		if result.Title != "Untrusted commit" {
			t.Fatalf("title = %q, want %q", result.Title, "Untrusted commit")
		}
		if remote.uploadCalls != 2 {
			t.Fatalf("uploadCalls = %d, want 2", remote.uploadCalls)
		}
		record := remote.procedureInputs[0]["record"].(map[string]any)
		markup := record["body"].(map[string]any)
		wantText := "Override ![local](https://tangled.org/blob/did:plc:repo/" + testMediaCID1 + ") and " +
			`<video src="https://tangled.org/blob/did:plc:repo/` + testMediaCID2 + `" controls></video>`
		if markup["text"] != wantText {
			t.Fatalf("record body = %q, want %q", markup["text"], wantText)
		}
	})
}
