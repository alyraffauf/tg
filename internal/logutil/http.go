package logutil

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	maxTraceRequestBodyBytes  = 64 << 10
	maxTraceResponseBodyBytes = 64 << 10
	traceBodyPreviewLimit     = 4096
)

// LoggingTransport wraps an http.RoundTripper and emits graduated structured
// HTTP diagnostics with secret redaction:
//   - INFO:  method, redacted URL, status, duration, error
//   - DEBUG: plus redacted request and response headers
//   - TRACE: plus bounded redacted request/response body previews for safe text/JSON/form types
type LoggingTransport struct {
	Base   http.RoundTripper
	Logger *slog.Logger
}

// Unwrap returns the underlying RoundTripper so transport inspection (such as
// SSRF/proxy configuration) can reach the inner *http.Transport.
func (t *LoggingTransport) Unwrap() http.RoundTripper {
	if t == nil {
		return nil
	}
	return t.Base
}

func (t *LoggingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}
	logger := t.Logger
	if logger == nil || req == nil {
		return base.RoundTrip(req)
	}
	ctx := req.Context()
	level, enabled := activeHTTPLevel(ctx, logger)
	if !enabled {
		return base.RoundTrip(req)
	}

	sensitiveBody := isSensitiveBodyEndpoint(req)
	reqPreview, reqTruncated, hasReqBody := "", false, false
	if level <= LevelTrace {
		reqPreview, reqTruncated, hasReqBody = traceRequestBody(req, sensitiveBody)
	}

	start := time.Now()
	resp, err := base.RoundTrip(req)
	duration := time.Since(start)

	redactedURL := RedactURL(req.URL.String())
	attrs := baseHTTPAttrs(req.Method, redactedURL, resp, duration, err)
	if level <= slog.LevelDebug {
		attrs = appendHeaderAttrs(attrs, req, resp)
	}
	if level <= LevelTrace {
		attrs = appendRequestBodyAttrs(attrs, reqPreview, reqTruncated, hasReqBody)
	}
	logger.LogAttrs(ctx, level, "http request", attrs...)

	if level <= LevelTrace && resp != nil {
		traceResponseBody(ctx, logger, req.Method, redactedURL, resp, sensitiveBody)
	}
	return resp, err
}

func activeHTTPLevel(ctx context.Context, logger *slog.Logger) (slog.Level, bool) {
	switch {
	case logger.Enabled(ctx, LevelTrace):
		return LevelTrace, true
	case logger.Enabled(ctx, slog.LevelDebug):
		return slog.LevelDebug, true
	case logger.Enabled(ctx, slog.LevelInfo):
		return slog.LevelInfo, true
	default:
		return slog.LevelError, false
	}
}

func baseHTTPAttrs(method, redactedURL string, resp *http.Response, duration time.Duration, err error) []slog.Attr {
	attrs := make([]slog.Attr, 0, 10)
	attrs = append(attrs,
		slog.String("method", method),
		slog.String("url", redactedURL),
		slog.Int64("duration_ms", duration.Milliseconds()),
	)
	if err != nil {
		attrs = append(attrs, slog.String("err", RedactString(err.Error())))
	} else if resp != nil {
		attrs = append(attrs, slog.Int("status", resp.StatusCode))
	}
	return attrs
}

func appendHeaderAttrs(attrs []slog.Attr, req *http.Request, resp *http.Response) []slog.Attr {
	if reqHeaders := RedactHeaders(req.Header); len(reqHeaders) > 0 {
		attrs = append(attrs, slog.Any("req_headers", reqHeaders))
	}
	if resp != nil {
		if respHeaders := RedactHeaders(resp.Header); len(respHeaders) > 0 {
			attrs = append(attrs, slog.Any("resp_headers", respHeaders))
		}
	}
	return attrs
}

func appendRequestBodyAttrs(attrs []slog.Attr, reqPreview string, reqTruncated, hasReqBody bool) []slog.Attr {
	if !hasReqBody {
		return attrs
	}
	attrs = append(attrs, slog.String("req_body", reqPreview))
	if reqTruncated {
		attrs = append(attrs, slog.Bool("req_body_truncated", true))
	}
	return attrs
}

func traceRequestBody(req *http.Request, sensitiveBody bool) (string, bool, bool) {
	if sensitiveBody {
		if req.Body == nil || req.Body == http.NoBody {
			return "", false, false
		}
		return "[omitted: sensitive endpoint]", false, true
	}
	return peekRequestBody(req)
}

func traceResponseBody(ctx context.Context, logger *slog.Logger, method, redactedURL string, resp *http.Response, sensitiveBody bool) {
	if sensitiveBody {
		logOmittedSensitiveResponseBody(ctx, logger, method, redactedURL, resp)
		return
	}
	wrapTracingResponseBody(ctx, logger, method, redactedURL, resp)
}

func isSensitiveBodyEndpoint(req *http.Request) bool {
	if req == nil || req.URL == nil {
		return false
	}
	path := strings.ToLower(strings.TrimSuffix(req.URL.Path, "/"))
	return strings.HasSuffix(path, "/xrpc/org.tangled.secret.addsecret")
}

