package app

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/rivo/uniseg"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/tangled"
)

const (
	MaxMarkdownImageBytes    = 1_000_000
	MaxMarkdownVideoBytes    = 5_000_000
	maxMarkdownTextBytes     = 262_144
	MaxMarkdownTextGraphemes = 65_536
	mediaSniffBytes          = 512
	standardCIDv1Length      = 59
	MarkdownMentionUserType  = "org.tangled.markup.markdown#mentionUser"
	MarkdownMentionRecType   = "org.tangled.markup.markdown#mentionRecord"
)

type MediaKind uint8

const (
	MediaImage MediaKind = iota + 1
	MediaVideo
)

type markdownImage struct {
	nodeStart          int
	start, end         int
	destination, title string
}

// Capture the source span of each image and its destination after the closing
// bracket. Replacing the destination span handles reference-style images without
// changing shared definitions, while nodeStart..end allows replacing an attached
// video reference with a <video> player element.
type imageLinkParser struct {
	parser.InlineParser

	images []markdownImage
}

func (p *imageLinkParser) Parse(parent ast.Node, reader text.Reader, ctx parser.Context) ast.Node {
	_, before := reader.Position()
	node := p.InlineParser.Parse(parent, reader, ctx)
	if image, ok := node.(*ast.Image); ok {
		_, after := reader.Position()
		p.images = append(p.images, markdownImage{
			nodeStart:   image.Pos(),
			start:       before.Start + 1,
			end:         after.Start,
			destination: string(util.URLEscape(image.Destination, true)),
			title:       string(image.Title),
		})
	}
	return node
}

func (p *imageLinkParser) CloseBlock(parent ast.Node, reader text.Reader, ctx parser.Context) {
	if closer, ok := p.InlineParser.(parser.CloseBlocker); ok {
		closer.CloseBlock(parent, reader, ctx)
	}
}

func localMarkdownImages(body string) []markdownImage {
	images, _ := parseMarkdownImages(body)
	return images
}

func parseMarkdownImages(body string) ([]markdownImage, [][2]int) {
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
	var altSpans [][2]int
	for _, image := range links.images {
		if image.nodeStart < 0 || image.nodeStart >= image.start || image.start > image.end || image.end > len(body) {
			continue
		}
		altSpans = append(altSpans, [2]int{image.nodeStart, image.start})
		uri, err := url.Parse(image.destination)
		if err == nil && uri.Scheme == "" && uri.Host == "" && uri.Path != "" && !strings.HasPrefix(uri.Path, "/blob/") {
			image.destination = uri.Path
			images = append(images, image)
		}
	}
	sort.Slice(images, func(i, j int) bool { return images[i].start < images[j].start })
	return images, altSpans
}

type pendingMarkdownMedia struct {
	data     []byte
	MimeType string
	Kind     MediaKind
}

func readMarkdownImage(path string) (pendingMarkdownMedia, error) {
	return ReadMarkdownMedia(path, false)
}

