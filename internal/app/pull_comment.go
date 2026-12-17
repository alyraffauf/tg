package app

import "context"

func (s *Service) CommentPull(ctx context.Context, t Target, rkey, body string, opts ...CommentOptions) (*CreatedRecordResult, error) {
	var options CommentOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	var commitOID string
	if options.Revision != "" {
		resolved, err := s.resolveCommitRevision(ctx, options.RepoDir, options.Revision)
		if err != nil {
			return nil, err
		}
		commitOID = resolved
	}
	repo, err := s.resolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	item, _, err := s.readTicket(ctx, repo, rkey, true)
	if err != nil {
		return nil, err
	}
	return s.createFeedComment(ctx, repo, *item, body, options.ReplyTo, commitOID)
}
