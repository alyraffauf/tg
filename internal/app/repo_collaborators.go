package app

import (
	"context"
	"fmt"
)

// ListCollaborators lists the collaborator grants on a repository.
func (s *Service) ListCollaborators(ctx context.Context, t Target) (*CollaboratorListResult, error) {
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