func ReadMarkdownMedia(path string, allowVideo bool) (pendingMarkdownMedia, error) {
	info, err := os.Stat(path)
	if err != nil {
		return pendingMarkdownMedia{}, err
	}
	if !info.Mode().IsRegular() {
		return pendingMarkdownMedia{}, errors.New("not a regular file")
	}
	//nolint:gosec // path is a user-supplied attachment or local Markdown image path validated as a regular file.
	file, err := os.Open(path)
	if err != nil {
		return pendingMarkdownMedia{}, err
	}
	defer func() { _ = file.Close() }()
	info, err = file.Stat()
	if err != nil {
		return pendingMarkdownMedia{}, err
	}
	if !info.Mode().IsRegular() {
		return pendingMarkdownMedia{}, errors.New("not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxMarkdownVideoBytes+1))
	if err != nil {
		return pendingMarkdownMedia{}, err
	}
	kind, mimeType, err := DetectMediaType(data)
	if err != nil {
		return pendingMarkdownMedia{}, err
	}
	if kind == MediaVideo && !allowVideo {
		return pendingMarkdownMedia{}, fmt.Errorf("unsupported image content type %s (pass --attach to upload MP4 videos)", mimeType)
	}
	if err := validateMediaSize(kind, len(data)); err != nil {
		return pendingMarkdownMedia{}, err
	}
	return pendingMarkdownMedia{data: data, MimeType: mimeType, Kind: kind}, nil
}

func validateMediaSize(kind MediaKind, size int) error {
	switch kind {
	case MediaImage:
		if size > MaxMarkdownImageBytes {
			return fmt.Errorf("image exceeds %d bytes", MaxMarkdownImageBytes)
		}
	case MediaVideo:
		if size > MaxMarkdownVideoBytes {
			return fmt.Errorf("video exceeds %d bytes", MaxMarkdownVideoBytes)
		}
	}
	return nil
}

func DetectMediaType(data []byte) (MediaKind, string, error) {
	if len(data) == 0 {
		return 0, "", errors.New("file is empty")
	}
	prefix := data[:min(len(data), mediaSniffBytes)]
	if kind, mimeType, ok := sniffMediaPrefix(prefix, len(data)); ok {
		return kind, mimeType, nil
	}
	mimeType := http.DetectContentType(prefix)
	if strings.HasPrefix(mimeType, "image/") {
		return MediaImage, mimeType, nil
	}
	return 0, mimeType, fmt.Errorf("unsupported media content type %s (only images and video/mp4 are supported)", mimeType)
}

func sniffMediaPrefix(prefix []byte, totalLen int) (MediaKind, string, bool) {
	if mime, ok := sniffImagePrefix(prefix); ok {
		return MediaImage, mime, true
	}
	if len(prefix) >= 8 && bytes.Equal(prefix[4:8], []byte("ftyp")) {
		return sniffBMFF(prefix, totalLen)
	}
	if sniffSVG(prefix) {
		return MediaImage, "image/svg+xml", true
	}
	return 0, "", false
}

func sniffImagePrefix(prefix []byte) (string, bool) {
	switch {
	case bytes.HasPrefix(prefix, []byte{0x89, 'P', 'N', 'G'}):
		return "image/png", true
	case len(prefix) >= 3 && prefix[0] == 0xFF && prefix[1] == 0xD8 && prefix[2] == 0xFF:
		return "image/jpeg", true
	case bytes.HasPrefix(prefix, []byte("GIF8")):
		return "image/gif", true
	case len(prefix) >= 12 && bytes.Equal(prefix[0:4], []byte("RIFF")) && bytes.Equal(prefix[8:12], []byte("WEBP")):
		return "image/webp", true
	case len(prefix) >= 6 && prefix[0] == 'B' && prefix[1] == 'M' && !bytes.Equal(prefix[2:6], []byte{0, 0, 0, 0}):
		return "image/bmp", true
	default:
		return "", false
	}
}

func sniffBMFF(prefix []byte, totalLen int) (MediaKind, string, bool) {
	header, end, ok := bmffBoxBounds(prefix, totalLen)
	if !ok {
		return 0, "", false
	}
	payload := prefix[header:end]
	if len(payload) < 8 {
		return 0, "", false
	}
	var heif string
	var mp4 bool
	if mime, found := classifyBMFFBrand(payload[0:4], &heif, &mp4); found {
		return MediaImage, mime, true
	}
	for offset := 8; offset+4 <= len(payload); offset += 4 {
		if mime, found := classifyBMFFBrand(payload[offset:offset+4], &heif, &mp4); found {
			return MediaImage, mime, true
		}
	}
	if heif != "" {
		return MediaImage, heif, true
	}
	if mp4 {
		return MediaVideo, "video/mp4", true
	}
	return 0, "", false
}

func bmffBoxBounds(prefix []byte, totalLen int) (int, int, bool) {
	if totalLen < 0 {
		return 0, 0, false
	}
	boxSize := binary.BigEndian.Uint32(prefix[0:4])
	switch boxSize {
	case 0:
		return 8, len(prefix), true
	case 1:
		if len(prefix) < 16 {
			return 0, 0, false
		}
		extended := binary.BigEndian.Uint64(prefix[8:16])
		if extended < 16 || extended > uint64(totalLen) {
			return 0, 0, false
		}
		end := len(prefix)
		if extended < uint64(end) {
			//nolint:gosec // extended is bounded by len(prefix) <= mediaSniffBytes.
			end = int(extended)
		}
		return 16, end, true
	default:
		if boxSize < 8 || int64(boxSize) > int64(totalLen) {
			return 0, 0, false
		}
		return 8, min(int(boxSize), len(prefix)), true
	}
}

func classifyBMFFBrand(brand []byte, heif *string, mp4 *bool) (string, bool) {
	switch string(brand) {
	case "avif", "avis":
		return "image/avif", true
	case "heic", "heix":
		return "image/heic", true
	case "hevc", "hevx":
		return "image/heic-sequence", true
	case "mif1":
		if *heif == "" {
			*heif = "image/heif"
		}
	case "msf1":
		if *heif == "" {
			*heif = "image/heif-sequence"
		}
	case "isom", "mp41", "mp42", "avc1", "M4V ":
		*mp4 = true
	default:
		if len(brand) == 4 && brand[0] == 'i' && brand[1] == 's' && brand[2] == 'o' && brand[3] >= '2' && brand[3] <= '9' {
			*mp4 = true
		}
	}
	return "", false
}

func sniffSVG(prefix []byte) bool {
	trimmed := bytes.TrimPrefix(prefix, []byte{0xEF, 0xBB, 0xBF})
	trimmed = bytes.TrimLeft(trimmed, " \t\r\n\f")
	if bytes.HasPrefix(trimmed, []byte("<svg")) {
		return true
	}
	return bytes.HasPrefix(trimmed, []byte("<?xml")) && bytes.Contains(trimmed, []byte("<svg"))
}

type stagedMarkdownMedia struct {
	offset   int64
	size     int
	mimeType string
	kind     MediaKind
	path     string
}

type explicitAttachment struct {
	displayPath string
	path        string
	key         string
}

type plannedReplacement struct {
	image        markdownImage
	path         string
	key          string
	explicit     bool
	replaceStart int
	replaceEnd   int
	isVideo      bool
}

type MarkdownMediaOptions struct {
	ImageDir         string
	Attachments      []string
	AutoImages       bool
	SkipBodyScan     bool
	SkipDestinations map[string]bool
}

func (s *Service) UploadMarkdownImages(ctx context.Context, repo *tangled.Repo, body *tangled.Markdown, imageDir string) (*tangled.Markdown, error) {
	return s.UploadMarkdownMedia(ctx, repo, body, MarkdownMediaOptions{ImageDir: imageDir, AutoImages: true})
}

func (s *Service) UploadMarkdownMedia(ctx context.Context, repo *tangled.Repo, body *tangled.Markdown, opts MarkdownMediaOptions) (*tangled.Markdown, error) {
	attachments, byKey, err := resolveExplicitAttachments(opts.Attachments)
	if err != nil {
		return nil, err
	}
	if body == nil && len(attachments) == 0 {
		return body, nil
	}
	text := ""
	if body != nil {
		text = body.Text
	}
	var planned []plannedReplacement
	var altSpans [][2]int
	if !opts.SkipBodyScan {
		planned, altSpans, err = planMarkdownMedia(text, byKey, opts)
		if err != nil {
			return nil, err
		}
	}
	if len(attachments) == 0 && len(planned) == 0 {
		return body, nil
	}

	// Stage validated bytes on disk so uploads use the validated snapshot without
	// retaining every media file in memory or rereading mutable source paths.
	spool, err := os.CreateTemp("", "tg-markdown-media-*")
	if err != nil {
		return nil, fmt.Errorf("stage Markdown media: %w", err)
	}
	defer func() { _ = os.Remove(spool.Name()) }()
	defer func() { _ = spool.Close() }()

	staged, replacements, err := stageAllMarkdownMedia(ctx, attachments, planned, altSpans, spool)
	if err != nil {
		return nil, err
	}
	if err = s.preflightMarkdownBodySize(backend.StringValue(repo.Value.RepoDid), text, attachments, replacements, staged); err != nil {
		return nil, err
	}
	newClient, owner, err := s.prepareMarkdownMediaUpload(ctx, repo)
	if err != nil {
		return nil, err
	}
	base := body
	if base == nil {
		base = &tangled.Markdown{Type: "org.tangled.markup.markdown"}
	}
	return s.rewriteMarkdownWithMedia(ctx, newClient, owner, base, attachments, replacements, spool, staged)
}

// resolveMediaPath resolves symlinks before calling filepath.Abs so paths like
// "link/../shot.png" traverse the symlink target rather than collapsing ".."
// lexically. When EvalSymlinks fails, the uncleaned path is preserved so os.Open
// reports the real filesystem error without redirecting to a different directory.
func resolveMediaPath(raw string) (string, string, error) {
	if resolved, err := filepath.EvalSymlinks(raw); err == nil {
		abs, absErr := filepath.Abs(resolved)
		if absErr != nil {
			return "", "", absErr
		}
		return abs, abs, nil
	}
	return raw, raw, nil
}

func resolveExplicitAttachments(paths []string) ([]explicitAttachment, map[string]int, error) {
	if len(paths) == 0 {
		return nil, nil, nil
	}
	attachments := make([]explicitAttachment, 0, len(paths))
	byKey := make(map[string]int, len(paths))
	for _, raw := range paths {
		if strings.TrimSpace(raw) == "" {
			return nil, nil, errors.New("attachment path must not be empty")
		}
		openPath, key, err := resolveMediaPath(raw)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve attachment %q: %w", raw, err)
		}
		if _, exists := byKey[key]; exists {
			continue
		}
		byKey[key] = len(attachments)
		attachments = append(attachments, explicitAttachment{displayPath: raw, path: openPath, key: key})
	}
	return attachments, byKey, nil
}

func planMarkdownMedia(text string, byKey map[string]int, opts MarkdownMediaOptions) ([]plannedReplacement, [][2]int, error) {
	images, altSpans := parseMarkdownImages(text)
	if len(images) == 0 {
		return nil, altSpans, nil
	}
	planned := make([]plannedReplacement, 0, len(images))
	for _, image := range images {
		path, key, matched, err := matchMarkdownReference(image.destination, opts.ImageDir, byKey)
		if err != nil {
			return nil, nil, err
		}
		if matched {
			planned = append(planned, plannedReplacement{image: image, path: path, key: key, explicit: true})
			continue
		}
		if !opts.AutoImages || opts.SkipDestinations[image.destination] {
			continue
		}
		planned = append(planned, plannedReplacement{image: image, path: path, key: key, explicit: false})
	}
	return planned, altSpans, nil
}

func matchMarkdownReference(dest, imageDir string, byKey map[string]int) (string, string, bool, error) {
	candidate := dest
	if !filepath.IsAbs(candidate) && imageDir != "" {
		// Preserve ".." components after symlinks rather than lexically cleaning via filepath.Join.
		candidate = strings.TrimRight(imageDir, string(filepath.Separator)) + string(filepath.Separator) + dest
	}
	openPath, key, err := resolveMediaPath(candidate)
	if err != nil {
		return "", "", false, err
	}
	if _, ok := byKey[key]; ok {
		return openPath, key, true, nil
	}
	// When the body came from --body-file in another directory, also allow
	// referencing an explicit --attach file by its CWD-relative path if no
	// file exists at the body-file-relative location.
	if imageDir != "" && !filepath.IsAbs(dest) && len(byKey) > 0 {
		if _, statErr := os.Stat(openPath); errors.Is(statErr, os.ErrNotExist) {
			if cwdPath, cwdKey, cwdErr := resolveMediaPath(dest); cwdErr == nil {
				if _, ok := byKey[cwdKey]; ok {
					return cwdPath, cwdKey, true, nil
				}
			}
		}
	}
	return openPath, key, false, nil
}

func stageAllMarkdownMedia(
	ctx context.Context,
	attachments []explicitAttachment,
	planned []plannedReplacement,
	altSpans [][2]int,
	spool *os.File,
) (map[string]stagedMarkdownMedia, []plannedReplacement, error) {
	staged := make(map[string]stagedMarkdownMedia, len(attachments)+len(planned))
	var offset int64
	for _, attachment := range attachments {
		entry, nextOffset, err := stageMediaFile(ctx, attachment.path, true, spool, offset, "attachment")
		if err != nil {
			return nil, nil, err
		}
		staged[attachment.key] = entry
		offset = nextOffset
	}
	replacements := selectMediaReplacements(planned, altSpans, staged)
	for _, item := range replacements {
		if _, exists := staged[item.key]; exists {
			continue
		}
		entry, nextOffset, err := stageMediaFile(ctx, item.path, false, spool, offset, "Markdown image")
		if err != nil {
			return nil, nil, err
		}
		staged[item.key] = entry
		offset = nextOffset
	}
	return staged, replacements, nil
}

func stageMediaFile(
	ctx context.Context,
	path string,
	allowVideo bool,
	spool *os.File,
	offset int64,
	label string,
) (stagedMarkdownMedia, int64, error) {
	media, err := ReadMarkdownMedia(path, allowVideo)
	if err != nil {
		return stagedMarkdownMedia{}, offset, fmt.Errorf("read %s %q: %w", label, path, err)
	}
	if err = ctx.Err(); err != nil {
		return stagedMarkdownMedia{}, offset, err
	}
	if _, err = spool.Write(media.data); err != nil {
		return stagedMarkdownMedia{}, offset, fmt.Errorf("stage %s %q: %w", label, path, err)
	}
	entry := stagedMarkdownMedia{
		offset:   offset,
		size:     len(media.data),
		mimeType: media.MimeType,
		kind:     media.Kind,
		path:     path,
	}
	return entry, offset + int64(len(media.data)), nil
}

func selectMediaReplacements(planned []plannedReplacement, altSpans [][2]int, staged map[string]stagedMarkdownMedia) []plannedReplacement {
	if len(planned) == 0 {
		return nil
	}
	resolved := make([]plannedReplacement, 0, len(planned))
	for _, item := range planned {
		if item.explicit && staged[item.key].kind == MediaVideo {
			// A video reference inside another image's alt text cannot render
			// as a <video> player; leave it unplaced so it appends cleanly.
			if isNestedInsideImageAlt(item.image, altSpans) {
				continue
			}
			item.replaceStart = item.image.nodeStart
			item.replaceEnd = item.image.end
			item.isVideo = true
		} else {
			item.replaceStart = item.image.start
			item.replaceEnd = item.image.end
		}
		resolved = append(resolved, item)
	}
	sort.Slice(resolved, func(i, j int) bool {
		if resolved[i].replaceStart != resolved[j].replaceStart {
			return resolved[i].replaceStart < resolved[j].replaceStart
		}
		return resolved[i].replaceEnd > resolved[j].replaceEnd
	})
	kept := make([]plannedReplacement, 0, len(resolved))
	lastEnd := 0
	for _, item := range resolved {
		if item.replaceStart < lastEnd {
			continue
		}
		kept = append(kept, item)
		lastEnd = item.replaceEnd
	}
	return kept
}

func isNestedInsideImageAlt(image markdownImage, altSpans [][2]int) bool {
	for _, span := range altSpans {
		if span[0] < image.nodeStart && image.end < span[1] {
			return true
		}
	}
	return false
}

func (s *Service) prepareMarkdownMediaUpload(ctx context.Context, repo *tangled.Repo) (func(context.Context) (backend.KnotClient, error), string, error) {
	if repo.DeclarationURI != "" {
		if err := s.VerifyRepositoryClaim(ctx, repo); err != nil {
			return nil, "", err
		}
	}
	if err := s.requireNative(ctx, repo); err != nil {
		return nil, "", err
	}
	pds, _, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, "", err
	}
	owner := backend.StringValue(repo.Value.RepoDid)
	// Mint a fresh service-auth JWT per blob upload so knot2's single-use jti
	// replay protection never rejects subsequent uploads in the same command.
	newClient := func(callCtx context.Context) (backend.KnotClient, error) {
		token, tokenErr := pds.GetServiceAuth(callCtx, owner, "com.atproto.repo.uploadBlob")
		if tokenErr != nil {
			return nil, fmt.Errorf("authorize media upload: %w", tokenErr)
		}
		return s.Knot.New(repo.Value.Knot, token), nil
	}
	return newClient, owner, nil
}

