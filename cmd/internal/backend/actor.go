package backend

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"

	// Register GIF and JPEG decoders for avatars.
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"math"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/tangled"
)

// LatestCommitOptions configures LatestCommit destination policy.
type LatestCommitOptions struct {
	// PublicOnly restricts direct host requests to public HTTPS endpoints
	// without following redirects.
	PublicOnly bool
}

// ActorProfile fetches an actor's Tangled profile. When actor is empty, it
// defaults to the currently authenticated account.
func (s *Client) ActorProfile(ctx context.Context, actor string) (*ActorProfileResult, error) {
	did, handle, err := s.resolveActorIdentity(ctx, actor)
	if err != nil {
		return nil, err
	}
	record, err := s.Appview.GetProfile(ctx, did)
	if err != nil && !errors.Is(err, tangled.ErrProfileNotFound) {
		return nil, err
	}
	result := &ActorProfileResult{
		DID:    did,
		Handle: handle,
	}
	if record == nil {
		return result, nil
	}
	result.HasProfile = true
	result.URI = record.URI
	result.CID = record.CID
	result.Description = record.Value.Description
	result.Location = record.Value.Location
	result.Pronouns = record.Value.Pronouns
	if labels := record.Value.Labels; labels != nil && labels.Type == "com.atproto.label.defs#selfLabels" {
		for _, label := range labels.Values {
			result.Labels = append(result.Labels, label.Val)
		}
	}
	result.Links = record.Value.Links
	result.PinnedRepositories = record.Value.PinnedRepositories
	result.PreferredHandle = record.Value.PreferredHandle
	result.Stats = record.Value.Stats
	result.IsOrganization = record.Value.IsOrganization
	return result, nil
}

// ActorActivity fetches an actor's contribution activity graph from Bobbin.
func (s *Client) ActorActivity(ctx context.Context, actor string, months int) (*ActorActivityResult, error) {
	if months == 0 {
		months = 6
	}
	if months < 1 || months > 12 {
		return nil, errors.New("activity months must be between 1 and 12")
	}
	did, handle, err := s.resolveActorIdentity(ctx, actor)
	if err != nil {
		return nil, err
	}
	raw, err := s.Appview.GetProfileActivity(ctx, did, months)
	if err != nil {
		return nil, err
	}
	return &ActorActivityResult{
		DID:       did,
		Handle:    handle,
		Months:    convertActivityMonths(raw.Months),
		Truncated: raw.Truncated,
	}, nil
}

// SearchActors performs handle prefix typeahead search via Bobbin.
func (s *Client) SearchActors(ctx context.Context, prefix string, limit int) (*ActorSearchResult, error) {
	trimmed := strings.TrimSpace(prefix)
	if trimmed == "" || len(trimmed) > 254 {
		return nil, errors.New("search prefix must be between 1 and 254 characters")
	}
	if limit == 0 {
		limit = 10
	}
	if limit < 1 || limit > 100 {
		return nil, errors.New("search limit must be between 1 and 100")
	}
	matches, err := s.Appview.SearchActorsTypeahead(ctx, trimmed, limit)
	if err != nil {
		return nil, err
	}
	actors := make([]ActorSearchMatch, 0, len(matches))
	for _, m := range matches {
		actors = append(actors, ActorSearchMatch{
			DID:    m.DID,
			Handle: m.Handle,
			URI:    m.URI,
		})
	}
	return &ActorSearchResult{Actors: actors}, nil
}

