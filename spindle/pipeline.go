package spindle

import (
	"context"
	"errors"
	"fmt"

	"github.com/bluesky-social/indigo/atproto/syntax"
)

func (c *Client) GetPipeline(ctx context.Context, pipelineID string, repo ...string) (*Pipeline, error) {
	params := map[string]any{"pipeline": pipelineID}
	if len(repo) > 0 {
		params["repo"] = repo[0]
	}
	var pipeline Pipeline
	if err := c.Get(ctx, nsidGetPipeline, params, &pipeline); err != nil {
		return nil, fmt.Errorf("get pipeline %q: %w", pipelineID, err)
	}
	return &pipeline, nil
}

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

func (c *Client) TriggerPipeline(ctx context.Context, input TriggerPipelineInput) (*TriggerPipelineOutput, error) {
	var wire struct {
		CI *TriggerPipelineOutput `json:"ci"`
		// Older Spindles return one pipeline and its message at the top level.
		Pipeline string `json:"pipeline"`
		Message  string `json:"message"`
	}
	if err := c.Post(ctx, nsidNotifyEvent, input, &wire); err != nil {
		return nil, fmt.Errorf("trigger pipeline: %w", err)
	}
	if wire.CI != nil {
		return wire.CI, nil
	}
	output := &TriggerPipelineOutput{Message: wire.Message}
	if wire.Pipeline != "" {
		output.Pipelines = []string{wire.Pipeline}
	}
	return output, nil
}

func (c *Client) CancelPipeline(ctx context.Context, input CancelPipelineInput) error {
	if err := c.Post(ctx, nsidCancelPipeline, input, nil); err != nil {
		return fmt.Errorf("cancel pipeline %q: %w", input.Pipeline, err)
	}
	return nil
}

func (c *Client) ApprovePipeline(ctx context.Context, input ApprovePipelineInput) error {
	if err := c.Post(ctx, nsidApprovePipeline, input, nil); err != nil {
		return fmt.Errorf("approve pipeline: %w", err)
	}
	return nil
}

func (c *Client) RetryPipeline(ctx context.Context, input RetryPipelineInput) (*RetryPipelineOutput, error) {
	var output RetryPipelineOutput
	if err := c.Post(ctx, nsidRetryPipeline, input, &output); err != nil {
		return nil, fmt.Errorf("retry pipeline: %w", err)
	}
	if output.Pipeline == "" {
		return nil, errors.New("retry accepted without a pipeline ID; inspect the repository's pipelines before retrying")
	}
	return &output, nil
}

const nsidDeclareRepo = syntax.NSID("org.tangled.ci.declareRepo")

// DeclareRepo registers a private repository with its spindle to enable CI.
func (c *Client) DeclareRepo(ctx context.Context, repoDID string) error {
	return c.Post(ctx, nsidDeclareRepo, map[string]any{"repo": repoDID}, nil)
}
