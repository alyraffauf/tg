package tangled

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/bluesky-social/indigo/atproto/syntax"
)

// maxPaginationPages caps how many pages fetchAllPages will follow, as a
// safety net against a server that never returns an empty cursor.
const maxPaginationPages = 1000

// ListItem is one item in an issue or pull-request listing.
type ListItem struct {
	Author         string          `json:"author,omitempty"`
	URI            string          `json:"uri"`
	CID            string          `json:"cid,omitempty"`
	Value          json.RawMessage `json:"value"`
	State          string          `json:"state"`
	StateUpdatedAt string          `json:"stateUpdatedAt,omitempty"`
	CommentCount   int64           `json:"commentCount"`
}

// StateCounts summarizes ticket matches per state before state filters apply.
type StateCounts struct {
	Open      int64 `json:"open"`
	Closed    int64 `json:"closed"`
	Completed int64 `json:"completed"`
}

// List is a page of issues or pull requests.
type List struct {
	Items       []ListItem      `json:"items"`
	Cursor      *string         `json:"cursor"`
	Total       *int64          `json:"total,omitempty"`
	StateCounts *StateCounts    `json:"stateCounts,omitempty"`
	Warnings    []RecordWarning `json:"warnings,omitempty"`
}

type RecordWarning struct {
	URI   string `json:"uri,omitempty"`
	Error string `json:"error"`
}

// ListOpts are the query parameters shared by ListIssues and ListPulls.
type ListOpts struct {
	Author   string // only items by this DID
	State    string // "open" or "closed"
	Limit    int64  // page size: 1-1000, default 50
	MaxItems int64  // maximum results to return; zero returns every item
	Order    string // "asc" or "desc"
	// Match, when set, keeps only tickets it accepts. It runs before MaxItems
	// counts results, so filtered listings still return up to MaxItems.
	Match func(Ticket) bool
}

func (o ListOpts) limit() int64 {
	limit := int64(50)
	if o.Limit > 0 {
		limit = o.Limit
	}
	// Client-side filters discard items, so small pages would cost extra
	// requests without shortening the result.
	if o.MaxItems > 0 && o.MaxItems < limit && o.Match == nil {
		return o.MaxItems
	}
	return limit
}

// params builds query parameters for a paginated issue or pull request list.
func (o ListOpts) params(subject, cursor string) map[string]any {
	params := map[string]any{"subject": subject, "limit": o.limit()}
	if o.Author != "" {
		params["author"] = o.Author
	}
	if o.State != "" {
		params["state"] = o.State
	}
	if o.Order != "" {
		params["order"] = o.Order
	}
	if cursor != "" {
		params["cursor"] = cursor
	}
	return params
}

// fetchAllPages calls fetch for successive pages, advancing the cursor it
// returns, until a page reports no further cursor. It returns every item
// across all pages combined.
func fetchAllPages[T any](ctx context.Context, maximumItems int64, fetch func(ctx context.Context, cursor string) (items []T, nextCursor *string, err error)) ([]T, error) {
	var all []T
	cursor := ""
	seen := make(map[string]bool)

	for range maxPaginationPages {
		items, nextCursor, err := fetch(ctx, cursor)
		if err != nil {
			return nil, err
		}
		if maximumItems > 0 && int64(len(items)) > maximumItems-int64(len(all)) {
			items = items[:maximumItems-int64(len(all))]
		}
		all = append(all, items...)

		if maximumItems > 0 && int64(len(all)) == maximumItems {
			return all, nil
		}

		if nextCursor == nil || *nextCursor == "" {
			return all, nil
		}
		if seen[*nextCursor] {
			return nil, fmt.Errorf("pagination repeated cursor %q", *nextCursor)
		}
		seen[*nextCursor] = true
		cursor = *nextCursor
	}

	return nil, fmt.Errorf("exceeded %d pages without reaching the end of the list", maxPaginationPages)
}

func (t *Tangled) ListIssues(ctx context.Context, repo string, opts ListOpts) (*List, error) {
	return t.listTickets(ctx, repo, opts, false)
}

func (t *Tangled) listTickets(ctx context.Context, repo string, opts ListOpts, pulls bool) (*List, error) {
	method := "org.tangled.repo.listIssues"
	if pulls {
		method = "org.tangled.repo.listPulls"
	}
	var warnings []RecordWarning
	var total *int64
	var stateCounts *StateCounts
	unfiltered := opts.Match == nil && opts.Author == ""
	items, err := fetchAllPages(ctx, opts.MaxItems, func(ctx context.Context, cursor string) ([]ListItem, *string, error) {
		params := ticketListParams(repo, cursor, opts, pulls)
		var page struct {
			Items       []json.RawMessage `json:"items"`
			Cursor      *string           `json:"cursor"`
			Total       *int64            `json:"total"`
			StateCounts *StateCounts      `json:"stateCounts"`
		}
		if err := t.Client.Get(ctx, syntax.NSID(method), params, &page); err != nil {
			return nil, nil, err
		}
		if unfiltered {
			if total == nil && page.Total != nil {
				v := *page.Total
				total = &v
			}
			if stateCounts == nil && page.StateCounts != nil {
				c := *page.StateCounts
				stateCounts = &c
			}
		}
		decoded, pageWarnings := decodeTicketPage(page.Items, opts, pulls)
		warnings = append(warnings, pageWarnings...)
		return decoded, page.Cursor, nil
	})
	if err != nil {
		return nil, fmt.Errorf("list tickets: %w", err)
	}
	return &List{Items: items, Total: total, StateCounts: stateCounts, Warnings: warnings}, nil
}

