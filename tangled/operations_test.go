package tangled

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"
)

func TestAwaitRecordRetriesNotSettledOverloadedAnd429(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xrpc/org.tangled.bobbin.awaitRecord" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch attempts.Add(1) {
		case 1:
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "NotSettled", "message": "indexing"})
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "Overloaded", "message": "busy"})
		case 3:
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "RateLimitExceeded", "message": "slow"})
		default:
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "indexed"})
		}
	}))
	defer server.Close()

	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	var sleeps []time.Duration
	client := &Tangled{
		Client: &atclient.APIClient{Client: server.Client(), Host: server.URL},
		AwaitNow: func() time.Time {
			return now
		},
		AwaitSleep: func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			now = now.Add(d)
			return nil
		},
	}

	if err := client.AwaitRecord(context.Background(), "at://did:plc:repo/org.tangled.track.ticket/1", "bafycid"); err != nil {
		t.Fatalf("AwaitRecord() error = %v", err)
	}
	if attempts.Load() != 4 {
		t.Fatalf("attempts = %d, want 4", attempts.Load())
	}
	wantSleeps := []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, 1000 * time.Millisecond}
	if len(sleeps) != len(wantSleeps) {
		t.Fatalf("sleeps = %v, want %v", sleeps, wantSleeps)
	}
	for i, want := range wantSleeps {
		if sleeps[i] != want {
			t.Fatalf("sleeps[%d] = %v, want %v", i, sleeps[i], want)
		}
	}
}

func TestAwaitRecordFailsFastOnRejectedAndNonRetryable4xx(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("uri") == "at://did:plc:repo/org.tangled.track.ticket/rejected" {
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "rejected", "detail": "invalid schema"})
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "InvalidRequest", "message": "bad uri"})
	}))
	defer server.Close()

	client := &Tangled{
		Client: &atclient.APIClient{Client: server.Client(), Host: server.URL},
		AwaitSleep: func(context.Context, time.Duration) error {
			t.Fatal("should not retry rejected or 400 InvalidRequest")
			return nil
		},
	}

	err := client.AwaitRecord(context.Background(), "at://did:plc:repo/org.tangled.track.ticket/rejected", "")
	if err == nil || !strings.Contains(err.Error(), "invalid schema") {
		t.Fatalf("rejected err = %v", err)
	}
	if attempts.Load() != 1 {
		t.Fatalf("rejected attempts = %d, want 1", attempts.Load())
	}

	attempts.Store(0)
	err = client.AwaitRecord(context.Background(), "at://did:plc:repo/org.tangled.track.ticket/bad", "")
	if err == nil {
		t.Fatal("expected error for InvalidRequest")
	}
	if attempts.Load() != 1 {
		t.Fatalf("InvalidRequest attempts = %d, want 1", attempts.Load())
	}
}

func TestAwaitRecordStopsWhenBudgetExpiresAfterSleep(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "NotSettled", "message": "still indexing"})
	}))
	defer server.Close()

	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	client := &Tangled{
		Client:            &atclient.APIClient{Client: server.Client(), Host: server.URL},
		AwaitBudget:       500 * time.Millisecond,
		AwaitInitialDelay: 250 * time.Millisecond,
		AwaitMaxDelay:     1 * time.Second,
		AwaitNow:          func() time.Time { return now },
		AwaitSleep: func(_ context.Context, d time.Duration) error {
			now = now.Add(d)
			return nil
		},
	}
	if err := client.AwaitRecord(context.Background(), "at://did:plc:repo/org.tangled.track.ticket/1", ""); err == nil {
		t.Fatal("AwaitRecord() = nil, want NotSettled error")
	}
	// Attempt 1 at t=0 -> sleep 250ms (t=250ms) -> Attempt 2 at t=250ms -> sleep 250ms (t=500ms, budget exhausted) -> stop without Attempt 3.
	if attempts.Load() != 2 {
		t.Fatalf("attempts = %d, want 2 (no extra request after budget exhausted)", attempts.Load())
	}
}

