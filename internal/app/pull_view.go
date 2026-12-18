package app

import "context"

func (s *Service) ViewPull(ctx context.Context, t Target, rkey string, opts ...ViewOptions) (*ViewResult, error) {
	var options ViewOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	if err := s.validateDirectViewOptions(true, options); err != nil {
		return nil, err
	}
	repo, err := s.resolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	if rkey == "" {
		inferred, inferErr := s.inferCurrentBranchPull(ctx, t, repo, options.Source, options.RepoDir)
		if inferErr != nil {
			return nil, inferErr
		}
		rkey = inferred.rkey
	}
	return s.viewResolvedTicket(ctx, t, repo, rkey, true, options)
}

// PullPipelines lists CI pipelines triggered for a pull request's patch rounds.
// When latestOnly is true, only the latest pipeline for the newest patch round
// is returned.
func (s *Service) PullPipelines(ctx context.Context, t Target, rkey string, latestOnly bool) ([]Pipeline, error) {
	repo, err := s.resolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	item, _, err := s.readTicket(ctx, repo, rkey, true)
	if err != nil {
		return nil, err
	}
	patches, err := s.appview.ListPatches(ctx, item.URI)
	if err != nil {
		return nil, err
	}
	return s.loadPullPipelines(ctx, t, repo, item.URI, patches, latestOnly)
}
