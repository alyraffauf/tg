package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/tangled"
)

// ErrStreamTimeout is returned when StreamEvents exceeds StreamOptions.Timeout.
var ErrStreamTimeout = errors.New("stream timed out")

// StreamCollectionShorthand pairs a CLI collection shorthand with its ATProto NSID.
type StreamCollectionShorthand struct {
	Name       string
	Collection string
}

var streamCollectionShorthands = []StreamCollectionShorthand{
	{Name: "refs", Collection: tangled.RefsCollection},
	{Name: "ticket", Collection: tangled.IssueCollection},
	{Name: "comment", Collection: tangled.FeedCommentCollection},
	{Name: "reaction", Collection: tangled.FeedReactionCollection},
	{Name: "artifact", Collection: tangled.ArtifactCollection},
	{Name: "patch", Collection: tangled.PatchCollection},
}

// StreamCollectionShorthands returns the supported --collection shorthands in display order.
func StreamCollectionShorthands() []StreamCollectionShorthand {
	return slices.Clone(streamCollectionShorthands)
}

// StreamOptions configures a live Jetstream event subscription.
type StreamOptions struct {
	Target       *Target
	DetectTarget bool
	Actors       []string
	Collections  []string
	TicketRKey   string
	Since        string
	Limit        int
	Timeout      time.Duration
	NoReconnect  bool
}

// StreamEvents subscribes to Jetstream and invokes onEvent for each matching
// event until ctx is canceled, Timeout elapses, Limit is reached, or onEvent
// returns an error.
func (s *Service) StreamEvents(ctx context.Context, opts StreamOptions, onEvent func(StreamEvent) error) error {
	if s.jetstream == nil {
		return errors.New("jetstream streaming is disabled; configure --jetstream")
	}
	if opts.Limit < 0 {
		return errors.New("stream limit must not be negative")
	}
	if opts.Timeout < 0 {
		return errors.New("stream timeout must not be negative")
	}
	cursor, err := parseJetstreamSince(opts.Since)
	if err != nil {
		return err
	}
	collections, err := normalizeStreamCollections(opts.Collections)
	if err != nil {
		return err
	}

	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeoutCause(ctx, opts.Timeout, ErrStreamTimeout)
		defer cancel()
	}

	subOpts, filter, err := s.prepareStreamSubscription(ctx, opts, collections, cursor)
	if err != nil {
		return wrapStreamTimeout(ctx, opts.Timeout, err)
	}

	var dedup streamCursorDedup
	emitted := 0
	var callbackErr error
	err = s.jetstream.Subscribe(ctx, subOpts, func(raw tangled.JetstreamEvent) error {
		if dedup.isDuplicate(raw) {
			return nil
		}
		if filter != nil && !filter(raw) {
			return nil
		}
		event := toStreamEvent(raw)
		if cbErr := onEvent(event); cbErr != nil {
			callbackErr = cbErr
			return cbErr
		}
		emitted++
		if opts.Limit > 0 && emitted >= opts.Limit {
			return tangled.ErrJetstreamStop
		}
		return nil
	})
	if callbackErr != nil {
		return callbackErr
	}
	return wrapStreamTimeout(ctx, opts.Timeout, err)
}

func wrapStreamTimeout(ctx context.Context, timeout time.Duration, err error) error {
	if err == nil {
		return nil
	}
	if timeout > 0 && errors.Is(context.Cause(ctx), ErrStreamTimeout) &&
		(errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrStreamTimeout)) {
		return fmt.Errorf("%w after %s", ErrStreamTimeout, timeout)
	}
	return err
}

type streamCursorDedup struct {
	lastCursor int64
	seen       map[string]bool
}

