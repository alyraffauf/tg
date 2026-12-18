package backend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bluesky-social/indigo/atproto/identity"

	"github.com/alyraffauf/tg/atproto"
)

func makeSolidPNG(t *testing.T, w, h int, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type staticPDSResolver struct {
	pdsURL string
	err    error
}

func (r staticPDSResolver) ResolveHandle(context.Context, string) (*identity.Identity, error) {
	return nil, r.err
}

func (r staticPDSResolver) ResolveDID(context.Context, string) (*identity.Identity, error) {
	return nil, r.err
}

func (r staticPDSResolver) ResolvePDS(context.Context, string) (string, error) {
	if r.err != nil {
		return "", r.err
	}
	return r.pdsURL, nil
}

func TestShrinkAvatarPNGCropsResizesAndAppliesCircleMask(t *testing.T) {
	raw := makeSolidPNG(t, 300, 120, color.NRGBA{R: 10, G: 20, B: 30, A: 255})
	out := shrinkAvatarPNG(raw)
	if len(out) == 0 {
		t.Fatal("shrinkAvatarPNG returned empty bytes")
	}
	decoded, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("decode output PNG: %v", err)
	}
	b := decoded.Bounds()
	if b.Dx() != avatarSize || b.Dy() != avatarSize {
		t.Fatalf("dimensions = %dx%d, want %dx%d", b.Dx(), b.Dy(), avatarSize, avatarSize)
	}
	if a := nrgbaAt(decoded, 0, 0).A; a != 0 {
		t.Errorf("top-left corner alpha = %d, want 0", a)
	}
	if a := nrgbaAt(decoded, avatarSize-1, avatarSize-1).A; a != 0 {
		t.Errorf("bottom-right corner alpha = %d, want 0", a)
	}
	center := nrgbaAt(decoded, avatarSize/2, avatarSize/2)
	if center != (color.NRGBA{R: 10, G: 20, B: 30, A: 255}) {
		t.Errorf("center pixel = %+v, want {10 20 30 255}", center)
	}
	if a := nrgbaAt(decoded, avatarSize/2, 0).A; a < 245 {
		t.Errorf("top edge center alpha = %d, want >= 245", a)
	}
}

func TestShrinkAvatarPNGRejectsInvalidInput(t *testing.T) {
	if got := shrinkAvatarPNG([]byte("not an image")); got != nil {
		t.Fatalf("expected nil for broken image, got %d bytes", len(got))
	}
}

func TestAvatarPlaceholderGradientIsDeterministic(t *testing.T) {
	a1 := avatarPlaceholderPNG("did:plc:alice")
	a2 := avatarPlaceholderPNG("did:plc:alice")
	b := avatarPlaceholderPNG("did:plc:bob")
	if len(a1) == 0 {
		t.Fatal("empty placeholder PNG")
	}
	if !bytes.Equal(a1, a2) {
		t.Fatal("placeholder PNG should be deterministic for the same DID")
	}
	if bytes.Equal(a1, b) {
		t.Fatal("placeholder PNG should differ across DIDs")
	}
}

