package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/alyraffauf/tg/internal/gitutil"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/spindle"
)

var errNoBranchPipeline = errors.New("no branch pipeline found")

// PipelineStatusOptions configures which branch PipelineStatus inspects.
type PipelineStatusOptions struct {
	Branch           string
	UseCurrentBranch bool
}

// PipelineStatus returns the most recent pipeline for a repository branch.
// When Branch is empty and UseCurrentBranch is true, tg checks the current
// Git branch or nearest jj bookmark above the repository's default branch,
// falling back to the repository's default branch if none is found.
func (s *Service) PipelineStatus(ctx context.Context, target Target, opts ...PipelineStatusOptions) (*PipelineStatusResult, error) {
	var options PipelineStatusOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	explicitBranchName, err := normalizeBranchOption(options.Branch)
	if err != nil {
		return nil, err
	}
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
	refs, err := reader.GetGitRefs(ctx, repoDID)
	if err != nil {
		return nil, err
	}
	requestedBranch, explicitBranch, isJJ, err := s.requestedStatusBranch(ctx, options, explicitBranchName, refs.DefaultBranch)
	if err != nil {
		return nil, err
	}
	branchName, branchHash, usedDefaultFallback, err := selectStatusBranch(target, refs, requestedBranch, explicitBranch, isJJ)
	if err != nil {
		return nil, err
	}
	client, err := s.pipelineReadClientForRepo(ctx, repo, spindleHost, repoDID, "org.tangled.ci.queryPipelines")
	if err != nil {
		return nil, err
	}
	pipeline, err := findBranchPipeline(ctx, client, repoDID, branchName, branchHash)
	if errors.Is(err, errNoBranchPipeline) {
		return nil, missingBranchPipelineError(target, branchName, usedDefaultFallback)
	}
	if err != nil {
		return nil, err
	}
	return &PipelineStatusResult{
		Branch:      branchName,
		Commit:      pipeline.Commit,
		Pipeline:    pipeline,
		HasFailures: pipelineHasFailures(*pipeline),
		Succeeded:   pipelineSucceeded(pipeline.Workflows),
	}, nil
}

func (s *Service) requestedStatusBranch(ctx context.Context, options PipelineStatusOptions, explicitBranchName, defaultBranch string) (branch string, explicit, isJJ bool, err error) {
	if explicitBranchName != "" {
		return explicitBranchName, true, false, nil
	}
	if !options.UseCurrentBranch {
		return "", false, false, nil
	}
	if kind, kindErr := s.git.RepoKind(ctx, ""); kindErr == nil && kind == gitutil.RepoKindJJ {
		candidates, candErr := s.git.CandidateBranches(ctx, "", defaultBranch)
		if candErr != nil {
			return "", false, true, fmt.Errorf("detect current branch or bookmark: %w", candErr)
		}
		if len(candidates) == 0 || candidates[0] == defaultBranch {
			return "", false, true, nil
		}
		return strings.TrimSpace(candidates[0]), false, true, nil
	}
	if current, branchErr := s.git.CurrentBranch(ctx, ""); branchErr == nil {
		return strings.TrimSpace(current), false, false, nil
	}
	return "", false, false, nil
}

func selectStatusBranch(target Target, refs *knot.GitRefs, requestedBranch string, explicitBranch, isJJ bool) (branchName, branchHash string, usedDefaultFallback bool, err error) {
	if requestedBranch == "" {
		branchName = refs.DefaultBranch
		if branchName == "" {
			return "", "", true, fmt.Errorf("repository %s has no default branch", target.String())
		}
		hash, found := refs.BranchHash(branchName)
		if !found {
			return "", "", true, fmt.Errorf("default branch %q has no head commit in %s", branchName, target.String())
		}
		return branchName, hash, true, nil
	}
	branchName = requestedBranch
	hash, found := refs.BranchHash(branchName)
	if !found {
		if explicitBranch {
			return "", "", false, fmt.Errorf("branch %q not found in %s", branchName, target.String())
		}
		if isJJ {
			return "", "", false, fmt.Errorf("bookmark %q not found in %s; run `jj git push --bookmark %s` or pass --branch", branchName, target.String(), branchName)
		}
		return "", "", false, fmt.Errorf("branch %q not found in %s; push the branch first or pass --branch", branchName, target.String())
	}
	return branchName, hash, false, nil
}

func missingBranchPipelineError(target Target, branchName string, usedDefaultFallback bool) error {
	if !usedDefaultFallback {
		return fmt.Errorf("no pipeline found for the latest %s commit on branch %q", target.String(), branchName)
	}
	if branchName != "" {
		return fmt.Errorf("no pipeline found for the latest %s commit on the default branch (%s)", target.String(), branchName)
	}
	return fmt.Errorf("no pipeline found for the latest %s commit on the default branch", target.String())
}

func normalizeBranchOption(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimPrefix(trimmed, "refs/heads/")
	if trimmed == "" {
		return "", fmt.Errorf("invalid branch name %q", raw)
	}
	return trimmed, nil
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

func findBranchPipeline(ctx context.Context, client pipelineClient, repoDID, branchName, branchHash string) (*Pipeline, error) {
	cursor := ""
	seenCursors := make(map[string]bool)
	commits := []string{strings.ToLower(branchHash)}
	for range maxPipelinePages {
		response, err := client.QueryPipelinesWithOptions(ctx, spindle.QueryPipelinesInput{
			Repo:    repoDID,
			Cursor:  cursor,
			Commits: commits,
		})
		if err != nil {
			return nil, err
		}
		if pipeline := latestBranchPipeline(pipelineItems(response.Pipelines), branchHash); pipeline != nil {
			return pipeline, nil
		}
		if response.Cursor == "" {
			return nil, errNoBranchPipeline
		}
		if seenCursors[response.Cursor] {
			return nil, fmt.Errorf("pipeline pagination repeated cursor %q", response.Cursor)
		}
		seenCursors[response.Cursor] = true
		cursor = response.Cursor
	}
	return nil, fmt.Errorf("exceeded %d pipeline pages while searching for branch %q", maxPipelinePages, branchName)
}

func latestBranchPipeline(pipelines []Pipeline, branchHash string) *Pipeline {
	for index := range pipelines {
		pipeline := &pipelines[index]
		if strings.EqualFold(pipeline.Commit, branchHash) {
			return pipeline
		}
	}
	return nil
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
