package app

import (
	"context"
	"fmt"

	"github.com/alyraffauf/tg/tangled"
)

type UpdatePullRoundInput struct {
	RepoDir string
	Rkey    string
	Base    string
	Head    string
	Target  Target
	Source  *Target
}

func (s *Service) UpdatePullRound(ctx context.Context, in UpdatePullRoundInput) (*UpdatedRecordResult, error) {
	repo, err := s.resolveRepo(ctx, in.Target)
	if err != nil {
		return nil, err
	}
	item, ticket, err := s.readTicket(ctx, repo, in.Rkey, true)
	if err != nil {
		return nil, err
	}
	patches, err := s.appview.ListPatches(ctx, item.URI)
	if err != nil {
		return nil, err
	}
	source, head := inferPullRoundSource(patches, in.Source, in.Head)
	base, err := s.resolvePullRoundBase(ctx, repo, source, in.Base, ticket.TargetBranch)
	if err != nil {
		return nil, err
	}
	change, err := s.resolvePullRange(ctx, CreatePullInput{RepoDir: in.RepoDir, Base: base, Head: head, Source: source}, repo)
	if err != nil {
		return nil, err
	}
	if change.Branch != ticket.TargetBranch {
		return nil, fmt.Errorf("base targets %q but ticket targets %q", change.Branch, ticket.TargetBranch)
	}
	receipt, warnings, err := s.submitPullPatch(ctx, repo, item.URI, change)
	if err != nil {
		return nil, err
	}
	return &UpdatedRecordResult{Rkey: in.Rkey, URI: receipt.URI, CID: receipt.CID, Warnings: warnings}, nil
}

func inferPullRoundSource(patches []tangled.Patch, source *Target, head string) (*Target, string) {
	if source != nil || len(patches) == 0 {
		return source, head
	}
	last := patches[len(patches)-1]
	if last.Value.Source == nil {
		return nil, head
	}
	inferred := &Target{RepoDID: last.Value.Source.Repo}
	if head == "" {
		head = last.Value.Source.Branch
	}
	return inferred, head
}

func (s *Service) resolvePullRoundBase(ctx context.Context, repo *tangled.Repo, source *Target, base, targetBranch string) (string, error) {
	if base != "" {
		return base, nil
	}
	if source != nil {
		resolved, err := s.resolveRepo(ctx, *source)
		if err != nil {
			return "", err
		}
		if stringValue(resolved.Value.RepoDid) != stringValue(repo.Value.RepoDid) {
			return "", errForkPullBaseRequired
		}
	}
	return "origin/" + targetBranch, nil
}