type uploadedMedia struct {
	url   string
	cid   string
	embed tangled.MediaEmbed
}

func (s *Service) preflightMarkdownBodySize(
	owner, text string,
	attachments []explicitAttachment,
	replacements []plannedReplacement,
	staged map[string]stagedMarkdownMedia,
) error {
	placeholderURL := s.BlobWebURL(owner, strings.Repeat("a", standardCIDv1Length))
	preview, err := renderMarkdownMedia(text, attachments, replacements, staged, func(string) (string, error) {
		return placeholderURL, nil
	})
	if err != nil {
		return err
	}
	return validateMarkdownTextLimits(preview)
}

func validateMarkdownTextLimits(text string) error {
	if !utf8.ValidString(text) {
		return errors.New("rendered Markdown body contains invalid UTF-8")
	}
	if len(text) > maxMarkdownTextBytes {
		return fmt.Errorf("rendered Markdown body exceeds %d bytes", maxMarkdownTextBytes)
	}
	if uniseg.GraphemeClusterCount(text) > MaxMarkdownTextGraphemes {
		return fmt.Errorf("rendered Markdown body exceeds %d graphemes", MaxMarkdownTextGraphemes)
	}
	return nil
}

func (s *Service) rewriteMarkdownWithMedia(
	ctx context.Context,
	newClient func(context.Context) (backend.KnotClient, error),
	owner string,
	body *tangled.Markdown,
	attachments []explicitAttachment,
	replacements []plannedReplacement,
	spool *os.File,
	staged map[string]stagedMarkdownMedia,
) (*tangled.Markdown, error) {
	result := *body
	if result.Type == "" {
		result.Type = "org.tangled.markup.markdown"
	}
	uploaded := map[string]uploadedMedia{}
	seenCIDs := map[string]bool{}

	resolveURL := func(key string) (string, error) {
		if item, exists := uploaded[key]; exists {
			return item.url, nil
		}
		file := staged[key]
		destURL, cid, blob, err := s.uploadStagedMarkdownMedia(ctx, newClient, owner, spool, file)
		if err != nil {
			return "", err
		}
		item := uploadedMedia{url: destURL, cid: cid, embed: mediaEmbedForBlob(file.kind, blob)}
		uploaded[key] = item
		if !seenCIDs[cid] {
			seenCIDs[cid] = true
			result.Blobs = append(result.Blobs, item.embed)
		}
		return item.url, nil
	}

	text, err := renderMarkdownMedia(body.Text, attachments, replacements, staged, resolveURL)
	if err != nil {
		return nil, err
	}
	if err = validateMarkdownTextLimits(text); err != nil {
		return nil, err
	}
	result.Text = text
	return &result, nil
}

