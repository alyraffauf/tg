package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"

	// Register GIF and JPEG decoders for avatar image decoding.
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/tangled"
)

const (
	avatarSize         = 48
	avatarCacheTTL     = 7 * 24 * time.Hour
	avatarMaxBytes     = 1_000_000
	avatarMaxSide      = 4096
	avatarParallel     = 8
	avatarFetchTimeout = 5 * time.Second
)

// ActorAvatars fetches, crops, caches, and returns 48x48 circular PNG avatars
// keyed by actor DID. Missing or undecodable avatars fall back to a
// deterministic circular gradient matching Tangled's avatar generator.
func (s *Service) ActorAvatars(ctx context.Context, dids []string) map[string][]byte {
	unique := dedupeAvatarDIDs(dids)
	if len(unique) == 0 {
		return nil
	}

	fetchCtx, cancel := context.WithTimeout(ctx, avatarFetchTimeout)
	defer cancel()

	cacheDir := avatarCacheDir()
	results := make(map[string][]byte, len(unique))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, avatarParallel)

	for _, did := range unique {
		wg.Add(1)
		go func(actorDID string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-fetchCtx.Done():
				return
			}
			pngBytes := s.loadSingleAvatar(fetchCtx, cacheDir, actorDID)
			if len(pngBytes) == 0 {
				return
			}
			mu.Lock()
			results[actorDID] = pngBytes
			mu.Unlock()
		}(did)
	}
	wg.Wait()
	return results
}

