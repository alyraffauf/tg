package atproto

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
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
}

// RoundTrip executes req and retries GET requests on 429/503 responses.
func (t *RetryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}
	if !isRetryableRequest(req) {
		return base.RoundTrip(req)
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
			return resp, nil
		}
		drainAndClose(resp.Body)
		if err := sleepFn(req.Context(), wait); err != nil {
			return nil, err
		}
	}
}

type noHTTPRetryKey struct{}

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
	if parsed, ok := parseRetryAfter(header, now); ok {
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

func parseRetryAfter(raw string, now time.Time) (time.Duration, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	if secs, err := strconv.ParseInt(trimmed, 10, 64); err == nil && secs >= 0 {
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
		default:
			return nil
		}
	}
	return nil
}
