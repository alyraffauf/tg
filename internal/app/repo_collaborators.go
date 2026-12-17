package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"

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

// AddCollaborator grants collaborator access on a repository owned by the
// active account. Collaborator grants are maintained directly by the Knot and
// are not attested on the owner's PDS.
func (s *Service) AddCollaborator(ctx context.Context, t Target, user string) (*CollaboratorChangeResult, error) {
	return s.changeCollaborator(ctx, t, user, true)
}

// RemoveCollaborator revokes collaborator access on a repository owned by the
// active account.
func (s *Service) RemoveCollaborator(ctx context.Context, t Target, user string) (*CollaboratorChangeResult, error) {
	return s.changeCollaborator(ctx, t, user, false)
}

func (s *Service) changeCollaborator(ctx context.Context, t Target, user string, add bool) (*CollaboratorChangeResult, error) {
	trimmed := strings.TrimPrefix(strings.TrimSpace(user), "@")
	if trimmed == "" {
		return nil, errors.New("collaborator handle or DID is required")
	}
	pds, actor, err := s.authenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := s.requireOwnedRepo(ctx, t, actor)
	if err != nil {
		return nil, err
	}
	subject, err := s.resolveCollaboratorSubject(ctx, trimmed)
	if err != nil {
		return nil, err
	}
	repoLabel := s.collaboratorRepoLabel(ctx, t, repo)
	if subject.DID == repo.OwnerDID {
		if add {
			return nil, fmt.Errorf("%s is already the owner of %s", subject.Handle, repoLabel)
		}
		return nil, fmt.Errorf("%s is the owner of %s and cannot be removed as a collaborator", subject.Handle, repoLabel)
	}
	if err = s.requireNative(ctx, repo); err != nil {
		return nil, err
	}
	repoDID := stringValue(repo.Value.RepoDid)
	uri := "at://" + repoDID + "/" + tangled.CollaboratorCollection + "/" + subject.DID
	if _, err = syntax.ParseATURI(uri); err != nil {
		return nil, fmt.Errorf("invalid collaborator record URI %q: %w", uri, err)
	}

	method := "com.atproto.repo.deleteRecord"
	action := "removed"
	input := map[string]any{
		"repo":       repoDID,
		"collection": tangled.CollaboratorCollection,
		"rkey":       subject.DID,
	}
	if add {
		method = "com.atproto.repo.createRecord"
		action = "added"
		input["record"] = map[string]any{
			"$type":     tangled.CollaboratorCollection,
			"createdAt": nowString(),
		}
	}

	token, err := pds.GetServiceAuth(ctx, repoDID, method)
	if err != nil {
		return nil, fmt.Errorf("authorize %s; renew OAuth grants with tg auth login if needed: %w", method, err)
	}
	if err = s.knot.New(repo.Value.Knot, token).Procedure(ctx, method, input, nil); err != nil {
		if !add && isCollaboratorRecordNotFound(err) {
			return nil, fmt.Errorf("%s is not a collaborator of %s: %w", subject.Handle, repoLabel, err)
		}
		if add {
			return nil, fmt.Errorf("add collaborator %s to %s: %w", subject.Handle, repoLabel, err)
		}
		return nil, fmt.Errorf("remove collaborator %s from %s: %w", subject.Handle, repoLabel, err)
	}
	return &CollaboratorChangeResult{
		Repo:    repoLabel,
		RepoDID: repoDID,
		Subject: subject,
		URI:     uri,
		Action:  action,
	}, nil
}

func (s *Service) resolveCollaboratorSubject(ctx context.Context, trimmed string) (Author, error) {
	if strings.HasPrefix(trimmed, "did:") {
		parsed, err := syntax.ParseDID(trimmed)
		if err != nil {
			return Author{}, fmt.Errorf("invalid collaborator DID %q: %w", trimmed, err)
		}
		did := parsed.String()
		if _, err = syntax.ParseRecordKey(did); err != nil {
			return Author{}, fmt.Errorf("collaborator DID %q cannot be used as a record key: %w", did, err)
		}
		return s.resolveAuthor(ctx, did), nil
	}
	handle, err := syntax.ParseHandle(trimmed)
	if err != nil || handle.IsInvalidHandle() {
		return Author{}, fmt.Errorf("invalid collaborator handle %q", trimmed)
	}
	normalized := handle.Normalize().String()
	ident, err := s.resolver.ResolveHandle(ctx, normalized)
	if err != nil {
		return Author{}, fmt.Errorf("resolve collaborator %q: %w", normalized, err)
	}
	if ident == nil {
		return Author{}, fmt.Errorf("resolve collaborator %q: empty identity", normalized)
	}
	did, err := syntax.ParseDID(ident.DID.String())
	if err != nil {
		return Author{}, fmt.Errorf("invalid collaborator DID %q: %w", ident.DID.String(), err)
	}
	didStr := did.String()
	if _, err = syntax.ParseRecordKey(didStr); err != nil {
		return Author{}, fmt.Errorf("collaborator DID %q cannot be used as a record key: %w", didStr, err)
	}
	resolvedHandle := normalized
	if !ident.Handle.IsInvalidHandle() && ident.Handle.String() != "" {
		resolvedHandle = ident.Handle.String()
	}
	return Author{DID: didStr, Handle: resolvedHandle}, nil
}

func (s *Service) collaboratorRepoLabel(ctx context.Context, t Target, repo *tangled.Repo) string {
	if t.Handle != "" && t.Repo != "" {
		return t.String()
	}
	if name := stringValue(repo.Value.Name); name != "" {
		return s.ownerHandle(ctx, repo.OwnerDID) + "/" + name
	}
	return stringValue(repo.Value.RepoDid)
}

func isCollaboratorRecordNotFound(err error) bool {
	var e *atclient.APIError
	if !errors.As(err, &e) {
		return false
	}
	return e.Name == "RecordNotFound" && (e.StatusCode == http.StatusBadRequest || e.StatusCode == http.StatusNotFound)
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
