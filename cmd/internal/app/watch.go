package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/internal/fsutil"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/tangled"
)

// WatchPullBatch journals observations before returning a bounded delivery batch.
// Sessions collect only while called. They are not background subscriptions.
func (s *Service) WatchPullBatch(ctx context.Context, input backend.PullWatchInput) (*backend.PullWatchResult, error) {
	if err := validateWatchInput(input); err != nil {
		return nil, err
	}
	ctx, cancelWatch := context.WithTimeout(ctx, input.Timeout)
	defer cancelWatch()
	dir, err := s.watchDir()
	if err != nil {
		return nil, err
	}
	repo, uri, err := s.resolveInitialWatchRepo(ctx, input)
	if err != nil {
		return nil, err
	}
	// Bind replay to caller-supplied configuration without an online lookup.
	// Resumed collection uses the repository endpoints pinned at creation.
	scope := s.WatchScope + "\n" + s.FosterKnot + "\n" + input.Target.String() + "\n" + input.Target.RepoDID
	session, sequence, lock, err := OpenWatchSession(dir, input.Cursor, uri, scope)
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Close() }()
	repo, err = s.bindWatchSessionRepo(ctx, dir, input, session, repo)
	if err != nil {
		return nil, err
	}
	if sequence < len(session.Events) {
		return session.batch(sequence, input), nil
	}
	return s.collectWatchEvents(ctx, dir, input, repo, session, sequence)
}

func validateWatchInput(input backend.PullWatchInput) error {
	if input.Timeout <= 0 || input.Timeout > time.Minute {
		return errors.New("watch timeout must be greater than zero and at most one minute")
	}
	if input.Interval < time.Second {
		return errors.New("watch interval must be at least one second")
	}
	if input.MaxEvents < 1 || input.MaxEvents > 10000 || input.MaxBytes < 1 || input.MaxBytes > WatchSessionBytes {
		return errors.New("watch limits must be 1–10000 events and 1–16777216 bytes")
	}
	_, err := syntax.ParseRecordKey(input.Rkey)
	return err
}

func (s *Service) resolveInitialWatchRepo(ctx context.Context, input backend.PullWatchInput) (*tangled.Repo, string, error) {
	if input.Cursor != "" {
		return nil, "", nil
	}
	repo, err := s.ResolveRepo(ctx, input.Target)
	if err != nil {
		return nil, "", err
	}
	if _, _, err = s.ReadTicket(ctx, repo, input.Rkey, true); err != nil {
		return nil, "", err
	}
	uri := "at://" + backend.StringValue(repo.Value.RepoDid) + "/" + tangled.IssueCollection + "/" + input.Rkey
	return repo, uri, nil
}

func (s *Service) bindWatchSessionRepo(ctx context.Context, dir string, input backend.PullWatchInput, session *WatchSession, repo *tangled.Repo) (*tangled.Repo, error) {
	if backend.ExtractRKey(session.PR) != input.Rkey {
		return nil, errors.New("cursor_mismatch")
	}
	if repo != nil {
		session.Repository = watchRepoMetadataFrom(repo.Value)
		session.Private = repo.IsPrivate()
		if session.Private {
			viewerDID, err := s.Sessions.CurrentDID(ctx)
			if err != nil {
				return nil, err
			}
			session.ViewerDID = viewerDID
		}
	} else {
		repo = &tangled.Repo{Value: session.Repository.toRepoMetadata()}
		if session.Private {
			repo.Manifest.Visibility = "private"
		}
	}
	if backend.StringValue(repo.Value.RepoDid) == "" {
		return nil, errors.New("cursor_mismatch: repository metadata missing; start a new session")
	}
	if session.Private && input.Cursor != "" {
		if err := s.verifyPrivateWatchAccess(ctx, session, backend.StringValue(repo.Value.RepoDid)); err != nil {
			return nil, err
		}
	}
	if input.Cursor == "" {
		if err := SaveWatchSession(dir, session); err != nil {
			return nil, err
		}
	}
	return repo, nil
}

func (s *Service) pollWatchUntilEvents(
	ctx context.Context,
	dir string,
	input backend.PullWatchInput,
	repo *tangled.Repo,
	session *WatchSession,
	sequence int,
) (*backend.PullWatchResult, error) {
	for {
		if !waitWatchTurn(ctx, session.NextPollAt.Sub(s.WatchTime())) {
			result := session.batch(sequence, input)
			if len(result.Events) == 0 {
				result.StopReason = "timeout"
			}
			return result, nil
		}
		if err := s.observePull(ctx, input.Target, repo, input.Rkey, session); err != nil {
			return nil, err
		}
		session.NextPollAt = s.WatchTime().Add(input.Interval)
		if err := SaveWatchSession(dir, session); err != nil {
			return nil, err
		}
		if sequence < len(session.Events) {
			return session.batch(sequence, input), nil
		}
	}
}

func waitWatchTurn(ctx context.Context, delay time.Duration) bool {
	if delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
		}
	}
	select {
	case <-ctx.Done():
		return false
	default:
		return true
	}
}

func marshalWatchJSON(value any) json.RawMessage {
	// Payloads are typed structs or already-validated JSON from a source decoder.
	raw, err := json.Marshal(value)
	if err != nil {
		return json.RawMessage("null")
	}
	return raw
}

func (session *WatchSession) Emit(kind, source string, data any, occurredAt, actor string) {
	raw := marshalWatchJSON(data)
	sequence := len(session.Events) + 1
	session.Events = append(session.Events, backend.PullWatchEvent{Version: 1, ID: fmt.Sprintf("%s:%d", session.ID, sequence), Type: kind, PR: session.PR, Source: source, ObservedAt: time.Now().UTC().Format(time.RFC3339Nano), OccurredAt: occurredAt, Actor: actor, Data: raw, Cursor: watchCursor(session.ID, sequence)})
}

func (session *WatchSession) sourceStatus(source, status string, err error) {
	if err != nil {
		session.Coverage[source] = "degraded"
		if session.Errors[source] == "" {
			session.Emit("source.error", source, backend.PullWatchError{Source: source, Code: "source_unavailable", Message: err.Error()}, "", "")
		}
		session.Errors[source] = err.Error()
		return
	}
	if session.Errors[source] != "" {
		session.Emit("source.recovered", source, map[string]string{"status": status}, "", "")
		delete(session.Errors, source)
	}
	session.Coverage[source] = status
}