func TestAvatarCacheValidationAndTTLExpiry(t *testing.T) {
	if got := avatarCacheFileName("did:web:x.test%3A8080"); got != "did%3Aweb%3Ax%2Etest%253A8080.png" {
		t.Fatalf("avatarCacheFileName = %q", got)
	}

	validPNG := makeSolidPNG(t, avatarSize, avatarSize, color.NRGBA{R: 1, G: 2, B: 3, A: 255})
	dir := t.TempDir()
	path := filepath.Join(dir, "avatars", avatarCacheFileName("did:plc:alice"))
	if err := writeCachedAvatar(path, validPNG); err != nil {
		t.Fatalf("writeCachedAvatar: %v", err)
	}
	if got, ok := readCachedAvatar(path); !ok || !bytes.Equal(got, validPNG) {
		t.Fatalf("readCachedAvatar did not return valid cached PNG")
	}

	// Expired entry is ignored.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	old := info.ModTime().Add(-avatarCacheTTL - time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if _, ok := readCachedAvatar(path); ok {
		t.Fatal("expired avatar cache entry should not be returned")
	}

	// Corrupt non-PNG bytes are rejected as a cache miss.
	corruptPath := filepath.Join(dir, "avatars", "corrupt.png")
	if err := writeCachedAvatar(corruptPath, []byte("not a png")); err != nil {
		t.Fatal(err)
	}
	if _, ok := readCachedAvatar(corruptPath); ok {
		t.Fatal("corrupt cache entry should be treated as cache miss")
	}

	// Wrong-dimension PNG is rejected as a cache miss.
	wrongDimPath := filepath.Join(dir, "avatars", "wrongdim.png")
	if err := writeCachedAvatar(wrongDimPath, makeSolidPNG(t, 16, 16, color.NRGBA{A: 255})); err != nil {
		t.Fatal(err)
	}
	if _, ok := readCachedAvatar(wrongDimPath); ok {
		t.Fatal("wrong-dimension cached PNG should be treated as cache miss")
	}

	// Oversized file (> avatarMaxBytes) is rejected before reading.
	oversizedPath := filepath.Join(dir, "avatars", "oversized.png")
	if err := writeCachedAvatar(oversizedPath, bytes.Repeat([]byte("A"), avatarMaxBytes+1)); err != nil {
		t.Fatal(err)
	}
	if _, ok := readCachedAvatar(oversizedPath); ok {
		t.Fatal("oversized cache file should be treated as cache miss")
	}

	// Symlink entry is rejected.
	if err := writeCachedAvatar(path, validPNG); err != nil {
		t.Fatal(err)
	}
	symlinkPath := filepath.Join(dir, "avatars", "link.png")
	if err := os.Symlink(path, symlinkPath); err != nil {
		t.Fatal(err)
	}
	if _, ok := readCachedAvatar(symlinkPath); ok {
		t.Fatal("symlink cache entry should be rejected")
	}
}

