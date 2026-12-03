package app

import (
	"context"
	"fmt"

	"github.com/alyraffauf/tg/spindle"
)

// CancelPipeline cancels every workflow in a pipeline, or only the selected workflows.
func (s *Service) CancelPipeline(ctx context.Context, target Target, pipelineID string, workflows []string) (*PipelineCancelResult, error) {
	repo, err := s.resolveRepo(ctx, target)
	if err != nil {
		return nil, err
	}
	spindleHost, repoDID, err := s.pipelineRepoTarget(ctx, target, repo)
	if err != nil {
		return nil, err
	}
	client, err := s.pipelineReadClientForRepo(ctx, repo, spindleHost, repoDID, "org.tangled.ci.getPipeline")
	if err != nil {
		return nil, err
	}
	pipeline, err := fetchOwnedPipeline(ctx, client, target, repoDID, pipelineID)
	if err != nil {
		return nil, err
	}
	if err := validateSelectedWorkflows(pipeline.Workflows, workflows); err != nil {
		return nil, err
	}
	cancellableWorkflows := selectCancellableWorkflows(pipeline.Workflows, workflows)
	if len(cancellableWorkflows) == 0 {
		return &PipelineCancelResult{Pipeline: pipelineID}, nil
	}

	pds, _, err := s.authenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	token, err := s.spindleToken(ctx, target, pds, spindleHost, repoDID, "org.tangled.ci.cancelPipeline")
	if err != nil {
		return nil, err
	}
	authenticatedClient, err := s.spindle.NewWithToken(spindleHost, token)
	if err != nil {
		return nil, fmt.Errorf("connect to pipeline spindle: %w", err)
	}
	workflowsForRequest := cancellableWorkflows
	if len(workflows) == 0 {
		workflowsForRequest = nil
	}
	if err := authenticatedClient.CancelPipeline(ctx, spindle.CancelPipelineInput{
		Pipeline: pipelineID, Repo: repoDID, Workflows: workflowsForRequest,
	}); err != nil {
		return nil, err
	}
	return &PipelineCancelResult{Pipeline: pipelineID, Workflows: cancellableWorkflows, CancellationRequested: true}, nil
}

func validateSelectedWorkflows(workflows []spindle.Workflow, selected []string) error {
	if len(selected) == 0 {
		return nil
	}
	byName := make(map[string]string, len(workflows))
	for _, workflow := range workflows {
		byName[workflow.Name] = workflow.Status
	}
	for _, name := range selected {
		status, found := byName[name]
		if !found {
			return fmt.Errorf("workflow %q was not found in the pipeline", name)
		}
		if status != "pending" && status != "running" && status != "blocked" {
			return fmt.Errorf("workflow %q is already finished with status %q", name, status)
		}
	}
	return nil
}

func selectCancellableWorkflows(workflows []spindle.Workflow, selected []string) []string {
	selectedWorkflows := make(map[string]bool, len(selected))
	for _, workflow := range selected {
		selectedWorkflows[workflow] = true
	}

	cancellable := make([]string, 0, len(workflows))
	for _, workflow := range workflows {
		if workflow.Status != "pending" && workflow.Status != "running" && workflow.Status != "blocked" {
			continue
		}
		if len(selectedWorkflows) == 0 || selectedWorkflows[workflow.Name] {
			cancellable = append(cancellable, workflow.Name)
		}
	}
	return cancellable
}