func (d *streamCursorDedup) isDuplicate(raw tangled.JetstreamEvent) bool {
	if raw.TimeUS <= 0 {
		return false
	}
	fp := jetstreamEventFingerprint(raw)
	if raw.TimeUS > d.lastCursor {
		d.lastCursor = raw.TimeUS
		d.seen = map[string]bool{fp: true}
		return false
	}
	if raw.TimeUS < d.lastCursor {
		return false
	}
	if d.seen[fp] {
		return true
	}
	if d.seen == nil {
		d.seen = make(map[string]bool)
	}
	d.seen[fp] = true
	return false
}

func jetstreamEventFingerprint(raw tangled.JetstreamEvent) string {
	var b strings.Builder
	b.WriteString(raw.DID)
	b.WriteByte('\x00')
	b.WriteString(raw.Kind)
	if raw.Commit != nil {
		b.WriteByte('\x00')
		b.WriteString(raw.Commit.Operation)
		b.WriteByte('\x00')
		b.WriteString(raw.Commit.Collection)
		b.WriteByte('\x00')
		b.WriteString(raw.Commit.RKey)
		b.WriteByte('\x00')
		b.WriteString(raw.Commit.CID)
		b.WriteByte('\x00')
		b.WriteString(raw.Commit.Rev)
	}
	if raw.Identity != nil {
		b.WriteByte('\x00')
		b.WriteString(raw.Identity.Handle)
		b.WriteByte('\x00')
		b.WriteString(strconv.FormatInt(raw.Identity.Seq, 10))
	}
	if raw.Account != nil {
		b.WriteByte('\x00')
		b.WriteString(strconv.FormatBool(raw.Account.Active))
		b.WriteByte('\x00')
		b.WriteString(raw.Account.Status)
		b.WriteByte('\x00')
		b.WriteString(strconv.FormatInt(raw.Account.Seq, 10))
	}
	return b.String()
}

func (s *Service) prepareStreamSubscription(
	ctx context.Context,
	opts StreamOptions,
	collections []string,
	cursor int64,
) (tangled.JetstreamOptions, func(tangled.JetstreamEvent) bool, error) {
	actorDIDs, err := s.resolveStreamActors(ctx, opts.Actors)
	if err != nil {
		return tangled.JetstreamOptions{}, nil, err
	}

	var repoDID string
	if opts.Target != nil || opts.DetectTarget {
		var repoErr error
		repoDID, repoErr = s.resolveStreamRepoDID(ctx, opts.Target, opts.DetectTarget)
		if repoErr != nil {
			return tangled.JetstreamOptions{}, nil, repoErr
		}
	}

	ticketRKey := strings.TrimSpace(opts.TicketRKey)
	if ticketRKey != "" {
		if repoDID == "" {
			return tangled.JetstreamOptions{}, nil, errors.New("ticket stream requires a repository target")
		}
		if _, keyErr := syntax.ParseRecordKey(ticketRKey); keyErr != nil {
			return tangled.JetstreamOptions{}, nil, fmt.Errorf("invalid ticket record key %q: %w", ticketRKey, keyErr)
		}
		ticketURI := "at://" + repoDID + "/" + tangled.IssueCollection + "/" + ticketRKey
		subOpts := buildTicketStreamSubscription(actorDIDs, collections, cursor, opts.NoReconnect)
		matcher := s.newTicketStreamMatcher(ctx, repoDID, ticketRKey, ticketURI)
		return subOpts, matcher.match, nil
	}

	dids := slices.Clone(actorDIDs)
	if repoDID != "" && !slices.Contains(dids, repoDID) {
		dids = append(dids, repoDID)
	}
	if len(collections) == 0 && len(dids) == 0 {
		collections = []string{"org.tangled.*"}
	}
	return tangled.JetstreamOptions{
		Collections: collections,
		DIDs:        dids,
		Cursor:      cursor,
		NoReconnect: opts.NoReconnect,
	}, nil, nil
}

