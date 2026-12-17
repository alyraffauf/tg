package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/tangled"
)

func (s *Service) resolveRepoDirectViaKnot(ctx context.Context, t Target) (*tangled.Repo, error) {
	if t.RepoDID == "" {
		return nil, errors.New("direct knot mode (--via knot) requires a repository DID (did:plc:...)")
	}
	ident, err := s.resolver.ResolveDID(ctx, t.RepoDID)
	if err != nil {
		return nil, fmt.Errorf("resolve repository DID: %w", err)
	}
	endpoint, gitURL, err := resolveRepositoryEndpoints(ident, t.RepoDID)
	if err != nil {
		return nil, err
	}
	output, err := s.readDirectKnotRecord(ctx, endpoint.Authority, t.RepoDID, tangled.RepoCollection, "self")
	if err != nil {
		return nil, fmt.Errorf("read manifest from knot %q: %w", endpoint.Authority, err)
	}
	rawManifest, err := json.Marshal(output.Value)
	if err != nil {
		return nil, err
	}
	var manifest tangled.Manifest
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		return nil, fmt.Errorf("decode repository manifest: %w", err)
	}
	if _, err := syntax.ParseDID(manifest.Declaration.Owner); err != nil {
		return nil, fmt.Errorf("invalid repository owner: %w", err)
	}
	if manifest.Declaration.Name == "" {
		return nil, errors.New("repository manifest is missing declaration.name")
	}
	repoDID := t.RepoDID
	name := manifest.Declaration.Name
	cidStr := ""
	if output.CID != nil {
		cidStr = output.CID.String()
	}
	return &tangled.Repo{
		URI:            output.URI,
		CID:            cidStr,
		OwnerDID:       manifest.Declaration.Owner,
		Manifest:       manifest,
		RecordURL:      "https://" + endpoint.Authority,
		GitURL:         gitURL,
		DeclarationURI: "at://" + manifest.Declaration.Owner + "/" + tangled.DeclarationCollection + "/" + strings.ToLower(name),
		Value: tangled.RepoMetadata{
			Name:        &name,
			Knot:        endpoint.Authority,
			RepoDid:     &repoDID,
			Spindle:     manifest.Spindle,
			Description: manifest.Description,
			Website:     manifest.Website,
			Topics:      manifest.Topics,
			CreatedAt:   manifest.CreatedAt,
		},
	}, nil
}

func (s *Service) readDirectKnotRecord(ctx context.Context, host, repoDID, collection, rkey string) (*atproto.GetRecordOutput, error) {
	output, err := s.knot.NewPublic(host).GetRecord(ctx, repoDID, collection, rkey)
	if err == nil {
		return output, nil
	}
	if !tangled.IsNotFound(err) {
		return nil, err
	}
	authed, authErr := s.knotReaderForHost(ctx, host, repoDID, true, "com.atproto.repo.getRecord")
	if authErr != nil {
		return nil, err
	}
	return authed.GetRecord(ctx, repoDID, collection, rkey)
}

func (s *Service) readTicketRecordDirectViaKnot(ctx context.Context, repo *tangled.Repo, uri, rkey string) (*tangled.ListItem, tangled.Ticket, error) {
	repoDID := stringValue(repo.Value.RepoDid)
	found, err := s.readSocialRecord(ctx, repo, repoDID, tangled.IssueCollection, rkey)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	if found == nil || found.URI != uri {
		return nil, tangled.Ticket{}, errors.New("knot returned a different ticket URI")
	}
	raw, err := json.Marshal(found.Value)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	ticket, err := decodeAnyTicket(raw)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	cidStr := ""
	if found.CID != nil {
		cidStr = found.CID.String()
	}
	author := extractKnotEditor(raw)
	if verReader, verReaderErr := s.knotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "org.tangled.repo.listRecordVersions"); verReaderErr == nil {
		if versions, verErr := collectAllRecordVersions(ctx, verReader, found.URI); verErr == nil && len(versions) > 0 {
			if creator := versions[len(versions)-1].Editor; creator != "" {
				author = creator
			}
		}
	}
	item := &tangled.ListItem{
		URI:    found.URI,
		CID:    cidStr,
		Value:  raw,
		Author: author,
		State:  ticket.State,
	}
	return item, ticket, nil
}

