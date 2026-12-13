package app

import (
	"context"
	"fmt"

	"github.com/alyraffauf/tg/atproto"
)

// ErrNotActingAsOrg is returned when ExitOrg is called while not delegated to an organization.
var ErrNotActingAsOrg = atproto.ErrNotActingAsOrg

// ActAs delegates subsequent operations to the stored organization account
// matching orgSelector while preserving the current account as controller.
func (s *Service) ActAs(ctx context.Context, orgSelector string) (*AuthDelegationResult, error) {
	s.clearViewerTokenCache()
	org, controller, err := s.auth.ActAs(orgSelector)
	s.clearViewerTokenCache()
	if err != nil {
		return nil, fmt.Errorf("act as %q: %w", orgSelector, err)
	}
	resolvedOrg := s.resolveAuthor(ctx, org.DID)
	resolvedController := s.resolveAuthor(ctx, controller.DID)
	return &AuthDelegationResult{
		Active:           true,
		DID:              org.DID,
		Handle:           resolvedOrg.Handle,
		Method:           org.Method,
		ControllerDID:    controller.DID,
		ControllerHandle: resolvedController.Handle,
	}, nil
}

// ExitOrg exits organization delegation and restores the controller account.
func (s *Service) ExitOrg(ctx context.Context) (*AuthDelegationResult, error) {
	s.clearViewerTokenCache()
	controller, exitedOrgDID, err := s.auth.ExitOrg()
	s.clearViewerTokenCache()
	if err != nil {
		return nil, err
	}
	resolvedController := s.resolveAuthor(ctx, controller.DID)
	return &AuthDelegationResult{
		Active:       true,
		DID:          controller.DID,
		Handle:       resolvedController.Handle,
		Method:       controller.Method,
		ExitedOrgDID: exitedOrgDID,
	}, nil
}