func (session *WatchSession) batch(sequence int, input backend.PullWatchInput) *backend.PullWatchResult {
	result := &backend.PullWatchResult{Events: []backend.PullWatchEvent{}, Cursor: watchCursor(session.ID, sequence), StopReason: "batch", Errors: []backend.PullWatchError{}, Coverage: session.Coverage}
	sources := make([]string, 0, len(session.Errors))
	for source := range session.Errors {
		sources = append(sources, source)
	}
	slices.Sort(sources)
	for _, source := range sources {
		result.Errors = append(result.Errors, backend.PullWatchError{Source: source, Code: "source_unavailable", Message: session.Errors[source]})
	}
	bytes := 0
	for _, event := range session.Events[sequence:] {
		raw, err := json.Marshal(event)
		if err != nil {
			continue
		}
		if bytes+len(raw)+1 > input.MaxBytes {
			result.StopReason = "byte_limit"
			if len(result.Events) == 0 {
				result.Errors = append(result.Errors, backend.PullWatchError{Source: event.Source, Code: "event_too_large", Message: "increase max-bytes to deliver this event; cursor has not advanced", EventID: event.ID})
			}
			return result
		}
		result.Events = append(result.Events, event)
		result.Cursor = event.Cursor
		bytes += len(raw) + 1
		if len(result.Events) == input.MaxEvents {
			result.StopReason = "event_limit"
			return result
		}
	}
	return result
}

type PullRecordEvent struct {
	URI           string          `json:"uri"`
	CID           string          `json:"cid,omitempty"`
	ChangeID      string          `json:"changeId,omitempty"`
	Value         json.RawMessage `json:"value"`
	Previous      json.RawMessage `json:"previous,omitempty"`
	ChangedFields []string        `json:"changedFields,omitempty"`
}

func (session *WatchSession) discover(kind, uri, cid string, value any) {
	if _, exists := session.Records[uri]; exists {
		return
	}
	raw := marshalWatchJSON(value)
	session.Records[uri] = WatchRecord{Kind: kind, CID: cid, Value: raw, AwaitingHead: cid != ""}
	session.Emit(kind+".discovered", "bobbin", PullRecordEvent{URI: uri, CID: cid, Value: raw}, "", "")
}

func (s *Service) observePull(ctx context.Context, target backend.Target, repo *tangled.Repo, rkey string, session *WatchSession) error {
	initial := !session.Initialized
	if err := s.observePullTicket(ctx, repo, rkey, session, initial); err != nil {
		return err
	}
	s.observePullRounds(ctx, repo, rkey, session)
	s.observePullComments(ctx, session)
	s.observePullHistory(ctx, repo, session)
	spindleCtx, cancelSpindle, spindleClipped := WatchSourceContextWithBudget(ctx)
	s.ObservePullPipelinesWithParent(ctx, spindleCtx, spindleClipped, target, repo, session)
	cancelSpindle()
	if initial {
		session.Initialized = true
		session.Emit("snapshot.complete", "watch", session.Coverage, "", "")
	} else if session.JetstreamEndpoint != "" {
		session.JetstreamOverlapEndUS = max(session.JetstreamOverlapEndUS, s.WatchTime().UnixMicro())
	}
	return nil
}

func (s *Service) observePullTicket(ctx context.Context, repo *tangled.Repo, rkey string, session *WatchSession, initial bool) error {
	if initial {
		item, ticket, err := s.ReadTicket(ctx, repo, rkey, true)
		if err != nil {
			return err
		}
		session.Emit("snapshot", "watch", map[string]any{"uri": session.PR, "history": "known record versions after baseline", "ci": "observed transitions", "collection": "only while watcher is running", "author": item.Author}, "", "")
		session.discover("ticket", item.URI, item.CID, ticket)
		session.sourceStatus("ticket", "current", nil)
		return nil
	}
	ticketCtx, cancelTicket := watchSourceContext(ctx)
	item, ticket, err := s.ReadTicket(ticketCtx, repo, rkey, true)
	cancelTicket()
	session.sourceStatus("ticket", "current", err)
	if err == nil {
		// The appview is still useful on older knots without record history. This
		// event claims observation, not a complete revision or deletion history.
		if !session.Records[item.URI].HistoryReady {
			session.observeRecord("ticket", item.URI, item.CID, ticket)
		}
	}
	return nil
}

func (s *Service) observePullRounds(ctx context.Context, repo *tangled.Repo, rkey string, session *WatchSession) {
	roundCtx, cancelRounds := watchSourceContext(ctx)
	patches, err := s.Appview.ListPatches(roundCtx, session.PR)
	cancelRounds()
	roundErr := err
	if err == nil {
		repoDID := backend.StringValue(repo.Value.RepoDid)
		for _, patch := range patches {
			if patch.Value.Ticket != rkey || !validWatchRecord(patch.URI, "org.tangled.review.patch") || backend.ExtractDID(patch.URI) != repoDID {
				roundErr = errors.Join(roundErr, errors.New("patch belongs to a different ticket"))
				continue
			}
			session.discover("round", patch.URI, patch.CID, patch.Value)
			if !session.Records[patch.URI].HistoryReady {
				session.observeRecord("round", patch.URI, patch.CID, patch.Value)
			}
		}
	}
	session.sourceStatus("rounds", "current", roundErr)
}

func (s *Service) observePullComments(ctx context.Context, session *WatchSession) {
	subjects := watchCommentSubjects(session)
	commentCtx, cancelComments := watchSourceContext(ctx)
	defer cancelComments()
	var commentErr error
	commentComplete := true
	if session.CommentCursors == nil {
		session.CommentCursors = map[string]string{}
	}
	for offset := range subjects {
		index := (session.CommentsNext + offset) % len(subjects)
		subject := subjects[index]
		if commentCtx.Err() != nil {
			session.CommentsNext = index
			commentComplete = false
			break
		}
		complete, err := s.observeCommentSubject(commentCtx, session, subject)
		if err != nil && commentCtx.Err() != nil {
			session.CommentsNext = index
			commentComplete = false
			break
		}
		if !complete {
			commentComplete = false
		}
		commentErr = errors.Join(commentErr, err)
	}
	commentStatus := "current"
	if !commentComplete {
		commentStatus = "partial_scan"
	}
	session.sourceStatus("comments", commentStatus, commentErr)
}

func watchCommentSubjects(session *WatchSession) []string {
	subjects := []string{session.PR}
	for uri, record := range session.Records {
		if record.Kind == "round" {
			subjects = append(subjects, uri)
		}
	}
	slices.Sort(subjects)
	return subjects
}

func (s *Service) observeCommentSubject(ctx context.Context, session *WatchSession, subject string) (bool, error) {
	page, err := s.Appview.ListCommentsPage(ctx, subject, session.CommentCursors[subject])
	if err != nil {
		return true, err
	}
	if page == nil {
		return true, errors.New("empty comment page")
	}
	if page.Cursor != "" && page.Cursor == session.CommentCursors[subject] {
		session.CommentCursors[subject] = ""
		return true, errors.New("comment pagination repeated cursor")
	}
	session.CommentCursors[subject] = page.Cursor
	var itemErr error
	for _, comment := range page.Items {
		if comment.Subject.URI != subject || !validWatchRecord(comment.URI, tangled.FeedCommentCollection) {
			itemErr = errors.Join(itemErr, errors.New("comment belongs to a different subject"))
			continue
		}
		session.discover("comment", comment.URI, comment.CID, comment)
		if !session.Records[comment.URI].HistoryReady {
			session.observeRecord("comment", comment.URI, comment.CID, comment)
		}
	}
	return page.Cursor == "", itemErr
}