func TestAwaitRecordWithoutCIDRequiresDeletedStatus(t *testing.T) {
	t.Run("retries indexed until deleted", func(t *testing.T) {
		var attempts atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if attempts.Add(1) < 3 {
				_ = json.NewEncoder(w).Encode(map[string]string{"status": "indexed"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "deleted"})
		}))
		defer server.Close()

		now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
		client := &Tangled{
			Client:   &atclient.APIClient{Client: server.Client(), Host: server.URL},
			AwaitNow: func() time.Time { return now },
			AwaitSleep: func(_ context.Context, d time.Duration) error {
				now = now.Add(d)
				return nil
			},
		}
		if err := client.AwaitRecord(context.Background(), "at://did:plc:repo/org.tangled.track.ticket/1", ""); err != nil {
			t.Fatalf("AwaitRecord() error = %v", err)
		}
		if attempts.Load() != 3 {
			t.Fatalf("attempts = %d, want 3", attempts.Load())
		}
	})

	t.Run("fails when budget expires while still indexed", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "indexed"})
		}))
		defer server.Close()

		now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
		client := &Tangled{
			Client:            &atclient.APIClient{Client: server.Client(), Host: server.URL},
			AwaitBudget:       500 * time.Millisecond,
			AwaitInitialDelay: 250 * time.Millisecond,
			AwaitMaxDelay:     1 * time.Second,
			AwaitNow:          func() time.Time { return now },
			AwaitSleep: func(_ context.Context, d time.Duration) error {
				now = now.Add(d)
				return nil
			},
		}
		err := client.AwaitRecord(context.Background(), "at://did:plc:repo/org.tangled.track.ticket/1", "")
		if err == nil || !strings.Contains(err.Error(), "still indexed") {
			t.Fatalf("AwaitRecord() error = %v, want still indexed error", err)
		}
	})
}

func TestViewerAuthModes(t *testing.T) {
	var lastAuth, lastViewer string
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastAuth = r.Header.Get("Authorization")
		lastViewer = r.Header.Get("X-Tangled-Viewer")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("direct"))
	}))
	defer direct.Close()

	var mode ReadAuthMode
	proxyHits := 0
	signedNSIDs := []string{}
	auth := ViewerAuth{
		Mode: func() ReadAuthMode { return mode },
		Token: func(context.Context) (string, error) {
			return "viewer-tok", nil
		},
		Proxy: func(req *http.Request, _ syntax.NSID) (*http.Response, bool, error) {
			proxyHits++
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("proxied")),
				Header:     make(http.Header),
				Request:    req,
			}, true, nil
		},
		ServiceToken: func(_ context.Context, nsid syntax.NSID) (string, error) {
			signedNSIDs = append(signedNSIDs, string(nsid))
			return "svc-" + string(nsid), nil
		},
	}

	do := func(nsid string) string {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, direct.URL+"/xrpc/"+nsid, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := auth.DoWithAuth(direct.Client(), req, syntax.NSID(nsid))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return string(body)
	}

	mode = ReadAuthNone
	if got := do("org.tangled.repo.getRepo"); got != "direct" || lastAuth != "" || lastViewer != "" {
		t.Fatalf("none mode: body=%q auth=%q viewer=%q", got, lastAuth, lastViewer)
	}

	mode = ReadAuthProxied
	if got := do("org.tangled.repo.getRepo"); got != "proxied" || proxyHits != 1 {
		t.Fatalf("proxied mode: body=%q proxyHits=%d", got, proxyHits)
	}
	if got := do(miniDocNSID); got != "direct" || proxyHits != 1 || lastAuth != "" {
		t.Fatalf("proxied miniDoc: body=%q proxyHits=%d auth=%q", got, proxyHits, lastAuth)
	}
	if got := do(archiveNSID); got != "direct" || lastAuth != "Bearer svc-"+archiveNSID {
		t.Fatalf("proxied archive fallback: body=%q auth=%q", got, lastAuth)
	}

	mode = ReadAuthSigned
	if got := do("org.tangled.repo.getRepo"); got != "direct" || lastAuth != "Bearer svc-org.tangled.repo.getRepo" {
		t.Fatalf("signed mode: body=%q auth=%q", got, lastAuth)
	}
	if len(signedNSIDs) != 2 {
		t.Fatalf("signedNSIDs = %v, want 2 calls", signedNSIDs)
	}
}

func TestTicketTitleReadCompatibility(t *testing.T) {
	for _, title := range []string{`"legacy"`, `{"$type":"org.tangled.markup.markdown#inline","text":"legacy"}`} {
		var ticket Ticket
		if err := json.Unmarshal([]byte(`{"$type":"org.tangled.track.ticket","title":`+title+`}`), &ticket); err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(ticket)
		if err != nil {
			t.Fatal(err)
		}
		var value map[string]any
		if err := json.Unmarshal(encoded, &value); err != nil {
			t.Fatal(err)
		}
		if value["title"].(map[string]any)["text"] != "legacy" {
			t.Fatalf("ticket=%s", encoded)
		}
	}
	var ticket Ticket
	if err := json.Unmarshal([]byte(`{"title":17}`), &ticket); err == nil {
		t.Fatal("accepted a numeric title")
	}
}