// LatestCommit fetches the latest ATProto commit CID, rev, and parsed timestamp
// for an account handle/DID or a repository (handle/repo or repo DID).
func (s *Client) LatestCommit(ctx context.Context, target string, opts ...LatestCommitOptions) (*LatestCommitResult, error) {
	var options LatestCommitOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	trimmed := strings.TrimSpace(target)
	if strings.Contains(trimmed, "/") {
		return s.latestCommitForRepoTarget(ctx, trimmed, options.PublicOnly)
	}
	did, ident, err := s.resolveDIDWithDoc(ctx, trimmed)
	if err != nil {
		return nil, err
	}
	if knotHost := knotHostFromIdentity(ident); knotHost != "" {
		return s.latestCommitOnKnot(ctx, did, knotHost, options.PublicOnly)
	}
	if strings.HasPrefix(trimmed, "did:") && s.Appview != nil {
		repo, repoErr := s.ResolveRepo(ctx, Target{RepoDID: did})
		if repoErr == nil && repo != nil && repo.Value.Knot != "" {
			return s.latestCommitOnKnot(ctx, did, repo.Value.Knot, options.PublicOnly)
		}
		if repoErr != nil && !isRepoLookupNotFound(repoErr) {
			return nil, fmt.Errorf("check whether %q is a repository DID: %w", did, repoErr)
		}
	}
	pdsURL := PDSURLFromIdentity(ident)
	if pdsURL == "" {
		return nil, fmt.Errorf("%q DID document names neither a knot nor a PDS", did)
	}
	return s.latestCommitOnPDS(ctx, did, pdsURL, options.PublicOnly)
}

func isRepoLookupNotFound(err error) bool {
	if tangled.IsNotFound(err) {
		return true
	}
	if apiErr, ok := errors.AsType[*atclient.APIError](err); ok {
		return apiErr.Name == "NotFound" || apiErr.Name == "RepoNotFound"
	}
	return false
}

func (s *Client) latestCommitForRepoTarget(ctx context.Context, raw string, publicOnly bool) (*LatestCommitResult, error) {
	parsed, err := ParseTarget(raw)
	if err != nil {
		return nil, err
	}
	repo, err := s.ResolveRepo(ctx, parsed)
	if err != nil {
		return nil, err
	}
	repoDID := StringValue(repo.Value.RepoDid)
	if repoDID == "" {
		return nil, fmt.Errorf("repository %q has no DID", parsed.String())
	}
	if repo.Value.Knot == "" {
		return nil, fmt.Errorf("repository %q has no knot host", parsed.String())
	}
	return s.latestCommitOnKnot(ctx, repoDID, repo.Value.Knot, publicOnly)
}

func (s *Client) latestCommitOnKnot(ctx context.Context, did, knotHost string, publicOnly bool) (*LatestCommitResult, error) {
	hostURL := normalizeServiceOrigin(knotHost)
	var commit *atproto.LatestCommit
	var err error
	if publicOnly {
		if checkErr := requireHTTPSOrigin(hostURL); checkErr != nil {
			return nil, checkErr
		}
		commit, err = atproto.NewPublic(hostURL, atproto.NewPublicHTTPClient(s.RequestTimeout())).GetLatestCommit(ctx, did)
	} else {
		commit, err = s.Knot.NewPublic(knotHost).GetLatestCommit(ctx, did)
	}
	if err != nil {
		return nil, err
	}
	return &LatestCommitResult{
		DID:      did,
		HostKind: "knot",
		Host:     hostURL,
		CID:      commit.CID,
		Rev:      commit.Rev,
		Time:     commit.Time,
	}, nil
}

func (s *Client) latestCommitOnPDS(ctx context.Context, did, pdsURL string, publicOnly bool) (*LatestCommitResult, error) {
	hostURL := strings.TrimRight(strings.TrimSpace(pdsURL), "/")
	var commit *atproto.LatestCommit
	var err error
	if publicOnly {
		if checkErr := requireHTTPSOrigin(hostURL); checkErr != nil {
			return nil, checkErr
		}
		commit, err = atproto.NewPublic(hostURL, atproto.NewPublicHTTPClient(s.RequestTimeout())).GetLatestCommit(ctx, did)
	} else {
		pds, _, pdsErr := s.Sessions.PublicPDS(ctx, did)
		if pdsErr != nil {
			return nil, pdsErr
		}
		commit, err = pds.GetLatestCommit(ctx, did)
	}
	if err != nil {
		return nil, err
	}
	return &LatestCommitResult{
		DID:      did,
		HostKind: "pds",
		Host:     hostURL,
		CID:      commit.CID,
		Rev:      commit.Rev,
		Time:     commit.Time,
	}, nil
}

func (s *Client) resolveActorIdentity(ctx context.Context, raw string) (did, handle string, err error) {
	did, ident, err := s.resolveDIDWithDoc(ctx, raw)
	if err != nil {
		return "", "", err
	}
	if ident != nil && !ident.Handle.IsInvalidHandle() && ident.Handle.String() != "" {
		handle = ident.Handle.String()
	}
	return did, handle, nil
}