func (s *Service) observePullHistory(ctx context.Context, repo *tangled.Repo, session *WatchSession) {
	historyHost := repo.Value.Knot
	if s.FosterKnot != "" && !repo.IsPrivate() {
		historyHost = s.FosterKnot
	}
	repoDID := backend.StringValue(repo.Value.RepoDid)
	uris := make([]string, 0, len(session.Records))
	for uri := range session.Records {
		uris = append(uris, uri)
	}
	slices.Sort(uris)
	historyCtx, cancelHistory := watchSourceContext(ctx)
	defer cancelHistory()
	versionsClient, blocksClient, historyErr := s.watchHistoryClients(historyCtx, historyHost, repoDID, repo.IsPrivate())
	historyComplete := true
	for offset := range uris {
		index := (session.HistoryNext + offset) % len(uris)
		uri := uris[index]
		if historyCtx.Err() != nil {
			session.HistoryNext = index
			historyComplete = false
			break
		}
		if backend.ExtractDID(uri) != repoDID {
			session.sourceStatus("history:"+uri, "unsupported", nil)
			continue
		}
		if historyErr != nil {
			session.sourceStatus("history:"+uri, "record_versions", historyErr)
			continue
		}
		err := session.RecordHistory(historyCtx, versionsClient.ListRecordVersions, blocksClient.GetRecordVersion, uri)
		if historyCtx.Err() != nil {
			session.HistoryNext = index
			historyComplete = false
			break
		}
		session.sourceStatus("history:"+uri, "record_versions", err)
	}
	historyStatus := "record_versions"
	if !historyComplete {
		historyStatus = "partial_scan"
	}
	session.sourceStatus("history", historyStatus, nil)
}

func (s *Service) watchHistoryClients(ctx context.Context, host, repoDID string, private bool) (backend.KnotClient, backend.KnotClient, error) {
	versionsClient, err := s.KnotReaderForHost(ctx, host, repoDID, private, "org.tangled.repo.listRecordVersions")
	if err != nil || !private {
		return versionsClient, versionsClient, err
	}
	blocksClient, err := s.KnotReaderForHost(ctx, host, repoDID, true, "com.atproto.sync.getBlocks")
	return versionsClient, blocksClient, err
}

func (session *WatchSession) observeRecord(kind, uri, cid string, value any) {
	record := session.Records[uri]
	if cid != "" && record.CID != "" && record.CID == cid {
		return
	}
	raw := marshalWatchJSON(value)
	if jsonEqual(record.Value, raw) {
		if record.CID == "" && cid != "" {
			record.CID = cid
			session.Records[uri] = record
		}
		return
	}
	session.Emit(kind+".observed", "bobbin", PullRecordEvent{URI: uri, CID: cid, Value: raw, Previous: record.Value, ChangedFields: changedJSONFields(record.Value, raw)}, "", "")
	record.CID = cid
	record.Value = raw
	record.AwaitingHead = cid != ""
	record.PendingOverlap = nil
	session.Records[uri] = record
}

func (s *Service) verifyPrivateWatchAccess(ctx context.Context, session *WatchSession, repoDID string) error {
	viewerDID, err := s.Sessions.CurrentDID(ctx)
	if err != nil {
		return fmt.Errorf("cursor_mismatch: sign in to resume a private watch session: %w", err)
	}
	if session.ViewerDID != "" && viewerDID != session.ViewerDID {
		return errors.New("cursor_mismatch: private watch session belongs to another account")
	}
	if _, err = s.Appview.GetRepoByDID(ctx, repoDID); err != nil {
		return fmt.Errorf("private repository access check failed: %w", err)
	}
	return nil
}

func (session *WatchSession) RecordHistory(
	ctx context.Context,
	listVersions func(context.Context, string, string) (*knot.RecordVersions, error),
	getVersion func(context.Context, string, string) (json.RawMessage, error),
	uri string,
) error {
	record := session.Records[uri]
	defer func() { session.Records[uri] = record }()
	if record.Scan == nil {
		record.Scan = &watchHistoryScan{Baseline: !record.HistoryAttempted}
		record.HistoryAttempted = true
	}
	if err := collectHistoryVersions(ctx, listVersions, uri, &record); err != nil {
		return err
	}
	if err := session.replayHistoryVersions(ctx, getVersion, uri, &record); err != nil {
		return err
	}
	record.Scan = nil
	return nil
}

func collectHistoryVersions(
	ctx context.Context,
	listVersions func(context.Context, string, string) (*knot.RecordVersions, error),
	uri string,
	record *WatchRecord,
) error {
	scan := record.Scan
	changes := make(map[string]bool, len(scan.Versions))
	for _, version := range scan.Versions {
		changes[version.ChangeID] = true
	}
	for !scan.Ready {
		if scan.Pages >= 100 {
			return errors.New("history exceeds 100 pages")
		}
		result, err := listVersions(ctx, uri, scan.Cursor)
		if err != nil {
			return err
		}
		if result == nil || result.URI != uri {
			return errors.New("invalid history response")
		}
		found, err := appendHistoryVersions(scan, changes, result.Versions, record.ChangeID)
		if err != nil {
			return err
		}
		scan.Pages++
		if scan.Baseline || found || result.Cursor == "" {
			return finishHistoryScan(record, found)
		}
		if slices.Contains(scan.SeenCursors, result.Cursor) {
			return errors.New("history pagination repeated cursor")
		}
		scan.SeenCursors = append(scan.SeenCursors, result.Cursor)
		scan.Cursor = result.Cursor
	}
	return nil
}

func appendHistoryVersions(scan *watchHistoryScan, changes map[string]bool, versions []knot.RecordVersion, checkpoint string) (bool, error) {
	for _, version := range versions {
		if version.ChangeID == "" {
			return false, errors.New("history has no change identity")
		}
		if version.ChangeID == checkpoint {
			return true, nil
		}
		if !changes[version.ChangeID] {
			scan.Versions = append(scan.Versions, version)
			changes[version.ChangeID] = true
		}
	}
	return false, nil
}

func finishHistoryScan(record *WatchRecord, found bool) error {
	scan := record.Scan
	if !scan.Baseline && !found && record.ChangeID != "" {
		record.Scan = nil
		return errors.New("history checkpoint missing; refusing to skip revisions")
	}
	if scan.Baseline && len(scan.Versions) > 0 {
		scan.Versions = scan.Versions[:1]
	} else {
		slices.Reverse(scan.Versions)
	}
	scan.Ready = true
	return nil
}

