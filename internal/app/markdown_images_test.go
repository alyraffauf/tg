package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"

	"github.com/alyraffauf/tg/tangled"
)

func TestLocalMarkdownImages(t *testing.T) {
	body := "Before ![screen](./screen.png \"title\") after.\n\n![ref][shot]\n\n[shot]: <other image.png>\n\n`![code](missing.png)`\n\n```md\n![example](missing.png)\n```\n\n![web](https://example.com/x.png)\n![existing](/blob/bafkexample)\n"
	images := localMarkdownImages(body)
	if len(images) != 2 {
		t.Fatalf("images = %+v", images)
	}
	if images[0].destination != "./screen.png" || images[0].title != "title" || images[1].destination != "other image.png" {
		t.Fatalf("images = %+v", images)
	}
	if body[images[0].start:images[0].end] != "(./screen.png \"title\")" || body[images[1].start:images[1].end] != "[shot]" {
		t.Fatalf("wrong image source spans: %+v", images)
	}
}

func TestUploadMarkdownImages(t *testing.T) {
	service, _, remote := migrationService(t)
	dir := t.TempDir()
	// DetectContentType recognizes this PNG signature.
	if err := os.WriteFile(filepath.Join(dir, "screen.png"), []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
		t.Fatal(err)
	}
	repo, err := service.resolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	body := &tangled.Markdown{Type: "org.tangled.markup.markdown", Text: "Before ![screen](screen.png) between ![again](screen.png) after."}
	result, err := service.uploadMarkdownImages(context.Background(), repo, body, dir)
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
	repo, err := service.resolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	body := &tangled.Markdown{Type: "org.tangled.markup.markdown", Text: "![screen](screen.png)"}
	result, err := service.uploadMarkdownImages(context.Background(), repo, body, dir)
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
	repo, err := service.resolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	body := &tangled.Markdown{Type: "org.tangled.markup.markdown", Text: `![screen](screen.png "saved title")`}
	result, err := service.uploadMarkdownImages(context.Background(), repo, body, dir)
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

func TestReadMarkdownImageRejectsOversizedAndNonImageFiles(t *testing.T) {
	for _, data := range [][]byte{[]byte("plain text"), make([]byte, maxMarkdownImageBytes+1)} {
		path := filepath.Join(t.TempDir(), "image.png")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := readMarkdownImage(path); err == nil {
			t.Fatal("expected invalid image error")
		}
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
				_, err = service.CreatePull(context.Background(), CreatePullInput{Target: migrationTarget(), Title: "Title", Body: body, ImageDir: dir})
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

func FuzzMarkdownImageSpans(f *testing.F) {
	for _, body := range []string{"![x](x.png)", "![x][ref]\n\n[ref]: x.png", "![x](\n x.png\n)", "![outer ![inner](i.png)](o.png)", "![x]\n\n[x]: x.png"} {
		f.Add(body)
	}
	f.Fuzz(func(t *testing.T, body string) {
		cursor := 0
		for _, image := range localMarkdownImages(body) {
			if image.start < cursor || image.end < image.start || image.end > len(body) {
				t.Fatalf("invalid source span %+v in %q", image, body)
			}
			cursor = image.end
		}
	})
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

func TestLocalMarkdownImageEscapedPaths(t *testing.T) {
	images := localMarkdownImages(`![x](screen\(1\).png) ![y](<other%20image.png>) ![z](a&amp;b.png)`)
	expected := []string{"screen(1).png", "other image.png", "a&b.png"}
	if len(images) != len(expected) {
		t.Fatalf("images = %+v", images)
	}
	for i, want := range expected {
		if images[i].destination != want {
			t.Fatalf("destination = %q, want %q", images[i].destination, want)
		}
	}
}

func TestMarkdownImagesVerifyOwnershipBeforeUploading(t *testing.T) {
	service, pds, remote := migrationService(t)
	repo, err := service.resolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	pds.claims = map[string]string{"example": "did:plc:someoneelse"}
	dir := t.TempDir()
	if err = os.WriteFile(filepath.Join(dir, "image.png"), []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = service.uploadMarkdownImages(context.Background(), repo, &tangled.Markdown{Text: "![x](image.png)"}, dir)
	if err == nil {
		t.Fatal("accepted invalid ownership claim")
	}
	if remote.uploadCalls != 0 {
		t.Fatal("uploaded before verifying ownership")
	}
}

func TestMarkdownImageTitleEscapes(t *testing.T) {
	for _, title := range []string{`a\"b`, `a\\b`, `a\*b`, `a\&quot;b`, `a&quot;b`, `a"b`} {
		var original, rewritten bytes.Buffer
		source := "![x](image.png '" + title + "')"
		if err := goldmark.Convert([]byte(source), &original); err != nil {
			t.Fatal(err)
		}
		images := localMarkdownImages(source)
		if len(images) != 1 {
			t.Fatalf("images = %+v", images)
		}
		replacement := source[:images[0].start] + `(image.png "` + quoteMarkdownImageTitle(images[0].title) + `")`
		if err := goldmark.Convert([]byte(replacement), &rewritten); err != nil {
			t.Fatal(err)
		}
		if original.String() != rewritten.String() {
			t.Fatalf("title changed for %q: %s -> %s", title, &original, &rewritten)
		}
	}
}

func FuzzMarkdownImageTitles(f *testing.F) {
	for _, title := range []string{`a\"b`, `a\\b`, `a\&amp;b`, `a\&#34;b`, `a"b`, "a\nb"} {
		f.Add(title)
	}
	f.Fuzz(func(t *testing.T, title string) {
		source := "![x](image.png '" + title + "')"
		images := localMarkdownImages(source)
		if len(images) != 1 || images[0].end != len(source) {
			return
		}
		replacement := source[:images[0].start] + `(image.png "` + quoteMarkdownImageTitle(images[0].title) + `")`
		var original, rewritten bytes.Buffer
		if err := goldmark.Convert([]byte(source), &original); err != nil {
			t.Fatal(err)
		}
		if err := goldmark.Convert([]byte(replacement), &rewritten); err != nil {
			t.Fatal(err)
		}
		if original.String() != rewritten.String() {
			t.Fatalf("render changed for %q: %s -> %s", source, &original, &rewritten)
		}
	})
}