func renderMarkdownMedia(
	text string,
	attachments []explicitAttachment,
	replacements []plannedReplacement,
	staged map[string]stagedMarkdownMedia,
	resolveURL func(string) (string, error),
) (string, error) {
	placed := map[string]bool{}
	var rewritten strings.Builder
	cursor := 0
	for _, item := range replacements {
		destURL, err := resolveURL(item.key)
		if err != nil {
			return "", err
		}
		placed[item.key] = true
		rewritten.WriteString(text[cursor:item.replaceStart])
		if item.isVideo {
			rewritten.WriteString(renderVideoEmbed(destURL))
		} else {
			rewritten.WriteString("(" + escapeMarkdownDestination(destURL))
			if item.image.title != "" {
				rewritten.WriteString(" \"" + quoteMarkdownImageTitle(item.image.title) + "\"")
			}
			rewritten.WriteString(")")
		}
		cursor = item.replaceEnd
	}
	rewritten.WriteString(text[cursor:])
	return appendUnplacedAttachments(rewritten.String(), attachments, placed, staged, resolveURL)
}

func appendUnplacedAttachments(
	text string,
	attachments []explicitAttachment,
	placed map[string]bool,
	staged map[string]stagedMarkdownMedia,
	resolveURL func(string) (string, error),
) (string, error) {
	var unplaced []explicitAttachment
	for _, attachment := range attachments {
		if !placed[attachment.key] {
			unplaced = append(unplaced, attachment)
		}
	}
	if len(unplaced) == 0 {
		return text, nil
	}
	var out strings.Builder
	first := strings.TrimSpace(text) == ""
	if !first {
		out.WriteString(strings.TrimRight(text, "\r\n"))
	}
	for _, attachment := range unplaced {
		destURL, err := resolveURL(attachment.key)
		if err != nil {
			return "", err
		}
		if !first {
			out.WriteString("\n\n")
		}
		first = false
		if staged[attachment.key].kind == MediaVideo {
			out.WriteString(renderVideoEmbed(destURL))
		} else {
			out.WriteString("![" + escapeMarkdownAltText(filepath.Base(attachment.displayPath)) + "](" + escapeMarkdownDestination(destURL) + ")")
		}
	}
	return out.String(), nil
}

