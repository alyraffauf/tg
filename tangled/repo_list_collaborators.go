package tangled

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/bluesky-social/indigo/atproto/syntax"
)

// Collaborator is one collaborator grant returned by org.tangled.repo.listCollaborators.
type Collaborator struct {
	URI            string `json:"uri,omitempty"`
	CID            string `json:"cid,omitempty"`
	Subject        string `json:"subject"`
	AddedBy        string `json:"addedBy"`
	CreatedAt      string `json:"createdAt"`
	VerifiedAt     string `json:"verifiedAt,omitempty"`
	EffectiveSince string `json:"effectiveSince"`
}

// CollaboratorList is the full set of collaborators for a repository.
type CollaboratorList struct {
	Items    []Collaborator  `json:"items"`
	Total    *int64          `json:"total,omitempty"`
	Warnings []RecordWarning `json:"warnings,omitempty"`
}

// ListCollaborators follows every page of org.tangled.repo.listCollaborators
// for repoDID, skipping malformed rows as warnings.
func (t *Tangled) ListCollaborators(ctx context.Context, repoDID string) (*CollaboratorList, error) {
	var warnings []RecordWarning
	var total *int64
	items, err := fetchAllPages(ctx, 0, func(ctx context.Context, cursor string) ([]Collaborator, *string, error) {
		params := map[string]any{"subject": repoDID, "limit": int64(100)}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var page struct {
			Items  []json.RawMessage `json:"items"`
			Cursor *string           `json:"cursor"`
			Total  *int64            `json:"total"`
		}
		if err := t.Client.Get(ctx, syntax.NSID("org.tangled.repo.listCollaborators"), params, &page); err != nil {
			return nil, nil, err
		}
		if total == nil && page.Total != nil {
			v := *page.Total
			total = &v
		}
		decoded, pageWarnings := decodeCollaboratorPage(page.Items)
		warnings = append(warnings, pageWarnings...)
		return decoded, page.Cursor, nil
	})
	if err != nil {
		return nil, fmt.Errorf("list collaborators for %q: %w", repoDID, err)
	}
	return &CollaboratorList{Items: items, Total: total, Warnings: warnings}, nil
}

func decodeCollaboratorPage(rawItems []json.RawMessage) ([]Collaborator, []RecordWarning) {
	decoded := make([]Collaborator, 0, len(rawItems))
	var warnings []RecordWarning
	for _, raw := range rawItems {
		var item Collaborator
		if err := json.Unmarshal(raw, &item); err != nil {
			warnings = append(warnings, RecordWarning{Error: fmt.Sprintf("decode collaborator: %v", err)})
			continue
		}
		if err := validateCollaborator(item); err != nil {
			warnings = append(warnings, RecordWarning{URI: item.URI, Error: err.Error()})
			continue
		}
		decoded = append(decoded, item)
	}
	return decoded, warnings
}

func validateCollaborator(item Collaborator) error {
	if _, err := syntax.ParseDID(item.Subject); err != nil {
		return fmt.Errorf("invalid collaborator subject %q: %w", item.Subject, err)
	}
	if _, err := syntax.ParseDID(item.AddedBy); err != nil {
		return fmt.Errorf("invalid collaborator addedBy %q: %w", item.AddedBy, err)
	}
	if _, err := syntax.ParseDatetime(item.CreatedAt); err != nil {
		return fmt.Errorf("invalid collaborator createdAt %q: %w", item.CreatedAt, err)
	}
	if _, err := syntax.ParseDatetime(item.EffectiveSince); err != nil {
		return fmt.Errorf("invalid collaborator effectiveSince %q: %w", item.EffectiveSince, err)
	}
	if item.VerifiedAt != "" {
		if _, err := syntax.ParseDatetime(item.VerifiedAt); err != nil {
			return fmt.Errorf("invalid collaborator verifiedAt %q: %w", item.VerifiedAt, err)
		}
	}
	return nil
}
