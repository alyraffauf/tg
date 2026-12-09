package app

import (
	"context"
	"fmt"

	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/tangled"
)

func (s *Service) describeOriginKnot(ctx context.Context, repo *tangled.Repo) (*knot.Description, error) {
	description, err := s.knot.NewPublic(repo.Value.Knot).DescribeKnot(ctx)
	if err != nil {
		return nil, fmt.Errorf("probe origin knot capabilities: %w", err)
	}
	return description, nil
}

func (s *Service) nativeSocial(ctx context.Context, repo *tangled.Repo) (bool, error) {
	description, err := s.describeOriginKnot(ctx, repo)
	if err != nil {
		return false, err
	}
	return description.HasCapability(knot.CapabilitySocialWrites), nil
}
