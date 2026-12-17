package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/alyraffauf/tg/tangled"
)

// ListOptions filters and limits issue and pull-request listings.
type ListOptions struct {
	Author string
	State  string
	Limit  int64
	Order  string
	// Labels keeps items carrying every named label. Entries match repository
	// label definitions by exact name, key, or definition AT-URI.
	Labels []string
	// Query runs full-text/faceted Bobbin search (org.tangled.search.query).
	Query string
	// Since and Until restrict matches by creation timestamp (RFC 3339 or YYYY-MM-DD).
	Since string
	Until string
	// Sort selects result ordering: "created" (default) or "relevance".
	Sort string
}

func (options ListOptions) usesSearch() bool {
	return strings.TrimSpace(options.Query) != "" ||
		strings.TrimSpace(options.Author) != "" ||
		len(options.Labels) > 0 ||
		strings.TrimSpace(options.Since) != "" ||
		strings.TrimSpace(options.Until) != "" ||
		options.Sort == "relevance"
}

// ListIssues lists issues in the target repository.
func (s *Service) ListIssues(ctx context.Context, t Target, options ListOptions) (*ItemListResult, error) {
	listOptions, err := s.issueListOptions(ctx, options)
	if err != nil {
		return nil, err
	}
	return s.listTickets(ctx, t, options, listOptions, false)
}

func (s *Service) listTickets(ctx context.Context, t Target, options ListOptions, listOptions tangled.ListOpts, pull bool) (*ItemListResult, error) {
	since, until, err := normalizeTicketTimeRange(options.Since, options.Until)
	if err != nil {
		return nil, err
	}
	repoDid, err := s.repoDID(ctx, t)
	if err != nil {
		return nil, err
	}

	var catalog labelCatalog
	var warnings []RecordWarning
	searchOptions := options
	if len(options.Labels) > 0 {
		catalog, err = s.loadCompleteLabelCatalog(ctx, repoDid)
		if err != nil {
			return nil, fmt.Errorf("read label definitions for %q: %w", t.Repo, err)
		}
		searchOptions.Labels, err = catalog.resolveSearchLabels(options.Labels)
		if err != nil {
			return nil, err
		}
	}

	list, err := s.fetchTicketList(ctx, t, repoDid, searchOptions, listOptions, since, until, pull)
	if err != nil {
		return nil, fmt.Errorf("list %s for %q: %w", ticketKindPlural(pull), t.Repo, err)
	}
	if len(options.Labels) == 0 {
		catalog, warnings = s.loadFallbackDisplayLabelCatalog(ctx, repoDid, list.Items, pull)
	}
	warnings = append(warnings, recordWarnings(list.Warnings)...)

	items, itemWarnings := s.buildItems(ctx, list.Items, pull, catalog)
	var stateCounts *TicketStateCounts
	if list.StateCounts != nil {
		stateCounts = &TicketStateCounts{
			Open:      list.StateCounts.Open,
			Closed:    list.StateCounts.Closed,
			Completed: list.StateCounts.Completed,
		}
	}
	return &ItemListResult{
		Items:       items,
		Total:       list.Total,
		StateCounts: stateCounts,
		Warnings:    append(warnings, itemWarnings...),
	}, nil
}

func (s *Service) fetchTicketList(
	ctx context.Context,
	t Target,
	repoDid string,
	options ListOptions,
	listOptions tangled.ListOpts,
	since, until string,
	pull bool,
) (*tangled.List, error) {
	switch {
	case s.readVia == "knot":
		if options.usesSearch() {
			return nil, errors.New("ticket search requires Bobbin (omit --via knot)")
		}
		return s.listTicketsDirectViaKnot(ctx, t, listOptions, pull)
	case options.usesSearch():
		searchOpts := tangled.TicketSearchOpts{
			Query:    strings.TrimSpace(options.Query),
			State:    listOptions.State,
			Author:   listOptions.Author,
			Labels:   options.Labels,
			Since:    since,
			Until:    until,
			Order:    listOptions.Order,
			Limit:    defaultListLimit,
			MaxItems: listOptions.MaxItems,
		}
		if options.Sort == "relevance" {
			searchOpts.Sort = "relevance"
		}
		return s.appview.SearchTickets(ctx, repoDid, searchOpts, pull)
	default:
		return s.listAppviewTickets(ctx, repoDid, listOptions, pull)
	}
}

