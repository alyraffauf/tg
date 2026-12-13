package knot

import (
	"context"

	"github.com/alyraffauf/tg/atproto"
)

// GetLatestCommit calls com.atproto.sync.getLatestCommit on the knot for a repository DID.
func (c *Client) GetLatestCommit(ctx context.Context, did string) (*atproto.LatestCommit, error) {
	return (&atproto.ATProto{Client: c.APIClient}).GetLatestCommit(ctx, did)
}
