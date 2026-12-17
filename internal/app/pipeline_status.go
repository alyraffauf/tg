package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/alyraffauf/tg/spindle"
)

var errNoDefaultBranchPipeline = errors.New("no default branch pipeline found")

// PipelineStatus returns the most recent pipeline for a repository.
func (s *Service) PipelineStatus(ctx context.Context, target Target) (*PipelineStatusResult, error) {
	repo, err := s.resolveRepo(ctx, target)
	if err != nil {
		return nil, err
	}
	spindleHost, repoDID, err := s.pipelineRepoTarget(ctx, target, repo)
	if err != nil {
		return nil, err
	}
	reader, err := s.knotReader(ctx, repo)
	if err != nil {
		return nil, err
	}
	defaultBranch, err := reader.GetDefaultBranch(ctx, repoDID)
	if err != nil {
		return nil, err
	}
	client, err := s.pipelineReadClientForRepo(ctx, repo, spindleHost, repoDID, "org.tangled.ci.queryPipelines")
	if err != nil {
		return nil, err
	}
	pipeline, err := findDefaultBranchPipeline(ctx, client, repoDID, defaultBranch.Name, defaultBranch.Hash)
	if errors.Is(err, errNoDefaultBranchPipeline) {
		return nil, fmt.Errorf("no pipeline found for the latest %s commit on the default branch", target.String())
	}
	if err != nil {
		return nil, err
	}
	return &PipelineStatusResult{
		Commit:      pipeline.Commit,
		Pipeline:    pipeline,
		HasFailures: pipelineHasFailures(*pipeline),
		Succeeded:   pipelineSucceeded(pipeline.Workflows),
	}, nil
}

// PipelineStatuses returns the latest pipeline status for each requested commit
// that has at least one pipeline, batching commits in chunks of 25.
func (s *Service) PipelineStatuses(ctx context.Context, target Target, commits []string) (*PipelineStatusesResult, error) {
	normalized, err := normalizeCommitFilters(commits)
	if err != nil {
		return nil, err
	}
	if len(normalized) == 0 {
		return nil, errors.New("at least one commit SHA is required")
	}
	client, repoDID, err := s.pipelineReadClient(ctx, target, "org.tangled.ci.queryPipelines")
	if err != nil {
		return nil, err
	}
	pipelines, err := listPipelineCommitBatches(ctx, client, repoDID, normalized, nil, 0)
	if err != nil {
		return nil, err
	}
	latestByCommit := make(map[string]Pipeline, len(normalized))
	for _, pipeline := range pipelines {
		key := strings.ToLower(pipeline.Commit)
		existing, found := latestByCommit[key]
		if !found || comparePipelinesNewestFirst(pipeline, existing) < 0 {
			latestByCommit[key] = pipeline
		}
	}
	items := make([]PipelineCommitStatus, 0, len(latestByCommit))
	hasFailures := false
	allSucceeded := len(normalized) > 0
	for _, commit := range normalized {
		pipeline, found := latestByCommit[commit]
		if !found {
			allSucceeded = false
			continue
		}
		copyPipeline := pipeline
		if pipelineHasFailures(copyPipeline) {
			hasFailures = true
		}
		if !pipelineSucceeded(copyPipeline.Workflows) {
			allSucceeded = false
		}
		items = append(items, PipelineCommitStatus{
			Commit:   commit,
			State:    pipelineAggregateState(copyPipeline.Workflows),
			Pipeline: &copyPipeline,
		})
	}
	return &PipelineStatusesResult{Items: items, HasFailures: hasFailures, Succeeded: allSucceeded}, nil
}

