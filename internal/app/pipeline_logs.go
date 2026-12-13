package app

import (
	"context"

	"github.com/alyraffauf/tg/spindle"
)

// PipelineLogs streams log events from a pipeline. A non-empty workflows list
// filters to the named workflows.
func (s *Service) PipelineLogs(ctx context.Context, target Target, pipelineID string, workflows []string, onEvent func(PipelineLogEvent) error) error {
	repo, err := s.resolveRepo(ctx, target)
	if err != nil {
		return err
	}
	spindleHost, repoDID, err := s.pipelineRepoTarget(ctx, target, repo)
	if err != nil {
		return err
	}
	client, err := s.pipelineReadClientForRepo(ctx, repo, spindleHost, repoDID, "org.tangled.ci.getPipeline")
	if err != nil {
		return err
	}
	pipeline, err := fetchOwnedPipeline(ctx, client, target, repoDID, pipelineID)
	if err != nil {
		return err
	}
	opts := spindle.SubscribeLogsOptions{
		Repo:      repoDID,
		Workflows: workflows,
		Live:      pipelineHasUnfinishedWorkflow(pipeline.Workflows),
	}
	if repo.IsPrivate() {
		opts.TokenForAttempt = func(attemptCtx context.Context) (string, error) {
			pds, _, authErr := s.authenticatedPDS(attemptCtx)
			if authErr != nil {
				return "", authErr
			}
			return s.spindleTokenForRepo(attemptCtx, repo, pds, spindleHost, repoDID, "org.tangled.ci.subscribePipelineLogs")
		}
	}
	return client.SubscribePipelineLogsWithOptions(ctx, pipelineID, opts, func(event spindle.PipelineLogEvent) error {
		return onEvent(PipelineLogEvent{
			Type:    event.Type,
			Control: convertControl(event.Control),
			Data:    convertData(event.Data),
		})
	})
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
