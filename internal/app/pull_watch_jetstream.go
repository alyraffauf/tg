package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/alyraffauf/tg/tangled"
)

const jetstreamStartOverlap = 5 * time.Second

func (s *Service) canUseJetstream(repo *tangled.Repo) bool {
	return s.jetstream != nil && !repo.IsPrivate()
}

func (s *Service) canUseJetstreamForSession(repo *tangled.Repo, session *watchSession) bool {
	if !s.canUseJetstream(repo) {
		return false
	}
	return session.JetstreamEndpoint != "" && session.JetstreamEndpoint == s.jetstreamURL
}

func (s *Service) collectWatchEvents(
	ctx context.Context,
	dir string,
	input PullWatchInput,
	repo *tangled.Repo,
	session *watchSession,
	sequence int,
) (*PullWatchResult, error) {
	if !session.Initialized {
		return s.collectInitialWatchSnapshot(ctx, dir, input, repo, session, sequence)
	}
	if s.canUseJetstreamForSession(repo, session) {
		return s.streamWatchUntilEvents(ctx, dir, input, repo, session, sequence)
	}
	if repo.IsPrivate() && s.jetstream != nil {
		session.Coverage["jetstream"] = "unsupported_private"
	}
	return s.pollWatchUntilEvents(ctx, dir, input, repo, session, sequence)
}

func (s *Service) collectInitialWatchSnapshot(
	ctx context.Context,
	dir string,
	input PullWatchInput,
	repo *tangled.Repo,
	session *watchSession,
	sequence int,
) (*PullWatchResult, error) {
	if !waitWatchTurn(ctx, session.NextPollAt.Sub(s.watchTime())) {
		result := session.batch(sequence, input)
		result.StopReason = "timeout"
		return result, nil
	}
	var jetstreamStart int64
	if s.canUseJetstream(repo) {
		jetstreamStart = max(int64(0), s.watchTime().Add(-jetstreamStartOverlap).UnixMicro())
	} else if repo.IsPrivate() && s.jetstream != nil {
		session.Coverage["jetstream"] = "unsupported_private"
	}
	if err := s.observePull(ctx, input.Target, repo, input.Rkey, session); err != nil {
		return nil, err
	}
	if s.canUseJetstream(repo) {
		session.JetstreamEndpoint = s.jetstreamURL
		if jetstreamStart > 0 && session.JetstreamCursor == 0 {
			session.JetstreamCursor = jetstreamStart
		}
		session.JetstreamOverlapEndUS = max(session.JetstreamOverlapEndUS, s.watchTime().UnixMicro())
	}
	session.NextPollAt = s.watchTime().Add(input.Interval)
	if err := saveWatchSession(dir, session); err != nil {
		return nil, err
	}
	if sequence < len(session.Events) {
		return session.batch(sequence, input), nil
	}
	return s.pollWatchUntilEvents(ctx, dir, input, repo, session, sequence)
}

type jetstreamWatchRunner struct {
	jsCh        chan tangled.JetstreamEvent
	connectedCh chan struct{}
	errCh       chan error
	done        chan struct{}
	cancel      context.CancelFunc
}

func (r *jetstreamWatchRunner) stop() {
	r.cancel()
	<-r.done
}

func (s *Service) startJetstreamWatch(ctx context.Context, cursor int64) *jetstreamWatchRunner {
	streamCtx, cancel := context.WithCancel(ctx)
	runner := &jetstreamWatchRunner{
		jsCh:        make(chan tangled.JetstreamEvent, 64),
		connectedCh: make(chan struct{}, 1),
		errCh:       make(chan error, 1),
		done:        make(chan struct{}),
		cancel:      cancel,
	}
	go func() {
		defer close(runner.done)
		opts := tangled.JetstreamOptions{
			Collections: tangled.TicketStreamCollections,
			Cursor:      cursor,
			OnConnect: func() {
				select {
				case runner.connectedCh <- struct{}{}:
				default:
				}
			},
		}
		runner.errCh <- s.jetstream.Subscribe(streamCtx, opts, func(event tangled.JetstreamEvent) error {
			select {
			case runner.jsCh <- event:
				return nil
			case <-streamCtx.Done():
				return tangled.ErrJetstreamStop
			}
		})
	}()
	return runner
}

