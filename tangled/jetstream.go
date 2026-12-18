package tangled

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/gorilla/websocket"
)

const (
	// DefaultJetstream is Tangled's public Jetstream endpoint.
	DefaultJetstream = "wss://index.tangled.network"

	maxJetstreamCollections  = 100
	maxJetstreamDIDs         = 10_000
	maxJetstreamMessageBytes = 8 << 20
	maxJetstreamRetries      = 3

	defaultMinHealthyDuration = 30 * time.Second
)

// ErrJetstreamStop is returned by a Subscribe callback to end streaming cleanly.
var ErrJetstreamStop = errors.New("jetstream stop")

// TicketStreamCollections lists the ATProto collections relevant to issues and PRs.
var TicketStreamCollections = []string{
	IssueCollection,
	PatchCollection,
	FeedCommentCollection,
	FeedReactionCollection,
	AttestationCollection,
}

var jetstreamPrefixPattern = regexp.MustCompile(`^(?:[a-zA-Z0-9-]+\.)+\*$`)

// JetstreamOptions configures a Jetstream subscription.
type JetstreamOptions struct {
	Collections []string
	DIDs        []string
	// Cursor replays events starting at this Unix microsecond timestamp when > 0.
	Cursor      int64
	NoReconnect bool
	OnConnect   func()
}

// JetstreamEvent is one decoded event from an ATProto Jetstream firehose.
type JetstreamEvent struct {
	DID      string             `json:"did"`
	TimeUS   int64              `json:"time_us"`
	Kind     string             `json:"kind"`
	Commit   *JetstreamCommit   `json:"commit,omitempty"`
	Identity *JetstreamIdentity `json:"identity,omitempty"`
	Account  *JetstreamAccount  `json:"account,omitempty"`
}

// JetstreamIdentity describes a DID identity update event on Jetstream.
type JetstreamIdentity struct {
	DID    string `json:"did,omitempty"`
	Handle string `json:"handle,omitempty"`
	Seq    int64  `json:"seq,omitempty"`
	Time   string `json:"time,omitempty"`
}

// JetstreamAccount describes an account status change event on Jetstream.
type JetstreamAccount struct {
	DID    string `json:"did,omitempty"`
	Active bool   `json:"active"`
	Status string `json:"status,omitempty"`
	Seq    int64  `json:"seq,omitempty"`
	Time   string `json:"time,omitempty"`
}

// JetstreamCommit describes a repository record mutation on Jetstream.
type JetstreamCommit struct {
	Rev        string          `json:"rev,omitempty"`
	Operation  string          `json:"operation"`
	Collection string          `json:"collection"`
	RKey       string          `json:"rkey"`
	CID        string          `json:"cid,omitempty"`
	Record     json.RawMessage `json:"record,omitempty"`
}

// URI returns the AT-URI for a commit event, or empty string for non-commit events.
func (e JetstreamEvent) URI() string {
	if e.Kind != "commit" || e.Commit == nil || e.DID == "" || e.Commit.Collection == "" || e.Commit.RKey == "" {
		return ""
	}
	return "at://" + e.DID + "/" + e.Commit.Collection + "/" + e.Commit.RKey
}

// OccurredAt formats TimeUS as an RFC3339Nano UTC timestamp when present.
func (e JetstreamEvent) OccurredAt() string {
	if e.TimeUS <= 0 {
		return ""
	}
	return time.UnixMicro(e.TimeUS).UTC().Format(time.RFC3339Nano)
}

// JetstreamClient subscribes to an ATProto Jetstream WebSocket endpoint.
type JetstreamClient struct {
	Endpoint           string
	Dialer             *websocket.Dialer
	Backoffs           []time.Duration
	MinHealthyDuration time.Duration
}

// NewJetstreamClient validates endpoint and constructs a JetstreamClient.
func NewJetstreamClient(endpoint string) (*JetstreamClient, error) {
	normalized, err := ValidateJetstreamURL(endpoint)
	if err != nil {
		return nil, err
	}
	return &JetstreamClient{
		Endpoint: normalized,
		Dialer: &websocket.Dialer{
			Proxy:            http.ProxyFromEnvironment,
			HandshakeTimeout: 10 * time.Second,
		},
		Backoffs:           []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second},
		MinHealthyDuration: defaultMinHealthyDuration,
	}, nil
}

