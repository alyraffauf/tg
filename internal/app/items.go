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
		ticket, err := decodeTicket(listItem.Value, pull)
		if err != nil {
			warnings = append(warnings, RecordWarning{URI: listItem.URI, Error: fmt.Sprintf("decode record: %v", err)})
			continue
		}

		updated := listItem.StateUpdatedAt
		if updated == "" {
			updated = ticket.CreatedAt
		}

		sourceBranch := ""
		var head string
		var roundCount int
		if pull {
			patches, err := s.appview.ListPatches(ctx, listItem.URI)
			if err != nil {
				warnings = append(warnings, RecordWarning{URI: listItem.URI, Error: fmt.Sprintf("read patch source: %v", err)})
			} else {
				roundCount = len(patches)
				if roundCount > 0 {
					latest := patches[roundCount-1]
					head = latest.Value.Head.OID
					if latest.Value.Source != nil {
						sourceBranch = latest.Value.Source.Branch
					}
				}
			}
		}

		labels, unresolvedKeys := catalog.appliedLabels(ticket.TangledLabels)
		if len(unresolvedKeys) > 0 {
			warnings = append(warnings, RecordWarning{URI: listItem.URI, Error: unresolvedLabelMessage(unresolvedKeys)})
		}

		title := ticket.Title.Text
		if title == "" {
			title = "(no title)"
		}

		result = append(result, Item{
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
		})
	}

	return result, warnings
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
	if idx := strings.LastIndex(uri, "/"); idx != -1 {
		return uri[idx+1:]
	}
	return uri
}
