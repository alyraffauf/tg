package app

import (
	"context"
	"errors"
)

// errPullDeleteMerged reports an attempt to delete a merged pull request
// without an explicit override.
var errPullDeleteMerged = errors.New("pull request is recorded as merged; pass --force to delete a merged pull request")

// DeletePullInput identifies a pull request to delete and optional safeguards.
type DeletePullInput struct {
	Target      Target
	Rkey        string
	ExpectedCID string
	Force       bool
}

// DeletePull permanently deletes a pull request ticket from its origin Knot.
func (s *Service) DeletePull(ctx context.Context, input DeletePullInput) (*TicketDeleteResult, error) {
	return s.deleteTicket(ctx, ticketDeleteInput{
		ExpectedCID: input.ExpectedCID,
		Target:      input.Target,
		Rkey:        input.Rkey,
		Pull:        true,
		Force:       input.Force,
	})
}
