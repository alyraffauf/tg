package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/alyraffauf/tg/atproto"
)

// AuthStatus probes the active session. A missing session is reported as a
// zero AuthStatusResult (Authenticated=false), not an error.
func (s *Service) AuthStatus(ctx context.Context) (*AuthStatusResult, error) {
	status, did, err := s.auth.SessionStatus(ctx)
	if err != nil {
		if errors.Is(err, atproto.ErrNotAuthenticated) {
			return &AuthStatusResult{}, nil
		}
		if _, pinnedMissing := errors.AsType[*atproto.PinnedAccountNotLoggedInError](err); pinnedMissing {
			return nil, err
		}
		return nil, fmt.Errorf("check session: %w", err)
	}
	author := s.resolveAuthor(ctx, did.String())
	result := &AuthStatusResult{
		Authenticated: true,
		Status:        status,
		DID:           author.DID,
		Handle:        author.Handle,
		Pinned:        s.auth.IsPinnedAccount(),
	}
	if controllerDID, ctrlErr := s.auth.ControllerDID(); ctrlErr == nil && controllerDID != "" && controllerDID != author.DID {
		controller := s.resolveAuthor(ctx, controllerDID)
		result.ControllerDID = controller.DID
		result.ControllerHandle = controller.Handle
	}
	return result, nil
}