func findDefaultBranchPipeline(ctx context.Context, client pipelineClient, repoDID, branchName, branchHash string) (*Pipeline, error) {
	cursor := ""
	seenCursors := make(map[string]bool)
	var commits []string
	if branchHash != "" {
		commits = []string{branchHash}
	}
	for range maxPipelinePages {
		response, err := client.QueryPipelinesWithOptions(ctx, spindle.QueryPipelinesInput{
			Repo:    repoDID,
			Cursor:  cursor,
			Commits: commits,
		})
		if err != nil {
			return nil, err
		}
		if pipeline := latestDefaultBranchPipeline(pipelineItems(response.Pipelines), branchName, branchHash); pipeline != nil {
			return pipeline, nil
		}
		if response.Cursor == "" {
			return nil, errNoDefaultBranchPipeline
		}
		if seenCursors[response.Cursor] {
			return nil, fmt.Errorf("pipeline pagination repeated cursor %q", response.Cursor)
		}
		seenCursors[response.Cursor] = true
		cursor = response.Cursor
	}
	return nil, fmt.Errorf("exceeded %d pipeline pages while searching for the latest default-branch commit", maxPipelinePages)
}

func latestDefaultBranchPipeline(pipelines []Pipeline, branchName, branchHash string) *Pipeline {
	for index := range pipelines {
		pipeline := &pipelines[index]
		if branchHash != "" && pipeline.Commit == branchHash {
			return pipeline
		}
		if branchHash == "" && pipelineTargetsBranch(*pipeline, branchName) {
			return pipeline
		}
	}
	return nil
}

func pipelineTargetsBranch(pipeline Pipeline, branchName string) bool {
	triggerType, _ := pipeline.Trigger["$type"].(string)
	if triggerType == "org.tangled.event.pullRequest" {
		targetBranch, _ := pipeline.Trigger["targetBranch"].(string)
		return targetBranch == branchName
	}
	ref, _ := pipeline.Trigger["ref"].(string)
	return strings.TrimPrefix(ref, "refs/heads/") == branchName
}

func pipelineHasFailures(pipeline Pipeline) bool {
	for _, workflow := range pipeline.Workflows {
		if workflow.Status == "failed" || workflow.Status == "timeout" {
			return true
		}
	}
	return false
}

// pipelineSucceeded reports whether a pipeline has at least one workflow and
// every workflow ended with status "success".
func pipelineSucceeded(workflows []PipelineWorkflow) bool {
	if len(workflows) == 0 {
		return false
	}
	for _, workflow := range workflows {
		if workflow.Status != "success" {
			return false
		}
	}
	return true
}

// pipelineWorkflowsSucceeded reports whether all workflows (or every selected
// workflow when selected is non-empty) ended with status "success".
func pipelineWorkflowsSucceeded(workflows []PipelineWorkflow, selected []string) bool {
	if len(selected) == 0 {
		return pipelineSucceeded(workflows)
	}
	for _, selector := range selected {
		if !workflowSelectorSucceeded(workflows, selector) {
			return false
		}
	}
	return true
}

func workflowSelectorSucceeded(workflows []PipelineWorkflow, selector string) bool {
	if selector == "" {
		return false
	}
	if matched, ok := workflowStatusByField(workflows, selector, false); matched {
		return ok
	}
	matched, ok := workflowStatusByField(workflows, selector, true)
	return matched && ok
}

func workflowStatusByField(workflows []PipelineWorkflow, selector string, byID bool) (matched, succeeded bool) {
	succeeded = true
	for _, workflow := range workflows {
		value := workflow.Name
		if byID {
			value = workflow.ID
		}
		if value != selector {
			continue
		}
		matched = true
		if workflow.Status != "success" {
			succeeded = false
		}
	}
	return matched, succeeded
}

// pipelineAggregateState derives a single pipeline state from its workflows,
// treating any unfinished workflow as unfinished even if another has failed.
func pipelineAggregateState(workflows []PipelineWorkflow) string {
	statuses := make(map[string]bool, len(workflows))
	for _, workflow := range workflows {
		statuses[workflow.Status] = true
	}
	switch {
	case statuses["running"]:
		return "running"
	case statuses["pending"]:
		return "pending"
	case statuses["blocked"]:
		return "blocked"
	case statuses["failed"] || statuses["timeout"]:
		return "failed"
	case statuses["cancelled"]:
		return "cancelled"
	case len(workflows) > 0:
		return "success"
	default:
		return "pending"
	}
}
