package tangled

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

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

// CountStars counts distinct accounts, as Tangled's repository view does.
func (t *Tangled) CountStars(ctx context.Context, subject string) (int64, error) {
	var result struct {
		Count           int64  `json:"count"`
		DistinctAuthors *int64 `json:"distinctAuthors"`
	}
	if err := t.Client.Get(ctx, syntax.NSID("org.tangled.feed.countStars"), map[string]any{"subject": subject}, &result); err != nil {
		return 0, fmt.Errorf("count stars for %q: %w", subject, err)
	}
	if result.DistinctAuthors != nil {
		return *result.DistinctAuthors, nil
	}
	return result.Count, nil
}

// labelDefinitionPageSize keeps definition listings to one request for
// typical repositories while staying under the lexicon's maximum of 1000.
const labelDefinitionPageSize int64 = 100

// LabelDefinition is one org.tangled.label.definition record owned by a
// repository. Names are not unique and Color is optional.
type LabelDefinition struct {
	URI       string
	CID       string
	Key       string
	Name      string
	Color     string
	CreatedAt string
}

// LabelDefinitionList is every label definition of a repository matching the
// query, plus records the appview returned but tg could not decode.
type LabelDefinitionList struct {
	Items    []LabelDefinition
	Total    *int64
	Warnings []RecordWarning
}

// LabelDefinitionListOpts configures org.tangled.label.listDefinitions queries.
type LabelDefinitionListOpts struct {
	MaxItems int64  // maximum items to return; zero returns every item
	Order    string // "asc" or "desc"; empty uses the server default
}

func (o LabelDefinitionListOpts) pageLimit() int64 {
	if o.MaxItems > 0 && o.MaxItems < labelDefinitionPageSize {
		return o.MaxItems
	}
	return labelDefinitionPageSize
}

// ListLabelDefinitions follows every page of org.tangled.label.listDefinitions
// for repoDID in creation order.
func (t *Tangled) ListLabelDefinitions(ctx context.Context, repoDID string) (*LabelDefinitionList, error) {
	return t.ListLabelDefinitionsWithOptions(ctx, repoDID, LabelDefinitionListOpts{Order: "asc"})
}

// ListLabelDefinitionsWithOptions follows pages of org.tangled.label.listDefinitions
// for repoDID according to opts.
func (t *Tangled) ListLabelDefinitionsWithOptions(ctx context.Context, repoDID string, opts LabelDefinitionListOpts) (*LabelDefinitionList, error) {
	var warnings []RecordWarning
	var total *int64
	items, err := fetchAllPages(ctx, opts.MaxItems, func(ctx context.Context, cursor string) ([]LabelDefinition, *string, error) {
		params := map[string]any{"subject": repoDID, "limit": opts.pageLimit()}
		if opts.Order != "" {
			params["order"] = opts.Order
		}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var page struct {
			Items []struct {
				URI   string          `json:"uri"`
				CID   string          `json:"cid"`
				Value json.RawMessage `json:"value"`
			} `json:"items"`
			Cursor *string `json:"cursor"`
			Total  *int64  `json:"total"`
		}
		if err := t.Client.Get(ctx, syntax.NSID("org.tangled.label.listDefinitions"), params, &page); err != nil {
			return nil, nil, err
		}
		if total == nil && page.Total != nil {
			v := *page.Total
			total = &v
		}
		definitions := make([]LabelDefinition, 0, len(page.Items))
		for _, item := range page.Items {
			definition, err := decodeLabelDefinition(repoDID, item.URI, item.Value)
			if err != nil {
				warnings = append(warnings, RecordWarning{URI: item.URI, Error: fmt.Sprintf("invalid label definition: %v", err)})
				continue
			}
			definition.CID = item.CID
			definitions = append(definitions, definition)
		}
		return definitions, page.Cursor, nil
	})
	if err != nil {
		return nil, fmt.Errorf("list label definitions: %w", err)
	}
	return &LabelDefinitionList{Items: items, Total: total, Warnings: warnings}, nil
}

func decodeLabelDefinition(repoDID, uri string, raw json.RawMessage) (LabelDefinition, error) {
	parsed, err := syntax.ParseATURI(uri)
	if err != nil {
		return LabelDefinition{}, err
	}
	if parsed.Authority().String() != repoDID || parsed.Collection().String() != LabelDefinitionCollection || parsed.RecordKey() == "" {
		return LabelDefinition{}, fmt.Errorf("URI is not a definition in repository %s", repoDID)
	}
	var value struct {
		Type      string `json:"$type"`
		Name      string `json:"name"`
		Color     string `json:"color"`
		CreatedAt string `json:"createdAt"`
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		return LabelDefinition{}, err
	}
	if value.Type != "" && value.Type != LabelDefinitionCollection {
		return LabelDefinition{}, fmt.Errorf("unexpected record type %q", value.Type)
	}
	if value.Name == "" {
		return LabelDefinition{}, errors.New("definition has no name")
	}
	return LabelDefinition{
		URI:       uri,
		Key:       parsed.RecordKey().String(),
		Name:      value.Name,
		Color:     value.Color,
		CreatedAt: value.CreatedAt,
	}, nil
}