func (s *Service) streamWatchUntilEvents(
	ctx context.Context,
	dir string,
	input PullWatchInput,
	repo *tangled.Repo,
	session *watchSession,
	sequence int,
) (*PullWatchResult, error) {
	repoDID := stringValue(repo.Value.RepoDid)
	runner := s.startJetstreamWatch(ctx, session.JetstreamCursor)
	maintTimer, maintC := s.newWatchMaintenanceTimer(repo, session)
	if maintTimer != nil {
		defer maintTimer.Stop()
	}

	for {
		select {
		case <-runner.connectedCh:
			session.sourceStatus("jetstream", "streaming", nil)
			if sequence < len(session.Events) {
				runner.stop()
				return finishWatchBatch(dir, session, sequence, input)
			}
		case ev := <-runner.jsCh:
			session.sourceStatus("jetstream", "streaming", nil)
			session.consumeJetstreamEvent(ev, repoDID, input.Rkey)
			if sequence < len(session.Events) {
				drainBufferedJetstream(runner.jsCh, session, repoDID, input.Rkey, sequence+input.MaxEvents)
				runner.stop()
				return finishWatchBatch(dir, session, sequence, input)
			}
		case <-maintC:
			maintC = s.handleWatchMaintenance(ctx, input, repo, session, maintTimer)
			if sequence < len(session.Events) {
				runner.stop()
				return finishWatchBatch(dir, session, sequence, input)
			}
		case jsErr := <-runner.errCh:
			runner.cancel()
			return s.handleJetstreamExit(ctx, dir, input, repo, session, sequence, jsErr)
		case <-ctx.Done():
			runner.stop()
			return finishWatchTimeout(dir, session, sequence, input)
		}
	}
}

func (s *Service) handleJetstreamExit(
	ctx context.Context,
	dir string,
	input PullWatchInput,
	repo *tangled.Repo,
	session *watchSession,
	sequence int,
	jsErr error,
) (*PullWatchResult, error) {
	if ctx.Err() != nil {
		return finishWatchTimeout(dir, session, sequence, input)
	}
	if jsErr == nil {
		jsErr = errors.New("jetstream stream closed")
	}
	session.sourceStatus("jetstream", "degraded", jsErr)
	if err := saveWatchSession(dir, session); err != nil {
		return nil, err
	}
	return s.pollWatchUntilEvents(ctx, dir, input, repo, session, sequence)
}

func (session *watchSession) needsMaintenance(repo *tangled.Repo) bool {
	return stringValue(repo.Value.Spindle) != "" || session.hasPendingDiscovery()
}

func (session *watchSession) hasPendingDiscovery() bool {
	if session.Coverage["comments"] == "partial_scan" {
		return true
	}
	for _, cursor := range session.CommentCursors {
		if cursor != "" {
			return true
		}
	}
	return false
}

func (s *Service) newWatchMaintenanceTimer(repo *tangled.Repo, session *watchSession) (*time.Timer, <-chan time.Time) {
	if !session.needsMaintenance(repo) {
		return nil, nil
	}
	delay := max(time.Duration(0), session.NextPollAt.Sub(s.watchTime()))
	timer := time.NewTimer(delay)
	return timer, timer.C
}

func (s *Service) handleWatchMaintenance(
	ctx context.Context,
	input PullWatchInput,
	repo *tangled.Repo,
	session *watchSession,
	timer *time.Timer,
) <-chan time.Time {
	if session.hasPendingDiscovery() {
		s.observePullRounds(ctx, repo, input.Rkey, session)
		s.observePullComments(ctx, session)
		session.JetstreamOverlapEndUS = max(session.JetstreamOverlapEndUS, s.watchTime().UnixMicro())
	}
	if stringValue(repo.Value.Spindle) != "" {
		s.pollWatchSpindle(ctx, input.Target, repo, session)
	}
	session.NextPollAt = s.watchTime().Add(input.Interval)
	if session.needsMaintenance(repo) {
		timer.Reset(input.Interval)
		return timer.C
	}
	return nil
}

func (s *Service) pollWatchSpindle(ctx context.Context, target Target, repo *tangled.Repo, session *watchSession) {
	if ctx.Err() != nil {
		return
	}
	spindleCtx, cancelSpindle, clipped := watchSourceContextWithBudget(ctx)
	s.observePullPipelinesWithParent(ctx, spindleCtx, clipped, target, repo, session)
	cancelSpindle()
}