// ValidateJetstreamURL checks that raw is a ws:// or wss:// origin or /subscribe URL
// without credentials, query parameters, or fragments, and returns its /subscribe URL.
func ValidateJetstreamURL(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("invalid jetstream URL: %w", err)
	}
	if parsed.Scheme != "wss" && parsed.Scheme != "ws" {
		return "", errors.New("jetstream URL must use ws or wss scheme")
	}
	if parsed.Host == "" {
		return "", errors.New("jetstream URL must include a host")
	}
	if parsed.Path != "" && parsed.Path != "/" && parsed.Path != "/subscribe" {
		return "", errors.New("jetstream URL path must be / or /subscribe")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("jetstream URL must not include credentials, query parameters, or fragments")
	}
	parsed.Path = "/subscribe"
	return parsed.String(), nil
}

// BuildJetstreamURL builds a validated Jetstream subscription URL with query filters.
func BuildJetstreamURL(endpoint string, opts JetstreamOptions) (string, error) {
	base, err := ValidateJetstreamURL(endpoint)
	if err != nil {
		return "", err
	}
	collections, err := validateJetstreamCollections(opts.Collections)
	if err != nil {
		return "", err
	}
	dids, err := validateJetstreamDIDs(opts.DIDs)
	if err != nil {
		return "", err
	}
	if opts.Cursor < 0 {
		return "", errors.New("jetstream cursor must not be negative")
	}
	parsed, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	query := url.Values{}
	for _, collection := range collections {
		query.Add("wantedCollections", collection)
	}
	for _, did := range dids {
		query.Add("wantedDids", did)
	}
	if opts.Cursor > 0 {
		query.Set("cursor", strconv.FormatInt(opts.Cursor, 10))
	}
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

// IsValidJetstreamCollection reports whether value is a valid Jetstream
// collection filter: either a full ATProto NSID or a prefix.* wildcard.
func IsValidJetstreamCollection(value string) bool {
	if _, err := syntax.ParseNSID(value); err == nil {
		return true
	}
	return jetstreamPrefixPattern.MatchString(value)
}

func validateJetstreamCollections(raw []string) ([]string, error) {
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, value := range raw {
		if seen[value] {
			continue
		}
		if !IsValidJetstreamCollection(value) {
			return nil, fmt.Errorf("invalid jetstream collection filter %q", value)
		}
		seen[value] = true
		out = append(out, value)
	}
	if len(out) > maxJetstreamCollections {
		return nil, fmt.Errorf("too many jetstream collections (%d > %d)", len(out), maxJetstreamCollections)
	}
	return out, nil
}

func validateJetstreamDIDs(raw []string) ([]string, error) {
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, value := range raw {
		if seen[value] {
			continue
		}
		if _, err := syntax.ParseDID(value); err != nil {
			return nil, fmt.Errorf("invalid jetstream DID filter %q", value)
		}
		seen[value] = true
		out = append(out, value)
	}
	if len(out) > maxJetstreamDIDs {
		return nil, fmt.Errorf("too many jetstream DIDs (%d > %d)", len(out), maxJetstreamDIDs)
	}
	return out, nil
}

// Subscribe streams Jetstream events until ctx is canceled, onEvent returns
// ErrJetstreamStop or another error, or the stream terminates.
//
// If an established stream drops transiently, Subscribe reconnects with backoff
// using the latest observed cursor unless opts.NoReconnect is true. An initial
// handshake failure or permanent WebSocket close returns immediately.
func (c *JetstreamClient) Subscribe(ctx context.Context, opts JetstreamOptions, onEvent func(JetstreamEvent) error) error {
	cursor := opts.Cursor
	openedOnce := false
	retries := 0
	minHealthy := c.minHealthyDuration()
	for {
		attemptOpts := opts
		attemptOpts.Cursor = cursor
		opened, connectedFor, err := c.subscribeOnce(ctx, attemptOpts, &cursor, onEvent)
		if err == nil || errors.Is(err, ErrJetstreamStop) {
			return nil
		}
		if opened {
			openedOnce = true
			if connectedFor >= minHealthy {
				retries = 0
			}
		}
		if opts.NoReconnect || ctx.Err() != nil || !openedOnce || !isRetryableJetstreamError(err) || retries >= maxJetstreamRetries {
			return err
		}
		if waitErr := waitJetstreamBackoff(ctx, c.backoffFor(retries)); waitErr != nil {
			return waitErr
		}
		retries++
	}
}

func (c *JetstreamClient) minHealthyDuration() time.Duration {
	if c.MinHealthyDuration > 0 {
		return c.MinHealthyDuration
	}
	return defaultMinHealthyDuration
}

func (c *JetstreamClient) subscribeOnce(
	ctx context.Context,
	opts JetstreamOptions,
	cursor *int64,
	onEvent func(JetstreamEvent) error,
) (bool, time.Duration, error) {
	subscribeURL, err := BuildJetstreamURL(c.Endpoint, opts)
	if err != nil {
		return false, 0, err
	}
	dialer := c.Dialer
	if dialer == nil {
		dialer = &websocket.Dialer{Proxy: http.ProxyFromEnvironment, HandshakeTimeout: 10 * time.Second}
	}
	ctxDeadline, hasCtxDeadline := ctx.Deadline()
	ctxWonDeadline := hasCtxDeadline && (dialer.HandshakeTimeout <= 0 || ctxDeadline.Before(time.Now().Add(dialer.HandshakeTimeout)))
	conn, resp, err := dialer.DialContext(ctx, subscribeURL, nil)
	if resp != nil && resp.Body != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}
	if err != nil {
		return false, 0, dialJetstreamError(ctx, err, ctxDeadline, ctxWonDeadline)
	}
	connectedAt := time.Now()
	if opts.OnConnect != nil {
		opts.OnConnect()
	}
	readErr := readJetstreamLoop(ctx, conn, cursor, onEvent)
	return true, time.Since(connectedAt), readErr
}