func (s *Service) listTicketsDirectViaKnot(ctx context.Context, t Target, listOptions tangled.ListOpts, pull bool) (*tangled.List, error) {
	repo, err := s.resolveRepoDirectViaKnot(ctx, t)
	if err != nil {
		return nil, err
	}
	return s.listTicketsForKnotRepo(ctx, repo, listOptions, pull)
}

func (s *Service) listTicketsForKnotRepo(ctx context.Context, repo *tangled.Repo, listOptions tangled.ListOpts, pull bool) (*tangled.List, error) {
	repoDID := stringValue(repo.Value.RepoDid)
	reader, err := s.knotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "com.atproto.repo.listRecords")
	if err != nil {
		return nil, err
	}
	entries, err := collectMatchingKnotTickets(ctx, reader, repoDID, listOptions.State, pull)
	if err != nil {
		return nil, err
	}
	sortDirectKnotTickets(entries, listOptions.Order)
	items := make([]tangled.ListItem, 0, len(entries))
	for _, entry := range entries {
		items = append(items, entry.item)
		if listOptions.MaxItems > 0 && int64(len(items)) >= listOptions.MaxItems {
			break
		}
	}
	return &tangled.List{Items: items}, nil
}

type directTicketEntry struct {
	item      tangled.ListItem
	createdAt time.Time
	hasTime   bool
}

func collectMatchingKnotTickets(
	ctx context.Context,
	reader knotClient,
	repoDID, wantState string,
	pull bool,
) ([]directTicketEntry, error) {
	var entries []directTicketEntry
	seenCursors := make(map[string]bool)
	cursor := ""
	for range maxRecordHistoryPages {
		page, pageErr := reader.ListRecords(ctx, repoDID, tangled.IssueCollection, atproto.ListRecordsOpts{
			Limit:  100,
			Cursor: cursor,
		})
		if pageErr != nil {
			return nil, pageErr
		}
		for _, rec := range page.Records {
			if entry, ok := directKnotTicketItem(rec, wantState, pull); ok {
				entries = append(entries, entry)
			}
		}
		nextCursor, done, cursorErr := nextPaginationCursor(page.Cursor, len(page.Records), seenCursors, "knot ticket")
		if cursorErr != nil {
			return nil, cursorErr
		}
		if done {
			return entries, nil
		}
		cursor = nextCursor
	}
	return nil, fmt.Errorf("knot ticket list exceeded %d pages and could not be completely sorted", maxRecordHistoryPages)
}

func sortDirectKnotTickets(entries []directTicketEntry, order string) {
	asc := order == "asc"
	slices.SortStableFunc(entries, func(a, b directTicketEntry) int {
		if a.hasTime && b.hasTime {
			if c := a.createdAt.Compare(b.createdAt); c != 0 {
				if asc {
					return c
				}
				return -c
			}
		} else if a.hasTime != b.hasTime {
			if a.hasTime {
				return -1
			}
			return 1
		}
		if asc {
			return cmp.Compare(a.item.URI, b.item.URI)
		}
		return cmp.Compare(b.item.URI, a.item.URI)
	})
}

func directKnotTicketItem(rec atproto.RecordItem, wantState string, pull bool) (directTicketEntry, bool) {
	rawVal, err := json.Marshal(rec.Value)
	if err != nil {
		return directTicketEntry{}, false
	}
	ticket, err := decodeTicket(rawVal, pull)
	if err != nil {
		return directTicketEntry{}, false
	}
	state := ticket.State
	if pull && state == "completed" {
		state = "merged"
	}
	if wantState != "" && wantState != "all" && state != wantState {
		return directTicketEntry{}, false
	}
	parsedTime, timeErr := time.Parse(time.RFC3339Nano, ticket.CreatedAt)
	return directTicketEntry{
		item: tangled.ListItem{
			URI:    rec.URI,
			CID:    rec.CID,
			Value:  rawVal,
			Author: extractKnotEditor(rawVal),
			State:  state,
		},
		createdAt: parsedTime,
		hasTime:   timeErr == nil,
	}, true
}