func logOmittedSensitiveResponseBody(ctx context.Context, logger *slog.Logger, method, redactedURL string, resp *http.Response) {
	if resp.Body == nil || resp.Body == http.NoBody {
		return
	}
	logger.LogAttrs(ctx, LevelTrace, "http response body",
		slog.String("method", method),
		slog.String("url", redactedURL),
		slog.Int("status", resp.StatusCode),
		slog.String("resp_body", "[omitted: sensitive endpoint]"),
	)
}

func isTraceableContentType(contentType string) bool {
	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	switch mediaType {
	case "application/json",
		"application/problem+json",
		"application/x-www-form-urlencoded",
		"text/plain",
		"text/x-patch",
		"application/xml",
		"text/xml":
		return true
	default:
		return strings.HasSuffix(mediaType, "+json")
	}
}

// peekRequestBody inspects a replayable request body via req.GetBody without
// touching or consuming req.Body. Streaming and non-replayable bodies are
// skipped so RoundTrip never stalls or alters outbound stream behavior.
func peekRequestBody(req *http.Request) (preview string, truncated, ok bool) {
	if req.Body == nil || req.Body == http.NoBody {
		return "", false, false
	}
	contentType := req.Header.Get("Content-Type")
	if !isTraceableContentType(contentType) {
		return "[omitted: non-text content-type]", false, true
	}
	if req.Header.Get("Content-Encoding") != "" {
		return "[omitted: encoded body]", false, true
	}
	if req.GetBody == nil || req.ContentLength < 0 || req.ContentLength > maxTraceRequestBodyBytes {
		return "[omitted: non-replayable or large body]", false, true
	}
	clone, err := req.GetBody()
	if err != nil {
		return "[omitted: unreadable body]", false, true
	}
	defer func() { _ = clone.Close() }()
	data, err := io.ReadAll(io.LimitReader(clone, maxTraceRequestBodyBytes+1))
	if err != nil {
		return "[omitted: unreadable body]", false, true
	}
	incomplete := len(data) > maxTraceRequestBodyBytes
	if incomplete {
		data = data[:maxTraceRequestBodyBytes]
	}
	preview, truncated = redactBody(contentType, data, traceBodyPreviewLimit, incomplete)
	return preview, truncated, preview != ""
}

func wrapTracingResponseBody(ctx context.Context, logger *slog.Logger, method, redactedURL string, resp *http.Response) {
	if resp.Body == nil || resp.Body == http.NoBody {
		return
	}
	contentType := resp.Header.Get("Content-Type")
	if !isTraceableContentType(contentType) {
		return
	}
	if resp.Header.Get("Content-Encoding") != "" {
		logger.LogAttrs(ctx, LevelTrace, "http response body",
			slog.String("method", method),
			slog.String("url", redactedURL),
			slog.Int("status", resp.StatusCode),
			slog.String("resp_body", "[omitted: encoded body]"),
		)
		return
	}
	resp.Body = &tracingResponseBody{
		orig:        resp.Body,
		ctx:         ctx,
		logger:      logger,
		method:      method,
		url:         redactedURL,
		status:      resp.StatusCode,
		contentType: contentType,
	}
}

type tracingResponseBody struct {
	orig        io.ReadCloser
	ctx         context.Context
	logger      *slog.Logger
	method      string
	url         string
	status      int
	contentType string

	mu         sync.Mutex
	buf        bytes.Buffer
	incomplete bool
	sawEOF     bool
	logged     bool
}

func (b *tracingResponseBody) Read(p []byte) (int, error) {
	n, err := b.orig.Read(p)
	b.mu.Lock()
	if n > 0 && !b.incomplete {
		remaining := maxTraceResponseBodyBytes - b.buf.Len()
		if n <= remaining {
			_, _ = b.buf.Write(p[:n])
		} else {
			if remaining > 0 {
				_, _ = b.buf.Write(p[:remaining])
			}
			b.incomplete = true
		}
	}
	if errors.Is(err, io.EOF) {
		b.sawEOF = true
		b.flushLocked()
	} else if err != nil {
		b.incomplete = true
	}
	b.mu.Unlock()
	return n, err
}

func (b *tracingResponseBody) Close() error {
	err := b.orig.Close()
	b.mu.Lock()
	if !b.sawEOF {
		b.incomplete = true
	}
	b.flushLocked()
	b.mu.Unlock()
	return err
}

func (b *tracingResponseBody) flushLocked() {
	if b.logged {
		return
	}
	b.logged = true
	if b.buf.Len() == 0 && !b.incomplete {
		return
	}
	preview, truncated := redactBody(b.contentType, b.buf.Bytes(), traceBodyPreviewLimit, b.incomplete)
	if preview == "" {
		return
	}
	attrs := []slog.Attr{
		slog.String("method", b.method),
		slog.String("url", b.url),
		slog.Int("status", b.status),
		slog.String("resp_body", preview),
	}
	if truncated {
		attrs = append(attrs, slog.Bool("resp_body_truncated", true))
	}
	b.logger.LogAttrs(b.ctx, LevelTrace, "http response body", attrs...)
}