func (s *Service) resolveStreamRepoDID(ctx context.Context, target *Target, detectTarget bool) (string, error) {
	var resolvedTarget Target
	var repo *tangled.Repo
	var err error
	if target != nil {
		resolvedTarget = *target
		repo, err = s.resolveRepo(ctx, resolvedTarget)
	} else if detectTarget {
		resolvedTarget, repo, err = s.repoFromCWD(ctx)
		if err != nil && ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	if err != nil {
		return "", err
	}
	if repo.IsPrivate() {
		return "", errors.New("private repositories do not publish events to public Jetstream")
	}
	repoDID := stringValue(repo.Value.RepoDid)
	if repoDID == "" {
		return "", fmt.Errorf("repository %q has no DID", resolvedTarget.String())
	}
	return repoDID, nil
}

func buildTicketStreamSubscription(
	actorDIDs, collections []string,
	cursor int64,
	noReconnect bool,
) tangled.JetstreamOptions {
	if len(collections) == 0 {
		collections = slices.Clone(tangled.TicketStreamCollections)
	}
	// Do not pass repoDID in wantedDids for ticket streams: attestations live
	// on editor PDS DIDs, not the repository DID.
	return tangled.JetstreamOptions{
		Collections: collections,
		DIDs:        actorDIDs,
		Cursor:      cursor,
		NoReconnect: noReconnect,
	}
}

type ticketStreamMatcher struct {
	repoDID       string
	ticketRKey    string
	ticketURI     string
	knownSubjects map[string]bool
	knownRecords  map[string]bool
}

func (s *Service) newTicketStreamMatcher(ctx context.Context, repoDID, ticketRKey, ticketURI string) *ticketStreamMatcher {
	m := &ticketStreamMatcher{
		repoDID:       repoDID,
		ticketRKey:    ticketRKey,
		ticketURI:     ticketURI,
		knownSubjects: map[string]bool{ticketURI: true},
		knownRecords:  map[string]bool{ticketURI: true},
	}
	if s.appview == nil {
		return m
	}
	seedCtx, cancel := context.WithTimeout(ctx, s.requestTimeout())
	defer cancel()
	// Best-effort seed from existing patches and comments so patch-round comments
	// and deletions of pre-existing records match immediately.
	if patches, err := s.appview.ListPatches(seedCtx, ticketURI); err == nil {
		for _, patch := range patches {
			if patch.URI != "" {
				m.knownSubjects[patch.URI] = true
				m.knownRecords[patch.URI] = true
			}
		}
	}
	for subject := range slices.Values(mapKeys(m.knownSubjects)) {
		if comments, err := s.appview.ListComments(seedCtx, subject); err == nil {
			for _, comment := range comments {
				if comment.URI != "" {
					m.knownSubjects[comment.URI] = true
					m.knownRecords[comment.URI] = true
				}
			}
		}
	}
	return m
}

func mapKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

func (m *ticketStreamMatcher) match(event tangled.JetstreamEvent) bool {
	if event.Kind != "commit" || event.Commit == nil {
		return false
	}
	uri := event.URI()
	if uri == m.ticketURI {
		return true
	}
	if event.Commit.Operation == "delete" {
		if !m.knownRecords[uri] {
			return false
		}
		delete(m.knownRecords, uri)
		delete(m.knownSubjects, uri)
		return true
	}
	if len(event.Commit.Record) == 0 {
		return false
	}
	switch event.Commit.Collection {
	case tangled.PatchCollection:
		return m.matchPatch(event, uri)
	case tangled.FeedCommentCollection:
		if !m.matchesKnownSubject(event.Commit.Record) {
			return false
		}
		m.rememberRecord(uri, true)
		return true
	case tangled.FeedReactionCollection, tangled.AttestationCollection:
		if !m.matchesKnownSubject(event.Commit.Record) {
			return false
		}
		m.rememberRecord(uri, false)
		return true
	default:
		return false
	}
}

func (m *ticketStreamMatcher) matchPatch(event tangled.JetstreamEvent, uri string) bool {
	if event.DID != m.repoDID {
		return false
	}
	var patch struct {
		Ticket string `json:"ticket"`
	}
	if json.Unmarshal(event.Commit.Record, &patch) != nil {
		return false
	}
	if patch.Ticket != m.ticketRKey && patch.Ticket != m.ticketURI {
		return false
	}
	m.rememberRecord(uri, true)
	return true
}

func (m *ticketStreamMatcher) matchesKnownSubject(raw json.RawMessage) bool {
	var subjectHolder struct {
		Subject struct {
			URI string `json:"uri"`
		} `json:"subject"`
	}
	if json.Unmarshal(raw, &subjectHolder) != nil {
		return false
	}
	return m.knownSubjects[subjectHolder.Subject.URI]
}

func (m *ticketStreamMatcher) rememberRecord(uri string, isSubject bool) {
	if uri == "" {
		return
	}
	m.knownRecords[uri] = true
	if isSubject {
		m.knownSubjects[uri] = true
	}
}

func (s *Service) resolveStreamActors(ctx context.Context, raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(raw))
	dids := make([]string, 0, len(raw))
	for _, entry := range raw {
		trimmed := strings.TrimPrefix(strings.TrimSpace(entry), "@")
		if trimmed == "" {
			return nil, errors.New("actor handle or DID must not be empty")
		}
		var did string
		if strings.HasPrefix(trimmed, "did:") {
			parsed, err := syntax.ParseDID(trimmed)
			if err != nil {
				return nil, fmt.Errorf("invalid actor DID %q: %w", trimmed, err)
			}
			did = parsed.String()
		} else {
			ident, err := s.resolver.ResolveHandle(ctx, trimmed)
			if err != nil {
				return nil, fmt.Errorf("resolve actor %q: %w", trimmed, err)
			}
			did = ident.DID.String()
		}
		if !seen[did] {
			seen[did] = true
			dids = append(dids, did)
		}
	}
	return dids, nil
}

