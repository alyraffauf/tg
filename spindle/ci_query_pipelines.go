package spindle

import (
	"context"
	"fmt"
)

const defaultQueryPipelinesLimit = 250

func (c *Client) QueryPipelines(ctx context.Context, repoDID, cursor string, triggers ...string) (*QueryPipelinesOutput, error) {
	return c.QueryPipelinesWithOptions(ctx, QueryPipelinesInput{
		Repo:     repoDID,
		Cursor:   cursor,
		Limit:    defaultQueryPipelinesLimit,
		Triggers: triggers,
	})
}

// QueryPipelinesByCommits queries pipelines filtered by commit SHAs and triggers.
func (c *Client) QueryPipelinesByCommits(ctx context.Context, repoDID string, commits, triggers []string, cursor string) (*QueryPipelinesOutput, error) {
	return c.QueryPipelinesWithOptions(ctx, QueryPipelinesInput{
		Repo:     repoDID,
		Cursor:   cursor,
		Limit:    defaultQueryPipelinesLimit,
		Commits:  commits,
		Triggers: triggers,
	})
}

// QueryPipelinesWithOptions queries pipelines with optional commit, trigger,
// cursor, and page-size filters.
func (c *Client) QueryPipelinesWithOptions(ctx context.Context, input QueryPipelinesInput) (*QueryPipelinesOutput, error) {
	limit := input.Limit
	if limit <= 0 || limit > defaultQueryPipelinesLimit {
		limit = defaultQueryPipelinesLimit
	}
	params := map[string]any{"repo": input.Repo, "limit": limit}
	if len(input.Commits) > 0 {
		params["commits"] = input.Commits
	}
	if len(input.Triggers) > 0 {
		params["triggers"] = input.Triggers
	}
	if input.Cursor != "" {
		params["cursor"] = input.Cursor
	}
	var output QueryPipelinesOutput
	if err := c.Get(ctx, nsidQueryPipelines, params, &output); err != nil {
		return nil, fmt.Errorf("query pipelines for %q: %w", input.Repo, err)
	}
	return &output, nil
}

func (c *Client) QueryLatestPipeline(ctx context.Context, repoDID string) (*QueryPipelinesOutput, error) {
	return c.QueryPipelinesWithOptions(ctx, QueryPipelinesInput{Repo: repoDID, Limit: 1})
}