func (s *Client) resolveDIDWithDoc(ctx context.Context, raw string) (string, *identity.Identity, error) {
	trimmed := strings.TrimPrefix(strings.TrimSpace(raw), "@")
	if trimmed == "" {
		currentDID, err := s.Sessions.CurrentDID(ctx)
		if err != nil {
			return "", nil, err
		}
		trimmed = currentDID
	}
	if strings.HasPrefix(trimmed, "did:") {
		if _, err := syntax.ParseDID(trimmed); err != nil {
			return "", nil, fmt.Errorf("invalid DID %q: %w", trimmed, err)
		}
		ident, err := s.Resolver.ResolveDID(ctx, trimmed)
		if err != nil {
			return "", nil, err
		}
		return ident.DID.String(), ident, nil
	}
	ident, err := s.Resolver.ResolveHandle(ctx, trimmed)
	if err != nil {
		return "", nil, err
	}
	return ident.DID.String(), ident, nil
}

func knotHostFromIdentity(ident *identity.Identity) string {
	if ident == nil {
		return ""
	}
	svc, ok := ident.Services["tangled_knot"]
	if !ok || svc.Type != "TangledKnot" || svc.URL == "" {
		return ""
	}
	u, err := url.Parse(svc.URL)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Host
}

func PDSURLFromIdentity(ident *identity.Identity) string {
	if ident == nil {
		return ""
	}
	for _, svc := range ident.Services {
		if svc.Type == "AtprotoPersonalDataServer" && svc.URL != "" {
			return svc.URL
		}
	}
	return ""
}

func normalizeServiceOrigin(host string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(host), "/")
	if strings.Contains(trimmed, "://") {
		return trimmed
	}
	return "https://" + trimmed
}

func requireHTTPSOrigin(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("restricted probe requires an https origin, got %q", rawURL)
	}
	return nil
}

func convertActivityMonths(raw []tangled.ActivityMonth) []ActorActivityMonth {
	months := make([]ActorActivityMonth, 0, len(raw))
	for _, m := range raw {
		months = append(months, ActorActivityMonth{
			Start:           m.Start,
			Commits:         m.Commits,
			CommitRepoCount: m.CommitRepoCount,
			CommitRepos:     convertActivityCommitRepos(m.CommitRepos),
			Issues:          convertActivityTickets(m.Issues),
			Pulls:           convertActivityTickets(m.Pulls),
			Repos:           convertActivityRepos(m.Repos),
		})
	}
	return months
}

func convertActivityRepoRef(ref tangled.ActivityRepoRef) ActorActivityRepoRef {
	return ActorActivityRepoRef{
		DID:         ref.DID,
		Name:        ref.Name,
		OwnerDID:    ref.OwnerDID,
		OwnerHandle: ref.OwnerHandle,
		URI:         ref.URI,
	}
}

func convertActivityCommitRepos(raw []tangled.ActivityCommitRepo) []ActorActivityCommitRepo {
	out := make([]ActorActivityCommitRepo, 0, len(raw))
	for _, cr := range raw {
		recent := make([]ActorActivityCommit, 0, len(cr.Recent))
		for _, c := range cr.Recent {
			recent = append(recent, ActorActivityCommit{SHA: c.SHA, Subject: c.Subject})
		}
		out = append(out, ActorActivityCommitRepo{
			Commits: cr.Commits,
			Recent:  recent,
			Repo:    convertActivityRepoRef(cr.Repo),
		})
	}
	return out
}

func convertActivityTickets(raw []tangled.ActivityTicket) []ActorActivityTicket {
	out := make([]ActorActivityTicket, 0, len(raw))
	for _, t := range raw {
		out = append(out, ActorActivityTicket{
			CommentCount: t.CommentCount,
			CreatedAt:    t.CreatedAt,
			Repo:         convertActivityRepoRef(t.Repo),
			State:        t.State,
			Title:        t.Title,
			URI:          t.URI,
		})
	}
	return out
}