func (session *WatchSession) replayHistoryVersions(
	ctx context.Context,
	getVersion func(context.Context, string, string) (json.RawMessage, error),
	uri string,
	record *WatchRecord,
) error {
	scan := record.Scan
	diverged := false
	for len(scan.Versions) > 0 {
		version := scan.Versions[0]
		if !scan.Baseline && matchesStreamedMutation(record.Streamed, version.CID) {
			if diverged {
				value, err := fetchHistoryVersionValue(ctx, getVersion, uri, version.CID)
				if err != nil {
					return err
				}
				record.CID = version.CID
				record.Value = value
			}
			record.ChangeID = version.ChangeID
			record.Streamed = record.Streamed[1:]
			scan.Versions = scan.Versions[1:]
			continue
		}
		value, err := fetchHistoryVersionValue(ctx, getVersion, uri, version.CID)
		if err != nil {
			return err
		}
		kind := historyEventKind(record.Kind, version.CID, scan.Baseline)
		session.Emit(kind, "knot", PullRecordEvent{URI: uri, CID: version.CID, ChangeID: version.ChangeID, Value: value, Previous: record.Value, ChangedFields: changedJSONFields(record.Value, value)}, version.CreatedAt, version.Editor)
		record.CID = version.CID
		record.Value = value
		record.ChangeID = version.ChangeID
		record.HistoryReady = true
		record.AwaitingHead = version.CID != ""
		record.PendingOverlap = nil
		if !scan.Baseline {
			diverged = true
		}
		scan.Versions = scan.Versions[1:]
	}
	return nil
}

func fetchHistoryVersionValue(
	ctx context.Context,
	getVersion func(context.Context, string, string) (json.RawMessage, error),
	uri, cid string,
) (json.RawMessage, error) {
	if cid == "" {
		return json.RawMessage("null"), nil
	}
	return getVersion(ctx, uri, cid)
}

func matchesStreamedMutation(streamed []watchStreamedMutation, cid string) bool {
	if len(streamed) == 0 {
		return false
	}
	next := streamed[0]
	if next.Deleted {
		return cid == ""
	}
	return cid != "" && cid == next.CID
}

func historyEventKind(recordKind, cid string, baseline bool) string {
	if baseline {
		return recordKind + ".baseline"
	}
	if cid == "" {
		return recordKind + ".deleted"
	}
	return recordKind + ".updated"
}

func jsonEqual(left, right json.RawMessage) bool {
	var a, b any
	if json.Unmarshal(left, &a) != nil || json.Unmarshal(right, &b) != nil {
		return false
	}
	return reflect.DeepEqual(a, b)
}

func changedJSONFields(left, right json.RawMessage) []string {
	var a, b map[string]json.RawMessage
	_ = json.Unmarshal(left, &a)
	_ = json.Unmarshal(right, &b)
	keys := map[string]bool{}
	for key := range a {
		keys[key] = true
	}
	for key := range b {
		keys[key] = true
	}
	fields := []string{}
	for key := range keys {
		if !jsonEqual(a[key], b[key]) {
			fields = append(fields, key)
		}
	}
	slices.Sort(fields)
	return fields
}

func (s *Service) ObservePullPipelines(ctx context.Context, target backend.Target, repo *tangled.Repo, session *WatchSession) {
	s.ObservePullPipelinesWithParent(context.Background(), ctx, false, target, repo, session)
}

func (s *Service) ObservePullPipelinesWithParent(parentCtx, ctx context.Context, clipped bool, target backend.Target, repo *tangled.Repo, session *WatchSession) {
	if parentCtx.Err() != nil {
		return
	}
	if backend.StringValue(repo.Value.Spindle) == "" {
		session.sourceStatus("spindle", "unconfigured", nil)
		return
	}
	host, repoDID, err := s.PipelineRepoTarget(ctx, target, repo)
	if err != nil {
		reportSpindleError(parentCtx, ctx, clipped, session, err)
		return
	}
	queryClient, err := s.PipelineReadClientForRepo(ctx, repo, host, repoDID, "org.tangled.ci.queryPipelines")
	if err != nil {
		reportSpindleError(parentCtx, ctx, clipped, session, err)
		return
	}
	refreshErr := s.refreshActivePullPipelines(ctx, target, repo, host, repoDID, queryClient, session)
	if parentCtx.Err() != nil {
		return
	}
	s.scanPullPipelinePages(parentCtx, ctx, clipped, queryClient, repoDID, backend.StringValue(repo.Value.Spindle), refreshErr, session)
}