func renderVideoEmbed(destURL string) string {
	return `<video src="` + html.EscapeString(destURL) + `" controls></video>`
}

func mediaEmbedForBlob(kind MediaKind, blob *atproto.Blob) tangled.MediaEmbed {
	if kind == MediaVideo {
		return tangled.MediaEmbed{Type: tangled.VideoEmbedType, Video: blob}
	}
	return tangled.MediaEmbed{Type: tangled.ImageEmbedType, Image: blob}
}

func (s *Service) uploadStagedMarkdownMedia(
	ctx context.Context,
	newClient func(context.Context) (backend.KnotClient, error),
	owner string,
	spool *os.File,
	file stagedMarkdownMedia,
) (string, string, *atproto.Blob, error) {
	data := make([]byte, file.size)
	if _, err := spool.ReadAt(data, file.offset); err != nil {
		return "", "", nil, fmt.Errorf("read staged media: %w", err)
	}
	client, err := newClient(ctx)
	if err != nil {
		return "", "", nil, err
	}
	blob, err := client.UploadBlob(ctx, data, file.mimeType)
	if err != nil {
		return "", "", nil, fmt.Errorf("upload media %q: %w", file.path, err)
	}
	if blob == nil {
		return "", "", nil, errors.New("media upload omitted blob")
	}
	cid, err := parseUploadedMediaCID(blob, file)
	if err != nil {
		return "", "", nil, err
	}
	return s.BlobWebURL(owner, cid), cid, blob, nil
}