func normalizeStreamCollections(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		for part := range strings.SplitSeq(entry, ",") {
			resolved, err := resolveStreamCollection(part)
			if err != nil {
				return nil, err
			}
			if !seen[resolved] {
				seen[resolved] = true
				out = append(out, resolved)
			}
		}
	}
	return out, nil
}

func resolveStreamCollection(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("collection filter must not be empty")
	}
	lower := strings.ToLower(trimmed)
	for _, shorthand := range streamCollectionShorthands {
		if shorthand.Name == lower {
			return shorthand.Collection, nil
		}
	}
	if tangled.IsValidJetstreamCollection(trimmed) {
		return trimmed, nil
	}
	return "", fmt.Errorf("invalid collection filter %q (valid: refs, ticket, comment, reaction, artifact, patch, NSID, or prefix.*)", trimmed)
}

func parseJetstreamSince(raw string) (int64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	if cursor, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		if cursor < 0 {
			return 0, errors.New("stream --since cursor must not be negative")
		}
		return cursor, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		return 0, fmt.Errorf("invalid --since value %q: expected RFC3339 timestamp or Unix microsecond cursor", raw)
	}
	micro := parsed.UnixMicro()
	if micro < 0 {
		return 0, errors.New("stream --since timestamp must not precede Unix epoch")
	}
	return micro, nil
}

func toStreamEvent(raw tangled.JetstreamEvent) StreamEvent {
	event := StreamEvent{
		Cursor: raw.TimeUS,
		Time:   raw.OccurredAt(),
		DID:    raw.DID,
		Kind:   raw.Kind,
	}
	if raw.Commit != nil {
		event.Operation = raw.Commit.Operation
		event.Collection = raw.Commit.Collection
		event.RKey = raw.Commit.RKey
		event.URI = raw.URI()
		event.CID = raw.Commit.CID
		if len(raw.Commit.Record) > 0 {
			event.Record = raw.Commit.Record
		}
	}
	if raw.Identity != nil {
		event.Handle = raw.Identity.Handle
	}
	if raw.Account != nil {
		active := raw.Account.Active
		event.Active = &active
		event.Status = raw.Account.Status
	}
	return event
}
