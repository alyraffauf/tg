package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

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

func (s *Service) readTicketDirectViaKnot(ctx context.Context, repo *tangled.Repo, uri, rkey string, pull bool) (*tangled.ListItem, tangled.Ticket, error) {
	repoDID := stringValue(repo.Value.RepoDid)
	reader, err := s.knotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "com.atproto.repo.getRecord")
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	found, err := reader.GetRecord(ctx, repoDID, tangled.IssueCollection, rkey)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	if found.URI != uri {
		return nil, tangled.Ticket{}, errors.New("knot returned a different ticket URI")
	}
	raw, err := json.Marshal(found.Value)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	ticket, err := decodeTicket(raw, pull)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	cidStr := ""
	if found.CID != nil {
		cidStr = found.CID.String()
	}
	item := &tangled.ListItem{
		URI:    found.URI,
		CID:    cidStr,
		Value:  raw,
		Author: extractKnotEditor(raw),
		State:  ticket.State,
	}
	return item, ticket, nil
}

func (s *Service) listTicketsDirectViaKnot(ctx context.Context, t Target, listOptions tangled.ListOpts, pull bool) (*tangled.List, error) {
	repo, err := s.resolveRepoDirectViaKnot(ctx, t)
	if err != nil {
		return nil, err
	}
	repoDID := stringValue(repo.Value.RepoDid)
	reader, err := s.knotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "com.atproto.repo.listRecords")
	if err != nil {
		return nil, err
	}
	var items []tangled.ListItem
	seenCursors := make(map[string]bool)
	cursor := ""
	for range maxRecordHistoryPages {
		page, pageErr := reader.ListRecords(ctx, repoDID, tangled.IssueCollection, atproto.ListRecordsOpts{
			Limit:   100,
			Cursor:  cursor,
			Reverse: listOptions.Order == "asc",
		})
		if pageErr != nil {
			return nil, pageErr
		}
		var capped bool
		items, capped = appendDirectKnotTickets(items, page.Records, listOptions, pull)
		if capped {
			return &tangled.List{Items: items}, nil
		}
		nextCursor, done, cursorErr := nextPaginationCursor(page.Cursor, len(page.Records), seenCursors, "knot ticket")
		if cursorErr != nil {
			return nil, cursorErr
		}
		if done {
			break
		}
		cursor = nextCursor
	}
	if listOptions.Order == "asc" {
		slices.Reverse(items)
	}
	return &tangled.List{Items: items}, nil
}

func appendDirectKnotTickets(
	items []tangled.ListItem,
	records []atproto.RecordItem,
	listOptions tangled.ListOpts,
	pull bool,
) ([]tangled.ListItem, bool) {
	for _, rec := range records {
		item, ok := directKnotTicketItem(rec, listOptions.State, pull)
		if !ok {
			continue
		}
		items = append(items, item)
		if listOptions.MaxItems > 0 && int64(len(items)) >= listOptions.MaxItems {
			return items, true
		}
	}
	return items, false
}

func directKnotTicketItem(rec atproto.RecordItem, wantState string, pull bool) (tangled.ListItem, bool) {
	rawVal, err := json.Marshal(rec.Value)
	if err != nil {
		return tangled.ListItem{}, false
	}
	ticket, err := decodeTicket(rawVal, pull)
	if err != nil {
		return tangled.ListItem{}, false
	}
	if wantState != "" && wantState != "all" && ticket.State != wantState {
		return tangled.ListItem{}, false
	}
	return tangled.ListItem{
		URI:    rec.URI,
		CID:    rec.CID,
		Value:  rawVal,
		Author: extractKnotEditor(rawVal),
		State:  ticket.State,
	}, true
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