func finishWatchBatch(dir string, session *watchSession, sequence int, input PullWatchInput) (*PullWatchResult, error) {
	if err := saveWatchSession(dir, session); err != nil {
		return nil, err
	}
	return session.batch(sequence, input), nil
}

func finishWatchTimeout(dir string, session *watchSession, sequence int, input PullWatchInput) (*PullWatchResult, error) {
	if err := saveWatchSession(dir, session); err != nil {
		return nil, err
	}
	result := session.batch(sequence, input)
	if len(result.Events) == 0 {
		result.StopReason = "timeout"
	}
	return result, nil
}

func drainBufferedJetstream(jsCh <-chan tangled.JetstreamEvent, session *watchSession, repoDID, rkey string, limit int) {
	for len(session.Events) < limit {
		select {
		case ev := <-jsCh:
			session.consumeJetstreamEvent(ev, repoDID, rkey)
		default:
			return
		}
	}
}

func (session *watchSession) consumeJetstreamEvent(ev tangled.JetstreamEvent, repoDID, rkey string) {
	if ev.TimeUS > session.JetstreamCursor {
		session.JetstreamCursor = ev.TimeUS
	}
	session.applyJetstreamEvent(ev, repoDID, rkey)
	if ev.TimeUS > session.JetstreamOverlapEndUS {
		session.flushExpiredOverlap()
	}
}

func (session *watchSession) flushExpiredOverlap() {
	uris := make([]string, 0)
	for uri, record := range session.Records {
		if record.AwaitingHead {
			uris = append(uris, uri)
		}
	}
	slices.Sort(uris)
	for _, uri := range uris {
		record := session.Records[uri]
		pending := record.PendingOverlap
		record.AwaitingHead = false
		record.PendingOverlap = nil
		session.Records[uri] = record
		for _, item := range pending {
			session.applyJetstreamMutation(record.Kind, uri, item.Operation, item.CID, item.Record, item.OccurredAt, item.Actor)
		}
	}
}

func (session *watchSession) applyJetstreamEvent(ev tangled.JetstreamEvent, repoDID, rkey string) {
	if ev.Kind != "commit" || ev.Commit == nil {
		return
	}
	uri := ev.URI()
	if uri == "" {
		return
	}
	if ev.Commit.Operation == "delete" {
		if existing, exists := session.Records[uri]; exists {
			session.applyJetstreamWithOverlap(existing.Kind, uri, "delete", "", nil, ev)
		}
		return
	}
	if ev.Commit.Operation != "create" && ev.Commit.Operation != "update" {
		return
	}
	kind, matched := session.matchJetstreamCommit(ev, uri, repoDID, rkey)
	if !matched {
		return
	}
	session.applyJetstreamWithOverlap(kind, uri, ev.Commit.Operation, ev.Commit.CID, ev.Commit.Record, ev)
}

func (session *watchSession) applyJetstreamWithOverlap(kind, uri, op, cid string, raw json.RawMessage, ev tangled.JetstreamEvent) {
	existing, exists := session.Records[uri]
	if exists && existing.AwaitingHead {
		if op != "delete" && cid != "" && existing.CID != "" && cid == existing.CID {
			existing.AwaitingHead = false
			existing.PendingOverlap = nil
			session.Records[uri] = existing
			return
		}
		if ev.TimeUS <= session.JetstreamOverlapEndUS {
			existing.PendingOverlap = append(existing.PendingOverlap, watchPendingJetstream{
				Operation:  op,
				CID:        cid,
				Record:     raw,
				OccurredAt: ev.OccurredAt(),
				Actor:      ev.DID,
			})
			session.Records[uri] = existing
			return
		}
		pending := existing.PendingOverlap
		existing.AwaitingHead = false
		existing.PendingOverlap = nil
		session.Records[uri] = existing
		for _, item := range pending {
			session.applyJetstreamMutation(existing.Kind, uri, item.Operation, item.CID, item.Record, item.OccurredAt, item.Actor)
		}
	}
	session.applyJetstreamMutation(kind, uri, op, cid, raw, ev.OccurredAt(), ev.DID)
}

