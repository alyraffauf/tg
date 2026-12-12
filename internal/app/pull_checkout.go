package app

import (
	"context"
	"fmt"

	"github.com/alyraffauf/tg/internal/gitutil"
	"github.com/alyraffauf/tg/tangled"
)

// CheckoutPullInput configures reconstructing a pull request in a local
// repository. Target may be empty, in which case the current repository is
// used.
type CheckoutPullInput struct {
	RepoDir string
	Rkey    string
	Target  *Target
	Branch  string
	Force   bool
}

// CheckoutPull downloads and applies the latest pull request patch.
func (s *Service) CheckoutPull(ctx context.Context, in CheckoutPullInput) (*PRCheckoutResult, error) {
	target, targetRecord, targetRepoDID, err := s.resolveCheckoutTarget(ctx, in.Target)
	if err != nil {
		return nil, err
	}

	patch, err := s.PullPatch(ctx, target, in.Rkey)
	if err != nil {
		return nil, err
	}
	if patch.TargetBranch == "" {
		return nil, fmt.Errorf("pull request %q has no target branch", in.Rkey)
	}

	branch := in.Branch
	if branch == "" {
		branch = "pr-" + in.Rkey
	}
	authHost, authToken, err := s.privateCheckoutAuth(ctx, targetRecord, targetRepoDID)
	if err != nil {
		return nil, err
	}
	if err = s.git.CheckoutPatch(ctx, gitutil.CheckoutPatchParams{
		RepoDir:      in.RepoDir,
		Branch:       branch,
		TargetBranch: patch.TargetBranch,
		Patch:        patch.Patch,
		Force:        in.Force,
		AuthHost:     authHost,
		AuthToken:    authToken,
	}); err != nil {
		return nil, err
	}
	return &PRCheckoutResult{Rkey: in.Rkey, Branch: branch}, nil
}

func (s *Service) resolveCheckoutTarget(ctx context.Context, requested *Target) (Target, *tangled.Repo, string, error) {
	localTarget, localRecord, err := s.repoFromCWD(ctx)
	if err != nil {
		return Target{}, nil, "", fmt.Errorf("detect local repository: %w", err)
	}

	target := localTarget
	if requested != nil {
		target = *requested
	}
	targetRecord := localRecord
	if target != localTarget {
		targetRecord, err = s.resolveRepo(ctx, target)
		if err != nil {
			return Target{}, nil, "", err
		}
	}
	localRepoDID := stringValue(localRecord.Value.RepoDid)
	if localRepoDID == "" {
		return Target{}, nil, "", fmt.Errorf("repository %q has no repository DID", localTarget.String())
	}
	targetRepoDID := stringValue(targetRecord.Value.RepoDid)
	if targetRepoDID == "" {
		return Target{}, nil, "", fmt.Errorf("repository %q has no repository DID", target.String())
	}
	if targetRepoDID != localRepoDID {
		return Target{}, nil, "", fmt.Errorf("pull request target %s does not match the current repository", target)
	}
	return target, targetRecord, targetRepoDID, nil
}

func (s *Service) privateCheckoutAuth(ctx context.Context, targetRecord *tangled.Repo, targetRepoDID string) (string, string, error) {
	if !targetRecord.IsPrivate() {
		return "", "", nil
	}
	pds, _, err := s.authenticatedPDS(ctx)
	if err != nil {
		return "", "", err
	}
	host, err := knotAuthorityFromHost(targetRecord.Value.Knot)
	if err != nil {
		return "", "", fmt.Errorf("verify private repository Knot: %w", err)
	}
	token, err := pds.GetServiceAuth(ctx, targetRepoDID, "org.tangled.git.uploadPack")
	if err != nil {
		return "", "", wrapPrivateAuthError("could not authorize HTTPS fetch of private repository", err)
	}
	return host, token, nil
}
