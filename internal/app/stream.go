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

// StreamOptions configures a live Jetstream event subscription.
type StreamOptions struct {
	Target      *Target
	Actors      []string
	Collections []string
	TicketRKey  string
	Since       string
	Limit       int
}

// StreamEvents subscribes to Jetstream and invokes onEvent for each matching
// event until ctx is canceled, Limit is reached, or onEvent returns an error.
func (s *Service) StreamEvents(ctx context.Context, opts StreamOptions, onEvent func(StreamEvent) error) error {
	if s.jetstream == nil {
		return errors.New("jetstream streaming is disabled; configure --jetstream")
	}
	if opts.Limit < 0 {
		return errors.New("stream limit must not be negative")
	}
	cursor, err := parseJetstreamSince(opts.Since)
	if err != nil {
		return err
	}

	subOpts, filter, err := s.prepareStreamSubscription(ctx, opts, cursor)
	if err != nil {
		return err
	}

	emitted := 0
	return s.jetstream.Subscribe(ctx, subOpts, func(raw tangled.JetstreamEvent) error {
		if filter != nil && !filter(raw) {
			return nil
		}
		event := toStreamEvent(raw)
		if err := onEvent(event); err != nil {
			return err
		}
		emitted++
		if opts.Limit > 0 && emitted >= opts.Limit {
			return tangled.ErrJetstreamStop
		}
		return nil
	})
}

func (s *Service) prepareStreamSubscription(
	ctx context.Context,
	opts StreamOptions,
	cursor int64,
) (tangled.JetstreamOptions, func(tangled.JetstreamEvent) bool, error) {
	actorDIDs, err := s.resolveStreamActors(ctx, opts.Actors)
	if err != nil {
		return tangled.JetstreamOptions{}, nil, err
	}

	var repoDID string
	if opts.Target != nil {
		repo, repoErr := s.resolveRepo(ctx, *opts.Target)
		if repoErr != nil {
			return tangled.JetstreamOptions{}, nil, repoErr
		}
		if repo.IsPrivate() {
			return tangled.JetstreamOptions{}, nil, errors.New("private repositories do not publish events to public Jetstream")
		}
		repoDID = stringValue(repo.Value.RepoDid)
		if repoDID == "" {
			return tangled.JetstreamOptions{}, nil, fmt.Errorf("repository %q has no DID", opts.Target.String())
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
		subOpts := buildTicketStreamSubscription(actorDIDs, opts.Collections, cursor)
		filter := func(event tangled.JetstreamEvent) bool {
			return matchesTicketStreamEvent(event, repoDID, ticketRKey, ticketURI)
		}
		return subOpts, filter, nil
	}

	dids := slices.Clone(actorDIDs)
	if repoDID != "" && !slices.Contains(dids, repoDID) {
		dids = append(dids, repoDID)
	}
	collections := normalizeStreamCollections(opts.Collections)
	if len(collections) == 0 && len(dids) == 0 {
		collections = []string{"org.tangled.*"}
	}
	return tangled.JetstreamOptions{
		Collections: collections,
		DIDs:        dids,
		Cursor:      cursor,
	}, nil, nil
}

func buildTicketStreamSubscription(
	actorDIDs, rawCollections []string,
	cursor int64,
) tangled.JetstreamOptions {
	collections := normalizeStreamCollections(rawCollections)
	if len(collections) == 0 {
		collections = slices.Clone(tangled.TicketStreamCollections)
	}
	// Do not pass repoDID in wantedDids for ticket streams: attestations live
	// on editor PDS DIDs, not the repository DID.
	return tangled.JetstreamOptions{
		Collections: collections,
		DIDs:        actorDIDs,
		Cursor:      cursor,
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

func normalizeStreamCollections(raw []string) []string {
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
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

func matchesTicketStreamEvent(event tangled.JetstreamEvent, repoDID, ticketRKey, ticketURI string) bool {
	if event.Kind != "commit" || event.Commit == nil {
		return false
	}
	if event.URI() == ticketURI {
		return true
	}
	if event.Commit.Operation == "delete" || len(event.Commit.Record) == 0 {
		return false
	}
	switch event.Commit.Collection {
	case tangled.PatchCollection:
		if event.DID != repoDID {
			return false
		}
		var patch struct {
			Ticket string `json:"ticket"`
		}
		if json.Unmarshal(event.Commit.Record, &patch) != nil {
			return false
		}
		return patch.Ticket == ticketRKey || patch.Ticket == ticketURI
	case tangled.FeedCommentCollection, tangled.FeedReactionCollection, tangled.AttestationCollection:
		var subjectHolder struct {
			Subject struct {
				URI string `json:"uri"`
			} `json:"subject"`
		}
		if json.Unmarshal(event.Commit.Record, &subjectHolder) != nil {
			return false
		}
		return subjectHolder.Subject.URI == ticketURI
	default:
		return false
	}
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
