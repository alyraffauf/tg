package spindle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/syntax"
)

const maxHealthResponseBytes = 64 << 10

// DescribeSpindle calls org.tangled.spindle.describeSpindle on the spindle.
func (c *Client) DescribeSpindle(ctx context.Context) (*Description, error) {
	var description Description
	if err := c.Get(ctx, nsidDescribeSpindle, nil, &description); err != nil {
		return nil, fmt.Errorf("describe spindle: %w", err)
	}
	if _, err := syntax.ParseDID(description.DID); err != nil {
		return nil, fmt.Errorf("spindle returned invalid DID %q: %w", description.DID, err)
	}
	return &description, nil
}

type healthStatusError struct {
	endpoint   string
	statusCode int
}

func (e *healthStatusError) Error() string {
	return fmt.Sprintf("health check %s returned HTTP %d", e.endpoint, e.statusCode)
}

func isMissingHealthRoute(err error) bool {
	var statusErr *healthStatusError
	if !errors.As(err, &statusErr) {
		return false
	}
	return statusErr.statusCode == http.StatusNotFound ||
		statusErr.statusCode == http.StatusMethodNotAllowed ||
		statusErr.statusCode == http.StatusNotImplemented
}

// Health probes the spindle's health endpoint, trying /xrpc/_health first and
// falling back to /_health only when /xrpc/_health is missing or unsupported.
func (c *Client) Health(ctx context.Context) (*Health, error) {
	httpClient := c.Client
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	base := strings.TrimRight(c.Host, "/")
	health, err := probeHealthPath(ctx, httpClient, base+"/xrpc/_health")
	if !isMissingHealthRoute(err) {
		return health, err
	}
	return probeHealthPath(ctx, httpClient, base+"/_health")
}

func probeHealthPath(ctx context.Context, httpClient *http.Client, endpoint string) (*Health, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	started := time.Now()
	response, err := httpClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("probe %s: %w", endpoint, err)
	}
	defer func() { _ = response.Body.Close() }()
	latency := time.Since(started).Milliseconds()
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxHealthResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("read health response from %s: %w", endpoint, err)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, &healthStatusError{endpoint: endpoint, statusCode: response.StatusCode}
	}
	var body json.RawMessage
	if len(raw) > 0 && json.Valid(raw) {
		body = json.RawMessage(raw)
	}
	return &Health{
		Status:    response.StatusCode,
		LatencyMs: latency,
		Body:      body,
	}, nil
}
