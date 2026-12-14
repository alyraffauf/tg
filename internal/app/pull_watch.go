package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/tangled"
)

// WatchPullBatch journals observations before returning a bounded delivery batch.
// Sessions collect only while called. They are not background subscriptions.
func (s *Service) WatchPullBatch(ctx context.Context, input PullWatchInput) (*PullWatchResult, error) {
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
	scope := s.watchScope + "\n" + s.fosterKnot + "\n" + input.Target.String() + "\n" + input.Target.RepoDID
	session, sequence, lock, err := openWatchSession(dir, input.Cursor, uri, scope)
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

func validateWatchInput(input PullWatchInput) error {
	if input.Timeout <= 0 || input.Timeout > time.Minute {
		return errors.New("watch timeout must be greater than zero and at most one minute")
	}
	if input.Interval < time.Second {
		return errors.New("watch interval must be at least one second")
	}
	if input.MaxEvents < 1 || input.MaxEvents > 10000 || input.MaxBytes < 1 || input.MaxBytes > watchSessionBytes {
		return errors.New("watch limits must be 1–10000 events and 1–16777216 bytes")
	}
	_, err := syntax.ParseRecordKey(input.Rkey)
	return err
}

func (s *Service) resolveInitialWatchRepo(ctx context.Context, input PullWatchInput) (*tangled.Repo, string, error) {
	if input.Cursor != "" {
		return nil, "", nil
	}
	repo, err := s.resolveRepo(ctx, input.Target)
	if err != nil {
		return nil, "", err
	}
	if _, _, err = s.readTicket(ctx, repo, input.Rkey, true); err != nil {
		return nil, "", err
	}
	uri := "at://" + stringValue(repo.Value.RepoDid) + "/" + tangled.IssueCollection + "/" + input.Rkey
	return repo, uri, nil
}

func (s *Service) bindWatchSessionRepo(ctx context.Context, dir string, input PullWatchInput, session *watchSession, repo *tangled.Repo) (*tangled.Repo, error) {
	if extractRKey(session.PR) != input.Rkey {
		return nil, errors.New("cursor_mismatch")
	}
	if repo != nil {
		session.Repository = watchRepoMetadataFrom(repo.Value)
		session.Private = repo.IsPrivate()
		if session.Private {
			viewerDID, err := s.sessions.CurrentDID(ctx)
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
	if stringValue(repo.Value.RepoDid) == "" {
		return nil, errors.New("cursor_mismatch: repository metadata missing; start a new session")
	}
	if session.Private && input.Cursor != "" {
		if err := s.verifyPrivateWatchAccess(ctx, session, stringValue(repo.Value.RepoDid)); err != nil {
			return nil, err
		}
	}
	if input.Cursor == "" {
		if err := saveWatchSession(dir, session); err != nil {
			return nil, err
		}
	}
	return repo, nil
}

func (s *Service) pollWatchUntilEvents(
	ctx context.Context,
	dir string,
	input PullWatchInput,
	repo *tangled.Repo,
	session *watchSession,
	sequence int,
) (*PullWatchResult, error) {
	for {
		if !waitWatchTurn(ctx, session.NextPollAt.Sub(s.watchTime())) {
			result := session.batch(sequence, input)
			if len(result.Events) == 0 {
				result.StopReason = "timeout"
			}
			return result, nil
		}
		if err := s.observePull(ctx, input.Target, repo, input.Rkey, session); err != nil {
			return nil, err
		}
		session.NextPollAt = s.watchTime().Add(input.Interval)
		if err := saveWatchSession(dir, session); err != nil {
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

func (s *Service) watchTime() time.Time {
	if s.watchNow != nil {
		return s.watchNow()
	}
	return time.Now()
}

func marshalWatchJSON(value any) json.RawMessage {
	// Payloads are typed structs or already-validated JSON from a source decoder.
	raw, err := json.Marshal(value)
	if err != nil {
		return json.RawMessage("null")
	}
	return raw
}

func (session *watchSession) emit(kind, source string, data any, occurredAt, actor string) {
	raw := marshalWatchJSON(data)
	sequence := len(session.Events) + 1
	session.Events = append(session.Events, PullWatchEvent{Version: 1, ID: fmt.Sprintf("%s:%d", session.ID, sequence), Type: kind, PR: session.PR, Source: source, ObservedAt: time.Now().UTC().Format(time.RFC3339Nano), OccurredAt: occurredAt, Actor: actor, Data: raw, Cursor: watchCursor(session.ID, sequence)})
}

func (session *watchSession) sourceStatus(source, status string, err error) {
	if err != nil {
		session.Coverage[source] = "degraded"
		if session.Errors[source] == "" {
			session.emit("source.error", source, PullWatchError{Source: source, Code: "source_unavailable", Message: err.Error()}, "", "")
		}
		session.Errors[source] = err.Error()
		return
	}
	if session.Errors[source] != "" {
		session.emit("source.recovered", source, map[string]string{"status": status}, "", "")
		delete(session.Errors, source)
	}
	session.Coverage[source] = status
}

func (session *watchSession) batch(sequence int, input PullWatchInput) *PullWatchResult {
	result := &PullWatchResult{Events: []PullWatchEvent{}, Cursor: watchCursor(session.ID, sequence), StopReason: "batch", Errors: []PullWatchError{}, Coverage: session.Coverage}
	sources := make([]string, 0, len(session.Errors))
	for source := range session.Errors {
		sources = append(sources, source)
	}
	slices.Sort(sources)
	for _, source := range sources {
		result.Errors = append(result.Errors, PullWatchError{Source: source, Code: "source_unavailable", Message: session.Errors[source]})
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
				result.Errors = append(result.Errors, PullWatchError{Source: event.Source, Code: "event_too_large", Message: "increase max-bytes to deliver this event; cursor has not advanced", EventID: event.ID})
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

type pullRecordEvent struct {
	URI           string          `json:"uri"`
	CID           string          `json:"cid,omitempty"`
	ChangeID      string          `json:"changeId,omitempty"`
	Value         json.RawMessage `json:"value"`
	Previous      json.RawMessage `json:"previous,omitempty"`
	ChangedFields []string        `json:"changedFields,omitempty"`
}

func (session *watchSession) discover(kind, uri, cid string, value any) {
	if _, exists := session.Records[uri]; exists {
		return
	}
	raw := marshalWatchJSON(value)
	session.Records[uri] = watchRecord{Kind: kind, CID: cid, Value: raw, AwaitingHead: cid != ""}
	session.emit(kind+".discovered", "bobbin", pullRecordEvent{URI: uri, CID: cid, Value: raw}, "", "")
}

func (s *Service) observePull(ctx context.Context, target Target, repo *tangled.Repo, rkey string, session *watchSession) error {
	initial := !session.Initialized
	if err := s.observePullTicket(ctx, repo, rkey, session, initial); err != nil {
		return err
	}
	s.observePullRounds(ctx, repo, rkey, session)
	s.observePullComments(ctx, session)
	s.observePullHistory(ctx, repo, session)
	spindleCtx, cancelSpindle, spindleClipped := watchSourceContextWithBudget(ctx)
	s.observePullPipelinesWithParent(ctx, spindleCtx, spindleClipped, target, repo, session)
	cancelSpindle()
	if initial {
		session.Initialized = true
		session.emit("snapshot.complete", "watch", session.Coverage, "", "")
	} else if session.JetstreamEndpoint != "" {
		session.JetstreamOverlapEndUS = max(session.JetstreamOverlapEndUS, s.watchTime().UnixMicro())
	}
	return nil
}

func (s *Service) observePullTicket(ctx context.Context, repo *tangled.Repo, rkey string, session *watchSession, initial bool) error {
	if initial {
		item, ticket, err := s.readTicket(ctx, repo, rkey, true)
		if err != nil {
			return err
		}
		session.emit("snapshot", "watch", map[string]any{"uri": session.PR, "history": "known record versions after baseline", "ci": "observed transitions", "collection": "only while watcher is running", "author": item.Author}, "", "")
		session.discover("ticket", item.URI, item.CID, ticket)
		session.sourceStatus("ticket", "current", nil)
		return nil
	}
	ticketCtx, cancelTicket := watchSourceContext(ctx)
	item, ticket, err := s.readTicket(ticketCtx, repo, rkey, true)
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

func (s *Service) observePullRounds(ctx context.Context, repo *tangled.Repo, rkey string, session *watchSession) {
	roundCtx, cancelRounds := watchSourceContext(ctx)
	patches, err := s.appview.ListPatches(roundCtx, session.PR)
	cancelRounds()
	roundErr := err
	if err == nil {
		repoDID := stringValue(repo.Value.RepoDid)
		for _, patch := range patches {
			if patch.Value.Ticket != rkey || !validWatchRecord(patch.URI, "org.tangled.review.patch") || extractDID(patch.URI) != repoDID {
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

func (s *Service) observePullComments(ctx context.Context, session *watchSession) {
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

func watchCommentSubjects(session *watchSession) []string {
	subjects := []string{session.PR}
	for uri, record := range session.Records {
		if record.Kind == "round" {
			subjects = append(subjects, uri)
		}
	}
	slices.Sort(subjects)
	return subjects
}

func (s *Service) observeCommentSubject(ctx context.Context, session *watchSession, subject string) (bool, error) {
	page, err := s.appview.ListCommentsPage(ctx, subject, session.CommentCursors[subject])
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

func (s *Service) observePullHistory(ctx context.Context, repo *tangled.Repo, session *watchSession) {
	historyHost := repo.Value.Knot
	if s.fosterKnot != "" && !repo.IsPrivate() {
		historyHost = s.fosterKnot
	}
	repoDID := stringValue(repo.Value.RepoDid)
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
		if extractDID(uri) != repoDID {
			session.sourceStatus("history:"+uri, "unsupported", nil)
			continue
		}
		if historyErr != nil {
			session.sourceStatus("history:"+uri, "record_versions", historyErr)
			continue
		}
		err := session.recordHistory(historyCtx, versionsClient.ListRecordVersions, blocksClient.GetRecordVersion, uri)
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

func (s *Service) watchHistoryClients(ctx context.Context, host, repoDID string, private bool) (knotClient, knotClient, error) {
	versionsClient, err := s.knotReaderForHost(ctx, host, repoDID, private, "org.tangled.repo.listRecordVersions")
	if err != nil || !private {
		return versionsClient, versionsClient, err
	}
	blocksClient, err := s.knotReaderForHost(ctx, host, repoDID, true, "com.atproto.sync.getBlocks")
	return versionsClient, blocksClient, err
}

func (session *watchSession) observeRecord(kind, uri, cid string, value any) {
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
	session.emit(kind+".observed", "bobbin", pullRecordEvent{URI: uri, CID: cid, Value: raw, Previous: record.Value, ChangedFields: changedJSONFields(record.Value, raw)}, "", "")
	record.CID = cid
	record.Value = raw
	record.AwaitingHead = cid != ""
	record.PendingOverlap = nil
	session.Records[uri] = record
}

func (s *Service) verifyPrivateWatchAccess(ctx context.Context, session *watchSession, repoDID string) error {
	viewerDID, err := s.sessions.CurrentDID(ctx)
	if err != nil {
		return fmt.Errorf("cursor_mismatch: sign in to resume a private watch session: %w", err)
	}
	if session.ViewerDID != "" && viewerDID != session.ViewerDID {
		return errors.New("cursor_mismatch: private watch session belongs to another account")
	}
	if _, err = s.appview.GetRepoByDID(ctx, repoDID); err != nil {
		return fmt.Errorf("private repository access check failed: %w", err)
	}
	return nil
}

func (session *watchSession) recordHistory(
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
	record *watchRecord,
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

func finishHistoryScan(record *watchRecord, found bool) error {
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

func (session *watchSession) replayHistoryVersions(
	ctx context.Context,
	getVersion func(context.Context, string, string) (json.RawMessage, error),
	uri string,
	record *watchRecord,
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
		session.emit(kind, "knot", pullRecordEvent{URI: uri, CID: version.CID, ChangeID: version.ChangeID, Value: value, Previous: record.Value, ChangedFields: changedJSONFields(record.Value, value)}, version.CreatedAt, version.Editor)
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

func (s *Service) observePullPipelines(ctx context.Context, target Target, repo *tangled.Repo, session *watchSession) {
	s.observePullPipelinesWithParent(context.Background(), ctx, false, target, repo, session)
}

func (s *Service) observePullPipelinesWithParent(parentCtx, ctx context.Context, clipped bool, target Target, repo *tangled.Repo, session *watchSession) {
	if parentCtx.Err() != nil {
		return
	}
	if stringValue(repo.Value.Spindle) == "" {
		session.sourceStatus("spindle", "unconfigured", nil)
		return
	}
	host, repoDID, err := s.pipelineRepoTarget(ctx, target, repo)
	if err != nil {
		reportSpindleError(parentCtx, ctx, clipped, session, err)
		return
	}
	queryClient, err := s.pipelineReadClientForRepo(ctx, repo, host, repoDID, "org.tangled.ci.queryPipelines")
	if err != nil {
		reportSpindleError(parentCtx, ctx, clipped, session, err)
		return
	}
	refreshErr := s.refreshActivePullPipelines(ctx, target, repo, host, repoDID, queryClient, session)
	if parentCtx.Err() != nil {
		return
	}
	s.scanPullPipelinePages(parentCtx, ctx, clipped, queryClient, repoDID, stringValue(repo.Value.Spindle), refreshErr, session)
}

func (s *Service) refreshActivePullPipelines(
	ctx context.Context,
	target Target,
	repo *tangled.Repo,
	host, repoDID string,
	queryClient pipelineClient,
	session *watchSession,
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
			client, err := s.pipelineReadClientForRepo(refreshCtx, repo, host, repoDID, "org.tangled.ci.getPipeline")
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
		found, err := fetchOwnedPipeline(requestCtx, getClient, target, repoDID, id)
		cancelRequest()
		if err != nil {
			refreshErr = errors.Join(refreshErr, err)
			continue
		}
		session.observePipeline(pipelineItem(*found), repoDID, stringValue(repo.Value.Spindle))
	}
	return refreshErr
}

func pipelineHasActiveWorkflow(pipeline Pipeline) bool {
	for _, workflow := range pipeline.Workflows {
		if workflow.Status != "success" && workflow.Status != "failed" && workflow.Status != "cancelled" && workflow.Status != "skipped" {
			return true
		}
	}
	return false
}

func reportSpindleError(parentCtx, ctx context.Context, clipped bool, session *watchSession, err error) {
	if parentCtx.Err() != nil ||
		(clipped && errors.Is(ctx.Err(), context.DeadlineExceeded) && errors.Is(err, context.DeadlineExceeded)) {
		return
	}
	session.sourceStatus("spindle", "degraded", err)
}

func reportSpindlePartialScan(parentCtx context.Context, clipped bool, session *watchSession, refreshErr error) {
	if parentCtx.Err() == nil && !clipped {
		session.sourceStatus("spindle", "partial_scan", refreshErr)
	}
}

func (s *Service) scanPullPipelinePages(
	parentCtx, ctx context.Context,
	clipped bool,
	queryClient pipelineClient,
	repoDID, spindleHost string,
	refreshErr error,
	session *watchSession,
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
	for _, pipeline := range pipelineItems(page.Pipelines) {
		session.observePipeline(pipeline, repoDID, spindleHost)
	}
	cursor := session.PipelineCursor
	if cursor == "" {
		cursor = page.Cursor
	}
	seen := map[string]bool{}
	for count := 0; cursor != "" && count < maxPipelinePages; count++ {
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
		for _, pipeline := range pipelineItems(next.Pipelines) {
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
	sourceCtx, cancel, _ := watchSourceContextWithBudget(ctx)
	return sourceCtx, cancel
}

func watchSourceContextWithBudget(ctx context.Context) (context.Context, context.CancelFunc, bool) {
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

func (session *watchSession) observePipeline(pipeline Pipeline, repoDID, host string) {
	if pipeline.Repo != repoDID || pipeline.Trigger["$type"] != "org.tangled.event.pullRequest" || pipeline.Trigger["pull"] != session.PR || pipeline.ID == "" {
		return
	}
	previous, exists := session.Pipelines[pipeline.ID]
	if !exists {
		session.emit("pipeline.discovered", "spindle", map[string]any{"spindle": host, "pipeline": pipeline}, pipeline.CreatedAt, "")
	} else {
		oldWorkflows := map[string]PipelineWorkflow{}
		for _, workflow := range previous.Workflows {
			oldWorkflows[workflow.ID] = workflow
		}
		for _, workflow := range pipeline.Workflows {
			if !reflect.DeepEqual(oldWorkflows[workflow.ID], workflow) {
				session.emit("workflow.updated", "spindle", map[string]any{"pipelineId": pipeline.ID, "repo": repoDID, "spindle": host, "workflow": workflow, "previous": oldWorkflows[workflow.ID]}, "", "")
			}
		}
		before, after := previous, pipeline
		before.Workflows = nil
		after.Workflows = nil
		if !reflect.DeepEqual(before, after) {
			session.emit("pipeline.updated", "spindle", map[string]any{"spindle": host, "pipeline": pipeline}, "", "")
		}
	}
	session.Pipelines[pipeline.ID] = pipeline
}

func validWatchRecord(uri, collection string) bool {
	parsed, err := syntax.ParseATURI(uri)
	return err == nil && parsed.Collection().String() == collection && parsed.RecordKey().String() != ""
}
