package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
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
	return &PipelineStatusResult{Commit: pipeline.Commit, Pipeline: pipeline, HasFailures: pipelineHasFailures(*pipeline)}, nil
}

func findDefaultBranchPipeline(ctx context.Context, client pipelineClient, repoDID, branchName, branchHash string) (*Pipeline, error) {
	cursor := ""
	seenCursors := make(map[string]bool)
	for range maxPipelinePages {
		response, err := client.QueryPipelines(ctx, repoDID, cursor)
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
