package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/tangled"
)

const maxMarkdownImageBytes = 1_000_000

type markdownImage struct {
	start, end         int
	destination, title string
}

// Capture the source span after each image's closing bracket. Replacing that
// span also handles reference-style images without changing shared definitions.
type imageLinkParser struct {
	parser.InlineParser

	images []markdownImage
}

func (p *imageLinkParser) Parse(parent ast.Node, reader text.Reader, ctx parser.Context) ast.Node {
	_, before := reader.Position()
	node := p.InlineParser.Parse(parent, reader, ctx)
	if image, ok := node.(*ast.Image); ok {
		_, after := reader.Position()
		p.images = append(p.images, markdownImage{before.Start + 1, after.Start, string(util.URLEscape(image.Destination, true)), string(image.Title)})
	}
	return node
}

func (p *imageLinkParser) CloseBlock(parent ast.Node, reader text.Reader, ctx parser.Context) {
	if closer, ok := p.InlineParser.(parser.CloseBlocker); ok {
		closer.CloseBlock(parent, reader, ctx)
	}
}

func localMarkdownImages(body string) []markdownImage {
	links := &imageLinkParser{InlineParser: parser.NewLinkParser()}
	inlines := parser.DefaultInlineParsers()
	for i := range inlines {
		if inlines[i].Priority == 200 {
			inlines[i] = util.Prioritized(links, 200)
		}
	}
	markdown := parser.NewParser(parser.WithBlockParsers(parser.DefaultBlockParsers()...), parser.WithInlineParsers(inlines...), parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...))
	markdown.Parse(text.NewReader([]byte(body)))
	var images []markdownImage
	for _, image := range links.images {
		uri, err := url.Parse(image.destination)
		if err == nil && uri.Scheme == "" && uri.Host == "" && uri.Path != "" && !strings.HasPrefix(uri.Path, "/blob/") {
			image.destination = uri.Path
			images = append(images, image)
		}
	}
	sort.Slice(images, func(i, j int) bool { return images[i].start < images[j].start })
	return images
}

type pendingMarkdownImage struct {
	data     []byte
	mimeType string
}

