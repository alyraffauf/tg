package atproto

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"
)

const maxBlobSize = 100 << 20

// ErrBlobTooLarge is returned when a downloaded blob exceeds the configured byte limit.
var ErrBlobTooLarge = errors.New("blob exceeds size limit")

// NewPublic returns an unauthenticated PDS client.
func NewPublic(host string, httpClient *http.Client) *ATProto {
	return &ATProto{Client: &atclient.APIClient{Client: httpClient, Host: host}}
}

// GetBlob downloads a blob from a PDS.
func (a *ATProto) GetBlob(ctx context.Context, did, cid string) ([]byte, error) {
	return a.GetBlobWithLimit(ctx, did, cid, maxBlobSize)
}

// GetBlobWithLimit downloads a blob from a PDS, enforcing limit while reading
// the response body so oversized responses are rejected without full buffering.
func (a *ATProto) GetBlobWithLimit(ctx context.Context, did, cid string, limit int64) ([]byte, error) {
	if limit <= 0 || limit > maxBlobSize {
		limit = maxBlobSize
	}
	request := atclient.NewAPIRequest(http.MethodGet, syntax.NSID("com.atproto.sync.getBlob"), nil)
	request.QueryParams = map[string][]string{"did": {did}, "cid": {cid}}
	response, err := a.Client.Do(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("get blob: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, &atclient.APIError{
			StatusCode: response.StatusCode,
			Message:    fmt.Sprintf("get blob: PDS returned HTTP %d", response.StatusCode),
		}
	}
	contents, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read blob: %w", err)
	}
	if int64(len(contents)) > limit {
		return nil, fmt.Errorf("read blob: %w (%d bytes)", ErrBlobTooLarge, limit)
	}
	return contents, nil
}