func (s *Service) listKnotPatches(ctx context.Context, repo *tangled.Repo, ticketURI string) ([]tangled.Patch, error) {
	byTicket, err := s.listAllKnotPatches(ctx, repo)
	if err != nil {
		return nil, err
	}
	return byTicket[extractRKey(ticketURI)], nil
}

func (s *Service) listAllKnotPatches(ctx context.Context, repo *tangled.Repo) (map[string][]tangled.Patch, error) {
	repoDID := stringValue(repo.Value.RepoDid)
	reader, err := s.knotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "com.atproto.repo.listRecords")
	if err != nil {
		return nil, err
	}
	byTicket := make(map[string][]tangled.Patch)
	seenCursors := make(map[string]bool)
	cursor := ""
	for range maxRecordHistoryPages {
		page, pageErr := reader.ListRecords(ctx, repoDID, tangled.PatchCollection, atproto.ListRecordsOpts{
			Limit:  100,
			Cursor: cursor,
		})
		if pageErr != nil {
			return nil, pageErr
		}
		appendGroupedKnotPatches(byTicket, page.Records, repoDID)
		nextCursor, done, cursorErr := nextPaginationCursor(page.Cursor, len(page.Records), seenCursors, "knot patch")
		if cursorErr != nil {
			return nil, cursorErr
		}
		if done {
			for ticketKey := range byTicket {
				sortKnotPatches(byTicket[ticketKey])
			}
			return byTicket, nil
		}
		cursor = nextCursor
	}
	return nil, fmt.Errorf("knot patch list exceeded %d pages", maxRecordHistoryPages)
}

func appendGroupedKnotPatches(byTicket map[string][]tangled.Patch, records []atproto.RecordItem, repoDID string) {
	for _, rec := range records {
		rawVal, err := json.Marshal(rec.Value)
		if err != nil {
			continue
		}
		var patch tangled.Patch
		patch.URI = rec.URI
		patch.CID = rec.CID
		if err := json.Unmarshal(rawVal, &patch.Value); err != nil {
			continue
		}
		ticketKey, ok := knotPatchTicketKey(patch.Value.Ticket, repoDID)
		if !ok {
			continue
		}
		byTicket[ticketKey] = append(byTicket[ticketKey], patch)
	}
}

func knotPatchTicketKey(ticket, repoDID string) (string, bool) {
	if ticket == "" {
		return "", false
	}
	if strings.HasPrefix(ticket, "at://") {
		prefix := "at://" + repoDID + "/" + tangled.IssueCollection + "/"
		rkey, ok := strings.CutPrefix(ticket, prefix)
		return rkey, ok && rkey != "" && !strings.Contains(rkey, "/")
	}
	if strings.Contains(ticket, "/") {
		return "", false
	}
	return ticket, true
}

func sortKnotPatches(patches []tangled.Patch) {
	slices.SortStableFunc(patches, func(a, b tangled.Patch) int {
		ta, errA := time.Parse(time.RFC3339Nano, a.Value.CreatedAt)
		tb, errB := time.Parse(time.RFC3339Nano, b.Value.CreatedAt)
		if errA == nil && errB == nil {
			if c := ta.Compare(tb); c != 0 {
				return c
			}
		}
		return cmp.Compare(a.URI, b.URI)
	})
}

func nextPaginationCursor(cursor *string, recordCount int, seen map[string]bool, label string) (string, bool, error) {
	if cursor == nil || *cursor == "" || recordCount == 0 {
		return "", true, nil
	}
	next := *cursor
	if seen[next] {
		return "", false, fmt.Errorf("%s pagination repeated cursor %q", label, next)
	}
	seen[next] = true
	return next, false, nil
}

func extractKnotEditor(raw json.RawMessage) string {
	var envelope struct {
		Editor string `json:"x-tngl-editor"`
	}
	_ = json.Unmarshal(raw, &envelope)
	return envelope.Editor
}