func readMarkdownImage(path string) (pendingMarkdownImage, error) {
	info, err := os.Stat(path)
	if err != nil {
		return pendingMarkdownImage{}, err
	}
	if !info.Mode().IsRegular() {
		return pendingMarkdownImage{}, errors.New("not a regular file")
	}
	//nolint:gosec // path is a user-referenced local Markdown image path validated as a regular file.
	file, err := os.Open(path)
	if err != nil {
		return pendingMarkdownImage{}, err
	}
	defer func() { _ = file.Close() }()
	info, err = file.Stat()
	if err != nil {
		return pendingMarkdownImage{}, err
	}
	if !info.Mode().IsRegular() {
		return pendingMarkdownImage{}, errors.New("not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxMarkdownImageBytes+1))
	if err != nil {
		return pendingMarkdownImage{}, err
	}
	if len(data) > maxMarkdownImageBytes {
		return pendingMarkdownImage{}, fmt.Errorf("image exceeds %d bytes", maxMarkdownImageBytes)
	}
	mimeType := http.DetectContentType(data)
	if !strings.HasPrefix(mimeType, "image/") {
		return pendingMarkdownImage{}, fmt.Errorf("unsupported image content type %s", mimeType)
	}
	return pendingMarkdownImage{data, mimeType}, nil
}

type stagedMarkdownImage struct {
	offset   int64
	size     int
	mimeType string
}

func (s *Service) uploadMarkdownImages(ctx context.Context, repo *tangled.Repo, body *tangled.Markdown, imageDir string) (*tangled.Markdown, error) {
	var images []markdownImage
	if body != nil {
		images = localMarkdownImages(body.Text)
	}
	if len(images) == 0 {
		return body, nil
	}
	// Stage validated bytes on disk so uploads use the validated snapshot without
	// retaining every image in memory or rereading mutable source paths.
	spool, err := os.CreateTemp("", "tg-markdown-images-*")
	if err != nil {
		return nil, fmt.Errorf("stage Markdown images: %w", err)
	}
	defer func() { _ = os.Remove(spool.Name()) }()
	defer func() { _ = spool.Close() }()

	pending, err := stageMarkdownImages(ctx, images, imageDir, spool)
	if err != nil {
		return nil, err
	}
	client, owner, err := s.markdownImageUploadClient(ctx, repo)
	if err != nil {
		return nil, err
	}
	return s.rewriteMarkdownWithUploads(ctx, client, owner, body, images, spool, pending)
}

func stageMarkdownImages(ctx context.Context, images []markdownImage, imageDir string, spool *os.File) (map[string]stagedMarkdownImage, error) {
	pending := map[string]stagedMarkdownImage{}
	var offset int64
	for i := range images {
		path := images[i].destination
		if !filepath.IsAbs(path) {
			path = filepath.Join(imageDir, path)
		}
		var err error
		path, err = filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		images[i].destination = path
		if _, exists := pending[path]; exists {
			continue
		}
		image, err := readMarkdownImage(path)
		if err != nil {
			return nil, fmt.Errorf("read Markdown image %q: %w", path, err)
		}
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if _, err = spool.Write(image.data); err != nil {
			return nil, fmt.Errorf("stage Markdown image %q: %w", path, err)
		}
		pending[path] = stagedMarkdownImage{offset, len(image.data), image.mimeType}
		offset += int64(len(image.data))
	}
	return pending, nil
}

func (s *Service) markdownImageUploadClient(ctx context.Context, repo *tangled.Repo) (knotClient, string, error) {
	if repo.DeclarationURI != "" {
		if err := s.verifyRepositoryClaim(ctx, repo); err != nil {
			return nil, "", err
		}
	}
	if err := s.requireNative(ctx, repo); err != nil {
		return nil, "", err
	}
	pds, _, err := s.authenticatedPDS(ctx)
	if err != nil {
		return nil, "", err
	}
	owner := stringValue(repo.Value.RepoDid)
	token, err := pds.GetServiceAuth(ctx, owner, "com.atproto.repo.uploadBlob")
	if err != nil {
		return nil, "", fmt.Errorf("authorize image upload: %w", err)
	}
	return s.knot.New(repo.Value.Knot, token), owner, nil
}

func (s *Service) rewriteMarkdownWithUploads(
	ctx context.Context,
	client knotClient,
	owner string,
	body *tangled.Markdown,
	images []markdownImage,
	spool *os.File,
	pending map[string]stagedMarkdownImage,
) (*tangled.Markdown, error) {
	result := *body
	urls := map[string]string{}
	var rewritten strings.Builder
	cursor := 0
	for _, image := range images {
		destination, exists := urls[image.destination]
		if !exists {
			var blob *atproto.Blob
			var err error
			destination, blob, err = s.uploadStagedMarkdownImage(ctx, client, owner, spool, pending[image.destination], image.destination)
			if err != nil {
				return nil, err
			}
			urls[image.destination] = destination
			result.Blobs = append(result.Blobs, tangled.ImageEmbed{Type: "org.tangled.markup.embed.image", Image: blob})
		}
		rewritten.WriteString(body.Text[cursor:image.start])
		rewritten.WriteString("(" + escapeMarkdownDestination(destination))
		if image.title != "" {
			title := quoteMarkdownImageTitle(image.title)
			rewritten.WriteString(" \"" + title + "\"")
		}
		rewritten.WriteString(")")
		cursor = image.end
	}
	rewritten.WriteString(body.Text[cursor:])
	result.Text = rewritten.String()
	return &result, nil
}

func (s *Service) uploadStagedMarkdownImage(
	ctx context.Context,
	client knotClient,
	owner string,
	spool *os.File,
	file stagedMarkdownImage,
	path string,
) (string, *atproto.Blob, error) {
	data := make([]byte, file.size)
	if _, err := spool.ReadAt(data, file.offset); err != nil {
		return "", nil, fmt.Errorf("read staged Markdown image: %w", err)
	}
	blob, err := client.UploadBlob(ctx, data, file.mimeType)
	if err != nil {
		return "", nil, fmt.Errorf("upload Markdown image %q: %w", path, err)
	}
	if blob == nil {
		return "", nil, errors.New("image upload omitted blob")
	}
	cid, err := parseUploadedImageCID(blob, file)
	if err != nil {
		return "", nil, err
	}
	return s.BlobWebURL(owner, cid), blob, nil
}

func parseUploadedImageCID(blob *atproto.Blob, file stagedMarkdownImage) (string, error) {
	raw, err := json.Marshal(blob.Ref)
	if err != nil {
		return "", err
	}
	var ref struct {
		Link string `json:"$link"`
	}
	if err = json.Unmarshal(raw, &ref); err != nil {
		return "", fmt.Errorf("invalid uploaded image reference: %w", err)
	}
	if _, err = syntax.ParseCID(ref.Link); err != nil {
		return "", fmt.Errorf("invalid uploaded image CID: %w", err)
	}
	if blob.Type != "blob" || blob.Size != int64(file.size) || blob.MimeType != file.mimeType {
		return "", errors.New("image upload returned inconsistent blob metadata")
	}
	return ref.Link, nil
}

var markdownDestinationReplacer = strings.NewReplacer(
	"(", "%28",
	")", "%29",
	"\\", "%5C",
	"<", "%3C",
	">", "%3E",
)

func escapeMarkdownDestination(destination string) string {
	return markdownDestinationReplacer.Replace(destination)
}

// Keep existing Markdown escapes and entities intact, escaping only quotes
// that would terminate the new double-quoted title.
func quoteMarkdownImageTitle(title string) string {
	var quoted strings.Builder
	escaped := false
	for i := range len(title) {
		char := title[i]
		if char == '"' && !escaped {
			quoted.WriteByte('\\')
		}
		quoted.WriteByte(char)
		if char == '\\' {
			escaped = !escaped
		} else {
			escaped = false
		}
	}
	return quoted.String()
}
