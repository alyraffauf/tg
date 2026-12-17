package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/internal/gitutil"
)

// Actions reported by RepoDefaultRemoteResult.
const (
	DefaultRemoteActionInspect = "inspect"
	DefaultRemoteActionSet     = "set"
	DefaultRemoteActionUnset   = "unset"
)

// InspectDefaultRemote inspects the checkout's persisted preferred Git remote
// and lists candidate Tangled remotes in priority order.
func (s *Service) InspectDefaultRemote(ctx context.Context) (*RepoDefaultRemoteResult, error) {
	inspection, err := s.git.InspectRemotes(ctx)
	if err != nil {
		return nil, fmt.Errorf("inspect git remotes: %w", err)
	}
	result := &RepoDefaultRemoteResult{
		Action:     DefaultRemoteActionInspect,
		Candidates: make([]RepoDefaultRemoteCandidate, 0, len(inspection.Remotes)),
	}
	for _, info := range inspection.Remotes {
		candidate, ok := plausibleRemoteCandidate(info)
		if !ok {
			continue
		}
		result.Candidates = append(result.Candidates, candidate)
		if candidate.Preferred && result.Remote == "" {
			result.Remote = candidate.Remote
			result.Target = candidate.Target
			result.Host = candidate.Host
			result.URL = candidate.URL
		}
	}
	if len(inspection.Preferred) > 1 {
		result.Warnings = append(result.Warnings, fmt.Sprintf(
			"multiple Git remotes are marked as preferred (%s); run \"tg repo set-default <remote>\" or \"tg repo set-default --unset\" to normalize",
			strings.Join(inspection.Preferred, ", "),
		))
	}
	if len(inspection.Preferred) > 0 && result.Remote == "" {
		result.Remote = inspection.Preferred[0]
		result.Warnings = append(result.Warnings, fmt.Sprintf(
			"preferred Git remote %q does not point to a Tangled repository; run \"tg repo set-default --unset\" or choose another remote with \"tg repo set-default <remote>\"",
			inspection.Preferred[0],
		))
	}
	return result, nil
}

// SetDefaultRemote validates that remote exists and points to a Tangled
// repository, then persists it in local Git config as remote.<name>.tangled-resolved.
func (s *Service) SetDefaultRemote(ctx context.Context, remote string) (*RepoDefaultRemoteResult, error) {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		return nil, errors.New("remote name is required")
	}
	inspection, err := s.git.InspectRemotes(ctx)
	if err != nil {
		return nil, fmt.Errorf("inspect git remotes: %w", err)
	}
	info, found := findRemoteInfo(inspection.Remotes, remote)
	if !found {
		return nil, fmt.Errorf("git remote %q does not exist in this checkout", remote)
	}
	selected, err := s.validateDefaultRemote(ctx, info)
	if err != nil {
		return nil, err
	}
	cleared, err := s.git.SetPreferredRemote(ctx, remote)
	if err != nil {
		return nil, err
	}
	return &RepoDefaultRemoteResult{
		Action:  DefaultRemoteActionSet,
		Remote:  remote,
		Target:  selected.Target,
		Host:    selected.Host,
		URL:     selected.URL,
		Cleared: cleared,
	}, nil
}

// UnsetDefaultRemote clears any locally persisted preferred Git remote in the
// current checkout.
func (s *Service) UnsetDefaultRemote(ctx context.Context) (*RepoDefaultRemoteResult, error) {
	cleared, err := s.git.UnsetPreferredRemote(ctx)
	if err != nil {
		return nil, err
	}
	result := &RepoDefaultRemoteResult{
		Action:  DefaultRemoteActionUnset,
		Cleared: cleared.Cleared,
	}
	if len(cleared.Remaining) > 0 {
		result.Warnings = append(result.Warnings, fmt.Sprintf(
			"preferred Git remote configuration remains outside local .git/config (%s)",
			strings.Join(cleared.Remaining, ", "),
		))
	}
	return result, nil
}

func findRemoteInfo(remotes []gitutil.RemoteInfo, name string) (gitutil.RemoteInfo, bool) {
	for _, info := range remotes {
		if info.Name == name {
			return info, true
		}
	}
	return gitutil.RemoteInfo{}, false
}

