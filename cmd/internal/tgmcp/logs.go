package tgmcp

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/alyraffauf/tg/cmd/internal/backend"
)

type logCollector struct {
	batch     logBatch
	remaining int
	maxEvents int
}

var errLogLimit = errors.New("pipeline log limit reached")

func (l *logCollector) collect(event backend.PipelineLogEvent) error {
	// Match the size of each JSON line in tg pipeline logs, including the newline.
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	l.remaining -= len(data) + 1
	if l.remaining < 0 {
		l.batch.StopReason = "byte_limit"
		return errLogLimit
	}
	l.batch.Events = append(l.batch.Events, event)
	if len(l.batch.Events) >= l.maxEvents {
		l.batch.StopReason = "event_limit"
		return errLogLimit
	}
	return nil
}

func (c *call) pipelineLogs(ctx context.Context) (*logBatch, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(c.seconds()*float64(time.Second)))
	defer cancel()
	stream := logCollector{remaining: c.number("max_bytes"), maxEvents: c.number("max_events")}
	id := c.str("pipeline_id")
	var err error
	if id == "" {
		var status *backend.PipelineStatusResult
		status, err = c.service.PipelineStatus(ctx, c.repo)
		if err == nil {
			id = status.Pipeline.ID
		}
	}
	if err == nil {
		_, err = c.service.PipelineLogs(ctx, c.repo, id, c.list("workflows"), stream.collect)
	}
	return stream.finish(ctx, err)
}

func (l *logCollector) finish(ctx context.Context, err error) (*logBatch, error) {
	switch {
	case l.batch.StopReason != "":
	case errors.Is(ctx.Err(), context.Canceled):
		return nil, ctx.Err()
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		l.batch.StopReason = "timeout"
	case err != nil:
		l.batch.StopReason = "error"
		l.batch.Error = new(operationError("pipeline logs", err, nil).Error())
	default:
		l.batch.StopReason = "complete"
	}
	return &l.batch, nil
}
