package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/alyraffauf/tg/spindle"
)

const commitBatchSize = 25

// PipelineListOptions filters and limits pipeline listings.
type PipelineListOptions struct {
	Commits  []string
	Triggers []string
	Limit    int
}

// ListPipelines returns pipelines for a repository, optionally filtered by
// commits, triggers, or result limit.
func (s *Service) ListPipelines(ctx context.Context, target Target, opts ...PipelineListOptions) ([]Pipeline, error) {
	var options PipelineListOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	if options.Limit < 0 {
		return nil, errors.New("pipeline limit must be positive")
	}
	triggers, err := normalizePipelineTriggers(options.Triggers)
	if err != nil {
		return nil, err
	}
	commits, err := normalizeCommitFilters(options.Commits)
	if err != nil {
		return nil, err
	}
	client, repoDID, err := s.pipelineReadClient(ctx, target, "org.tangled.ci.queryPipelines")
	if err != nil {
		return nil, err
	}
	if len(commits) > commitBatchSize {
		return listPipelineCommitBatches(ctx, client, repoDID, commits, triggers, options.Limit)
	}
	return listPipelinePagesWithOptions(ctx, client, spindle.QueryPipelinesInput{
		Repo:     repoDID,
		Commits:  commits,
		Triggers: triggers,
	}, options.Limit)
}

func listPipelinePages(ctx context.Context, client pipelineClient, repoDID string) ([]Pipeline, error) {
	return listPipelinePagesWithOptions(ctx, client, spindle.QueryPipelinesInput{Repo: repoDID}, 0)
}

func listPipelinePagesWithOptions(ctx context.Context, client pipelineClient, base spindle.QueryPipelinesInput, maxItems int) ([]Pipeline, error) {
	var pipelines []Pipeline
	cursor := ""
	seenCursors := make(map[string]bool)
	for range maxPipelinePages {
		input := base
		input.Cursor = cursor
		if maxItems > 0 {
			remaining := maxItems - len(pipelines)
			if remaining <= 0 {
				return pipelines, nil
			}
			if input.Limit <= 0 || remaining < input.Limit {
				input.Limit = remaining
			}
		}
		response, err := client.QueryPipelinesWithOptions(ctx, input)
		if err != nil {
			return nil, err
		}
		pipelines = append(pipelines, pipelineItems(response.Pipelines)...)
		if maxItems > 0 && len(pipelines) >= maxItems {
			return pipelines[:maxItems], nil
		}
		if response.Cursor == "" {
			return pipelines, nil
		}
		if seenCursors[response.Cursor] {
			return nil, fmt.Errorf("pipeline pagination repeated cursor %q", response.Cursor)
		}
		seenCursors[response.Cursor] = true
		cursor = response.Cursor
	}
	return nil, fmt.Errorf("exceeded %d pipeline pages without reaching the end of the list", maxPipelinePages)
}

func listPipelineCommitBatches(ctx context.Context, client pipelineClient, repoDID string, commits, triggers []string, maxItems int) ([]Pipeline, error) {
	var all []Pipeline
	for start := 0; start < len(commits); start += commitBatchSize {
		end := min(start+commitBatchSize, len(commits))
		batch, err := listPipelinePagesWithOptions(ctx, client, spindle.QueryPipelinesInput{
			Repo:     repoDID,
			Commits:  commits[start:end],
			Triggers: triggers,
		}, maxItems)
		if err != nil {
			return nil, err
		}
		all = append(all, batch...)
	}
	slices.SortStableFunc(all, comparePipelinesNewestFirst)
	if maxItems > 0 && len(all) > maxItems {
		all = all[:maxItems]
	}
	return all, nil
}

func comparePipelinesNewestFirst(a, b Pipeline) int {
	aTime, aErr := time.Parse(time.RFC3339Nano, a.CreatedAt)
	bTime, bErr := time.Parse(time.RFC3339Nano, b.CreatedAt)
	switch {
	case aErr == nil && bErr == nil:
		if cmp := bTime.Compare(aTime); cmp != 0 {
			return cmp
		}
	case aErr == nil:
		return -1
	case bErr == nil:
		return 1
	}
	if a.CreatedAt > b.CreatedAt {
		return -1
	}
	if a.CreatedAt < b.CreatedAt {
		return 1
	}
	return 0
}

func normalizePipelineTriggers(triggers []string) ([]string, error) {
	if len(triggers) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(triggers))
	normalized := make([]string, 0, len(triggers))
	for _, raw := range triggers {
		value := strings.TrimSpace(raw)
		switch value {
		case "push", "org.tangled.event.push":
			value = "org.tangled.event.push"
		case "pr", "pull", "pull-request", "org.tangled.event.pullRequest":
			value = "org.tangled.event.pullRequest"
		case "manual", "org.tangled.ci.trigger.manual":
			value = "org.tangled.ci.trigger.manual"
		case "schedule", "org.tangled.ci.trigger.schedule":
			value = "org.tangled.ci.trigger.schedule"
		default:
			return nil, fmt.Errorf("invalid pipeline trigger %q (valid: push, pr, manual, schedule, or full NSID)", raw)
		}
		if !seen[value] {
			seen[value] = true
			normalized = append(normalized, value)
		}
	}
	return normalized, nil
}

func normalizeCommitFilters(commits []string) ([]string, error) {
	if len(commits) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(commits))
	normalized := make([]string, 0, len(commits))
	for _, raw := range commits {
		commit := strings.ToLower(strings.TrimSpace(raw))
		if !isHexCommit(commit) {
			return nil, fmt.Errorf("invalid commit SHA %q (expected 40- or 64-character hex)", raw)
		}
		if !seen[commit] {
			seen[commit] = true
			normalized = append(normalized, commit)
		}
	}
	return normalized, nil
}

func isHexCommit(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for i := range len(value) {
		ch := value[i]
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
			return false
		}
	}
	return true
}