func TestActorAvatarsFetchCacheAndFallback(t *testing.T) {
	t.Run("fetches profile blob from PDS and caches resized PNG", func(t *testing.T) {
		cacheHome := t.TempDir()
		t.Setenv("XDG_CACHE_HOME", cacheHome)

		rawAvatar := makeSolidPNG(t, 96, 96, color.NRGBA{R: 25, G: 120, B: 210, A: 255})
		var recordHits atomic.Int32
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/xrpc/com.atproto.repo.getRecord":
				recordHits.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, `{"uri":"at://did:plc:alice/org.tangled.actor.profile/self","value":{"$type":"org.tangled.actor.profile","avatar":{"ref":{"$link":"bafkreiavatar"}}}}`)
			case "/xrpc/com.atproto.sync.getBlob":
				w.Header().Set("Content-Type", "image/png")
				_, _ = w.Write(rawAvatar)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(server.Close)

		svc := &Client{
			publicResolver:   staticPDSResolver{pdsURL: server.URL},
			avatarHTTPClient: server.Client(),
		}

		avatars := svc.ActorAvatars(context.Background(), []string{"did:plc:alice", "did:plc:alice", "not-a-did"})
		if len(avatars) != 1 {
			t.Fatalf("len(avatars) = %d, want 1", len(avatars))
		}
		decoded, err := png.Decode(bytes.NewReader(avatars["did:plc:alice"]))
		if err != nil {
			t.Fatalf("decode fetched avatar: %v", err)
		}
		center := nrgbaAt(decoded, avatarSize/2, avatarSize/2)
		if center != (color.NRGBA{R: 25, G: 120, B: 210, A: 255}) {
			t.Fatalf("fetched avatar center = %+v, want {25 120 210 255}", center)
		}
		if got := recordHits.Load(); got != 1 {
			t.Fatalf("recordHits = %d, want 1", got)
		}

		// Second call hits the validated disk cache without contacting the PDS again.
		cached := svc.ActorAvatars(context.Background(), []string{"did:plc:alice"})
		if got := recordHits.Load(); got != 1 {
			t.Fatalf("expected cache hit; recordHits = %d, want 1", got)
		}
		if !bytes.Equal(cached["did:plc:alice"], avatars["did:plc:alice"]) {
			t.Fatal("cached avatar bytes differ from first fetch")
		}
	})

	t.Run("missing profile returns deterministic gradient and caches it", func(t *testing.T) {
		cacheHome := t.TempDir()
		t.Setenv("XDG_CACHE_HOME", cacheHome)

		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(w, `{"error":"RecordNotFound","message":"not found"}`)
		}))
		t.Cleanup(server.Close)

		svc := &Client{
			publicResolver:   staticPDSResolver{pdsURL: server.URL},
			avatarHTTPClient: server.Client(),
		}

		avatars := svc.ActorAvatars(context.Background(), []string{"did:plc:missing"})
		want := avatarPlaceholderPNG("did:plc:missing")
		if !bytes.Equal(avatars["did:plc:missing"], want) {
			t.Fatal("missing profile did not return deterministic gradient placeholder")
		}
		cachePath := filepath.Join(cacheHome, "tg", "avatars", avatarCacheFileName("did:plc:missing"))
		if _, err := os.Stat(cachePath); err != nil {
			t.Fatalf("expected missing-avatar gradient to be cached: %v", err)
		}
	})

	t.Run("transient error returns gradient without poisoning cache", func(t *testing.T) {
		cacheHome := t.TempDir()
		t.Setenv("XDG_CACHE_HOME", cacheHome)

		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		t.Cleanup(server.Close)

		svc := &Client{
			publicResolver:   staticPDSResolver{pdsURL: server.URL},
			avatarHTTPClient: server.Client(),
		}

		avatars := svc.ActorAvatars(context.Background(), []string{"did:plc:flaky"})
		want := avatarPlaceholderPNG("did:plc:flaky")
		if !bytes.Equal(avatars["did:plc:flaky"], want) {
			t.Fatal("transient error did not return gradient placeholder")
		}
		cachePath := filepath.Join(cacheHome, "tg", "avatars", avatarCacheFileName("did:plc:flaky"))
		if _, err := os.Stat(cachePath); !os.IsNotExist(err) {
			t.Fatalf("transient error must not write cache file, stat err = %v", err)
		}
	})

	t.Run("rejects private loopback PDS endpoints by default", func(t *testing.T) {
		cacheHome := t.TempDir()
		t.Setenv("XDG_CACHE_HOME", cacheHome)

		var hits atomic.Int32
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(server.Close)

		// No custom avatarHTTPClient -> uses production atproto.NewPublicHTTPClient.
		svc := &Client{
			publicResolver: staticPDSResolver{pdsURL: server.URL},
		}

		avatars := svc.ActorAvatars(context.Background(), []string{"did:plc:ssrf"})
		if hits.Load() != 0 {
			t.Fatalf("private loopback PDS was contacted %d times, want 0", hits.Load())
		}
		if !bytes.Equal(avatars["did:plc:ssrf"], avatarPlaceholderPNG("did:plc:ssrf")) {
			t.Fatal("blocked private PDS should fall back to deterministic gradient")
		}
		cachePath := filepath.Join(cacheHome, "tg", "avatars", avatarCacheFileName("did:plc:ssrf"))
		if _, err := os.Stat(cachePath); !os.IsNotExist(err) {
			t.Fatalf("blocked private PDS error must not write cache file, stat err = %v", err)
		}
	})

	t.Run("refuses HTTP redirects during avatar fetch", func(t *testing.T) {
		cacheHome := t.TempDir()
		t.Setenv("XDG_CACHE_HOME", cacheHome)

		var targetHits atomic.Int32
		target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			targetHits.Add(1)
			_, _ = w.Write(makeSolidPNG(t, 48, 48, color.NRGBA{R: 255, A: 255}))
		}))
		t.Cleanup(target.Close)

		redirector := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/xrpc/com.atproto.repo.getRecord":
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, `{"uri":"at://did:plc:redir/org.tangled.actor.profile/self","value":{"avatar":{"ref":{"$link":"bafkreiredir"}}}}`)
			case "/xrpc/com.atproto.sync.getBlob":
				http.Redirect(w, r, target.URL+"/secret", http.StatusFound)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(redirector.Close)

		client := redirector.Client()
		client.CheckRedirect = atproto.NewPublicHTTPClient(time.Second).CheckRedirect
		svc := &Client{
			publicResolver:   staticPDSResolver{pdsURL: redirector.URL},
			avatarHTTPClient: client,
		}

		avatars := svc.ActorAvatars(context.Background(), []string{"did:plc:redir"})
		if targetHits.Load() != 0 {
			t.Fatalf("redirect target was contacted %d times, want 0", targetHits.Load())
		}
		if !bytes.Equal(avatars["did:plc:redir"], avatarPlaceholderPNG("did:plc:redir")) {
			t.Fatal("redirect failure should fall back to deterministic gradient")
		}
	})

	t.Run("aborts oversized streamed blob at avatarMaxBytes limit", func(t *testing.T) {
		cacheHome := t.TempDir()
		t.Setenv("XDG_CACHE_HOME", cacheHome)

		var bytesWritten atomic.Int64
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/xrpc/com.atproto.repo.getRecord":
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, `{"uri":"at://did:plc:huge/org.tangled.actor.profile/self","value":{"avatar":{"ref":{"$link":"bafkreihuge"}}}}`)
			case "/xrpc/com.atproto.sync.getBlob":
				w.Header().Set("Content-Type", "image/png")
				chunk := bytes.Repeat([]byte("X"), 64*1024)
				for range 64 { // 4 MiB total if fully read
					n, err := w.Write(chunk)
					bytesWritten.Add(int64(n))
					if err != nil {
						return
					}
					if flusher, ok := w.(http.Flusher); ok {
						flusher.Flush()
					}
				}
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(server.Close)

		svc := &Client{
			publicResolver:   staticPDSResolver{pdsURL: server.URL},
			avatarHTTPClient: server.Client(),
		}

		blob, err := svc.fetchAvatarBlob(context.Background(), "did:plc:huge")
		if err != nil {
			t.Fatalf("fetchAvatarBlob error = %v, want nil fallback for oversized blob", err)
		}
		if blob != nil {
			t.Fatalf("expected nil blob for oversized response, got %d bytes", len(blob))
		}
		// Verify direct GetBlobWithLimit returns ErrBlobTooLarge.
		pds := atproto.NewPublic(server.URL, server.Client())
		_, limitErr := pds.GetBlobWithLimit(context.Background(), "did:plc:huge", "bafkreihuge", avatarMaxBytes)
		if !errors.Is(limitErr, atproto.ErrBlobTooLarge) {
			t.Fatalf("GetBlobWithLimit error = %v, want ErrBlobTooLarge", limitErr)
		}
	})
}

