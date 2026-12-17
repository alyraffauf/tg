package app

import "context"

// DeleteIssue permanently deletes an issue record from its repository's Knot.
// An optional expectedCID rejects the deletion if the issue changed since that CID.
func (s *Service) DeleteIssue(ctx context.Context, t Target, rkey string, expectedCID ...string) (*TicketDeleteResult, error) {
	return s.deleteTicket(ctx, ticketDeleteInput{
		ExpectedCID: firstCID(expectedCID),
		Target:      t,
		Rkey:        rkey,
		Pull:        false,
	})
}