func (session *watchSession) applyJetstreamMutation(kind, uri, op, cid string, raw json.RawMessage, occurredAt, actor string) {
	if op == "delete" {
		session.applyJetstreamDelete(uri, occurredAt, actor)
		return
	}
	session.applyJetstreamUpsert(kind, uri, cid, raw, occurredAt, actor)
}

func (session *watchSession) matchJetstreamCommit(ev tangled.JetstreamEvent, uri, repoDID, rkey string) (string, bool) {
	switch ev.Commit.Collection {
	case tangled.IssueCollection:
		return "ticket", uri == session.PR
	case tangled.PatchCollection:
		return "round", ev.DID == repoDID && jetstreamPatchTicket(ev.Commit.Record) == rkey
	case tangled.FeedCommentCollection:
		subject := jetstreamSubjectURI(ev.Commit.Record)
		return "comment", subject == session.PR || session.hasRecordKind(subject, "round")
	case tangled.FeedReactionCollection:
		subject := jetstreamSubjectURI(ev.Commit.Record)
		return "reaction", subject == session.PR || session.hasRecordKind(subject, "round", "comment")
	case tangled.AttestationCollection:
		subject := jetstreamSubjectURI(ev.Commit.Record)
		return "attestation", subject == session.PR || session.hasRecordKind(subject, "round", "comment")
	default:
		return "", false
	}
}

func (session *watchSession) hasRecordKind(uri string, kinds ...string) bool {
	if uri == "" {
		return false
	}
	record, exists := session.Records[uri]
	return exists && slices.Contains(kinds, record.Kind)
}

func (session *watchSession) applyJetstreamDelete(uri, occurredAt, actor string) {
	existing, exists := session.Records[uri]
	if !exists {
		return
	}
	nullValue := json.RawMessage("null")
	if existing.CID == "" && bytes.Equal(bytes.TrimSpace(existing.Value), nullValue) {
		return
	}
	session.emit(
		existing.Kind+".deleted",
		"jetstream",
		pullRecordEvent{
			URI:           uri,
			Value:         nullValue,
			Previous:      existing.Value,
			ChangedFields: changedJSONFields(existing.Value, nullValue),
		},
		occurredAt,
		actor,
	)
	existing.CID = ""
	existing.Value = nullValue
	if existing.HistoryReady {
		existing.Streamed = append(existing.Streamed, watchStreamedMutation{Deleted: true})
	}
	session.Records[uri] = existing
}

func (session *watchSession) applyJetstreamUpsert(kind, uri, cid string, raw json.RawMessage, occurredAt, actor string) {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = json.RawMessage("{}")
	}
	existing, exists := session.Records[uri]
	if !exists {
		session.Records[uri] = watchRecord{Kind: kind, CID: cid, Value: raw}
		session.emit(kind+".discovered", "jetstream", pullRecordEvent{URI: uri, CID: cid, Value: raw}, occurredAt, actor)
		return
	}
	if cid != "" && existing.CID != "" && existing.CID == cid {
		return
	}
	if jsonEqual(existing.Value, raw) {
		if existing.CID == "" && cid != "" {
			existing.CID = cid
			session.Records[uri] = existing
		}
		return
	}
	session.emit(
		kind+".updated",
		"jetstream",
		pullRecordEvent{
			URI:           uri,
			CID:           cid,
			Value:         raw,
			Previous:      existing.Value,
			ChangedFields: changedJSONFields(existing.Value, raw),
		},
		occurredAt,
		actor,
	)
	existing.CID = cid
	existing.Value = raw
	if existing.HistoryReady {
		existing.Streamed = append(existing.Streamed, watchStreamedMutation{CID: cid})
	}
	session.Records[uri] = existing
}

func jetstreamPatchTicket(raw json.RawMessage) string {
	var record struct {
		Ticket string `json:"ticket"`
	}
	if json.Unmarshal(raw, &record) != nil {
		return ""
	}
	return record.Ticket
}

func jetstreamSubjectURI(raw json.RawMessage) string {
	var record struct {
		Subject struct {
			URI string `json:"uri"`
		} `json:"subject"`
	}
	if json.Unmarshal(raw, &record) != nil {
		return ""
	}
	return record.Subject.URI
}