func convertActivityRepos(raw []tangled.ActivityRepo) []ActorActivityRepo {
	out := make([]ActorActivityRepo, 0, len(raw))
	for _, r := range raw {
		out = append(out, ActorActivityRepo{
			Description: r.Description,
			Kind:        r.Kind,
			Repo:        convertActivityRepoRef(r.Repo),
		})
	}
	return out
}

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
func (s *Client) ActorAvatars(ctx context.Context, dids []string) map[string][]byte {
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

func (s *Client) loadSingleAvatar(ctx context.Context, cacheDir, did string) []byte {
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

func (s *Client) fetchAvatarBlob(ctx context.Context, did string) ([]byte, error) {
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
		client = atproto.NewPublicHTTPClient(min(s.RequestTimeout(), avatarFetchTimeout))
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

var avatarGradientPalette = [7]color.NRGBA{
	{R: 0xf0, G: 0x71, B: 0x78, A: 0xff},
	{R: 0xf7, G: 0x8c, B: 0x6c, A: 0xff},
	{R: 0xff, G: 0xcb, B: 0x6b, A: 0xff},
	{R: 0xc3, G: 0xe8, B: 0x8d, A: 0xff},
	{R: 0x89, G: 0xdd, B: 0xff, A: 0xff},
	{R: 0x82, G: 0xaa, B: 0xff, A: 0xff},
	{R: 0xc7, G: 0x92, B: 0xea, A: 0xff},
}

type gradientStop struct {
	offset float64
	color  color.NRGBA
}

type gradientGlow struct {
	x       float64
	y       float64
	r       float64
	opacity float64
	color   color.NRGBA
}

type avatarGradient struct {
	angle float64
	stops []gradientStop
	glow  gradientGlow
}

type mulberry32 uint32

func (m *mulberry32) next() float64 {
	*m += 0x6d2b79f5
	a := uint32(*m)
	t := (a ^ (a >> 15)) * (1 | a)
	t = (t + ((t ^ (t >> 7)) * (61 | t))) ^ t
	return float64(t^(t>>14)) / 4294967296.0
}

func hashAvatarSeed(seed string) uint32 {
	var h uint32 = 2166136261
	for _, unit := range utf16.Encode([]rune(seed)) {
		h = (h ^ uint32(unit)) * 16777619
	}
	return h
}

func roundPlaces(value, scale float64) float64 {
	return math.Round(value*scale) / scale
}

func avatarGradientForSeed(seed string) avatarGradient {
	rand := mulberry32(hashAvatarSeed(seed))
	angle := math.Round(rand.next() * 360.0)
	count := 3 + int(rand.next()*3.0)
	direction := 1
	if rand.next() < 0.5 {
		direction = -1
	}
	paletteLen := len(avatarGradientPalette)
	start := int(rand.next() * float64(paletteLen))
	stops := make([]gradientStop, count)
	for i := range count {
		idx := ((start+direction*i)%paletteLen + paletteLen) % paletteLen
		stops[i] = gradientStop{
			offset: roundPlaces(float64(i)/float64(count-1)*100.0, 10),
			color:  avatarGradientPalette[idx],
		}
	}
	glow := gradientGlow{
		x:       roundPlaces(0.2+rand.next()*0.6, 100),
		y:       roundPlaces(0.15+rand.next()*0.5, 100),
		r:       roundPlaces(0.55+rand.next()*0.35, 100),
		opacity: roundPlaces(0.25+rand.next()*0.2, 100),
		color:   avatarGradientPalette[int(rand.next()*float64(paletteLen))%paletteLen],
	}
	return avatarGradient{angle: angle, stops: stops, glow: glow}
}

func (g avatarGradient) draw(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	rad := -g.angle * math.Pi / 180.0
	sin, cos := math.Sin(rad), math.Cos(rad)
	fSize := float64(size)
	for y := range size {
		py := (float64(y) + 0.5) / fSize
		dy := py - 0.5
		for x := range size {
			px := (float64(x) + 0.5) / fSize
			dx := px - 0.5
			gx := 0.5 + dx*cos - dy*sin
			gy := 0.5 + dx*sin + dy*cos
			baseR, baseG, baseB := g.linear(clamp01((gx + gy) / 2.0))
			dist := math.Hypot(px-g.glow.x, py-g.glow.y) / g.glow.r
			alpha := g.glow.opacity * (1.0 - clamp01(dist))
			img.SetNRGBA(x, y, color.NRGBA{
				R: clampByte(baseR + (float64(g.glow.color.R)-baseR)*alpha),
				G: clampByte(baseG + (float64(g.glow.color.G)-baseG)*alpha),
				B: clampByte(baseB + (float64(g.glow.color.B)-baseB)*alpha),
				A: 0xff,
			})
		}
	}
	return img
}

func (g avatarGradient) linear(t float64) (r, gr, b float64) {
	pct := t * 100.0
	after := len(g.stops) - 1
	for i, stop := range g.stops {
		if stop.offset >= pct {
			after = i
			break
		}
	}
	if after == 0 {
		c := g.stops[0].color
		return float64(c.R), float64(c.G), float64(c.B)
	}
	from, to := g.stops[after-1], g.stops[after]
	span := math.Max(to.offset-from.offset, 1e-9)
	mix := clamp01((pct - from.offset) / span)
	return float64(from.color.R) + (float64(to.color.R)-float64(from.color.R))*mix,
		float64(from.color.G) + (float64(to.color.G)-float64(from.color.G))*mix,
		float64(from.color.B) + (float64(to.color.B)-float64(from.color.B))*mix
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func clampByte(v float64) uint8 {
	rounded := math.Round(v)
	if rounded <= 0 {
		return 0
	}
	if rounded >= 255 {
		return 255
	}
	return uint8(rounded)
}

// InspectIdentity resolves a DID or handle and classifies it as account, repo,
// knot, or spindle based on its DID document services.
func (s *Client) InspectIdentity(ctx context.Context, raw string) (*IdentityResult, error) {
	trimmed := strings.TrimPrefix(strings.TrimSpace(raw), "@")
	if trimmed == "" {
		return nil, errors.New("DID or handle is required")
	}
	var ident *identity.Identity
	var err error
	if strings.HasPrefix(trimmed, "did:") {
		if _, parseErr := syntax.ParseDID(trimmed); parseErr != nil {
			return nil, fmt.Errorf("invalid DID %q: %w", trimmed, parseErr)
		}
		ident, err = s.Resolver.ResolveDID(ctx, trimmed)
	} else {
		ident, err = s.Resolver.ResolveHandle(ctx, trimmed)
	}
	if err != nil {
		return nil, err
	}
	return classifyIdentity(ident), nil
}

func classifyIdentity(ident *identity.Identity) *IdentityResult {
	did := ident.DID.String()
	handle := ""
	if !ident.Handle.IsInvalidHandle() && ident.Handle.String() != "" {
		handle = ident.Handle.String()
	}

	services, pds, knotHost, spindleHost := extractIdentityServices(ident.Services)
	kind := identityKind(did, knotHost, spindleHost)

	return &IdentityResult{
		DID:      did,
		Kind:     kind,
		Handle:   handle,
		PDS:      pds,
		Knot:     knotHost,
		Spindle:  spindleHost,
		Services: services,
	}
}

func extractIdentityServices(raw map[string]identity.ServiceEndpoint) ([]IdentityService, string, string, string) {
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	services := make([]IdentityService, 0, len(keys))
	var pds, knotHost, spindleHost string
	for _, key := range keys {
		svc := raw[key]
		id := key
		if !strings.HasPrefix(id, "#") {
			id = "#" + id
		}
		services = append(services, IdentityService{
			ID:       id,
			Type:     svc.Type,
			Endpoint: svc.URL,
		})
		switch {
		case key == "atproto_pds" && svc.Type == "AtprotoPersonalDataServer":
			pds = svc.URL
		case key == "tangled_knot" && svc.Type == "TangledKnot":
			knotHost = hostFromURL(svc.URL)
		case key == "tangled_spindle" && svc.Type == "TangledSpindle":
			spindleHost = hostFromURL(svc.URL)
		}
	}
	return services, pds, knotHost, spindleHost
}

func identityKind(did, knotHost, spindleHost string) string {
	if didWebHost, ok := didWebHostname(did); ok {
		if knotHost != "" && strings.EqualFold(didWebHost, knotHost) {
			return "knot"
		}
		if spindleHost != "" && strings.EqualFold(didWebHost, spindleHost) {
			return "spindle"
		}
	}
	if knotHost != "" {
		return "repo"
	}
	return "account"
}

func hostFromURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Host)
}

func didWebHostname(did string) (string, bool) {
	rest, ok := strings.CutPrefix(did, "did:web:")
	if !ok || rest == "" {
		return "", false
	}
	decoded, err := url.PathUnescape(rest)
	if err != nil || decoded == "" {
		return "", false
	}
	return strings.ToLower(decoded), true
}

// APIOptions configures a generic XRPC call to the Tangled appview.
type APIOptions struct {
	NSID   string
	Method string
	Fields []string
}

// CallAPI invokes a generic GET or POST XRPC method on the configured appview.
func (s *Client) CallAPI(ctx context.Context, opts APIOptions) (*APIResult, error) {
	if s == nil || s.Appview == nil {
		return nil, errors.New("appview client is not configured")
	}
	nsid, err := syntax.ParseNSID(strings.TrimSpace(opts.NSID))
	if err != nil {
		return nil, fmt.Errorf("invalid XRPC NSID %q: %w", opts.NSID, err)
	}
	method, err := normalizeXRPCMethod(opts.Method)
	if err != nil {
		return nil, err
	}
	fields, err := parseXRPCFields(opts.Fields)
	if err != nil {
		return nil, err
	}

	req := tangled.XRPCRequest{
		NSID:   nsid,
		Method: method,
	}
	switch method {
	case http.MethodGet:
		req.Query = fields
	case http.MethodPost:
		body, bodyErr := encodeXRPCPOSTBody(fields)
		if bodyErr != nil {
			return nil, bodyErr
		}
		req.Body = body
	}

	resp, err := s.Appview.DoXRPC(ctx, req)
	if err != nil {
		return nil, err
	}

	return buildAPIResult(nsid.String(), method, resp), nil
}

func buildAPIResult(nsid, method string, resp *tangled.XRPCResponse) *APIResult {
	result := &APIResult{
		NSID:        nsid,
		Method:      method,
		Status:      resp.Status,
		ContentType: resp.ContentType,
		Raw:         resp.Body,
	}
	trimmed := bytes.TrimSpace(resp.Body)
	if len(trimmed) > 0 && isJSONContentType(resp.ContentType) && utf8.Valid(trimmed) && json.Valid(trimmed) {
		result.Data = json.RawMessage(trimmed)
		return result
	}
	if len(resp.Body) > 0 {
		if utf8.Valid(resp.Body) && bytes.IndexByte(resp.Body, 0) < 0 {
			result.Encoding = "utf-8"
			result.Body = string(resp.Body)
		} else {
			result.Encoding = "base64"
			result.Body = base64.StdEncoding.EncodeToString(resp.Body)
		}
	}
	return result
}

func normalizeXRPCMethod(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "get":
		return http.MethodGet, nil
	case "post":
		return http.MethodPost, nil
	default:
		return "", fmt.Errorf("invalid HTTP method %q: expected get or post", raw)
	}
}

func parseXRPCFields(raw []string) ([]tangled.XRPCField, error) {
	fields := make([]tangled.XRPCField, 0, len(raw))
	for _, entry := range raw {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			return nil, fmt.Errorf("invalid field %q: expected KEY=VALUE", entry)
		}
		fields = append(fields, tangled.XRPCField{Key: key, Value: value})
	}
	return fields, nil
}

func encodeXRPCPOSTBody(fields []tangled.XRPCField) ([]byte, error) {
	body := make(map[string]json.RawMessage, len(fields))
	for _, field := range fields {
		value, err := parseXRPCJSONFieldValue(field.Value)
		if err != nil {
			return nil, fmt.Errorf("encode field %q: %w", field.Key, err)
		}
		body[field.Key] = value
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal XRPC request body: %w", err)
	}
	return data, nil
}

func parseXRPCJSONFieldValue(raw string) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace([]byte(raw))
	if len(trimmed) > 0 && utf8.Valid(trimmed) && json.Valid(trimmed) {
		return json.RawMessage(trimmed), nil
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(encoded), nil
}

func isJSONContentType(contentType string) bool {
	if strings.TrimSpace(contentType) == "" {
		return true
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	mediaType = strings.ToLower(mediaType)
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}
