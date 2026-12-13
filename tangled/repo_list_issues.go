package tangled

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/bluesky-social/indigo/atproto/syntax"
)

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
