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

const (
	nsidActorGetProfile            syntax.NSID = "org.tangled.actor.getProfile"
	nsidActorGetProfileActivity    syntax.NSID = "org.tangled.actor.getProfileActivity"
	nsidActorSearchActorsTypeahead syntax.NSID = "org.tangled.actor.searchActorsTypeahead"
)

// ErrProfileNotFound is returned by GetProfile when the actor has no Tangled profile record.
var ErrProfileNotFound = errors.New("actor profile not found")

// SelfLabels contains the labels an actor applies to their own profile.
type SelfLabels struct {
	Type   string      `json:"$type"`
	Values []SelfLabel `json:"values"`
}

// SelfLabel is one ATProto self-label value.
type SelfLabel struct {
	Val string `json:"val"`
}

// ActorProfileValue holds fields of an org.tangled.actor.profile record.
type ActorProfileValue struct {
	Labels             *SelfLabels `json:"labels,omitempty"`
	Description        string      `json:"description,omitempty"`
	Location           string      `json:"location,omitempty"`
	Pronouns           string      `json:"pronouns,omitempty"`
	Links              []string    `json:"links,omitempty"`
	PinnedRepositories []string    `json:"pinnedRepositories,omitempty"`
	PreferredHandle    string      `json:"preferredHandle,omitempty"`
	Stats              []string    `json:"stats,omitempty"`
	IsOrganization     bool        `json:"isOrganization,omitempty"`
}

// ActorProfileRecord is returned by org.tangled.actor.getProfile.
type ActorProfileRecord struct {
	URI   string            `json:"uri"`
	CID   string            `json:"cid,omitempty"`
	Value ActorProfileValue `json:"value"`
}

// ActivityRepoRef identifies a repository in profile activity results.
type ActivityRepoRef struct {
	DID         string `json:"did,omitempty"`
	Name        string `json:"name"`
	OwnerDID    string `json:"ownerDid"`
	OwnerHandle string `json:"ownerHandle"`
	URI         string `json:"uri"`
}

// ActivityCommit is one recent commit entry in profile activity.
type ActivityCommit struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
}

// ActivityCommitRepo summarizes commits to one repository in a month.
type ActivityCommitRepo struct {
	Commits int              `json:"commits"`
	Recent  []ActivityCommit `json:"recent"`
	Repo    ActivityRepoRef  `json:"repo"`
}

// ActivityTicket is an issue or pull request activity item.
type ActivityTicket struct {
	CommentCount int             `json:"commentCount"`
	CreatedAt    string          `json:"createdAt"`
	Repo         ActivityRepoRef `json:"repo"`
	State        string          `json:"state"`
	Title        string          `json:"title"`
	URI          string          `json:"uri"`
}

// ActivityRepo is a created or forked repository activity item.
type ActivityRepo struct {
	Description string          `json:"description,omitempty"`
	Kind        string          `json:"kind"`
	Repo        ActivityRepoRef `json:"repo"`
}

// ActivityMonth holds one UTC calendar month of profile activity.
type ActivityMonth struct {
	Start           string               `json:"start"`
	Commits         int                  `json:"commits"`
	CommitRepoCount int                  `json:"commitRepoCount"`
	CommitRepos     []ActivityCommitRepo `json:"commitRepos"`
	Issues          []ActivityTicket     `json:"issues"`
	Pulls           []ActivityTicket     `json:"pulls"`
	Repos           []ActivityRepo       `json:"repos"`
}

// ProfileActivityOutput is returned by org.tangled.actor.getProfileActivity.
type ProfileActivityOutput struct {
	Months    []ActivityMonth `json:"months"`
	Truncated bool            `json:"truncated"`
}

// ActorMatch is one handle search result from org.tangled.actor.searchActorsTypeahead.
type ActorMatch struct {
	DID    string `json:"did"`
	Handle string `json:"handle"`
	URI    string `json:"uri"`
}

// GetProfile fetches an actor's Tangled profile record from Bobbin.
// It returns ErrProfileNotFound when the actor has no Tangled profile record.
func (t *Tangled) GetProfile(ctx context.Context, actorDID string) (*ActorProfileRecord, error) {
	if _, err := syntax.ParseDID(actorDID); err != nil {
		return nil, fmt.Errorf("invalid actor DID %q: %w", actorDID, err)
	}
	uri := "at://" + actorDID + "/" + ActorProfileCollection + "/self"
	var raw struct {
		URI   string          `json:"uri"`
		CID   string          `json:"cid,omitempty"`
		Value json.RawMessage `json:"value"`
	}
	if err := t.Client.Get(ctx, nsidActorGetProfile, map[string]any{"actor": uri}, &raw); err != nil {
		if IsNotFound(err) {
			return nil, ErrProfileNotFound
		}
		return nil, fmt.Errorf("get profile for %q: %w", actorDID, err)
	}
	var value ActorProfileValue
	if len(raw.Value) > 0 {
		if err := json.Unmarshal(raw.Value, &value); err != nil {
			return nil, fmt.Errorf("decode profile for %q: %w", actorDID, err)
		}
	}
	return &ActorProfileRecord{URI: raw.URI, CID: raw.CID, Value: value}, nil
}

// GetProfileActivity fetches an actor's contribution activity graph from Bobbin.
func (t *Tangled) GetProfileActivity(ctx context.Context, actorDID string, months int) (*ProfileActivityOutput, error) {
	if _, err := syntax.ParseDID(actorDID); err != nil {
		return nil, fmt.Errorf("invalid actor DID %q: %w", actorDID, err)
	}
	params := map[string]any{"actor": actorDID}
	if months > 0 {
		if months > 12 {
			return nil, errors.New("activity months must be between 1 and 12")
		}
		params["months"] = months
	}
	var out ProfileActivityOutput
	if err := t.Client.Get(ctx, nsidActorGetProfileActivity, params, &out); err != nil {
		return nil, fmt.Errorf("get profile activity for %q: %w", actorDID, err)
	}
	return &out, nil
}

// SearchActorsTypeahead searches Tangled accounts matching a handle prefix.
func (t *Tangled) SearchActorsTypeahead(ctx context.Context, query string, limit int) ([]ActorMatch, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" || len(trimmed) > 254 {
		return nil, errors.New("actor search query must be between 1 and 254 characters")
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 100 {
		return nil, errors.New("actor search limit must be between 1 and 100")
	}
	var out struct {
		Actors []ActorMatch `json:"actors"`
	}
	if err := t.Client.Get(ctx, nsidActorSearchActorsTypeahead, map[string]any{"q": trimmed, "limit": limit}, &out); err != nil {
		return nil, fmt.Errorf("search actors %q: %w", trimmed, err)
	}
	return out.Actors, nil
}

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
