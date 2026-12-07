package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/tangled"
	"github.com/bluesky-social/indigo/atproto/syntax"
)

// WatchPullBatch journals observations before returning a bounded delivery batch.
// Sessions collect only while called. They are not background subscriptions.
func (s *Service) WatchPullBatch(ctx context.Context, input PullWatchInput) (*PullWatchResult, error) {
	if input.Timeout <= 0 || input.Timeout > time.Minute {
		return nil, fmt.Errorf("watch timeout must be greater than zero and at most one minute")
	}
	if input.Interval < time.Second {
		return nil, fmt.Errorf("watch interval must be at least one second")
	}
	if input.MaxEvents < 1 || input.MaxEvents > 10000 || input.MaxBytes < 1 || input.MaxBytes > watchSessionBytes {
		return nil, fmt.Errorf("watch limits must be 1–10000 events and 1–16777216 bytes")
	}
	ctx, cancelWatch := context.WithTimeout(ctx, input.Timeout)
	defer cancelWatch()
	if _, err := syntax.ParseRecordKey(input.Rkey); err != nil {
		return nil, err
	}
	dir, err := s.watchDir()
	if err != nil {
		return nil, err
	}
	// Bind replay to caller-supplied configuration without an online lookup.
	// Resumed collection uses the repository endpoints pinned at creation.
	scope := s.watchScope + "\n" + s.fosterKnot + "\n" + input.Target.String() + "\n" + input.Target.RepoDID
	var repo *tangled.Repo
	uri := ""
	if input.Cursor == "" {
		repo, err = s.resolveRepo(ctx, input.Target)
		if err != nil {
			return nil, err
		}
		if _, _, err := s.readTicket(ctx, repo, input.Rkey, true); err != nil {
			return nil, err
		}
		uri = "at://" + stringValue(repo.Value.RepoDid) + "/" + tangled.IssueCollection + "/" + input.Rkey
	}
	session, sequence, lock, err := openWatchSession(dir, input.Cursor, uri, scope)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if extractRKey(session.PR) != input.Rkey {
		return nil, fmt.Errorf("cursor_mismatch")
	}
	if repo != nil {
		session.Repository = repo.Value
		session.Private = repo.IsPrivate()
		if session.Private {
			viewerDID, err := s.sessions.CurrentDID(ctx)
			if err != nil {
				return nil, err
			}
			session.ViewerDID = viewerDID
		}
	} else {
		repo = &tangled.Repo{Value: session.Repository}
		if session.Private {
			repo.Manifest.Visibility = "private"
		}
	}
	if stringValue(repo.Value.RepoDid) == "" {
		return nil, fmt.Errorf("cursor_mismatch: repository metadata missing; start a new session")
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
	if sequence < len(session.Events) {
		return session.batch(sequence, input), nil
	}
	for {
		if delay := session.NextPollAt.Sub(s.watchTime()); delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				result := session.batch(sequence, input)
				result.StopReason = "timeout"
				return result, nil
			case <-timer.C:
			}
		}
		if ctx.Err() != nil {
			result := session.batch(sequence, input)
			result.StopReason = "timeout"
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

func (s *Service) watchTime() time.Time {
	if s.watchNow != nil {
		return s.watchNow()
	}
	return time.Now()
}

func (session *watchSession) emit(kind, source string, data any, occurredAt, actor string) {
	// Payloads are typed structs or already-validated JSON from a source decoder.
	raw, _ := json.Marshal(data)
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
		raw, _ := json.Marshal(event)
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
	raw, _ := json.Marshal(value)
	session.Records[uri] = watchRecord{Kind: kind, Value: raw}
	session.emit(kind+".discovered", "bobbin", pullRecordEvent{URI: uri, CID: cid, Value: raw}, "", "")
}

func (s *Service) observePull(ctx context.Context, target Target, repo *tangled.Repo, rkey string, session *watchSession) error {
	initial := !session.Initialized
	if initial {
		item, ticket, err := s.readTicket(ctx, repo, rkey, true)
		if err != nil {
			return err
		}
		session.emit("snapshot", "watch", map[string]any{"uri": session.PR, "history": "known record versions after baseline", "ci": "observed transitions", "collection": "only while watcher is running", "author": item.Author}, "", "")
		session.discover("ticket", item.URI, item.CID, ticket)
		session.sourceStatus("ticket", "current", nil)
	} else {
		ticketCtx, cancelTicket := watchSourceContext(ctx)
		item, ticket, err := s.readTicket(ticketCtx, repo, rkey, true)
		cancelTicket()
		session.sourceStatus("ticket", "current", err)
		if err == nil {
			// The appview is still useful on older knots without record history. This
			// event claims observation, not a complete revision or deletion history.
			current := session.Records[item.URI]
			if !current.HistoryReady {
				session.observeRecord("ticket", item.URI, ticket)
			}
		}
	}
	roundCtx, cancelRounds := watchSourceContext(ctx)
	patches, err := s.appview.ListPatches(roundCtx, session.PR)
	cancelRounds()
	roundErr := err
	if err == nil {
		for _, patch := range patches {
			if patch.Value.Ticket != rkey || !validWatchRecord(patch.URI, "org.tangled.review.patch") || extractDID(patch.URI) != stringValue(repo.Value.RepoDid) {
				roundErr = errors.Join(roundErr, fmt.Errorf("patch belongs to a different ticket"))
				continue
			}
			session.discover("round", patch.URI, patch.CID, patch.Value)
			current := session.Records[patch.URI]
			if !current.HistoryReady {
				session.observeRecord("round", patch.URI, patch.Value)
			}
		}
	}
	session.sourceStatus("rounds", "current", roundErr)
	subjects := []string{session.PR}
	for uri, record := range session.Records {
		if record.Kind == "round" {
			subjects = append(subjects, uri)
		}
	}
	slices.Sort(subjects)
	commentCtx, cancelComments := watchSourceContext(ctx)
	var commentErr error
	commentComplete := true
	if session.CommentCursors == nil {
		session.CommentCursors = map[string]string{}
	}
	for offset := 0; offset < len(subjects); offset++ {
		index := (session.CommentsNext + offset) % len(subjects)
		subject := subjects[index]
		if commentCtx.Err() != nil {
			session.CommentsNext = index
			commentComplete = false
			break
		}
		page, err := s.appview.ListCommentsPage(commentCtx, subject, session.CommentCursors[subject])
		if err != nil {
			if commentCtx.Err() != nil {
				session.CommentsNext = index
				commentComplete = false
				break
			}
			commentErr = errors.Join(commentErr, err)
			continue
		}
		if page == nil {
			commentErr = errors.Join(commentErr, fmt.Errorf("empty comment page"))
			continue
		}
		if page.Cursor != "" && page.Cursor == session.CommentCursors[subject] {
			commentErr = errors.Join(commentErr, fmt.Errorf("comment pagination repeated cursor"))
			session.CommentCursors[subject] = ""
			continue
		}
		session.CommentCursors[subject] = page.Cursor
		if page.Cursor != "" {
			commentComplete = false
		}
		for _, comment := range page.Items {
			if comment.Subject.URI != subject || !validWatchRecord(comment.URI, tangled.FeedCommentCollection) {
				commentErr = errors.Join(commentErr, fmt.Errorf("comment belongs to a different subject"))
				continue
			}
			session.discover("comment", comment.URI, comment.CID, comment)
			current := session.Records[comment.URI]
			if !current.HistoryReady {
				session.observeRecord("comment", comment.URI, comment)
			}
		}
	}
	cancelComments()
	commentStatus := "current"
	if !commentComplete {
		commentStatus = "partial_scan"
	}
	session.sourceStatus("comments", commentStatus, commentErr)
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
	historyComplete := true
	versionsClient, historyErr := s.knotReaderForHost(historyCtx, historyHost, repoDID, repo.IsPrivate(), "org.tangled.repo.listRecordVersions")
	blocksClient := versionsClient
	if historyErr == nil && repo.IsPrivate() {
		blocksClient, historyErr = s.knotReaderForHost(historyCtx, historyHost, repoDID, true, "com.atproto.sync.getBlocks")
	}
	for offset := 0; offset < len(uris); offset++ {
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
	cancelHistory()
	historyStatus := "record_versions"
	if !historyComplete {
		historyStatus = "partial_scan"
	}
	session.sourceStatus("history", historyStatus, nil)
	spindleCtx, cancelSpindle := watchSourceContext(ctx)
	s.observePullPipelines(spindleCtx, target, repo, session)
	cancelSpindle()
	if initial {
		session.Initialized = true
		session.emit("snapshot.complete", "watch", session.Coverage, "", "")
	}
	return nil
}

func (session *watchSession) observeRecord(kind, uri string, value any) {
	record := session.Records[uri]
	raw, _ := json.Marshal(value)
	if jsonEqual(record.Value, raw) {
		return
	}
	session.emit(kind+".observed", "bobbin", pullRecordEvent{URI: uri, Value: raw, Previous: record.Value, ChangedFields: changedJSONFields(record.Value, raw)}, "", "")
	record.Value = raw
	session.Records[uri] = record
}

func (s *Service) verifyPrivateWatchAccess(ctx context.Context, session *watchSession, repoDID string) error {
	viewerDID, err := s.sessions.CurrentDID(ctx)
	if err != nil {
		return fmt.Errorf("cursor_mismatch: sign in to resume a private watch session: %w", err)
	}
	if session.ViewerDID != "" && viewerDID != session.ViewerDID {
		return fmt.Errorf("cursor_mismatch: private watch session belongs to another account")
	}
	if _, err := s.appview.GetRepoByDID(ctx, repoDID); err != nil {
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
	scan := record.Scan
	changes := map[string]bool{}
	for _, version := range scan.Versions {
		changes[version.ChangeID] = true
	}
	for !scan.Ready {
		if scan.Pages >= 100 {
			return fmt.Errorf("history exceeds 100 pages")
		}
		result, err := listVersions(ctx, uri, scan.Cursor)
		if err != nil {
			return err
		}
		if result == nil || result.URI != uri {
			return fmt.Errorf("invalid history response")
		}
		found := false
		for _, version := range result.Versions {
			if version.ChangeID == "" {
				return fmt.Errorf("history has no change identity")
			}
			if version.ChangeID == record.ChangeID {
				found = true
				break
			}
			if !changes[version.ChangeID] {
				scan.Versions = append(scan.Versions, version)
				changes[version.ChangeID] = true
			}
		}
		scan.Pages++
		if scan.Baseline || found || result.Cursor == "" {
			if !scan.Baseline && !found && record.ChangeID != "" {
				record.Scan = nil
				return fmt.Errorf("history checkpoint missing; refusing to skip revisions")
			}
			if scan.Baseline && len(scan.Versions) > 0 {
				scan.Versions = scan.Versions[:1]
			} else {
				slices.Reverse(scan.Versions)
			}
			scan.Ready = true
			break
		}
		if slices.Contains(scan.SeenCursors, result.Cursor) {
			return fmt.Errorf("history pagination repeated cursor")
		}
		scan.SeenCursors = append(scan.SeenCursors, result.Cursor)
		scan.Cursor = result.Cursor
	}
	for len(scan.Versions) > 0 {
		version := scan.Versions[0]
		value := json.RawMessage("null")
		if version.CID != "" {
			raw, err := getVersion(ctx, uri, version.CID)
			if err != nil {
				return err
			}
			value = raw
		}
		kind := record.Kind + ".updated"
		if version.CID == "" {
			kind = record.Kind + ".deleted"
		}
		if scan.Baseline {
			kind = record.Kind + ".baseline"
		}
		session.emit(kind, "knot", pullRecordEvent{URI: uri, CID: version.CID, ChangeID: version.ChangeID, Value: value, Previous: record.Value, ChangedFields: changedJSONFields(record.Value, value)}, version.CreatedAt, version.Editor)
		record.Value = value
		record.ChangeID = version.ChangeID
		record.HistoryReady = true
		scan.Versions = scan.Versions[1:]
	}
	record.Scan = nil
	return nil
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
	if stringValue(repo.Value.Spindle) == "" {
		session.sourceStatus("spindle", "unconfigured", nil)
		return
	}
	host, repoDID, err := s.pipelineRepoTarget(ctx, target, repo)
	if err != nil {
		session.sourceStatus("spindle", "degraded", err)
		return
	}
	queryClient, err := s.pipelineReadClientForRepo(ctx, repo, host, repoDID, "org.tangled.ci.queryPipelines")
	if err != nil {
		session.sourceStatus("spindle", "degraded", err)
		return
	}
	getClient := queryClient
	getClientResolved := !repo.IsPrivate()
	// Full paginated discovery also refreshes old rounds and terminal runs. An
	// incomplete scan is retried; absence never means deletion.
	ids := make([]string, 0, len(session.Pipelines))
	for id := range session.Pipelines {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	refreshCtx, cancelRefresh := watchSourceContext(ctx)
	var refreshErr error
	start := session.PipelineNext
	for offset := 0; offset < len(ids); offset++ {
		index := (start + offset) % len(ids)
		if refreshCtx.Err() != nil {
			break
		}
		id := ids[index]
		session.PipelineNext = (index + 1) % len(ids)
		previous := session.Pipelines[id]
		active := false
		for _, workflow := range previous.Workflows {
			if workflow.Status != "success" && workflow.Status != "failed" && workflow.Status != "cancelled" && workflow.Status != "skipped" {
				active = true
				break
			}
		}
		if !active {
			continue
		}
		if !getClientResolved {
			getClientResolved = true
			if client, err := s.pipelineReadClientForRepo(refreshCtx, repo, host, repoDID, "org.tangled.ci.getPipeline"); err != nil {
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
	cancelRefresh()
	// Always inspect the newest page, then continue any older discovery scan.
	page, err := queryClient.QueryPipelines(ctx, repoDID, "", "org.tangled.event.pullRequest")
	if err != nil {
		session.sourceStatus("spindle", "degraded", errors.Join(refreshErr, err))
		return
	}
	if page == nil {
		session.sourceStatus("spindle", "degraded", fmt.Errorf("empty pipeline page"))
		return
	}
	for _, pipeline := range pipelineItems(page.Pipelines) {
		session.observePipeline(pipeline, repoDID, stringValue(repo.Value.Spindle))
	}
	cursor := session.PipelineCursor
	if cursor == "" {
		cursor = page.Cursor
	}
	seen := map[string]bool{}
	for count := 0; cursor != "" && count < maxPipelinePages; count++ {
		session.PipelineCursor = cursor
		if ctx.Err() != nil {
			session.sourceStatus("spindle", "partial_scan", refreshErr)
			return
		}
		if seen[cursor] {
			session.sourceStatus("spindle", "degraded", fmt.Errorf("pipeline pagination repeated cursor"))
			return
		}
		seen[cursor] = true
		next, err := queryClient.QueryPipelines(ctx, repoDID, cursor, "org.tangled.event.pullRequest")
		if err != nil {
			session.sourceStatus("spindle", "degraded", errors.Join(refreshErr, err))
			return
		}
		if next == nil {
			session.sourceStatus("spindle", "degraded", fmt.Errorf("empty pipeline page"))
			return
		}
		for _, pipeline := range pipelineItems(next.Pipelines) {
			session.observePipeline(pipeline, repoDID, stringValue(repo.Value.Spindle))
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
	budget := 5 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)/4)
	}
	return context.WithTimeout(ctx, budget)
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