func dedupeAvatarDIDs(dids []string) []string {
	seen := make(map[string]struct{}, len(dids))
	out := make([]string, 0, len(dids))
	for _, did := range dids {
		trimmed := strings.TrimSpace(did)
		if !strings.HasPrefix(trimmed, "did:") {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func (s *Service) loadSingleAvatar(ctx context.Context, cacheDir, did string) []byte {
	var cachePath string
	if cacheDir != "" {
		cachePath = filepath.Join(cacheDir, avatarCacheFileName(did))
		if cached, ok := readCachedAvatar(cachePath); ok {
			return cached
		}
	}

	raw, err := s.fetchAvatarBlob(ctx, did)
	if err != nil {
		// Transient network error: return placeholder without poisoning the cache.
		return avatarPlaceholderPNG(did)
	}

	var encoded []byte
	if len(raw) > 0 {
		encoded = shrinkAvatarPNG(raw)
	}
	if len(encoded) == 0 {
		encoded = avatarPlaceholderPNG(did)
	}
	if cachePath != "" {
		_ = writeCachedAvatar(cachePath, encoded)
	}
	return encoded
}

func (s *Service) fetchAvatarBlob(ctx context.Context, did string) ([]byte, error) {
	if s == nil {
		return nil, errors.New("avatar fetch unavailable without service")
	}
	resolver := s.publicResolver
	if resolver == nil {
		return nil, errors.New("avatar fetch unavailable without public resolver")
	}
	pdsURL, err := resolver.ResolvePDS(ctx, did)
	if err != nil {
		return nil, err
	}
	host := strings.TrimRight(strings.TrimSpace(pdsURL), "/")
	if err = requireHTTPSOrigin(host); err != nil {
		return nil, err
	}
	client := s.avatarHTTPClient
	if client == nil {
		client = atproto.NewPublicHTTPClient(min(s.requestTimeout(), avatarFetchTimeout))
	}
	pds := atproto.NewPublic(host, client)
	record, err := pds.GetRecord(ctx, did, tangled.ActorProfileCollection, "self")
	if err != nil {
		if isAvatarGone(err) {
			return nil, nil
		}
		return nil, err
	}
	cid := extractAvatarCID(record.Value)
	if cid == "" {
		return nil, nil
	}
	blob, err := pds.GetBlobWithLimit(ctx, did, cid, avatarMaxBytes)
	if err != nil {
		if isAvatarGone(err) || errors.Is(err, atproto.ErrBlobTooLarge) {
			return nil, nil
		}
		return nil, err
	}
	return blob, nil
}

func isAvatarGone(err error) bool {
	if apiErr, ok := errors.AsType[*atclient.APIError](err); ok {
		return apiErr.StatusCode >= http.StatusBadRequest &&
			apiErr.StatusCode < http.StatusInternalServerError &&
			apiErr.StatusCode != http.StatusRequestTimeout &&
			apiErr.StatusCode != http.StatusTooManyRequests
	}
	return false
}

func extractAvatarCID(value any) string {
	if value == nil {
		return ""
	}
	var raw []byte
	switch v := value.(type) {
	case json.RawMessage:
		raw = v
	case []byte:
		raw = v
	default:
		encoded, err := json.Marshal(v)
		if err != nil {
			return ""
		}
		raw = encoded
	}
	var payload struct {
		Avatar *struct {
			CID string `json:"cid"`
			Ref *struct {
				Link string `json:"$link"`
			} `json:"ref"`
		} `json:"avatar"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || payload.Avatar == nil {
		return ""
	}
	if payload.Avatar.Ref != nil && payload.Avatar.Ref.Link != "" {
		return payload.Avatar.Ref.Link
	}
	return payload.Avatar.CID
}

func avatarCacheDir() string {
	if xdg := os.Getenv("XDG_CACHE_HOME"); xdg != "" {
		return filepath.Join(xdg, "tg", "avatars")
	}
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		return ""
	}
	return filepath.Join(base, "tg", "avatars")
}

func avatarCacheFileName(did string) string {
	var b strings.Builder
	b.Grow(len(did) + 4)
	for i := range len(did) {
		ch := did[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') {
			b.WriteByte(ch)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", ch)
	}
	b.WriteString(".png")
	return b.String()
}

func readCachedAvatar(path string) ([]byte, bool) {
	lstatInfo, err := os.Lstat(path)
	if err != nil || !isFreshRegularCacheFile(lstatInfo) {
		return nil, false
	}
	//nolint:gosec // cache path is constructed from XDG_CACHE_HOME and percent-encoded DID
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	fstatInfo, err := f.Stat()
	if err != nil || !fstatInfo.Mode().IsRegular() || !os.SameFile(lstatInfo, fstatInfo) {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, avatarMaxBytes+1))
	if err != nil || !isValidCachedAvatarPNG(data) {
		return nil, false
	}
	return data, true
}

func isFreshRegularCacheFile(info os.FileInfo) bool {
	if !info.Mode().IsRegular() {
		return false
	}
	if info.Size() <= 0 || info.Size() > avatarMaxBytes {
		return false
	}
	return time.Since(info.ModTime()) < avatarCacheTTL
}

func isValidCachedAvatarPNG(data []byte) bool {
	if len(data) == 0 || len(data) > avatarMaxBytes {
		return false
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	return err == nil && cfg.Width == avatarSize && cfg.Height == avatarSize
}

func writeCachedAvatar(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".avatar-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func avatarPlaceholderPNG(did string) []byte {
	img := avatarGradientForSeed(did).draw(avatarSize)
	applyCircleMask(img)
	return encodeAvatarPNG(img)
}

func shrinkAvatarPNG(raw []byte) []byte {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > avatarMaxSide || cfg.Height > avatarMaxSide {
		return nil
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	side := min(w, h)
	if side <= 0 {
		return nil
	}
	cropX := bounds.Min.X + (w-side)/2
	cropY := bounds.Min.Y + (h-side)/2
	small := resizeSquareBilinear(src, cropX, cropY, side, avatarSize)
	applyCircleMask(small)
	return encodeAvatarPNG(small)
}

func resizeSquareBilinear(src image.Image, cropX, cropY, side, dstSize int) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, dstSize, dstSize))
	scale := float64(side) / float64(dstSize)
	for y := range dstSize {
		sy := (float64(y)+0.5)*scale - 0.5
		y0 := int(math.Floor(sy))
		y1 := y0 + 1
		wy := sy - float64(y0)
		y0 = clampIndex(y0, side-1)
		y1 = clampIndex(y1, side-1)
		for x := range dstSize {
			sx := (float64(x)+0.5)*scale - 0.5
			x0 := int(math.Floor(sx))
			x1 := x0 + 1
			wx := sx - float64(x0)
			x0 = clampIndex(x0, side-1)
			x1 = clampIndex(x1, side-1)

			c00 := nrgbaAt(src, cropX+x0, cropY+y0)
			c10 := nrgbaAt(src, cropX+x1, cropY+y0)
			c01 := nrgbaAt(src, cropX+x0, cropY+y1)
			c11 := nrgbaAt(src, cropX+x1, cropY+y1)
			dst.SetNRGBA(x, y, bilerpNRGBA(c00, c10, c01, c11, wx, wy))
		}
	}
	return dst
}

func nrgbaAt(img image.Image, x, y int) color.NRGBA {
	return color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA) //nolint:forcetypeassert // NRGBAModel always returns color.NRGBA
}

func bilerpNRGBA(c00, c10, c01, c11 color.NRGBA, wx, wy float64) color.NRGBA {
	lerp := func(v00, v10, v01, v11 uint8) uint8 {
		top := float64(v00)*(1-wx) + float64(v10)*wx
		bot := float64(v01)*(1-wx) + float64(v11)*wx
		return clampByte(top*(1-wy) + bot*wy)
	}
	return color.NRGBA{
		R: lerp(c00.R, c10.R, c01.R, c11.R),
		G: lerp(c00.G, c10.G, c01.G, c11.G),
		B: lerp(c00.B, c10.B, c01.B, c11.B),
		A: lerp(c00.A, c10.A, c01.A, c11.A),
	}
}

func clampIndex(v, hi int) int {
	if v < 0 {
		return 0
	}
	if v > hi {
		return hi
	}
	return v
}

func applyCircleMask(img *image.NRGBA) {
	b := img.Bounds()
	radius := float64(b.Dx()) / 2.0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		dy := float64(y-b.Min.Y) + 0.5 - radius
		for x := b.Min.X; x < b.Max.X; x++ {
			dx := float64(x-b.Min.X) + 0.5 - radius
			coverage := clamp01(radius - math.Hypot(dx, dy) + 0.5)
			c := img.NRGBAAt(x, y)
			c.A = clampByte(float64(c.A) * coverage)
			img.SetNRGBA(x, y, c)
		}
	}
}

func encodeAvatarPNG(img *image.NRGBA) []byte {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil
	}
	return buf.Bytes()
}
