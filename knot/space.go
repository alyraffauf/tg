package knot

import (
	"context"
	"errors"

	"github.com/bluesky-social/indigo/atproto/syntax"
)

// SpaceLease describes a single indexer's read lease on a private repository.
type SpaceLease struct {
	Indexer      string `json:"indexer"`
	ExpiresAt    string `json:"expiresAt"`
	LeaseSeconds int64  `json:"leaseSeconds,omitempty"`
}

// MintedLink is a short-lived authenticated read URL minted by a knot.
type MintedLink struct {
	URL       string `json:"url"`
	ExpiresAt string `json:"expiresAt"`
}

// RefreshLease refreshes indexer read leases for a private repository on the knot.
func (c *Client) RefreshLease(ctx context.Context, repoDID string) ([]SpaceLease, error) {
	var out struct {
		Leases []SpaceLease `json:"leases"`
	}
	if err := c.Post(ctx, syntax.NSID("org.tangled.space.refreshLease"), map[string]any{"repo": repoDID}, &out); err != nil {
		return nil, err
	}
	return out.Leases, nil
}

// MintLink mints a short-lived URL for a read-only method on a repository.
func (c *Client) MintLink(ctx context.Context, repoDID, method string, params map[string]any) (*MintedLink, error) {
	if params == nil {
		params = map[string]any{}
	}
	var out MintedLink
	input := map[string]any{"repo": repoDID, "method": method, "params": params}
	if err := c.Post(ctx, syntax.NSID("org.tangled.repo.mintLink"), input, &out); err != nil {
		return nil, err
	}
	if out.URL == "" {
		return nil, errors.New("knot returned an empty link URL")
	}
	return &out, nil
}
