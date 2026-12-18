package tangled

import (
	"context"

	"github.com/bluesky-social/indigo/atproto/syntax"
)

// ReactionValue is the embedded org.tangled.feed.reaction record returned by Bobbin.
type ReactionValue struct {
	Type      string    `json:"$type"`
	Subject   StrongRef `json:"subject"`
	Reaction  string    `json:"reaction"`
	CreatedAt string    `json:"createdAt"`
	Editor    string    `json:"x-tngl-editor,omitempty"`
}

// ReactionView is one item returned by org.tangled.feed.listReactions.
type ReactionView struct {
	URI   string        `json:"uri"`
	CID   string        `json:"cid,omitempty"`
	Value ReactionValue `json:"value"`
}

// ListReactions lists all reactions targeting subject, ordered oldest first.
func (t *Tangled) ListReactions(ctx context.Context, subject string) ([]ReactionView, error) {
	return fetchAllPages(ctx, 0, func(ctx context.Context, cursor string) ([]ReactionView, *string, error) {
		var page struct {
			Items  []ReactionView `json:"items"`
			Cursor *string        `json:"cursor"`
		}
		params := map[string]any{"subject": subject, "order": "asc", "limit": 1000}
		if cursor != "" {
			params["cursor"] = cursor
		}
		err := t.Client.Get(ctx, syntax.NSID("org.tangled.feed.listReactions"), params, &page)
		return page.Items, page.Cursor, err
	})
}
