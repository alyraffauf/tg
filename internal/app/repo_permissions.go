package app

import (
	"context"
	"fmt"

	"github.com/alyraffauf/tg/tangled"
)

// RepoPermissions inspects the active viewer's advisory role and permissions
// on a repository (owner, collaborator, reader, or anonymous).
func (s *Service) RepoPermissions(ctx context.Context, t Target) (*RepoPermissionsResult, error) {
	repo, err := s.resolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	repoDID := stringValue(repo.Value.RepoDid)
	policy := repo.Manifest.ContributionPolicy
	if s.readAuthModeValue() == tangled.ReadAuthNone {
		canContribute := false
		return &RepoPermissionsResult{
			RepoDID:            repoDID,
			Role:               "anonymous",
			CanPush:            false,
			CanContribute:      &canContribute,
			ContributionPolicy: policy,
		}, nil
	}
	viewerDID, err := s.sessions.CurrentDID(ctx)
	if err != nil {
		if isNotAuthenticated(err) {
			canContribute := false
			return &RepoPermissionsResult{
				RepoDID:            repoDID,
				Role:               "anonymous",
				CanPush:            false,
				CanContribute:      &canContribute,
				ContributionPolicy: policy,
			}, nil
		}
		return nil, err
	}
	if viewerDID == repo.OwnerDID {
		canContribute := true
		return &RepoPermissionsResult{
			RepoDID:            repoDID,
			Viewer:             viewerDID,
			Role:               "owner",
			CanPush:            true,
			CanContribute:      &canContribute,
			ContributionPolicy: policy,
		}, nil
	}
	reader, err := s.knotReader(ctx, repo)
	if err != nil {
		return nil, err
	}
	_, err = reader.GetRecord(ctx, repoDID, tangled.CollaboratorCollection, viewerDID)
	if err == nil {
		canContribute := true
		return &RepoPermissionsResult{
			RepoDID:            repoDID,
			Viewer:             viewerDID,
			Role:               "collaborator",
			CanPush:            true,
			CanContribute:      &canContribute,
			ContributionPolicy: policy,
		}, nil
	}
	if !isRecordNotFound(err) {
		return nil, fmt.Errorf("check collaborator record on knot: %w", err)
	}
	var canContribute *bool
	switch policy {
	case "anyone":
		v := true
		canContribute = &v
	case "collaborators":
		v := false
		canContribute = &v
	}
	return &RepoPermissionsResult{
		RepoDID:            repoDID,
		Viewer:             viewerDID,
		Role:               "reader",
		CanPush:            false,
		CanContribute:      canContribute,
		ContributionPolicy: policy,
	}, nil
}
