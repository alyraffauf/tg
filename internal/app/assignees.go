package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/tangled"
)

const assignDisplayLookupTimeout = 2 * time.Second

// AssigneeEditInput configures assignee changes on an issue or pull request.
// Entries in Add and Remove may be handles (with or without leading "@"),
// DIDs, or "me" (the active authenticated account).
type AssigneeEditInput struct {
	Add    []string
	Remove []string
	Clear  bool
}

func (input AssigneeEditInput) isEmpty() bool {
	return !input.Clear && len(input.Add) == 0 && len(input.Remove) == 0
}

// AssignTicketInput configures assigning, unassigning, or clearing assignees
// on an issue or pull request.
type AssignTicketInput struct {
	Target      Target
	Rkey        string
	Assignees   AssigneeEditInput
	ExpectedCID string
}

var (
	// ErrInvalidAssignee means an assignee selector is empty or not a valid DID.
	ErrInvalidAssignee = errors.New("invalid assignee")
	// ErrConflictingAssigneeFlags means an edit combines --clear with --remove.
	ErrConflictingAssigneeFlags = errors.New("cannot combine --clear with --remove")
)

// AssignIssue assigns, unassigns, or clears assignees on an issue.
func (s *Service) AssignIssue(ctx context.Context, input AssignTicketInput) (*AssignResult, error) {
	return s.assignTicket(ctx, input, false)
}

// AssignPull assigns, unassigns, or clears assignees on a pull request.
func (s *Service) AssignPull(ctx context.Context, input AssignTicketInput) (*AssignResult, error) {
	return s.assignTicket(ctx, input, true)
}

func (s *Service) assignTicket(ctx context.Context, input AssignTicketInput, pull bool) (*AssignResult, error) {
	if input.Assignees.isEmpty() {
		return nil, errors.New("provide at least one assignee, --remove, or --clear")
	}
	if input.Assignees.Clear && len(input.Assignees.Remove) > 0 {
		return nil, ErrConflictingAssigneeFlags
	}
	addDIDs, removeDIDs, knownHandles, err := s.resolveAssigneeEdit(ctx, input.Assignees)
	if err != nil {
		return nil, err
	}
	repo, err := s.resolveNativeSocialRepo(ctx, input.Target)
	if err != nil {
		return nil, err
	}
	record, swapCID, err := s.loadTicketRecordForMutation(ctx, repo, input.Rkey, input.ExpectedCID, pull)
	if err != nil {
		return nil, err
	}
	finalDIDs, changed := applyAssigneeEdit(record, input.Assignees.Clear, addDIDs, removeDIDs)
	if !changed {
		uri := "at://" + stringValue(repo.Value.RepoDid) + "/" + tangled.IssueCollection + "/" + input.Rkey
		return &AssignResult{
			Rkey:      input.Rkey,
			URI:       uri,
			CID:       swapCID,
			Assignees: s.resolveAuthorsBounded(ctx, finalDIDs, knownHandles),
		}, nil
	}
	if legacyTitle, ok := record["title"].(string); ok {
		record["title"] = tangled.Markdown{Type: "org.tangled.markup.markdown#inline", Text: legacyTitle}
	}
	normalizeTicketLabelTokens(record)
	receipt, warnings, err := s.socialProcedure(ctx, repo, "com.atproto.repo.putRecord", map[string]any{
		"collection": tangled.IssueCollection,
		"rkey":       input.Rkey,
		"swapRecord": swapCID,
		"record":     record,
	})
	if err != nil {
		return nil, err
	}
	return &AssignResult{
		Rkey:      input.Rkey,
		URI:       receipt.URI,
		CID:       receipt.CID,
		Assignees: s.resolveAuthorsBounded(ctx, finalDIDs, knownHandles),
		Warnings:  warnings,
	}, nil
}

func (s *Service) resolveAssigneeEdit(ctx context.Context, input AssigneeEditInput) (addDIDs, removeDIDs []string, knownHandles map[string]string, err error) {
	var selfDID string
	knownHandles = make(map[string]string)
	addDIDs, err = s.resolveAssigneesWithSelf(ctx, input.Add, &selfDID, knownHandles)
	if err != nil {
		return nil, nil, nil, err
	}
	removeDIDs, err = s.resolveAssigneesWithSelf(ctx, input.Remove, &selfDID, knownHandles)
	if err != nil {
		return nil, nil, nil, err
	}
	return addDIDs, removeDIDs, knownHandles, nil
}

func (s *Service) resolveAssignees(ctx context.Context, raw []string) ([]string, error) {
	var selfDID string
	return s.resolveAssigneesWithSelf(ctx, raw, &selfDID, nil)
}

