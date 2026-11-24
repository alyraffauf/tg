package tangled

import (
	"context"
	"encoding/json"

	"github.com/bluesky-social/indigo/atproto/syntax"
)

// StrongRef identifies the version of a comment's subject or parent.
type StrongRef struct {
	URI string `json:"uri"`
	CID string `json:"cid"`
}

// CommentView is Bobbin's current projection of a discussion record.
type CommentView struct {
	URI       string          `json:"uri"`
	CID       string          `json:"cid"`
	Subject   StrongRef       `json:"subject"`
	Body      Markdown        `json:"body"`
	CreatedAt string          `json:"createdAt"`
	ReplyTo   *StrongRef      `json:"replyTo,omitempty"`
	Editor    string          `json:"editor,omitempty"`
	Embed     json.RawMessage `json:"embed,omitempty"`
}

func (t *Tangled) ListComments(ctx context.Context, subject string) ([]CommentView, error) {
	return fetchAllPages(ctx, 0, func(ctx context.Context, cursor string) ([]CommentView, *string, error) {
		var page struct {
			Items  []CommentView `json:"items"`
			Cursor *string       `json:"cursor"`
		}
		params := map[string]any{"subject": subject, "order": "asc", "limit": 1000}
		if cursor != "" {
			params["cursor"] = cursor
		}
		err := t.Client.Get(ctx, syntax.NSID("org.tangled.feed.listComments"), params, &page)
		return page.Items, page.Cursor, err
	})
}

// CommentPage is a bounded discussion page. A cursor traverses the listing;
// it is not a watermark for future mutations.
type CommentPage struct {
	Items  []CommentView `json:"items"`
	Cursor string        `json:"cursor,omitempty"`
}

// ListCommentsPage reads newest first so live discovery does not wait for a
// complete historical discussion scan.
func (t *Tangled) ListCommentsPage(ctx context.Context, subject, cursor string) (*CommentPage, error) {
	params := map[string]any{"subject": subject, "order": "desc", "limit": 1000}
	if cursor != "" {
		params["cursor"] = cursor
	}
	var page CommentPage
	if err := t.Client.Get(ctx, syntax.NSID("org.tangled.feed.listComments"), params, &page); err != nil {
		return nil, err
	}
	return &page, nil
}