func (s *Service) refreshActivePullPipelines(
	ctx context.Context,
	target backend.Target,
	repo *tangled.Repo,
	host, repoDID string,
	queryClient backend.PipelineClient,
	session *WatchSession,
) error {
	// Full paginated discovery also refreshes old rounds and terminal runs. An
	// incomplete scan is retried; absence never means deletion.
	ids := make([]string, 0, len(session.Pipelines))
	for id := range session.Pipelines {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	refreshCtx, cancelRefresh := watchSourceContext(ctx)
	defer cancelRefresh()
	getClient := queryClient
	getClientResolved := !repo.IsPrivate()
	var refreshErr error
	start := session.PipelineNext
	for offset := range ids {
		index := (start + offset) % len(ids)
		if refreshCtx.Err() != nil {
			break
		}
		id := ids[index]
		session.PipelineNext = (index + 1) % len(ids)
		if !pipelineHasActiveWorkflow(session.Pipelines[id]) {
			continue
		}
		if !getClientResolved {
			getClientResolved = true
			client, err := s.PipelineReadClientForRepo(refreshCtx, repo, host, repoDID, "org.tangled.ci.getPipeline")
			if err != nil {
				refreshErr = errors.Join(refreshErr, err)
				getClient = nil
			} else {
				getClient = client
			}
		}
		if getClient == nil {
			continue
		}
		requestCtx, cancelRequest := context.WithTimeout(refreshCtx, time.Second)
		found, err := backend.FetchOwnedPipeline(requestCtx, getClient, target, repoDID, id)
		cancelRequest()
		if err != nil {
			refreshErr = errors.Join(refreshErr, err)
			continue
		}
		session.observePipeline(backend.PipelineItem(*found), repoDID, backend.StringValue(repo.Value.Spindle))
	}
	return refreshErr
}

func pipelineHasActiveWorkflow(pipeline backend.Pipeline) bool {
	for _, workflow := range pipeline.Workflows {
		if workflow.Status != "success" && workflow.Status != "failed" && workflow.Status != "cancelled" && workflow.Status != "skipped" {
			return true
		}
	}
	return false
}

func reportSpindleError(parentCtx, ctx context.Context, clipped bool, session *WatchSession, err error) {
	if parentCtx.Err() != nil ||
		(clipped && errors.Is(ctx.Err(), context.DeadlineExceeded) && errors.Is(err, context.DeadlineExceeded)) {
		return
	}
	session.sourceStatus("spindle", "degraded", err)
}

func reportSpindlePartialScan(parentCtx context.Context, clipped bool, session *WatchSession, refreshErr error) {
	if parentCtx.Err() == nil && !clipped {
		session.sourceStatus("spindle", "partial_scan", refreshErr)
	}
}

func (s *Service) scanPullPipelinePages(
	parentCtx, ctx context.Context,
	clipped bool,
	queryClient backend.PipelineClient,
	repoDID, spindleHost string,
	refreshErr error,
	session *WatchSession,
) {
	// Always inspect the newest page, then continue any older discovery scan.
	page, err := queryClient.QueryPipelines(ctx, repoDID, "", "org.tangled.event.pullRequest")
	if err != nil {
		reportSpindleError(parentCtx, ctx, clipped, session, errors.Join(refreshErr, err))
		return
	}
	if page == nil {
		session.sourceStatus("spindle", "degraded", errors.New("empty pipeline page"))
		return
	}
	for _, pipeline := range backend.PipelineItems(page.Pipelines) {
		session.observePipeline(pipeline, repoDID, spindleHost)
	}
	cursor := session.PipelineCursor
	if cursor == "" {
		cursor = page.Cursor
	}
	seen := map[string]bool{}
	for count := 0; cursor != "" && count < backend.MaxPipelinePages; count++ {
		session.PipelineCursor = cursor
		if ctx.Err() != nil {
			reportSpindlePartialScan(parentCtx, clipped, session, refreshErr)
			return
		}
		if seen[cursor] {
			session.sourceStatus("spindle", "degraded", errors.New("pipeline pagination repeated cursor"))
			return
		}
		seen[cursor] = true
		next, nextErr := queryClient.QueryPipelines(ctx, repoDID, cursor, "org.tangled.event.pullRequest")
		if nextErr != nil {
			reportSpindleError(parentCtx, ctx, clipped, session, errors.Join(refreshErr, nextErr))
			return
		}
		if next == nil {
			session.sourceStatus("spindle", "degraded", errors.New("empty pipeline page"))
			return
		}
		for _, pipeline := range backend.PipelineItems(next.Pipelines) {
			session.observePipeline(pipeline, repoDID, spindleHost)
		}
		cursor = next.Cursor
		session.PipelineCursor = cursor
	}
	if cursor != "" {
		session.sourceStatus("spindle", "partial_scan", refreshErr)
		return
	}
	session.sourceStatus("spindle", "observed_transitions", refreshErr)
}

// Reserve time for other sources when one upstream is slow.
func watchSourceContext(ctx context.Context) (context.Context, context.CancelFunc) {
	sourceCtx, cancel, _ := WatchSourceContextWithBudget(ctx)
	return sourceCtx, cancel
}

func WatchSourceContextWithBudget(ctx context.Context) (context.Context, context.CancelFunc, bool) {
	budget := 5 * time.Second
	clipped := false
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline) / 4; remaining < budget {
			budget = remaining
			clipped = true
		}
	}
	sourceCtx, cancel := context.WithTimeout(ctx, budget)
	return sourceCtx, cancel, clipped
}

func (session *WatchSession) observePipeline(pipeline backend.Pipeline, repoDID, host string) {
	if pipeline.Repo != repoDID || pipeline.Trigger["$type"] != "org.tangled.event.pullRequest" || pipeline.Trigger["pull"] != session.PR || pipeline.ID == "" {
		return
	}
	previous, exists := session.Pipelines[pipeline.ID]
	if !exists {
		session.Emit("pipeline.discovered", "spindle", map[string]any{"spindle": host, "pipeline": pipeline}, pipeline.CreatedAt, "")
	} else {
		oldWorkflows := map[string]backend.PipelineWorkflow{}
		for _, workflow := range previous.Workflows {
			oldWorkflows[workflow.ID] = workflow
		}
		for _, workflow := range pipeline.Workflows {
			if !reflect.DeepEqual(oldWorkflows[workflow.ID], workflow) {
				session.Emit("workflow.updated", "spindle", map[string]any{"pipelineId": pipeline.ID, "repo": repoDID, "spindle": host, "workflow": workflow, "previous": oldWorkflows[workflow.ID]}, "", "")
			}
		}
		before, after := previous, pipeline
		before.Workflows = nil
		after.Workflows = nil
		if !reflect.DeepEqual(before, after) {
			session.Emit("pipeline.updated", "spindle", map[string]any{"spindle": host, "pipeline": pipeline}, "", "")
		}
	}
	session.Pipelines[pipeline.ID] = pipeline
}

func validWatchRecord(uri, collection string) bool {
	parsed, err := syntax.ParseATURI(uri)
	return err == nil && parsed.Collection().String() == collection && parsed.RecordKey().String() != ""
}

const (
	WatchSessionBytes = 16 << 20
	WatchSessionTTL   = 7 * 24 * time.Hour
	watchMaxSessions  = 32
)

type watchHistoryScan struct {
	Cursor      string               `json:"cursor"`
	Pages       int                  `json:"pages"`
	SeenCursors []string             `json:"seenCursors"`
	Versions    []knot.RecordVersion `json:"versions"`
	Baseline    bool                 `json:"baseline"`
	Ready       bool                 `json:"ready"`
}

type watchStreamedMutation struct {
	CID     string `json:"cid,omitempty"`
	Deleted bool   `json:"deleted,omitempty"`
}

type watchPendingJetstream struct {
	Operation  string          `json:"operation"`
	CID        string          `json:"cid,omitempty"`
	Record     json.RawMessage `json:"record,omitempty"`
	OccurredAt string          `json:"occurredAt,omitempty"`
	Actor      string          `json:"actor,omitempty"`
}

type WatchRecord struct {
	Scan             *watchHistoryScan       `json:"scan,omitempty"`
	Kind             string                  `json:"kind"`
	CID              string                  `json:"cid,omitempty"`
	Value            json.RawMessage         `json:"value"`
	ChangeID         string                  `json:"changeId"`
	HistoryAttempted bool                    `json:"historyAttempted"`
	HistoryReady     bool                    `json:"historyReady"`
	AwaitingHead     bool                    `json:"awaitingHead,omitempty"`
	PendingOverlap   []watchPendingJetstream `json:"pendingOverlap,omitempty"`
	Streamed         []watchStreamedMutation `json:"streamed,omitempty"`
}

