package spindle

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

const maxPipelineLogMessageBytes = 8 << 20

var defaultLogRetryDelays = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}

type logEventCounterKey struct {
	eventType string
	workflow  string
}

type logStreamError struct {
	err       error
	retryable bool
}

func (e *logStreamError) Error() string { return e.err.Error() }
func (e *logStreamError) Unwrap() error { return e.err }

// SubscribePipelineLogs streams log events from a pipeline over WebSocket.
// The spindle closes the connection when logs are fully delivered.
func (c *Client) SubscribePipelineLogs(ctx context.Context, pipelineID string, workflows []string, onEvent func(PipelineLogEvent) error, repo ...string) error {
	var repoDID string
	if len(repo) > 0 {
		repoDID = repo[0]
	}
	return c.SubscribePipelineLogsWithOptions(ctx, pipelineID, SubscribeLogsOptions{
		Repo:      repoDID,
		Workflows: workflows,
	}, onEvent)
}

// SubscribePipelineLogsWithOptions streams log events from a pipeline over
// WebSocket. When opts.Live is true, unexpected connection drops are retried
// with backoff while skipping already-emitted events per workflow.
func (c *Client) SubscribePipelineLogsWithOptions(ctx context.Context, pipelineID string, opts SubscribeLogsOptions, onEvent func(PipelineLogEvent) error) error {
	var repo []string
	if opts.Repo != "" {
		repo = []string{opts.Repo}
	}
	streamURL, err := c.subscribeLogsURL(pipelineID, opts.Workflows, repo)
	if err != nil {
		return err
	}
	delays := opts.RetryDelays
	if delays == nil {
		delays = defaultLogRetryDelays
	}
	emitted := make(map[logEventCounterKey]int)
	for attempt := 0; ; attempt++ {
		if attempt > 0 {
			if err := waitLogRetry(ctx, delays[attempt-1]); err != nil {
				return err
			}
		}
		err := c.runPipelineLogAttempt(ctx, streamURL, opts, emitted, onEvent)
		if err == nil {
			return nil
		}
		var streamErr *logStreamError
		if !opts.Live || !errors.As(err, &streamErr) || !streamErr.retryable || attempt >= len(delays) {
			return err
		}
	}
}

func waitLogRetry(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *Client) runPipelineLogAttempt(ctx context.Context, streamURL string, opts SubscribeLogsOptions, emitted map[logEventCounterKey]int, onEvent func(PipelineLogEvent) error) error {
	var tokenOverride string
	if opts.TokenForAttempt != nil {
		token, err := opts.TokenForAttempt(ctx)
		if err != nil {
			return err
		}
		tokenOverride = token
	}
	conn, statusCode, err := c.dialLogStream(ctx, streamURL, tokenOverride)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		retryable := statusCode == 0 || statusCode == http.StatusTooManyRequests || statusCode >= http.StatusInternalServerError
		return &logStreamError{err: err, retryable: retryable}
	}
	defer func() { _ = conn.Close() }()
	conn.SetReadLimit(maxPipelineLogMessageBytes)

	// Interrupt a read blocked on the connection when ctx is cancelled.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()

	return readPipelineLogStream(ctx, conn, opts.Live, emitted, onEvent)
}

func (c *Client) subscribeLogsURL(pipelineID string, workflows, repo []string) (string, error) {
	u, err := url.Parse(c.Host)
	if err != nil {
		return "", fmt.Errorf("parse spindle host: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	default:
		return "", fmt.Errorf("spindle host must be http(s), got %q", u.Scheme)
	}
	u.Path = "/xrpc/" + nsidSubscribeLogs.String()
	query := url.Values{"pipeline": []string{pipelineID}}
	if len(repo) > 0 {
		query.Set("repo", repo[0])
	}
	if len(workflows) > 0 {
		query["workflows"] = workflows
	}
	u.RawQuery = query.Encode()
	return u.String(), nil
}

func (c *Client) dialLogStream(ctx context.Context, streamURL, tokenOverride string) (*websocket.Conn, int, error) {
	var headers http.Header
	if tokenOverride != "" {
		headers = http.Header{"Authorization": []string{"Bearer " + tokenOverride}}
	} else if token, ok := c.Auth.(bearerAuth); ok && token != "" {
		headers = http.Header{"Authorization": []string{"Bearer " + string(token)}}
	}
	handshakeTimeout := 30 * time.Second
	if c.Client != nil && c.Client.Timeout > 0 {
		handshakeTimeout = c.Client.Timeout
	}
	dialer := websocket.Dialer{HandshakeTimeout: handshakeTimeout}
	conn, resp, err := dialer.DialContext(ctx, streamURL, headers)
	statusCode := 0
	if resp != nil {
		statusCode = resp.StatusCode
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
	}
	if err != nil {
		return nil, statusCode, fmt.Errorf("connect pipeline log subscription: %w", err)
	}
	return conn, statusCode, nil
}

func readPipelineLogStream(ctx context.Context, conn *websocket.Conn, live bool, emitted map[logEventCounterKey]int, onEvent func(PipelineLogEvent) error) error {
	replay := make(map[logEventCounterKey]int, len(emitted))
	maps.Copy(replay, emitted)
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if websocket.IsCloseError(err, websocket.CloseNormalClosure) || (!live && websocket.IsCloseError(err, websocket.CloseGoingAway)) {
				return nil
			}
			return &logStreamError{
				err:       fmt.Errorf("pipeline log stream ended unexpectedly; received logs may be incomplete: %w", err),
				retryable: true,
			}
		}
		event, ok, err := decodeLogEvent(data)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		key := logEventKey(event)
		if remaining := replay[key]; remaining > 0 {
			replay[key] = remaining - 1
			continue
		}
		emitted[key]++
		if err := onEvent(event); err != nil {
			return err
		}
	}
}

func logEventKey(event PipelineLogEvent) logEventCounterKey {
	workflow := ""
	switch {
	case event.Data != nil:
		workflow = event.Data.Workflow
	case event.Control != nil:
		workflow = event.Control.Workflow
	}
	return logEventCounterKey{eventType: event.Type, workflow: workflow}
}

// decodeLogEvent decodes one WebSocket frame into an event. Frames with fewer
// than two CBOR maps or an unknown header type are skipped and return ok=false.
func decodeLogEvent(data []byte) (PipelineLogEvent, bool, error) {
	maps, err := decodeCBORMaps(data)
	if err != nil {
		return PipelineLogEvent{}, false, fmt.Errorf("decode pipeline log frame: %w", err)
	}
	if len(maps) < 2 {
		return PipelineLogEvent{}, false, nil
	}
	header, body := maps[0], maps[1]
	switch header["t"] {
	case "#control":
		return PipelineLogEvent{
			Type: "control",
			Control: &PipelineLogControl{
				Outcome:  mapString(body, "outcome"),
				Kind:     mapString(body, "kind"),
				Step:     mapInt(body, "step"),
				Time:     mapString(body, "time"),
				Status:   mapString(body, "status"),
				Content:  mapString(body, "content"),
				Workflow: mapString(body, "workflow"),
				Command:  mapStringOpt(body, "command"),
			},
		}, true, nil
	case "#data":
		return PipelineLogEvent{
			Type: "data",
			Data: &PipelineLogData{
				Step:     mapInt(body, "step"),
				Time:     mapString(body, "time"),
				Stream:   mapString(body, "stream"),
				Content:  mapString(body, "content"),
				Workflow: mapString(body, "workflow"),
			},
		}, true, nil
	default:
		return PipelineLogEvent{}, false, nil
	}
}
