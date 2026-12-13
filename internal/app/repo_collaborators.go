package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/tangled"
)

// ListCollaborators lists the collaborator grants on a repository.
func (s *Service) ListCollaborators(ctx context.Context, t Target) (*CollaboratorListResult, error) {
	if s.readVia == "knot" {
		return s.listCollaboratorsDirectViaKnot(ctx, t)
	}
	repoDID, err := s.repoDID(ctx, t)
	if err != nil {
		return nil, err
	}
	list, err := s.appview.ListCollaborators(ctx, repoDID)
	if err != nil {
		return nil, fmt.Errorf("list collaborators for %q: %w", t.String(), err)
	}
	items := make([]Collaborator, 0, len(list.Items))
	for _, entry := range list.Items {
		items = append(items, Collaborator{
			Subject:        s.resolveAuthor(ctx, entry.Subject),
			AddedBy:        s.resolveAuthor(ctx, entry.AddedBy),
			CreatedAt:      entry.CreatedAt,
			VerifiedAt:     entry.VerifiedAt,
			EffectiveSince: entry.EffectiveSince,
		})
	}
	return &CollaboratorListResult{
		Items:    items,
		Total:    list.Total,
		Warnings: recordWarnings(list.Warnings),
	}, nil
}

func (s *Service) listCollaboratorsDirectViaKnot(ctx context.Context, t Target) (*CollaboratorListResult, error) {
	repo, err := s.resolveRepoDirectViaKnot(ctx, t)
	if err != nil {
		return nil, err
	}
	repoDID := stringValue(repo.Value.RepoDid)
	reader, err := s.knotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "com.atproto.repo.listRecords")
	if err != nil {
		return nil, err
	}
	items := []Collaborator{}
	seenCursors := make(map[string]bool)
	cursor := ""
	for range maxRecordHistoryPages {
		page, pageErr := reader.ListRecords(ctx, repoDID, tangled.CollaboratorCollection, atproto.ListRecordsOpts{
			Limit:  100,
			Cursor: cursor,
		})
		if pageErr != nil {
			return nil, fmt.Errorf("list collaborators for %q: %w", t.String(), pageErr)
		}
		for _, rec := range page.Records {
			subjectDID, addedByDID, createdAt := decodeKnotCollaborator(rec)
			if subjectDID == "" {
				continue
			}
			items = append(items, Collaborator{
				Subject:   s.resolveAuthor(ctx, subjectDID),
				AddedBy:   s.resolveAuthor(ctx, addedByDID),
				CreatedAt: createdAt,
			})
		}
		nextCursor, done, cursorErr := nextPaginationCursor(page.Cursor, len(page.Records), seenCursors, "knot collaborator")
		if cursorErr != nil {
			return nil, cursorErr
		}
		if done {
			total := int64(len(items))
			return &CollaboratorListResult{Items: items, Total: &total}, nil
		}
		cursor = nextCursor
	}
	return nil, fmt.Errorf("knot collaborator list exceeded %d pages", maxRecordHistoryPages)
}

func decodeKnotCollaborator(rec atproto.RecordItem) (subjectDID, addedByDID, createdAt string) {
	raw, err := json.Marshal(rec.Value)
	if err == nil {
		var payload struct {
			Subject   string `json:"subject"`
			AddedBy   string `json:"addedBy"`
			Editor    string `json:"x-tngl-editor"`
			CreatedAt string `json:"createdAt"`
		}
		if json.Unmarshal(raw, &payload) == nil {
			subjectDID = payload.Subject
			addedByDID = payload.AddedBy
			if addedByDID == "" {
				addedByDID = payload.Editor
			}
			createdAt = payload.CreatedAt
		}
	}
	if subjectDID == "" {
		if idx := strings.LastIndex(rec.URI, "/"); idx >= 0 {
			subjectDID = rec.URI[idx+1:]
		}
	}
	return subjectDID, addedByDID, createdAt
}
