package atproto

import (
	"context"
	"crypto/tls"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alyraffauf/tg/internal/logutil"
)

const (
	defaultMaxRetryWait = 5 * time.Second
	maxDrainBytes       = 64 << 10
)

var defaultRetryDelays = []time.Duration{
	250 * time.Millisecond,
	1000 * time.Millisecond,
}

// RetryTransport retries idempotent GET requests that receive HTTP 429 or 503
// responses, honoring the Retry-After header when within MaxWait.
type RetryTransport struct {
	Base    http.RoundTripper
	Delays  []time.Duration
	MaxWait time.Duration
	Now     func() time.Time
	Sleep   func(context.Context, time.Duration) error
	Logger  *slog.Logger
}

// RoundTrip executes req and retries GET requests on 429/503 responses.
func (t *RetryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}
	if !isRetryableRequest(req) {
		return roundTripObserved(base, req)
	}
	delays := t.Delays
	if len(delays) == 0 {
		delays = defaultRetryDelays
	}
	maxWait := t.MaxWait
	if maxWait <= 0 {
		maxWait = defaultMaxRetryWait
	}
	nowFn := t.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	sleepFn := t.Sleep
	if sleepFn == nil {
		sleepFn = sleepContext
	}

	for attempt := 0; ; attempt++ {
		attemptReq := req
		if attempt > 0 {
			attemptReq = req.Clone(req.Context())
		}
		resp, err := base.RoundTrip(attemptReq)
		if err != nil {
			return nil, err
		}
		if !isRetryableStatus(resp.StatusCode) || attempt >= len(delays) {
			return resp, nil
		}
		wait, ok := retryDelay(resp.Header.Get("Retry-After"), delays[attempt], maxWait, nowFn())
		if !ok {
			t.logRetrySkip(req, resp.StatusCode, resp.Header.Get("Retry-After"))
			return resp, nil
		}
		t.logRetryAttempt(req, resp.StatusCode, attempt+1, wait)
		drainAndClose(resp.Body)
		if err := sleepFn(req.Context(), wait); err != nil {
			return nil, err
		}
	}
}

func (t *RetryTransport) logRetrySkip(req *http.Request, status int, retryAfter string) {
	if t.Logger == nil {
		return
	}
	t.Logger.DebugContext(req.Context(), "skipping HTTP retry because Retry-After exceeds max wait",
		"method", req.Method,
		"url", logutil.RedactURL(req.URL.String()),
		"status", status,
		"retry_after", retryAfter,
	)
}

func (t *RetryTransport) logRetryAttempt(req *http.Request, status, attempt int, wait time.Duration) {
	if t.Logger == nil {
		return
	}
	t.Logger.DebugContext(req.Context(), "retrying HTTP request",
		"method", req.Method,
		"url", logutil.RedactURL(req.URL.String()),
		"status", status,
		"attempt", attempt,
		"wait_ms", wait.Milliseconds(),
	)
}

type noHTTPRetryKey struct{}

type writeAttemptMetaKey struct{}

// WriteAttemptMeta captures low-level HTTP transport facts for a single write
// attempt so callers can tell whether the request positively failed before
// leaving this machine and whether the server sent a Retry-After header.
type WriteAttemptMeta struct {
	mu               sync.Mutex
	failedBeforeSend bool
	sent             bool
	retryAfter       string
}

// WithWriteAttemptMeta returns a context instrumented with httptrace and
// RetryTransport hooks that disable transport-level GET retries (giving the
// caller single ownership of retry budgets and Retry-After) and record whether
// the request positively failed before dispatch or wrote bytes to the wire.
func WithWriteAttemptMeta(ctx context.Context) (context.Context, *WriteAttemptMeta) {
	meta := &WriteAttemptMeta{}
	trace := &httptrace.ClientTrace{
		DNSDone: func(info httptrace.DNSDoneInfo) {
			if info.Err != nil {
				meta.markFailedBeforeSend()
			}
		},
		ConnectDone: func(_, _ string, err error) {
			if err != nil {
				meta.markFailedBeforeSend()
			}
		},
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			if err != nil {
				meta.markFailedBeforeSend()
			}
		},
		WroteHeaders: func() { meta.markSent() },
		WroteRequest: func(httptrace.WroteRequestInfo) { meta.markSent() },
	}
	ctx = httptrace.WithClientTrace(ctx, trace)
	ctx = context.WithValue(ctx, noHTTPRetryKey{}, true)
	ctx = context.WithValue(ctx, writeAttemptMetaKey{}, meta)
	return ctx, meta
}

