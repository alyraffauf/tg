package spindle

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

const maxPipelineLogMessageBytes = 8 << 20

// SubscribePipelineLogs streams log events from a pipeline over WebSocket.
// The spindle closes the connection when logs are fully delivered.
func (c *Client) SubscribePipelineLogs(ctx context.Context, pipelineID string, workflows []string, onEvent func(PipelineLogEvent) error, repo ...string) error {
	u, err := url.Parse(c.Host)
	if err != nil {
		return fmt.Errorf("parse spindle host: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	default:
		return fmt.Errorf("spindle host must be http(s), got %q", u.Scheme)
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

	var headers http.Header
	if token, ok := c.Auth.(bearerAuth); ok && token != "" {
		headers = http.Header{"Authorization": []string{"Bearer " + string(token)}}
	}
	handshakeTimeout := 30 * time.Second
	if c.Client != nil && c.Client.Timeout > 0 {
		handshakeTimeout = c.Client.Timeout
	}
	dialer := websocket.Dialer{HandshakeTimeout: handshakeTimeout}
	conn, _, err := dialer.DialContext(ctx, u.String(), headers)
	if err != nil {
		return fmt.Errorf("connect pipeline log subscription: %w", err)
	}
	defer conn.Close()
	conn.SetReadLimit(maxPipelineLogMessageBytes)

	// Interrupt a read blocked on the connection when ctx is cancelled.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			conn.Close()
		case <-done:
		}
	}()

	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				return nil
			}
			return fmt.Errorf("pipeline log stream ended unexpectedly; received logs may be incomplete: %w", err)
		}
		event, err := decodeLogEvent(data)
		if err != nil {
			return err
		}
		if event == nil {
			continue
		}
		if err := onEvent(*event); err != nil {
			return err
		}
	}
}

// decodeLogEvent decodes one WebSocket frame into an event. Frames with fewer
// than two CBOR maps or an unknown header type are skipped and return nil.
func decodeLogEvent(data []byte) (*PipelineLogEvent, error) {
	maps, err := decodeCBORMaps(data)
	if err != nil {
		return nil, fmt.Errorf("decode pipeline log frame: %w", err)
	}
	if len(maps) < 2 {
		return nil, nil
	}
	header, body := maps[0], maps[1]
	switch header["t"] {
	case "#control":
		return &PipelineLogEvent{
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
		}, nil
	case "#data":
		return &PipelineLogEvent{
			Type: "data",
			Data: &PipelineLogData{
				Step:     mapInt(body, "step"),
				Time:     mapString(body, "time"),
				Stream:   mapString(body, "stream"),
				Content:  mapString(body, "content"),
				Workflow: mapString(body, "workflow"),
			},
		}, nil
	default:
		return nil, nil
	}
}
