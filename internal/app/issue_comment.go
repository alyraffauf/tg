package app

import (
	"context"
	"errors"
)

// CommentIssue adds a comment to the issue identified by rkey.
func (s *Service) CommentIssue(ctx context.Context, t Target, rkey, body string, opts ...CommentOptions) (*CreatedRecordResult, error) {
	var options CommentOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	if options.Revision != "" {
		return nil, errors.New("commit pins are only supported on pull request comments")
	}
	repo, err := s.resolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	issue, _, err := s.readTicket(ctx, repo, rkey, false)
	if err != nil {
		return nil, err
	}
	return s.createFeedComment(ctx, repo, *issue, body, options.ReplyTo, "")
}
