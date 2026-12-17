package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

// ApprovePipeline releases the workflows waiting for approval in a pipeline.
func (s *Service) ApprovePipeline(ctx context.Context, target Target, pipelineID string) (*PipelineApproveResult, error) {
	if strings.TrimSpace(pipelineID) == "" {
		return nil, errors.New("pipeline ID is required")
	}
	client, repoDID, err := s.authenticatedPipelineClient(ctx, target, "org.tangled.ci.approvePipeline")
	if err != nil {
		return nil, err
	}
	if err := client.ApprovePipeline(ctx, spindle.ApprovePipelineInput{Repo: repoDID, Pipeline: pipelineID}); err != nil {
		return nil, err
	}
	return &PipelineApproveResult{Pipeline: pipelineID, ApprovalRequested: true}, nil
}

// PipelineRetryOptions configures workflow selection for RetryPipeline.
type PipelineRetryOptions struct {
	// Failed reruns only workflows in failed, timeout, or cancelled status.
	Failed bool
}

// RetryPipeline creates a new pipeline from the original run's stored specification.
func (s *Service) RetryPipeline(ctx context.Context, target Target, pipelineID string, workflows []string, opts ...PipelineRetryOptions) (*PipelineRetryResult, error) {
	pipelineID = strings.TrimSpace(pipelineID)
	if pipelineID == "" {
		return nil, errors.New("pipeline ID is required")
	}
	var options PipelineRetryOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	if options.Failed && len(workflows) > 0 {
		return nil, errors.New("--failed cannot be combined with --workflow")
	}
	repo, err := s.resolveRepo(ctx, target)
	if err != nil {
		return nil, err
	}
	host, repoDID, err := s.pipelineRepoTarget(ctx, target, repo)
	if err != nil {
		return nil, err
	}
	verified := false
	if options.Failed {
		if repo.IsPrivate() {
			if err = s.verifyRepositoryClaim(ctx, repo); err != nil {
				return nil, err
			}
			verified = true
		}
		workflows, err = s.failedPipelineWorkflows(ctx, target, repo, host, repoDID, pipelineID)
		if err != nil {
			return nil, err
		}
	}
	client, err := s.authenticatedPipelineClientForRepo(ctx, repo, host, repoDID, "org.tangled.ci.retryPipeline", verified)
	if err != nil {
		return nil, err
	}
	response, err := client.RetryPipeline(ctx, spindle.RetryPipelineInput{Repo: repoDID, Pipeline: pipelineID, Workflows: workflows})
	if err != nil {
		return nil, err
	}
	return &PipelineRetryResult{Pipeline: response.Pipeline, OriginalPipeline: pipelineID, Workflows: workflows}, nil
}

func (s *Service) failedPipelineWorkflows(ctx context.Context, target Target, repo *tangled.Repo, host, repoDID, pipelineID string) ([]string, error) {
	readClient, err := s.pipelineReadClientForRepo(ctx, repo, host, repoDID, "org.tangled.ci.getPipeline")
	if err != nil {
		return nil, err
	}
	pipeline, err := fetchOwnedPipeline(ctx, readClient, target, repoDID, pipelineID)
	if err != nil {
		return nil, err
	}
	workflows, err := selectFailedWorkflows(pipeline.Workflows)
	if err != nil {
		return nil, err
	}
	if len(workflows) == 0 {
		return nil, fmt.Errorf("pipeline %q has no failed, timed out, or cancelled workflows", pipelineID)
	}
	return workflows, nil
}

func selectFailedWorkflows(workflows []spindle.Workflow) ([]string, error) {
	selected := make([]string, 0, len(workflows))
	seen := make(map[string]bool, len(workflows))
	for _, workflow := range workflows {
		switch workflow.Status {
		case "failed", "timeout", "cancelled":
		default:
			continue
		}
		if strings.TrimSpace(workflow.ID) == "" {
			return nil, errors.New("failed workflow has no ID")
		}
		if seen[workflow.ID] {
			continue
		}
		seen[workflow.ID] = true
		selected = append(selected, workflow.ID)
	}
	return selected, nil
}

func (s *Service) authenticatedPipelineClient(ctx context.Context, target Target, method string) (pipelineClient, string, error) {
	repo, err := s.resolveRepo(ctx, target)
	if err != nil {
		return nil, "", err
	}
	host, repoDID, err := s.pipelineRepoTarget(ctx, target, repo)
	if err != nil {
		return nil, "", err
	}
	client, err := s.authenticatedPipelineClientForRepo(ctx, repo, host, repoDID, method, false)
	if err != nil {
		return nil, "", err
	}
	return client, repoDID, nil
}

func (s *Service) authenticatedPipelineClientForRepo(ctx context.Context, repo *tangled.Repo, host, repoDID, method string, verified bool) (pipelineClient, error) {
	pds, _, err := s.authenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	if !verified {
		if err = s.verifyRepositoryClaim(ctx, repo); err != nil {
			return nil, err
		}
	}
	token, err := s.spindleTokenForRepo(ctx, repo, pds, host, repoDID, method)
	if err != nil {
		return nil, err
	}
	client, err := s.spindle.NewWithToken(host, token)
	if err != nil {
		return nil, fmt.Errorf("connect to pipeline spindle: %w", err)
	}
	return client, nil
}