func ticketListParams(repo, cursor string, opts ListOpts, pulls bool) map[string]any {
	params := opts.params(repo, cursor)
	delete(params, "author")
	if !pulls {
		return params
	}
	delete(params, "state")
	if opts.State != "" {
		state := opts.State
		if state == "merged" {
			state = "completed"
		}
		params["status"] = state
	}
	return params
}

func decodeTicketPage(rawItems []json.RawMessage, opts ListOpts, pulls bool) ([]ListItem, []RecordWarning) {
	var decoded []ListItem
	var warnings []RecordWarning
	for _, raw := range rawItems {
		item, ok, warning := decodeTicketItem(raw, opts, pulls)
		if warning != nil {
			warnings = append(warnings, *warning)
			continue
		}
		if ok {
			decoded = append(decoded, item)
		}
	}
	return decoded, warnings
}

func decodeTicketItem(raw json.RawMessage, opts ListOpts, pulls bool) (ListItem, bool, *RecordWarning) {
	var item ListItem
	if err := json.Unmarshal(raw, &item); err != nil {
		return ListItem{}, false, &RecordWarning{Error: err.Error()}
	}
	var ticket Ticket
	if err := json.Unmarshal(item.Value, &ticket); err != nil || ticket.Type != IssueCollection {
		return ListItem{}, false, &RecordWarning{URI: item.URI, Error: "invalid ticket record"}
	}
	if (ticket.TargetBranch != "") != pulls {
		return ListItem{}, false, &RecordWarning{URI: item.URI, Error: "ticket is not the requested resource kind"}
	}
	if opts.Author != "" && item.Author != opts.Author {
		return ListItem{}, false, nil
	}
	if opts.Match != nil && !opts.Match(ticket) {
		return ListItem{}, false, nil
	}
	if pulls && item.State == "completed" {
		item.State = "merged"
	}
	return item, true, nil
}

func (t *Tangled) GetTicket(ctx context.Context, uri string) (*ListItem, error) {
	var value struct {
		URI    string `json:"uri"`
		CID    string `json:"cid"`
		Author struct {
			DID string `json:"did"`
		} `json:"author"`
		Title         Markdown     `json:"title"`
		Body          *Markdown    `json:"body"`
		State         string       `json:"state"`
		Assignees     []string     `json:"assignees,omitempty"`
		TargetBranch  string       `json:"targetBranch"`
		TangledLabels []LabelToken `json:"tangledLabels"`
		CreatedAt     string       `json:"createdAt"`
	}
	if err := t.Client.Get(ctx, syntax.NSID("org.tangled.track.getTicketView"), map[string]any{"uri": uri}, &value); err != nil {
		return nil, err
	}
	ticket := Ticket{Assignees: value.Assignees, Type: IssueCollection, Title: value.Title, Body: value.Body, State: value.State, TargetBranch: value.TargetBranch, TangledLabels: value.TangledLabels, CreatedAt: value.CreatedAt}
	data, err := json.Marshal(ticket)
	if err != nil {
		return nil, err
	}
	return &ListItem{URI: value.URI, CID: value.CID, Value: data, State: value.State, Author: value.Author.DID}, nil
}

func (t *Tangled) ListPatches(ctx context.Context, ticket string) ([]Patch, error) {
	return fetchAllPages(ctx, 0, func(ctx context.Context, cursor string) ([]Patch, *string, error) {
		var page struct {
			Items  []Patch `json:"items"`
			Cursor *string `json:"cursor"`
		}
		params := map[string]any{"ticket": ticket, "order": "asc", "limit": 500}
		if cursor != "" {
			params["cursor"] = cursor
		}
		err := t.Client.Get(ctx, syntax.NSID("org.tangled.temp.review.listPatches"), params, &page)
		return page.Items, page.Cursor, err
	})
}

func (t *Tangled) ListPulls(ctx context.Context, repo string, opts ListOpts) (*List, error) {
	return t.listTickets(ctx, repo, opts, true)
}

type RepoList struct {
	Items    []Repo          `json:"items"`
	Cursor   *string         `json:"cursor"`
	Warnings []RecordWarning `json:"warnings,omitempty"`
}

func (t *Tangled) ListRepos(ctx context.Context, owner string) (*RepoList, error) {
	var warnings []RecordWarning
	items, err := fetchAllPages(ctx, 0, func(ctx context.Context, cursor string) ([]Repo, *string, error) {
		var page struct {
			Items  []json.RawMessage `json:"items"`
			Cursor *string           `json:"cursor"`
		}
		params := map[string]any{"subject": owner, "limit": 100}
		if cursor != "" {
			params["cursor"] = cursor
		}
		if err := t.Client.Get(ctx, syntax.NSID("org.tangled.repo.listRepos"), params, &page); err != nil {
			return nil, nil, err
		}
		var decoded []Repo
		for _, raw := range page.Items {
			var repo Repo
			if err := json.Unmarshal(raw, &repo); err != nil {
				warnings = append(warnings, RecordWarning{Error: err.Error()})
				continue
			}
			decoded = append(decoded, repo)
		}
		return decoded, page.Cursor, nil
	})
	if err != nil {
		return nil, fmt.Errorf("list repositories: %w", err)
	}
	return &RepoList{Items: items, Warnings: warnings}, nil
}