func (s *Service) resolveAssigneesWithSelf(ctx context.Context, raw []string, selfDID *string, knownHandles map[string]string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	resolved := make([]string, 0, len(raw))
	for _, item := range raw {
		did, handle, err := s.resolveAssignee(ctx, item, selfDID)
		if err != nil {
			return nil, err
		}
		if knownHandles != nil && handle != "" {
			knownHandles[did] = handle
		}
		if !slices.Contains(resolved, did) {
			resolved = append(resolved, did)
		}
	}
	return resolved, nil
}

func (s *Service) resolveAssignee(ctx context.Context, raw string, selfDID *string) (did, handle string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", fmt.Errorf("%w: specify a handle, DID, or \"me\"", ErrInvalidAssignee)
	}
	if trimmed == "me" {
		if *selfDID == "" {
			current, currentErr := s.sessions.CurrentDID(ctx)
			if currentErr != nil {
				return "", "", currentErr
			}
			if _, parseErr := syntax.ParseDID(current); parseErr != nil {
				return "", "", fmt.Errorf("%w %q: %w", ErrInvalidAssignee, current, parseErr)
			}
			*selfDID = current
		}
		return *selfDID, "", nil
	}
	if strings.HasPrefix(trimmed, "did:") {
		if _, parseErr := syntax.ParseDID(trimmed); parseErr != nil {
			return "", "", fmt.Errorf("%w %q: %w", ErrInvalidAssignee, trimmed, parseErr)
		}
		return trimmed, "", nil
	}
	cleanHandle := strings.TrimPrefix(trimmed, "@")
	if cleanHandle == "" {
		return "", "", fmt.Errorf("%w %q: specify a handle, DID, or \"me\"", ErrInvalidAssignee, raw)
	}
	ident, err := s.resolver.ResolveHandle(ctx, cleanHandle)
	if err != nil {
		return "", "", fmt.Errorf("resolve assignee %q: %w", trimmed, err)
	}
	resolvedHandle := ""
	if !ident.Handle.IsInvalidHandle() {
		resolvedHandle = ident.Handle.String()
	}
	return ident.DID.String(), resolvedHandle, nil
}

// applyAssigneeEdit updates a raw ticket record's assignees in place.
// Additions are applied before removals (matching Tangled 0.1.0), duplicates
// are collapsed preserving order, and the field is omitted when empty. It
// reports the resulting DID list and whether the stored value changed.
func applyAssigneeEdit(record map[string]any, clearAssignees bool, addDIDs, removeDIDs []string) ([]string, bool) {
	existing, hadNonString := existingAssigneeDIDs(record["assignees"])

	var updated []string
	if clearAssignees {
		updated = append([]string(nil), addDIDs...)
	} else {
		updated = make([]string, 0, len(existing)+len(addDIDs))
		for _, did := range existing {
			if slices.Contains(removeDIDs, did) || slices.Contains(updated, did) {
				continue
			}
			updated = append(updated, did)
		}
		for _, did := range addDIDs {
			if slices.Contains(removeDIDs, did) || slices.Contains(updated, did) {
				continue
			}
			updated = append(updated, did)
		}
	}
	changed := hadNonString || !slices.Equal(existing, updated)

	if len(updated) == 0 {
		delete(record, "assignees")
	} else {
		stored := make([]any, len(updated))
		for i, did := range updated {
			stored[i] = did
		}
		record["assignees"] = stored
	}
	return updated, changed
}

func existingAssigneeDIDs(raw any) ([]string, bool) {
	switch values := raw.(type) {
	case nil:
		return nil, false
	case []string:
		return append([]string(nil), values...), false
	case []any:
		dids := make([]string, 0, len(values))
		hadNonString := false
		for _, value := range values {
			did, ok := value.(string)
			if !ok || did == "" {
				hadNonString = true
				continue
			}
			dids = append(dids, did)
		}
		return dids, hadNonString
	default:
		return nil, true
	}
}

func (s *Service) resolveAuthors(ctx context.Context, dids []string) []Author {
	authors := make([]Author, 0, len(dids))
	for _, did := range dids {
		if did == "" {
			continue
		}
		authors = append(authors, s.resolveAuthor(ctx, did))
	}
	return authors
}

// resolveAuthorsBounded resolves display handles for an already-completed write
// under a short shared deadline, falling back to DIDs so slow identity lookups
// never mask or time out a saved mutation.
func (s *Service) resolveAuthorsBounded(ctx context.Context, dids []string, knownHandles map[string]string) []Author {
	authors := make([]Author, 0, len(dids))
	timeout := min(assignDisplayLookupTimeout, s.requestTimeout())
	lookupCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for _, did := range dids {
		if did == "" {
			continue
		}
		if handle := knownHandles[did]; handle != "" {
			authors = append(authors, Author{DID: did, Handle: handle})
			continue
		}
		if lookupCtx.Err() != nil {
			authors = append(authors, Author{DID: did, Handle: did})
			continue
		}
		authors = append(authors, s.resolveAuthor(lookupCtx, did))
	}
	return authors
}