func dialJetstreamError(ctx context.Context, err error, ctxDeadline time.Time, ctxWonDeadline bool) error {
	if ctxWonDeadline && errors.Is(err, os.ErrDeadlineExceeded) && ctx.Err() == nil {
		// gorilla/websocket applies ctx's deadline to the socket, so netpoll
		// can return i/o timeout microseconds before ctx's timer fires.
		wait := max(time.Until(ctxDeadline), 0) + 50*time.Millisecond
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
		timer.Stop()
	}
	if ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded)) {
		return fmt.Errorf("connect jetstream: %w", ctx.Err())
	}
	return fmt.Errorf("connect jetstream: %w", err)
}

func readJetstreamLoop(
	ctx context.Context,
	conn *websocket.Conn,
	cursor *int64,
	onEvent func(JetstreamEvent) error,
) error {
	conn.SetReadLimit(maxJetstreamMessageBytes)
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
			_ = conn.Close()
		case <-done:
		}
	}()
	defer func() {
		close(done)
		_ = conn.Close()
	}()

	for {
		msgType, payload, err := conn.ReadMessage()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return &jetstreamStreamError{err: err}
		}
		if msgType != websocket.TextMessage {
			continue
		}
		event, ok := decodeJetstreamEvent(payload)
		if !ok {
			continue
		}
		if event.TimeUS > *cursor {
			*cursor = event.TimeUS
		}
		if onEvent != nil {
			if cbErr := onEvent(event); cbErr != nil {
				return cbErr
			}
		}
	}
}

func decodeJetstreamEvent(payload []byte) (JetstreamEvent, bool) {
	var event JetstreamEvent
	if err := json.Unmarshal(payload, &event); err != nil {
		return JetstreamEvent{}, false
	}
	if event.Kind != "commit" {
		return event, event.Kind == "identity" || event.Kind == "account"
	}
	if event.Commit == nil {
		return JetstreamEvent{}, false
	}
	if _, err := syntax.ParseDID(event.DID); err != nil {
		return JetstreamEvent{}, false
	}
	if _, err := syntax.ParseNSID(event.Commit.Collection); err != nil {
		return JetstreamEvent{}, false
	}
	if _, err := syntax.ParseRecordKey(event.Commit.RKey); err != nil {
		return JetstreamEvent{}, false
	}
	switch event.Commit.Operation {
	case "delete":
		return event, true
	case "create", "update":
		if _, err := syntax.ParseCID(event.Commit.CID); err != nil {
			return JetstreamEvent{}, false
		}
		return event, true
	default:
		return JetstreamEvent{}, false
	}
}

type jetstreamStreamError struct {
	err error
}

func (e *jetstreamStreamError) Error() string {
	return fmt.Sprintf("jetstream stream: %v", e.err)
}

func (e *jetstreamStreamError) Unwrap() error {
	return e.err
}

func isRetryableJetstreamError(err error) bool {
	var streamErr *jetstreamStreamError
	if !errors.As(err, &streamErr) {
		return false
	}
	if websocket.IsCloseError(
		streamErr.err,
		websocket.CloseProtocolError,
		websocket.CloseUnsupportedData,
		websocket.CloseInvalidFramePayloadData,
		websocket.ClosePolicyViolation,
		websocket.CloseMessageTooBig,
		websocket.CloseMandatoryExtension,
	) {
		return false
	}
	return true
}

func (c *JetstreamClient) backoffFor(attempt int) time.Duration {
	if len(c.Backoffs) == 0 {
		return time.Second
	}
	if attempt >= len(c.Backoffs) {
		return c.Backoffs[len(c.Backoffs)-1]
	}
	return c.Backoffs[attempt]
}

func waitJetstreamBackoff(ctx context.Context, delay time.Duration) error {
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