// FailedBeforeSend reports whether httptrace positively observed a DNS,
// connect, or TLS failure before any request bytes were written to the wire.
func (m *WriteAttemptMeta) FailedBeforeSend() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.failedBeforeSend && !m.sent
}

// Sent reports whether request headers or body bytes were written to the wire
// or a response was received.
func (m *WriteAttemptMeta) Sent() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sent
}

// RetryAfter returns the raw Retry-After response header captured for this
// attempt, if any.
func (m *WriteAttemptMeta) RetryAfter() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.retryAfter
}

func (m *WriteAttemptMeta) markFailedBeforeSend() {
	m.mu.Lock()
	if !m.sent {
		m.failedBeforeSend = true
	}
	m.mu.Unlock()
}

func (m *WriteAttemptMeta) markSent() {
	m.mu.Lock()
	m.sent = true
	m.failedBeforeSend = false
	m.mu.Unlock()
}

func (m *WriteAttemptMeta) recordResponse(retryAfter string) {
	m.mu.Lock()
	m.sent = true
	m.failedBeforeSend = false
	m.retryAfter = retryAfter
	m.mu.Unlock()
}

func writeAttemptMetaFromContext(ctx context.Context) *WriteAttemptMeta {
	if ctx == nil {
		return nil
	}
	meta, _ := ctx.Value(writeAttemptMetaKey{}).(*WriteAttemptMeta)
	return meta
}

func roundTripObserved(base http.RoundTripper, req *http.Request) (*http.Response, error) {
	meta := writeAttemptMetaFromContext(req.Context())
	resp, err := base.RoundTrip(req)
	if meta != nil && resp != nil {
		meta.recordResponse(resp.Header.Get("Retry-After"))
	}
	return resp, err
}

// WithoutHTTPRetry returns a shallow clone of req whose context disables
// automatic RetryTransport retries (for example, when carrying a single-use
// bearer token).
func WithoutHTTPRetry(req *http.Request) *http.Request {
	if req == nil {
		return nil
	}
	return req.WithContext(context.WithValue(req.Context(), noHTTPRetryKey{}, true))
}

func isRetryableRequest(req *http.Request) bool {
	if req == nil || req.Method != http.MethodGet {
		return false
	}
	if disabled, _ := req.Context().Value(noHTTPRetryKey{}).(bool); disabled {
		return false
	}
	return req.Body == nil || req.Body == http.NoBody
}

func isRetryableStatus(code int) bool {
	return code == http.StatusTooManyRequests || code == http.StatusServiceUnavailable
}

// retryDelay returns how long to wait before the next attempt, or ok=false
// when the server's Retry-After asks to wait longer than maxWait.
func retryDelay(header string, fallback, maxWait time.Duration, now time.Time) (time.Duration, bool) {
	if parsed, ok := ParseRetryAfter(header, now); ok {
		if parsed > maxWait {
			return 0, false
		}
		return parsed, true
	}
	if fallback > maxWait {
		return maxWait, true
	}
	return fallback, true
}

// ParseRetryAfter parses an HTTP Retry-After header value (either non-negative
// delta-seconds or an HTTP-date) relative to now.
func ParseRetryAfter(raw string, now time.Time) (time.Duration, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	if secs, err := strconv.ParseInt(trimmed, 10, 64); err == nil && secs >= 0 {
		const maxSecs = math.MaxInt64 / int64(time.Second)
		if secs > maxSecs {
			return time.Duration(math.MaxInt64), true
		}
		return time.Duration(secs) * time.Second, true
	}
	if at, err := http.ParseTime(trimmed); err == nil {
		if delay := at.Sub(now); delay > 0 {
			return delay, true
		}
		return 0, true
	}
	return 0, false
}

func drainAndClose(body io.ReadCloser) {
	if body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(body, maxDrainBytes))
	_ = body.Close()
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func unwrapHTTPTransport(rt http.RoundTripper) *http.Transport {
	for rt != nil {
		switch typed := rt.(type) {
		case *http.Transport:
			return typed
		case *RetryTransport:
			rt = typed.Base
		case interface{ Unwrap() http.RoundTripper }:
			rt = typed.Unwrap()
		default:
			return nil
		}
	}
	return nil
}
