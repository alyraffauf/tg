package spindle

import (
	"context"

	"github.com/bluesky-social/indigo/atproto/syntax"
)

const nsidDeclareRepo = syntax.NSID("org.tangled.ci.declareRepo")

// DeclareRepo registers a private repository with its spindle to enable CI.
func (c *Client) DeclareRepo(ctx context.Context, repoDID string) error {
	return c.Post(ctx, nsidDeclareRepo, map[string]any{"repo": repoDID}, nil)
}
