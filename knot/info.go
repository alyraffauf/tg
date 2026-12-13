package knot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
)

const (
	MemberCollection = "org.tangled.knot.member"

	maxHealthResponseBytes = 64 << 10
	defaultMembersLimit    = 50
	maxMembersLimit        = 100
)

// Health describes the response from a knot health probe.
type Health struct {
	Status    int             `json:"status"`
	LatencyMs int64           `json:"latencyMs"`
	Body      json.RawMessage `json:"body,omitempty"`
}

// Member is one org.tangled.knot.member entry from a knot's did:web repository.
type Member struct {
	DID       string `json:"did"`
	CreatedAt string `json:"createdAt,omitempty"`
}

// MemberList is one page of org.tangled.knot.member records.
type MemberList struct {
	Members []Member `json:"members"`
	Cursor  string   `json:"cursor,omitempty"`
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

// Health probes the knot's /xrpc/_health endpoint, falling back to /_health
// only when /xrpc/_health is missing or unsupported.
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

// DIDForHost derives the did:web identifier for a knot host or URL.
func DIDForHost(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "did:") {
		if _, err := syntax.ParseDID(trimmed); err != nil {
			return "", err
		}
		return trimmed, nil
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid knot host %q", raw)
	}
	did := "did:web:" + strings.ReplaceAll(strings.ToLower(u.Host), ":", "%3A")
	if _, err := syntax.ParseDID(did); err != nil {
		return "", err
	}
	return did, nil
}

// ListMembers reads one page of org.tangled.knot.member records from the knot's did:web repo.
func (c *Client) ListMembers(ctx context.Context, knotDID string, limit int, cursor string) (*MemberList, error) {
	if knotDID == "" {
		var err error
		knotDID, err = DIDForHost(c.Host)
		if err != nil {
			return nil, err
		}
	}
	if limit == 0 {
		limit = defaultMembersLimit
	}
	if limit < 1 || limit > maxMembersLimit {
		return nil, fmt.Errorf("knot members limit must be between 1 and %d", maxMembersLimit)
	}
	page, err := c.ListRecords(ctx, knotDID, MemberCollection, atproto.ListRecordsOpts{
		Limit:  int64(limit),
		Cursor: cursor,
	})
	if err != nil {
		return nil, fmt.Errorf("list knot members: %w", err)
	}
	members := make([]Member, 0, len(page.Records))
	for _, rec := range page.Records {
		member, ok := decodeMemberRecord(rec)
		if ok {
			members = append(members, member)
		}
	}
	nextCursor := ""
	if page.Cursor != nil {
		nextCursor = *page.Cursor
	}
	return &MemberList{
		Members: members,
		Cursor:  nextCursor,
	}, nil
}

func decodeMemberRecord(rec atproto.RecordItem) (Member, bool) {
	atURI, err := syntax.ParseATURI(rec.URI)
	if err != nil {
		return Member{}, false
	}
	rkey := atURI.RecordKey().String()
	if _, err := syntax.ParseDID(rkey); err != nil {
		return Member{}, false
	}
	createdAt := ""
	if raw, err := json.Marshal(rec.Value); err == nil {
		var value struct {
			CreatedAt string `json:"createdAt"`
		}
		if json.Unmarshal(raw, &value) == nil {
			createdAt = value.CreatedAt
		}
	}
	return Member{DID: rkey, CreatedAt: createdAt}, true
}
