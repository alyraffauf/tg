package atproto

import (
	"context"
	"fmt"
	"time"

	"github.com/bluesky-social/indigo/atproto/syntax"
)

// LatestCommit is returned by com.atproto.sync.getLatestCommit.
type LatestCommit struct {
	CID  string
	Rev  string
	Time string
}

// GetLatestCommit calls com.atproto.sync.getLatestCommit for did and parses the
// TID revision into an RFC3339Nano UTC timestamp.
func (a *ATProto) GetLatestCommit(ctx context.Context, did string) (*LatestCommit, error) {
	if _, err := syntax.ParseDID(did); err != nil {
		return nil, fmt.Errorf("invalid DID %q: %w", did, err)
	}
	var out struct {
		CID string `json:"cid"`
		Rev string `json:"rev"`
	}
	if err := a.Client.Get(ctx, syntax.NSID("com.atproto.sync.getLatestCommit"), map[string]any{"did": did}, &out); err != nil {
		return nil, fmt.Errorf("get latest commit for %q: %w", did, err)
	}
	if _, err := syntax.ParseCID(out.CID); err != nil {
		return nil, fmt.Errorf("invalid commit CID %q: %w", out.CID, err)
	}
	tid, err := syntax.ParseTID(out.Rev)
	if err != nil {
		return nil, fmt.Errorf("invalid commit rev %q: %w", out.Rev, err)
	}
	return &LatestCommit{
		CID:  out.CID,
		Rev:  out.Rev,
		Time: tid.Time().UTC().Format(time.RFC3339Nano),
	}, nil
}
