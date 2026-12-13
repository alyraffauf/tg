package atproto

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRetryTransportRetriesGETOn429And503(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := attempts.Add(1)
		switch n {
		case 1:
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte("slow down"))
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("overloaded"))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		}
	}))
	defer server.Close()

	var waits []time.Duration
	transport := &RetryTransport{
		Base: server.Client().Transport,
		Sleep: func(_ context.Context, d time.Duration) error {
			waits = append(waits, d)
			return nil
		},
	}
	client := &http.Client{Transport: transport}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, server.URL, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("status=%d body=%q, want 200 ok", resp.StatusCode, string(body))
	}
	if attempts.Load() != 3 {
		t.Fatalf("attempts = %d, want 3", attempts.Load())
	}
	if len(waits) != 2 || waits[0] != time.Second || waits[1] != time.Second {
		t.Fatalf("waits = %v, want [1s 1s]", waits)
	}
}

func TestRetryTransportRespectsMaxWaitAndDoesNotRetryPOST(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		if r.URL.Path == "/long-wait" {
			w.Header().Set("Retry-After", "10")
		}
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()

	transport := &RetryTransport{
		Base: server.Client().Transport,
		Sleep: func(context.Context, time.Duration) error {
			t.Fatal("should not sleep")
			return nil
		},
	}
	client := &http.Client{Transport: transport}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, server.URL+"/long-wait", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("Get(/long-wait) error = %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests || attempts.Load() != 1 {
		t.Fatalf("long-wait status=%d attempts=%d, want 429/1", resp.StatusCode, attempts.Load())
	}

	attempts.Store(0)
	postReq, err := http.NewRequestWithContext(context.Background(), http.MethodPost, server.URL+"/post", strings.NewReader("payload"))
	if err != nil {
		t.Fatal(err)
	}
	postReq.Header.Set("Content-Type", "text/plain")
	postResp, err := client.Do(postReq)
	if err != nil {
		t.Fatalf("Post() error = %v", err)
	}
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusTooManyRequests || attempts.Load() != 1 {
		t.Fatalf("POST status=%d attempts=%d, want 429/1", postResp.StatusCode, attempts.Load())
	}
}

func TestRetryTransportParsesHTTPDateRetryAfter(t *testing.T) {
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	header := now.Add(3 * time.Second).Format(http.TimeFormat)
	wait, ok := retryDelay(header, 250*time.Millisecond, 5*time.Second, now)
	if !ok || wait != 3*time.Second {
		t.Fatalf("retryDelay(http-date) = (%v, %v), want (3s, true)", wait, ok)
	}

	tooFar := now.Add(30 * time.Second).Format(http.TimeFormat)
	if _, ok := retryDelay(tooFar, 250*time.Millisecond, 5*time.Second, now); ok {
		t.Fatal("retryDelay(30s) = ok, want false when exceeding maxWait")
	}
}

func TestRetryTransportSkipsWithoutHTTPRetry(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()

	client := &http.Client{
		Transport: &RetryTransport{
			Base: server.Client().Transport,
			Sleep: func(context.Context, time.Duration) error {
				t.Fatal("should not sleep when WithoutHTTPRetry is set")
				return nil
			},
		},
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, server.URL, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(WithoutHTTPRetry(req))
	if err != nil {
		t.Fatalf("Do() error = %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests || attempts.Load() != 1 {
		t.Fatalf("status=%d attempts=%d, want 429/1", resp.StatusCode, attempts.Load())
	}
}