type watchRepoMetadata struct {
	Name        *string  `json:"Name"`
	Knot        string   `json:"Knot"`
	RepoDid     *string  `json:"RepoDid"`
	Spindle     *string  `json:"Spindle"`
	Description *string  `json:"Description"`
	Website     *string  `json:"Website"`
	Topics      []string `json:"Topics"`
	CreatedAt   string   `json:"CreatedAt"`
}

func watchRepoMetadataFrom(meta tangled.RepoMetadata) watchRepoMetadata {
	return watchRepoMetadata{
		Name:        meta.Name,
		Knot:        meta.Knot,
		RepoDid:     meta.RepoDid,
		Spindle:     meta.Spindle,
		Description: meta.Description,
		Website:     meta.Website,
		Topics:      meta.Topics,
		CreatedAt:   meta.CreatedAt,
	}
}

func (meta watchRepoMetadata) toRepoMetadata() tangled.RepoMetadata {
	return tangled.RepoMetadata{
		Name:        meta.Name,
		Knot:        meta.Knot,
		RepoDid:     meta.RepoDid,
		Spindle:     meta.Spindle,
		Description: meta.Description,
		Website:     meta.Website,
		Topics:      meta.Topics,
		CreatedAt:   meta.CreatedAt,
	}
}

type WatchSession struct {
	Repository            watchRepoMetadata           `json:"repository"`
	Private               bool                        `json:"private,omitempty"`
	ViewerDID             string                      `json:"viewerDid,omitempty"`
	PipelineNext          int                         `json:"pipelineNext"`
	Version               int                         `json:"version"`
	ID                    string                      `json:"id"`
	PR                    string                      `json:"pr"`
	Scope                 string                      `json:"scope"`
	NextPollAt            time.Time                   `json:"nextPollAt"`
	CreatedAt             time.Time                   `json:"createdAt"`
	HistoryNext           int                         `json:"historyNext"`
	CommentCursors        map[string]string           `json:"commentCursors"`
	CommentsNext          int                         `json:"commentsNext"`
	PipelineCursor        string                      `json:"pipelineCursor"`
	JetstreamEndpoint     string                      `json:"jetstreamEndpoint,omitempty"`
	JetstreamCursor       int64                       `json:"jetstreamCursor,omitempty"`
	JetstreamOverlapEndUS int64                       `json:"jetstreamOverlapEndUs,omitempty"`
	Initialized           bool                        `json:"initialized"`
	Records               map[string]WatchRecord      `json:"records"`
	Pipelines             map[string]backend.Pipeline `json:"pipelines"`
	Coverage              map[string]string           `json:"coverage"`
	Errors                map[string]string           `json:"errors"`
	Events                []backend.PullWatchEvent    `json:"events"`
}

func watchCursor(id string, sequence int) string {
	return base64.RawURLEncoding.EncodeToString([]byte("1:" + id + ":" + strconv.Itoa(sequence)))
}

func ParseWatchCursor(cursor string) (string, int, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", 0, errors.New("cursor_invalid")
	}
	parts := strings.Split(string(raw), ":")
	if len(parts) != 3 || parts[0] != "1" || len(parts[1]) != 32 {
		return "", 0, errors.New("cursor_invalid")
	}
	if _, err = hex.DecodeString(parts[1]); err != nil {
		return "", 0, errors.New("cursor_invalid")
	}
	sequence, err := strconv.Atoi(parts[2])
	if err != nil || sequence < 0 {
		return "", 0, errors.New("cursor_invalid")
	}
	return parts[1], sequence, nil
}

func (s *Service) watchDir() (string, error) {
	if s.WatchDirectory != "" {
		return s.WatchDirectory, nil
	}
	root := os.Getenv("XDG_STATE_HOME")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(root, "tg", "pr-watch"), nil
}

func OpenWatchSession(dir, cursor, pr, scope string) (*WatchSession, int, *os.File, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, 0, nil, err
	}
	var id string
	var sequence int
	var err error
	if cursor != "" {
		id, sequence, err = ParseWatchCursor(cursor)
	} else {
		id, err = createWatchSession(dir, pr, scope)
	}
	if err != nil {
		return nil, 0, nil, err
	}
	return loadLockedWatchSession(dir, id, sequence, pr, scope)
}

func createWatchSession(dir, pr, scope string) (string, error) {
	// Serialize session creation and quota enforcement across CLI/MCP processes.
	lock, err := fsutil.TryLock(filepath.Join(dir, "create.lock"))
	if err != nil {
		return "", err
	}
	defer func() { _ = lock.Close() }()
	if err = cleanupWatchPending(dir); err != nil {
		return "", err
	}
	count, err := pruneExpiredWatchSessions(dir)
	if err != nil {
		return "", err
	}
	if count >= watchMaxSessions {
		return "", fmt.Errorf("capacity_exceeded: at most %d watch sessions retained for seven days", watchMaxSessions)
	}
	var random [16]byte
	if _, err = rand.Read(random[:]); err != nil {
		return "", err
	}
	id := hex.EncodeToString(random[:])
	session := &WatchSession{
		Version:   1,
		ID:        id,
		PR:        pr,
		Scope:     scope,
		CreatedAt: time.Now(),
		Records:   map[string]WatchRecord{},
		Pipelines: map[string]backend.Pipeline{},
		Coverage:  map[string]string{},
		Errors:    map[string]string{},
		Events:    []backend.PullWatchEvent{},
	}
	if err = SaveWatchSession(dir, session); err != nil {
		return "", err
	}
	return id, nil
}

func pruneExpiredWatchSessions(dir string) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		expired, err := isWatchSessionEntryExpired(dir, entry)
		if err != nil {
			return 0, err
		}
		if expired {
			removed, err := tryRemoveExpiredWatchSession(dir, entry.Name())
			if err != nil {
				return 0, err
			}
			if removed {
				continue
			}
		}
		count++
	}
	return count, nil
}

func isWatchSessionEntryExpired(dir string, entry os.DirEntry) (bool, error) {
	info, err := entry.Info()
	if err != nil {
		return false, err
	}
	if time.Since(info.ModTime()) > WatchSessionTTL {
		return true, nil
	}
	//nolint:gosec // entry.Name() comes from os.ReadDir(dir) inside the watch state directory.
	file, err := os.Open(filepath.Join(dir, entry.Name()))
	if err != nil {
		return false, err
	}
	var metadata struct {
		CreatedAt time.Time `json:"createdAt"`
	}
	err = json.NewDecoder(io.LimitReader(file, WatchSessionBytes+1)).Decode(&metadata)
	_ = file.Close()
	if err != nil {
		return false, fmt.Errorf("read watch session %s: %w", entry.Name(), err)
	}
	return time.Since(metadata.CreatedAt) > WatchSessionTTL, nil
}

func tryLockWatchFile(path string) (*os.File, bool) {
	lock, err := fsutil.TryLock(path)
	if err != nil {
		return nil, false
	}
	return lock, true
}