func plausibleRemoteCandidate(info gitutil.RemoteInfo) (RepoDefaultRemoteCandidate, bool) {
	// Prefer hosted Tangled URLs over unverified custom hosts when a remote has
	// multiple URLs so inspection matches set-default and detection.
	for _, candidate := range info.Candidates {
		if candidate.Context.KnotHost == "" {
			return RepoDefaultRemoteCandidate{
				Remote:    info.Name,
				Target:    candidateTarget(candidate.Context),
				Host:      gitutil.HostedGitHost,
				URL:       gitutil.SanitizeRemoteURL(candidate.URL),
				Preferred: info.Preferred,
			}, true
		}
	}
	for _, candidate := range info.Candidates {
		if !isPlausibleTangledCandidate(candidate.Context) {
			continue
		}
		return RepoDefaultRemoteCandidate{
			Remote:    info.Name,
			Target:    candidateTarget(candidate.Context),
			Host:      candidateHost(candidate.Context),
			URL:       gitutil.SanitizeRemoteURL(candidate.URL),
			Preferred: info.Preferred,
		}, true
	}
	return RepoDefaultRemoteCandidate{}, false
}

func isPlausibleTangledCandidate(candidate gitutil.RepoContext) bool {
	if candidate.KnotHost == "" || candidate.RepoDID != "" {
		return true
	}
	return isHandleOrDID(candidate.Handle)
}

func isHandleOrDID(value string) bool {
	if _, err := syntax.ParseDID(value); err == nil {
		return true
	}
	_, err := syntax.ParseHandle(value)
	return err == nil
}

func candidateTarget(candidate gitutil.RepoContext) string {
	if candidate.RepoDID != "" {
		return candidate.RepoDID
	}
	return candidate.Handle + "/" + candidate.Repo
}

func candidateHost(candidate gitutil.RepoContext) string {
	if candidate.KnotHost != "" {
		return candidate.KnotHost
	}
	return gitutil.HostedGitHost
}

func (s *Service) validateDefaultRemote(ctx context.Context, info gitutil.RemoteInfo) (RepoDefaultRemoteCandidate, error) {
	var failures []string
	for _, candidate := range info.Candidates {
		if candidate.Context.KnotHost == "" && candidate.Context.RepoDID == "" {
			return RepoDefaultRemoteCandidate{
				Remote:    info.Name,
				Target:    candidateTarget(candidate.Context),
				Host:      gitutil.HostedGitHost,
				URL:       gitutil.SanitizeRemoteURL(candidate.URL),
				Preferred: true,
			}, nil
		}
		verified, err := s.verifyRemoteCandidate(ctx, info.Name, candidate)
		if err != nil {
			failures = append(failures, err.Error())
			continue
		}
		return verified, nil
	}
	if len(failures) > 0 {
		return RepoDefaultRemoteCandidate{}, fmt.Errorf("git remote %q does not match a Tangled repository record: %s", info.Name, strings.Join(failures, "; "))
	}
	return RepoDefaultRemoteCandidate{}, fmt.Errorf("git remote %q does not point to a Tangled repository", info.Name)
}

func (s *Service) verifyRemoteCandidate(ctx context.Context, remote string, candidate gitutil.RemoteCandidate) (RepoDefaultRemoteCandidate, error) {
	if candidate.Context.RepoDID != "" {
		target, _, err := s.resolveRepoDID(ctx, candidate.Context.RepoDID, candidate.Context.KnotHost)
		if err != nil {
			return RepoDefaultRemoteCandidate{}, fmt.Errorf("%s: %w", candidate.Context.RepoDID, err)
		}
		return RepoDefaultRemoteCandidate{
			Remote:    remote,
			Target:    target.String(),
			Host:      candidateHost(candidate.Context),
			URL:       gitutil.SanitizeRemoteURL(candidate.URL),
			Preferred: true,
		}, nil
	}
	if !isHandleOrDID(candidate.Context.Handle) {
		return RepoDefaultRemoteCandidate{}, fmt.Errorf("%s/%s: %q is not a valid ATProto handle or DID", candidate.Context.Handle, candidate.Context.Repo, candidate.Context.Handle)
	}
	target := Target{Handle: candidate.Context.Handle, Repo: candidate.Context.Repo}
	repo, err := s.resolveRepo(ctx, target)
	if err != nil {
		return RepoDefaultRemoteCandidate{}, fmt.Errorf("%s: %w", target, err)
	}
	candidateAuthority, candidateErr := knotAuthorityFromHost(candidate.Context.KnotHost)
	recordAuthority, recordErr := knotAuthorityFromHost(repo.Value.Knot)
	if candidateErr != nil || recordErr != nil || candidateAuthority != recordAuthority {
		return RepoDefaultRemoteCandidate{}, fmt.Errorf("%s: remote Knot %q does not match repository record Knot %q", target, candidate.Context.KnotHost, repo.Value.Knot)
	}
	return RepoDefaultRemoteCandidate{
		Remote:    remote,
		Target:    target.String(),
		Host:      candidateAuthority,
		URL:       gitutil.SanitizeRemoteURL(candidate.URL),
		Preferred: true,
	}, nil
}
