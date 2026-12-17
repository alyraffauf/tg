package tangled

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/bluesky-social/indigo/atproto/syntax"
)

// ArtifactListItem is one item in an org.tangled.repo.listArtifacts response.
type ArtifactListItem struct {
	URI   string          `json:"uri"`
	CID   string          `json:"cid,omitempty"`
	Value json.RawMessage `json:"value"`
}

// ArtifactList is a collection of release artifact records returned by Bobbin.
type ArtifactList struct {
	Items    []ArtifactListItem `json:"items"`
	Cursor   *string            `json:"cursor,omitempty"`
	Total    *int64             `json:"total,omitempty"`
	Warnings []RecordWarning    `json:"warnings,omitempty"`
}

// ArtifactListOpts configures org.tangled.repo.listArtifacts pagination and order.
type ArtifactListOpts struct {
	Limit    int64  // page size: 1-1000, default 50
	MaxItems int64  // maximum results to return; zero returns every item
	Order    string // "asc" or "desc"
}

func (o ArtifactListOpts) limit() int64 {
	limit := int64(50)
	if o.Limit > 0 {
		limit = o.Limit
	}
	if o.MaxItems > 0 && o.MaxItems < limit {
		return o.MaxItems
	}
	return limit
}

// ListArtifacts lists release artifacts for a repository DID via Bobbin.
func (t *Tangled) ListArtifacts(ctx context.Context, subject string, opts ArtifactListOpts) (*ArtifactList, error) {
	var total *int64
	items, err := fetchAllPages(ctx, opts.MaxItems, func(ctx context.Context, cursor string) ([]ArtifactListItem, *string, error) {
		params := map[string]any{
			"subject": subject,
			"limit":   opts.limit(),
		}
		if opts.Order != "" {
			params["order"] = opts.Order
		}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var page ArtifactList
		if err := t.Client.Get(ctx, syntax.NSID("org.tangled.repo.listArtifacts"), params, &page); err != nil {
			return nil, nil, fmt.Errorf("list artifacts for %q: %w", subject, err)
		}
		if total == nil && page.Total != nil {
			value := *page.Total
			total = &value
		}
		return page.Items, page.Cursor, nil
	})
	if err != nil {
		return nil, err
	}
	return &ArtifactList{Items: items, Total: total}, nil
}
