package tangled

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/bluesky-social/indigo/atproto/syntax"
)

// SearchHit is one record returned by org.tangled.search.query.
type SearchHit struct {
	URI   string         `json:"uri"`
	CID   string         `json:"cid"`
	NSID  string         `json:"nsid"`
	Score float64        `json:"score"`
	Value map[string]any `json:"value"`
}

// SearchResult contains the records matching a query.
type SearchResult struct {
	Hits   []SearchHit `json:"hits"`
	Cursor string      `json:"cursor,omitempty"`
}

// Search queries repository manifests, applying the type filter before the result limit.
func (t *Tangled) Search(ctx context.Context, query string, limit int64) (*SearchResult, error) {
	if limit < 0 {
		return nil, errors.New("search limit cannot be negative")
	}
	pageLimit := int64(100)
	if limit > 0 && limit < pageLimit {
		pageLimit = limit
	}
	hits, err := fetchAllPages(ctx, limit, func(ctx context.Context, cursor string) ([]SearchHit, *string, error) {
		params := map[string]any{"q": query, "nsid": RepoCollection, "limit": pageLimit}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var page SearchResult
		if err := t.Client.Get(ctx, syntax.NSID("org.tangled.search.query"), params, &page); err != nil {
			return nil, nil, err
		}
		return page.Hits, &page.Cursor, nil
	})
	if err != nil {
		return nil, fmt.Errorf("search for %q: %w", query, err)
	}
	return &SearchResult{Hits: hits}, nil
}

// TicketSearchOpts configures org.tangled.search.query for issues and pull requests.
type TicketSearchOpts struct {
	Query    string
	State    string
	Author   string
	Labels   []string
	Since    string
	Until    string
	Sort     string // "relevance", "created-asc", "created-desc"
	Order    string // "asc" or "desc", used when Sort is empty
	Limit    int64
	MaxItems int64
}

// SearchTickets queries Bobbin's full-text and faceted search endpoint for
// issues or pull requests in repo.
func (t *Tangled) SearchTickets(ctx context.Context, repo string, opts TicketSearchOpts, pulls bool) (*List, error) {
	if opts.MaxItems < 0 {
		return nil, errors.New("search limit cannot be negative")
	}
	baseParams := buildTicketSearchParams(repo, opts, pulls)
	var warnings []RecordWarning
	var total *int64
	var stateCounts *StateCounts
	items, err := fetchAllPages(ctx, opts.MaxItems, func(ctx context.Context, cursor string) ([]ListItem, *string, error) {
		params := cloneParamsWithCursor(baseParams, cursor)
		var page struct {
			Hits        []json.RawMessage `json:"hits"`
			Cursor      *string           `json:"cursor"`
			Total       *int64            `json:"total"`
			StateCounts *StateCounts      `json:"stateCounts"`
		}
		if err := t.Client.Get(ctx, syntax.NSID("org.tangled.search.query"), params, &page); err != nil {
			return nil, nil, err
		}
		if total == nil && page.Total != nil {
			v := *page.Total
			total = &v
		}
		if stateCounts == nil && page.StateCounts != nil {
			c := *page.StateCounts
			stateCounts = &c
		}
		decoded, pageWarnings := decodeTicketPage(page.Hits, ListOpts{}, pulls)
		warnings = append(warnings, pageWarnings...)
		return decoded, page.Cursor, nil
	})
	if err != nil {
		return nil, fmt.Errorf("search tickets: %w", err)
	}
	return &List{Items: items, Total: total, StateCounts: stateCounts, Warnings: warnings}, nil
}

func buildTicketSearchParams(repo string, opts TicketSearchOpts, pulls bool) map[string]any {
	pageLimit := int64(50)
	if opts.Limit > 0 {
		pageLimit = opts.Limit
	}
	if opts.MaxItems > 0 && opts.MaxItems < pageLimit {
		pageLimit = opts.MaxItems
	}
	kind := "issue"
	if pulls {
		kind = "pull"
	}
	sortOrder := opts.Sort
	if sortOrder == "" {
		order := opts.Order
		if order == "" {
			order = "desc"
		}
		sortOrder = "created-" + order
	}
	params := map[string]any{
		"repo":  repo,
		"nsid":  IssueCollection,
		"kind":  kind,
		"limit": pageLimit,
		"sort":  sortOrder,
	}
	if query := buildTicketSearchQuery(opts.State, opts.Query); query != "" {
		params["q"] = query
	}
	if opts.Author != "" {
		params["author"] = opts.Author
	}
	if len(opts.Labels) > 0 {
		params["label"] = opts.Labels
	}
	if opts.Since != "" {
		params["since"] = opts.Since
	}
	if opts.Until != "" {
		params["until"] = opts.Until
	}
	return params
}

func cloneParamsWithCursor(base map[string]any, cursor string) map[string]any {
	params := make(map[string]any, len(base)+1)
	maps.Copy(params, base)
	if cursor != "" {
		params["cursor"] = cursor
	}
	return params
}

func buildTicketSearchQuery(state, rawQuery string) string {
	trimmed := strings.TrimSpace(rawQuery)
	if state == "" {
		return trimmed
	}
	qualifier := "is:" + state
	if trimmed == "" {
		return qualifier
	}
	return qualifier + " " + trimmed
}
