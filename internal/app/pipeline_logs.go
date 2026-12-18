package app

import (
	"context"

	"github.com/alyraffauf/tg/spindle"
)

// PipelineLogsOptions configures pipeline log streaming.
type PipelineLogsOptions struct {
	// CheckStatus refreshes the pipeline's final workflow statuses after the
	// log stream finishes and reports whether all selected workflows succeeded.
	CheckStatus bool
}

// PipelineLogsResult summarizes the final state of a pipeline after its log
// stream finishes when CheckStatus is enabled.
type PipelineLogsResult struct {
	Pipeline  *Pipeline
	Succeeded bool
}

// PipelineLogs streams log events from a pipeline. A non-empty workflows list
// filters to the named workflows.
func (s *Service) PipelineLogs(ctx context.Context, target Target, pipelineID string, workflows []string, onEvent func(PipelineLogEvent) error, opts ...PipelineLogsOptions) (PipelineLogsResult, error) {
	var options PipelineLogsOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	repo, err := s.resolveRepo(ctx, target)
	if err != nil {
		return PipelineLogsResult{}, err
	}
	spindleHost, repoDID, err := s.pipelineRepoTarget(ctx, target, repo)
	if err != nil {
		return PipelineLogsResult{}, err
	}
	client, err := s.pipelineReadClientForRepo(ctx, repo, spindleHost, repoDID, "org.tangled.ci.getPipeline")
	if err != nil {
		return PipelineLogsResult{}, err
	}
	pipeline, err := fetchOwnedPipeline(ctx, client, target, repoDID, pipelineID)
	if err != nil {
		return PipelineLogsResult{}, err
	}
	resolvedWorkflows := resolvePipelineWorkflowNames(pipeline.Workflows, workflows)
	subscribeOpts := spindle.SubscribeLogsOptions{
		Repo:      repoDID,
		Workflows: resolvedWorkflows,
		Live:      pipelineHasUnfinishedWorkflow(pipeline.Workflows),
	}
	if repo.IsPrivate() {
		subscribeOpts.TokenForAttempt = func(attemptCtx context.Context) (string, error) {
			pds, _, authErr := s.authenticatedPDS(attemptCtx)
			if authErr != nil {
				return "", authErr
			}
			return s.spindleTokenForRepo(attemptCtx, repo, pds, spindleHost, repoDID, "org.tangled.ci.subscribePipelineLogs")
		}
	}
	if err = client.SubscribePipelineLogsWithOptions(ctx, pipelineID, subscribeOpts, func(event spindle.PipelineLogEvent) error {
		return onEvent(PipelineLogEvent{
			Type:    event.Type,
			Control: convertControl(event.Control),
			Data:    convertData(event.Data),
		})
	}); err != nil {
		return PipelineLogsResult{}, err
	}
	if !options.CheckStatus {
		return PipelineLogsResult{}, nil
	}
	statusClient, err := s.pipelineReadClientForRepo(ctx, repo, spindleHost, repoDID, "org.tangled.ci.getPipeline")
	if err != nil {
		return PipelineLogsResult{}, err
	}
	finalPipeline, err := fetchOwnedPipeline(ctx, statusClient, target, repoDID, pipelineID)
	if err != nil {
		return PipelineLogsResult{}, err
	}
	item := pipelineItem(*finalPipeline)
	return PipelineLogsResult{
		Pipeline:  &item,
		Succeeded: pipelineWorkflowsSucceeded(item.Workflows, resolvedWorkflows),
	}, nil
}

// resolvePipelineWorkflowNames maps requested workflow selectors onto the
// workflow names Spindle expects for org.tangled.ci.subscribePipelineLogs.
// Exact workflow Name matches take precedence; an ID match translates to that
// workflow's Name when present so log streaming and exit-status checks agree.
func resolvePipelineWorkflowNames(workflows []spindle.Workflow, selected []string) []string {
	if len(selected) == 0 {
		return nil
	}
	hasName := make(map[string]bool, len(workflows))
	nameByID := make(map[string]string, len(workflows))
	for _, workflow := range workflows {
		if workflow.Name != "" {
			hasName[workflow.Name] = true
		}
		if workflow.ID != "" && workflow.Name != "" {
			nameByID[workflow.ID] = workflow.Name
		}
	}
	resolved := make([]string, 0, len(selected))
	for _, selector := range selected {
		if hasName[selector] {
			resolved = append(resolved, selector)
			continue
		}
		if name, ok := nameByID[selector]; ok {
			resolved = append(resolved, name)
			continue
		}
		resolved = append(resolved, selector)
	}
	return resolved
}

func pipelineHasUnfinishedWorkflow(workflows []spindle.Workflow) bool {
	for _, workflow := range workflows {
		if workflow.Status == "pending" || workflow.Status == "blocked" || workflow.Status == "running" {
			return true
		}
	}
	return false
}

func convertControl(c *spindle.PipelineLogControl) *PipelineLogControl {
	if c == nil {
		return nil
	}
	return &PipelineLogControl{
		Outcome: c.Outcome,
		Kind:    c.Kind, Step: c.Step, Time: c.Time, Status: c.Status,
		Content: c.Content, Workflow: c.Workflow, Command: c.Command,
	}
}

func convertData(d *spindle.PipelineLogData) *PipelineLogData {
	if d == nil {
		return nil
	}
	return &PipelineLogData{
		Step: d.Step, Time: d.Time, Stream: d.Stream,
		Content: d.Content, Workflow: d.Workflow,
	}
}