func (s *Service) loadFallbackDisplayLabelCatalog(
	ctx context.Context,
	repoDid string,
	items []tangled.ListItem,
	pull bool,
) (labelCatalog, []RecordWarning) {
	for _, item := range items {
		ticket, err := decodeTicket(item.Value, pull)
		if err == nil && len(appliedLabelKeys(ticket.TangledLabels)) > 0 {
			return s.loadDisplayLabelCatalog(ctx, repoDid)
		}
	}
	return newLabelCatalog(repoDid, nil), nil
}

func (s *Service) listAppviewTickets(ctx context.Context, repoDid string, listOptions tangled.ListOpts, pull bool) (*tangled.List, error) {
	if pull {
		return s.appview.ListPulls(ctx, repoDid, listOptions)
	}
	return s.appview.ListIssues(ctx, repoDid, listOptions)
}

func ticketKindPlural(pull bool) string {
	if pull {
		return "PRs"
	}
	return "issues"
}

func (s *Service) issueListOptions(ctx context.Context, options ListOptions) (tangled.ListOpts, error) {
	return s.appviewListOptions(ctx, options, "issue", "open", "closed", "completed")
}

func (s *Service) pullListOptions(ctx context.Context, options ListOptions) (tangled.ListOpts, error) {
	return s.appviewListOptions(ctx, options, "pull request", "open", "closed", "merged")
}

func (s *Service) appviewListOptions(ctx context.Context, options ListOptions, resource string, states ...string) (tangled.ListOpts, error) {
	if options.Limit < 0 {
		return tangled.ListOpts{}, fmt.Errorf("%s list limit must be positive", resource)
	}
	if options.State != "" && !isAllowedValue(options.State, states) {
		return tangled.ListOpts{}, fmt.Errorf("invalid %s state %q", resource, options.State)
	}
	if options.Order != "" && !isAllowedValue(options.Order, []string{"asc", "desc"}) {
		return tangled.ListOpts{}, fmt.Errorf("invalid list order %q", options.Order)
	}
	if options.Sort != "" && !isAllowedValue(options.Sort, []string{"created", "relevance"}) {
		return tangled.ListOpts{}, fmt.Errorf("invalid sort mode %q (valid: created, relevance)", options.Sort)
	}
	if options.Sort == "relevance" && options.Order != "" {
		return tangled.ListOpts{}, errors.New("cannot combine --sort relevance with --order")
	}

	author, err := s.resolveAuthorFilter(ctx, options.Author)
	if err != nil {
		return tangled.ListOpts{}, err
	}
	return tangled.ListOpts{
		Author:   author,
		State:    options.State,
		Limit:    defaultListLimit,
		MaxItems: options.Limit,
		Order:    options.Order,
	}, nil
}

func normalizeTicketTimeRange(rawSince, rawUntil string) (since, until string, err error) {
	var sinceTime, untilTime time.Time
	if strings.TrimSpace(rawSince) != "" {
		sinceTime, since, err = parseTicketTimestamp(rawSince, false)
		if err != nil {
			return "", "", fmt.Errorf("invalid --since timestamp %q: %w", rawSince, err)
		}
	}
	if strings.TrimSpace(rawUntil) != "" {
		untilTime, until, err = parseTicketTimestamp(rawUntil, true)
		if err != nil {
			return "", "", fmt.Errorf("invalid --until timestamp %q: %w", rawUntil, err)
		}
	}
	if since != "" && until != "" && sinceTime.After(untilTime) {
		return "", "", errors.New("--since must not be after --until")
	}
	return since, until, nil
}

func parseTicketTimestamp(raw string, endOfDay bool) (time.Time, string, error) {
	trimmed := strings.TrimSpace(raw)
	if parsed, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return parsed, parsed.UTC().Format(time.RFC3339Nano), nil
	}
	if parsed, err := time.Parse("2006-01-02", trimmed); err == nil {
		if endOfDay {
			parsed = parsed.Add(24*time.Hour - time.Nanosecond)
		}
		return parsed, parsed.UTC().Format(time.RFC3339Nano), nil
	}
	return time.Time{}, "", errors.New("expected RFC 3339 timestamp or YYYY-MM-DD date")
}

func (s *Service) resolveAuthorFilter(ctx context.Context, author string) (string, error) {
	if author == "" || strings.HasPrefix(author, "did:") {
		return author, nil
	}
	identity, err := s.resolver.ResolveHandle(ctx, author)
	if err != nil {
		return "", fmt.Errorf("resolve author %q: %w", author, err)
	}
	return identity.DID.String(), nil
}

func isAllowedValue(value string, allowed []string) bool {
	return slices.Contains(allowed, value)
}
