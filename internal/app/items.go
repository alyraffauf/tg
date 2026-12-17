package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/alyraffauf/tg/tangled"
)

// defaultListLimit is the page size used when listing issues, pulls, and
// records via the appview or PDS.
const defaultListLimit int64 = 100

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// resolveAuthor uses the DID when an author has no usable handle.
func (s *Service) resolveAuthor(ctx context.Context, did string) Author {
	return Author{DID: did, Handle: s.ownerHandle(ctx, did)}
}

// buildItems decodes listing records and reports records it could not use.
func (s *Service) buildItems(ctx context.Context, items []tangled.ListItem, pull bool, catalog labelCatalog) ([]Item, []RecordWarning) {
	result := make([]Item, 0, len(items))
	var warnings []RecordWarning

	for _, listItem := range items {
		item, itemWarnings, ok := s.buildItem(ctx, listItem, pull, catalog)
		warnings = append(warnings, itemWarnings...)
		if ok {
			result = append(result, item)
		}
	}

	return result, warnings
}

func (s *Service) buildItem(ctx context.Context, listItem tangled.ListItem, pull bool, catalog labelCatalog) (Item, []RecordWarning, bool) {
	ticket, err := decodeTicket(listItem.Value, pull)
	if err != nil {
		return Item{}, []RecordWarning{{URI: listItem.URI, Error: fmt.Sprintf("decode record: %v", err)}}, false
	}

	updated := listItem.StateUpdatedAt
	if updated == "" {
		updated = ticket.CreatedAt
	}

	var warnings []RecordWarning
	sourceBranch, head, roundCount, patchWarning := s.pullPatchSummary(ctx, listItem.URI, pull)
	if patchWarning != nil {
		warnings = append(warnings, *patchWarning)
	}

	labels, unresolvedKeys := catalog.appliedLabels(ticket.TangledLabels)
	if len(unresolvedKeys) > 0 {
		warnings = append(warnings, RecordWarning{URI: listItem.URI, Error: unresolvedLabelMessage(unresolvedKeys)})
	}

	title := ticket.Title.Text
	if title == "" {
		title = "(no title)"
	}

	return Item{
		Rkey:         extractRKey(listItem.URI),
		URI:          listItem.URI,
		Title:        title,
		State:        listItem.State,
		Author:       s.resolveAuthor(ctx, listItem.Author),
		CreatedAt:    ticket.CreatedAt,
		UpdatedAt:    updated,
		CommentCount: listItem.CommentCount,
		SourceBranch: sourceBranch,
		Head:         head,
		RoundCount:   roundCount,
		TargetBranch: ticket.TargetBranch,
		Labels:       labels,
		Assignees:    s.resolveAuthors(ctx, ticket.Assignees),
	}, warnings, true
}

func (s *Service) pullPatchSummary(ctx context.Context, uri string, pull bool) (sourceBranch, head string, roundCount int, warning *RecordWarning) {
	if !pull {
		return "", "", 0, nil
	}
	patches, err := s.appview.ListPatches(ctx, uri)
	if err != nil {
		return "", "", 0, &RecordWarning{URI: uri, Error: fmt.Sprintf("read patch source: %v", err)}
	}
	roundCount = len(patches)
	if roundCount == 0 {
		return "", "", 0, nil
	}
	latest := patches[roundCount-1]
	head = latest.Value.Head.OID
	if latest.Value.Source != nil {
		sourceBranch = latest.Value.Source.Branch
	}
	return sourceBranch, head, roundCount, nil
}

func recordWarnings(warnings []tangled.RecordWarning) []RecordWarning {
	result := make([]RecordWarning, 0, len(warnings))
	for _, warning := range warnings {
		result = append(result, RecordWarning{URI: warning.URI, Error: warning.Error})
	}
	return result
}

func extractDID(uri string) string {
	uri = strings.TrimPrefix(uri, "at://")
	did, _, _ := strings.Cut(uri, "/")
	return did
}

func extractRKey(uri string) string {
	if _, after, ok := strings.CutLast(uri, "/"); ok {
		return after
	}
	return uri
}