func parseUploadedMediaCID(blob *atproto.Blob, file stagedMarkdownMedia) (string, error) {
	cid, err := extractBlobCID(blob)
	if err != nil {
		return "", err
	}
	if blob.Type != "blob" || blob.Size != int64(file.size) || !uploadedMimeMatchesKind(file.kind, blob.MimeType) {
		return "", errors.New("media upload returned inconsistent blob metadata")
	}
	return cid, nil
}

func extractBlobCID(blob *atproto.Blob) (string, error) {
	if blob == nil {
		return "", errors.New("missing blob")
	}
	raw, err := json.Marshal(blob.Ref)
	if err != nil {
		return "", err
	}
	var ref struct {
		Link string `json:"$link"`
	}
	if err = json.Unmarshal(raw, &ref); err != nil {
		return "", fmt.Errorf("invalid uploaded media reference: %w", err)
	}
	if _, err = syntax.ParseCID(ref.Link); err != nil {
		return "", fmt.Errorf("invalid uploaded media CID: %w", err)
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

func uploadedMimeMatchesKind(kind MediaKind, mimeType string) bool {
	switch kind {
	case MediaImage:
		return strings.HasPrefix(mimeType, "image/")
	case MediaVideo:
		return mimeType == "video/mp4"
	default:
		return false
	}
}

func mergeMarkdownBlobs(oldBody map[string]any, text string, fresh []tangled.MediaEmbed) []any {
	var merged []any
	seen := map[string]bool{}
	if isMarkdownBodyMap(oldBody) {
		existing, _ := oldBody["blobs"].([]any)
		for _, raw := range existing {
			entry, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			cid := rawEmbedCID(entry)
			if cid == "" || !strings.Contains(text, cid) || seen[cid] {
				continue
			}
			normalizeEmbedType(entry)
			seen[cid] = true
			merged = append(merged, entry)
		}
	}
	for _, embed := range fresh {
		blob := embed.Image
		if blob == nil {
			blob = embed.Video
		}
		cid, err := extractBlobCID(blob)
		if err != nil || !strings.Contains(text, cid) || seen[cid] {
			continue
		}
		seen[cid] = true
		merged = append(merged, embed)
	}
	return merged
}

func isMarkdownBodyMap(body map[string]any) bool {
	if body == nil {
		return false
	}
	bodyType, _ := body["$type"].(string)
	return bodyType == "" || bodyType == "org.tangled.markup.markdown"
}

func rawEmbedCID(entry map[string]any) string {
	blob, ok := entry["image"].(map[string]any)
	if !ok {
		blob, ok = entry["video"].(map[string]any)
		if !ok {
			return ""
		}
	}
	if ref, ok := blob["ref"].(map[string]any); ok {
		if link, ok := ref["$link"].(string); ok {
			return link
		}
	}
	cid, _ := blob["cid"].(string)
	return cid
}

func normalizeEmbedType(entry map[string]any) {
	if existing, _ := entry["$type"].(string); existing != "" {
		return
	}
	if _, ok := entry["image"].(map[string]any); ok {
		entry["$type"] = tangled.ImageEmbedType
	} else if _, ok := entry["video"].(map[string]any); ok {
		entry["$type"] = tangled.VideoEmbedType
	}
}

// escapeMarkdownAltText escapes characters that could terminate or break a
// Markdown image alt label, matching the Tangled SDK's alt escaping.
func escapeMarkdownAltText(alt string) string {
	var out strings.Builder
	out.Grow(len(alt))
	for _, r := range alt {
		switch r {
		case '\r', '\n':
			out.WriteByte(' ')
		case '\\', '[', ']', '`', '<':
			out.WriteByte('\\')
			out.WriteRune(r)
		default:
			out.WriteRune(r)
		}
	}
	return out.String()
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

func localMarkdownImageDestinations(body string) map[string]bool {
	images := localMarkdownImages(body)
	if len(images) == 0 {
		return nil
	}
	destinations := make(map[string]bool, len(images))
	for _, img := range images {
		destinations[img.destination] = true
	}
	return destinations
}

func mergeMarkdownMentions(text string, existingBody map[string]any, preserveAll bool) []any {
	if !isMarkdownBodyMap(existingBody) {
		return nil
	}
	existingMentions, ok := existingBody["mentions"].([]any)
	if !ok || len(existingMentions) == 0 {
		return nil
	}
	if preserveAll {
		return existingMentions
	}
	seen := map[string]bool{}
	var kept []any
	for _, raw := range existingMentions {
		key, ok := retainedMentionKey(text, raw)
		if ok && !seen[key] {
			seen[key] = true
			kept = append(kept, raw)
		}
	}
	return kept
}

func retainedMentionKey(text string, raw any) (string, bool) {
	obj, ok := raw.(map[string]any)
	if !ok {
		return "", false
	}
	kind, _ := obj["$type"].(string)
	switch kind {
	case MarkdownMentionUserType:
		handle, _ := obj["handle"].(string)
		if handle != "" && containsMentionToken(text, "@"+handle) {
			return kind + ":" + handle, true
		}
	case MarkdownMentionRecType:
		label, _ := obj["label"].(string)
		if label != "" && containsMentionToken(text, "#"+label) {
			return kind + ":" + label, true
		}
	}
	return "", false
}

func containsMentionToken(text, token string) bool {
	for offset := 0; offset < len(text); {
		idx := strings.Index(text[offset:], token)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(token)
		if mentionBoundaryBefore(text[:start]) && mentionBoundaryAfter(text[end:]) {
			return true
		}
		offset = start + 1
	}
	return false
}

func mentionBoundaryBefore(prefix string) bool {
	if prefix == "" {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(prefix)
	return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
}

func mentionBoundaryAfter(suffix string) bool {
	if suffix == "" {
		return true
	}
	r, size := utf8.DecodeRuneInString(suffix)
	if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '/' {
		return false
	}
	if r == '.' && size < len(suffix) {
		next, _ := utf8.DecodeRuneInString(suffix[size:])
		if unicode.IsLetter(next) || unicode.IsDigit(next) {
			return false
		}
	}
	return true
}