func TestCallAPIEndToEndWithProductionService(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/xrpc/org.tangled.bobbin.getCoverage":
			_, _ = w.Write([]byte(`{"ready":true}`))
		case r.Method == http.MethodPost && r.URL.Path == "/xrpc/org.tangled.query.enrichResponse":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"data":{},"output":{"ready":true}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	service := new(Client)
	service.Init(server.URL, Options{})
	if err := service.SetReadAuth("none"); err != nil {
		t.Fatal(err)
	}

	got, err := service.CallAPI(context.Background(), APIOptions{
		NSID: "org.tangled.bobbin.getCoverage",
	})
	if err != nil {
		t.Fatalf("GET CallAPI() error = %v", err)
	}
	if string(got.Data) != `{"ready":true}` {
		t.Fatalf("GET Data = %s", got.Data)
	}

	posted, err := service.CallAPI(context.Background(), APIOptions{
		NSID:   "org.tangled.query.enrichResponse",
		Method: "post",
		Fields: []string{"xrpc=org.tangled.bobbin.getCoverage", "enrich=[]"},
	})
	if err != nil {
		t.Fatalf("POST CallAPI() error = %v", err)
	}
	if string(posted.Data) != `{"data":{},"output":{"ready":true}}` {
		t.Fatalf("POST Data = %s", posted.Data)
	}
}