func isWatchSessionID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func tryRemoveExpiredWatchSession(dir, name string) (bool, error) {
	base := strings.TrimSuffix(name, ".json")
	expiredLock, locked := tryLockWatchFile(filepath.Join(dir, base+".lock"))
	if !locked {
		return false, nil
	}
	err := os.Remove(filepath.Join(dir, name))
	_ = os.Remove(filepath.Join(dir, base+".pending"))
	_ = expiredLock.Close()
	if err != nil {
		return false, err
	}
	return true, nil
}

func loadLockedWatchSession(dir, id string, sequence int, pr, scope string) (*WatchSession, int, *os.File, error) {
	lock, err := fsutil.TryLock(filepath.Join(dir, id+".lock"))
	if err != nil {
		return nil, 0, nil, err
	}
	fail := func(err error) (*WatchSession, int, *os.File, error) {
		_ = lock.Close()
		return nil, 0, nil, err
	}
	//nolint:gosec // id is a validated 32-char hex watch session ID inside the watch state directory.
	file, err := os.Open(filepath.Join(dir, id+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return fail(errors.New("cursor_expired"))
	}
	if err != nil {
		return fail(err)
	}
	defer func() { _ = file.Close() }()
	var session WatchSession
	if err = json.NewDecoder(io.LimitReader(file, WatchSessionBytes+1)).Decode(&session); err != nil {
		return fail(err)
	}
	if err = validateWatchSession(&session, id, sequence, pr, scope); err != nil {
		return fail(err)
	}
	return &session, sequence, lock, nil
}

func validateWatchSession(session *WatchSession, id string, sequence int, pr, scope string) error {
	if session.Version != 1 || session.ID != id || (pr != "" && session.PR != pr) || session.Scope != scope {
		return errors.New("cursor_mismatch")
	}
	if time.Since(session.CreatedAt) > WatchSessionTTL {
		return errors.New("cursor_expired")
	}
	if !validWatchSessionState(session) {
		return errors.New("invalid watch session state")
	}
	if sequence > len(session.Events) {
		return errors.New("cursor_invalid")
	}
	return nil
}

func validWatchSessionState(session *WatchSession) bool {
	if session.Records == nil || session.Pipelines == nil || session.Coverage == nil || session.Errors == nil {
		return false
	}
	return session.HistoryNext >= 0 && session.CommentsNext >= 0 && session.PipelineNext >= 0 && session.JetstreamCursor >= 0 && session.JetstreamOverlapEndUS >= 0
}

func SaveWatchSession(dir string, session *WatchSession) error {
	raw, err := json.Marshal(session)
	if err != nil {
		return err
	}
	if len(raw) > WatchSessionBytes {
		return errors.New("capacity_exceeded: watch session exceeds 16 MiB; start a new session")
	}
	// A session lock (or the creation lock for a fresh ID) owns this path.
	// A crash leaves at most one recoverable staging file for the session.
	//nolint:gosec // session.ID is an internal hex session identifier inside the watch state directory.
	file, err := os.OpenFile(filepath.Join(dir, session.ID+".pending"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	if err = file.Chmod(0o600); err != nil {
		_ = file.Close()
		return err
	}
	if _, err = file.Write(raw); err != nil {
		_ = file.Close()
		return err
	}
	if err = file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err = os.Rename(file.Name(), filepath.Join(dir, session.ID+".json")); err != nil {
		return err
	}
	return fsutil.SyncDir(dir)
}

// The creation lock serializes cleanup with new sessions. Resumed writers hold
// their session lock, so their staging files cannot be removed while in use.
func cleanupWatchPending(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err = cleanupWatchEntry(dir, entry); err != nil {
			return err
		}
	}
	return nil
}

func cleanupWatchEntry(dir string, entry os.DirEntry) error {
	if strings.HasPrefix(entry.Name(), ".watch-") {
		return cleanupLegacyWatchFile(dir, entry)
	}
	if !strings.HasSuffix(entry.Name(), ".pending") {
		return nil
	}
	id := strings.TrimSuffix(entry.Name(), ".pending")
	if !isWatchSessionID(id) {
		return nil
	}
	lock, locked := tryLockWatchFile(filepath.Join(dir, id+".lock"))
	if !locked {
		return nil
	}
	err := os.Remove(filepath.Join(dir, entry.Name()))
	_ = lock.Close()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func cleanupLegacyWatchFile(dir string, entry os.DirEntry) error {
	info, err := entry.Info()
	if err != nil {
		return err
	}
	if time.Since(info.ModTime()) <= WatchSessionTTL {
		return nil
	}
	if err = os.Remove(filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

const jetstreamStartOverlap = 5 * time.Second

func (s *Service) canUseJetstream(repo *tangled.Repo) bool {
	return s.Jetstream != nil && !repo.IsPrivate()
}

func (s *Service) canUseJetstreamForSession(repo *tangled.Repo, session *WatchSession) bool {
	if !s.canUseJetstream(repo) {
		return false
	}
	return session.JetstreamEndpoint != "" && session.JetstreamEndpoint == s.JetstreamURL
}

func (s *Service) collectWatchEvents(
	ctx context.Context,
	dir string,
	input backend.PullWatchInput,
	repo *tangled.Repo,
	session *WatchSession,
	sequence int,
) (*backend.PullWatchResult, error) {
	if !session.Initialized {
		return s.collectInitialWatchSnapshot(ctx, dir, input, repo, session, sequence)
	}
	if s.canUseJetstreamForSession(repo, session) {
		return s.streamWatchUntilEvents(ctx, dir, input, repo, session, sequence)
	}
	if repo.IsPrivate() && s.Jetstream != nil {
		session.Coverage["jetstream"] = "unsupported_private"
	}
	return s.pollWatchUntilEvents(ctx, dir, input, repo, session, sequence)
}

func (s *Service) collectInitialWatchSnapshot(
	ctx context.Context,
	dir string,
	input backend.PullWatchInput,
	repo *tangled.Repo,
	session *WatchSession,
	sequence int,
) (*backend.PullWatchResult, error) {
	if !waitWatchTurn(ctx, session.NextPollAt.Sub(s.WatchTime())) {
		result := session.batch(sequence, input)
		result.StopReason = "timeout"
		return result, nil
	}
	var jetstreamStart int64
	if s.canUseJetstream(repo) {
		jetstreamStart = max(int64(0), s.WatchTime().Add(-jetstreamStartOverlap).UnixMicro())
	} else if repo.IsPrivate() && s.Jetstream != nil {
		session.Coverage["jetstream"] = "unsupported_private"
	}
	if err := s.observePull(ctx, input.Target, repo, input.Rkey, session); err != nil {
		return nil, err
	}
	if s.canUseJetstream(repo) {
		session.JetstreamEndpoint = s.JetstreamURL
		if jetstreamStart > 0 && session.JetstreamCursor == 0 {
			session.JetstreamCursor = jetstreamStart
		}
		session.JetstreamOverlapEndUS = max(session.JetstreamOverlapEndUS, s.WatchTime().UnixMicro())
	}
	session.NextPollAt = s.WatchTime().Add(input.Interval)
	if err := SaveWatchSession(dir, session); err != nil {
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
		runner.errCh <- s.Jetstream.Subscribe(streamCtx, opts, func(event tangled.JetstreamEvent) error {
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
	input backend.PullWatchInput,
	repo *tangled.Repo,
	session *WatchSession,
	sequence int,
) (*backend.PullWatchResult, error) {
	repoDID := backend.StringValue(repo.Value.RepoDid)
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
	input backend.PullWatchInput,
	repo *tangled.Repo,
	session *WatchSession,
	sequence int,
	jsErr error,
) (*backend.PullWatchResult, error) {
	if ctx.Err() != nil {
		return finishWatchTimeout(dir, session, sequence, input)
	}
	if jsErr == nil {
		jsErr = errors.New("jetstream stream closed")
	}
	session.sourceStatus("jetstream", "degraded", jsErr)
	if err := SaveWatchSession(dir, session); err != nil {
		return nil, err
	}
	return s.pollWatchUntilEvents(ctx, dir, input, repo, session, sequence)
}

func (session *WatchSession) needsMaintenance(repo *tangled.Repo) bool {
	return backend.StringValue(repo.Value.Spindle) != "" || session.hasPendingDiscovery()
}

func (session *WatchSession) hasPendingDiscovery() bool {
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

func (s *Service) newWatchMaintenanceTimer(repo *tangled.Repo, session *WatchSession) (*time.Timer, <-chan time.Time) {
	if !session.needsMaintenance(repo) {
		return nil, nil
	}
	delay := max(time.Duration(0), session.NextPollAt.Sub(s.WatchTime()))
	timer := time.NewTimer(delay)
	return timer, timer.C
}

func (s *Service) handleWatchMaintenance(
	ctx context.Context,
	input backend.PullWatchInput,
	repo *tangled.Repo,
	session *WatchSession,
	timer *time.Timer,
) <-chan time.Time {
	if session.hasPendingDiscovery() {
		s.observePullRounds(ctx, repo, input.Rkey, session)
		s.observePullComments(ctx, session)
		session.JetstreamOverlapEndUS = max(session.JetstreamOverlapEndUS, s.WatchTime().UnixMicro())
	}
	if backend.StringValue(repo.Value.Spindle) != "" {
		s.pollWatchSpindle(ctx, input.Target, repo, session)
	}
	session.NextPollAt = s.WatchTime().Add(input.Interval)
	if session.needsMaintenance(repo) {
		timer.Reset(input.Interval)
		return timer.C
	}
	return nil
}

func (s *Service) pollWatchSpindle(ctx context.Context, target backend.Target, repo *tangled.Repo, session *WatchSession) {
	if ctx.Err() != nil {
		return
	}
	spindleCtx, cancelSpindle, clipped := WatchSourceContextWithBudget(ctx)
	s.ObservePullPipelinesWithParent(ctx, spindleCtx, clipped, target, repo, session)
	cancelSpindle()
}

func finishWatchBatch(dir string, session *WatchSession, sequence int, input backend.PullWatchInput) (*backend.PullWatchResult, error) {
	if err := SaveWatchSession(dir, session); err != nil {
		return nil, err
	}
	return session.batch(sequence, input), nil
}

func finishWatchTimeout(dir string, session *WatchSession, sequence int, input backend.PullWatchInput) (*backend.PullWatchResult, error) {
	if err := SaveWatchSession(dir, session); err != nil {
		return nil, err
	}
	result := session.batch(sequence, input)
	if len(result.Events) == 0 {
		result.StopReason = "timeout"
	}
	return result, nil
}

func drainBufferedJetstream(jsCh <-chan tangled.JetstreamEvent, session *WatchSession, repoDID, rkey string, limit int) {
	for len(session.Events) < limit {
		select {
		case ev := <-jsCh:
			session.consumeJetstreamEvent(ev, repoDID, rkey)
		default:
			return
		}
	}
}

func (session *WatchSession) consumeJetstreamEvent(ev tangled.JetstreamEvent, repoDID, rkey string) {
	if ev.TimeUS > session.JetstreamCursor {
		session.JetstreamCursor = ev.TimeUS
	}
	session.applyJetstreamEvent(ev, repoDID, rkey)
	if ev.TimeUS > session.JetstreamOverlapEndUS {
		session.flushExpiredOverlap()
	}
}

func (session *WatchSession) flushExpiredOverlap() {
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

func (session *WatchSession) applyJetstreamEvent(ev tangled.JetstreamEvent, repoDID, rkey string) {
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

func (session *WatchSession) applyJetstreamWithOverlap(kind, uri, op, cid string, raw json.RawMessage, ev tangled.JetstreamEvent) {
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

func (session *WatchSession) applyJetstreamMutation(kind, uri, op, cid string, raw json.RawMessage, occurredAt, actor string) {
	if op == "delete" {
		session.applyJetstreamDelete(uri, occurredAt, actor)
		return
	}
	session.applyJetstreamUpsert(kind, uri, cid, raw, occurredAt, actor)
}

func (session *WatchSession) matchJetstreamCommit(ev tangled.JetstreamEvent, uri, repoDID, rkey string) (string, bool) {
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

func (session *WatchSession) hasRecordKind(uri string, kinds ...string) bool {
	if uri == "" {
		return false
	}
	record, exists := session.Records[uri]
	return exists && slices.Contains(kinds, record.Kind)
}

func (session *WatchSession) applyJetstreamDelete(uri, occurredAt, actor string) {
	existing, exists := session.Records[uri]
	if !exists {
		return
	}
	nullValue := json.RawMessage("null")
	if existing.CID == "" && bytes.Equal(bytes.TrimSpace(existing.Value), nullValue) {
		return
	}
	session.Emit(
		existing.Kind+".deleted",
		"jetstream",
		PullRecordEvent{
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

func (session *WatchSession) applyJetstreamUpsert(kind, uri, cid string, raw json.RawMessage, occurredAt, actor string) {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = json.RawMessage("{}")
	}
	existing, exists := session.Records[uri]
	if !exists {
		session.Records[uri] = WatchRecord{Kind: kind, CID: cid, Value: raw}
		session.Emit(kind+".discovered", "jetstream", PullRecordEvent{URI: uri, CID: cid, Value: raw}, occurredAt, actor)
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
	session.Emit(
		kind+".updated",
		"jetstream",
		PullRecordEvent{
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
