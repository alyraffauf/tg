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
	if _, err := fetchOwnedPipeline(ctx, client, target, repoDID, pipelineID); err != nil {
		return err
	}
	logClient := client
	if repo.IsPrivate() {
		logClient, err = s.pipelineReadClientForRepo(ctx, repo, spindleHost, repoDID, "org.tangled.ci.subscribePipelineLogs")
		if err != nil {
			return err
		}
	}
	return logClient.SubscribePipelineLogs(ctx, pipelineID, workflows, func(event spindle.PipelineLogEvent) error {
		return onEvent(PipelineLogEvent{
			Type:    event.Type,
			Control: convertControl(event.Control),
			Data:    convertData(event.Data),
		})
	}, repoDID)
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
