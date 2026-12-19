package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/gitutil"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/tangled"
)

// ViewRepo fetches a single repository record.
func (s *Service) ViewRepo(ctx context.Context, t backend.Target) (*backend.RepoItem, error) {
	tangledRepo, err := s.ResolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	name := backend.StringValue(tangledRepo.Value.Name)
	if name == "" {
		name = t.Repo
	}
	repoDID := backend.StringValue(tangledRepo.Value.RepoDid)
	labels := []backend.Label{}
	var warnings []string
	var stars int64
	if repoDID != "" && s.ReadVia != "knot" {
		stars, err = s.Appview.CountStars(ctx, repoDID)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("count stars: %v", err))
		}
		catalog, catalogWarnings := s.LoadDisplayLabelCatalog(ctx, repoDID)
		labels = catalog.DefinitionLabels()
		for _, warning := range catalogWarnings {
			warnings = append(warnings, formatRecordWarning(warning))
		}
	}
	return &backend.RepoItem{
		Stars:              stars,
		Labels:             labels,
		Warnings:           warnings,
		Name:               name,
		Author:             s.OwnerHandle(ctx, tangledRepo.OwnerDID),
		URI:                tangledRepo.URI,
		Knot:               tangledRepo.Value.Knot,
		Description:        backend.StringValue(tangledRepo.Value.Description),
		Website:            backend.StringValue(tangledRepo.Value.Website),
		Spindle:            backend.StringValue(tangledRepo.Value.Spindle),
		Topics:             tangledRepo.Value.Topics,
		ContributionPolicy: tangledRepo.Manifest.ContributionPolicy,
		Source:             repoSourceFromManifest(tangledRepo.Manifest.Source),
		CreatedAt:          tangledRepo.Value.CreatedAt,
		RepoDid:            repoDID,
		Private:            tangledRepo.IsPrivate(),
	}, nil
}

func repoSourceFromManifest(source *tangled.ManifestSource) *backend.RepoSource {
	if source == nil {
		return nil
	}
	switch source.Type {
	case "org.tangled.repo.defs#sourceTangled":
		if source.DID == "" {
			return nil
		}
		return &backend.RepoSource{Kind: "tangled", Repo: source.DID}
	case "org.tangled.repo.defs#sourceExternal":
		u, err := url.Parse(source.URI)
		if err != nil || source.URI == "" {
			return nil
		}
		u.User = nil
		return &backend.RepoSource{Kind: "external", URL: u.String()}
	default:
		return nil
	}
}

var readmeNames = []string{
	"README.md",
	"readme.md",
	"README.markdown",
	"readme.markdown",
}

func (s *Service) RepoReadme(ctx context.Context, t backend.Target) (string, error) {
	if s.ReadVia == "knot" {
		return "", nil
	}
	repo, err := s.ResolveRepo(ctx, t)
	if err != nil {
		return "", err
	}
	repoDID := backend.StringValue(repo.Value.RepoDid)
	if repoDID == "" {
		return "", fmt.Errorf("repository %q has no DID", t.String())
	}

	for _, name := range readmeNames {
		contents, err := s.Appview.GetBlob(ctx, repoDID, name)
		if err != nil {
			if tangled.IsNotFound(err) {
				continue
			}
			return "", fmt.Errorf("read %q: %w", name, err)
		}
		return string(contents), nil
	}
	return "", nil
}

// RepoReadmeImage reads from the same repository and default branch as RepoReadme.
func (s *Service) RepoReadmeImage(ctx context.Context, repoDID, path string) ([]byte, error) {
	if repoDID == "" || s.ReadVia == "knot" {
		return nil, errors.New("README images require a repository DID and Bobbin")
	}
	return s.Appview.GetBlob(ctx, repoDID, path)
}

// RepoPermissions inspects the active viewer's advisory role and permissions
// on a repository (owner, collaborator, reader, or anonymous).
func (s *Service) RepoPermissions(ctx context.Context, t backend.Target) (*backend.RepoPermissionsResult, error) {
	repo, err := s.ResolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	repoDID := backend.StringValue(repo.Value.RepoDid)
	policy := repo.Manifest.ContributionPolicy
	if s.ReadAuthModeValue() == tangled.ReadAuthNone {
		canContribute := false
		return &backend.RepoPermissionsResult{
			RepoDID:            repoDID,
			Role:               "anonymous",
			CanPush:            false,
			CanContribute:      &canContribute,
			ContributionPolicy: policy,
		}, nil
	}
	viewerDID, err := s.Sessions.CurrentDID(ctx)
	if err != nil {
		if backend.IsNotAuthenticated(err) {
			canContribute := false
			return &backend.RepoPermissionsResult{
				RepoDID:            repoDID,
				Role:               "anonymous",
				CanPush:            false,
				CanContribute:      &canContribute,
				ContributionPolicy: policy,
			}, nil
		}
		return nil, err
	}
	if viewerDID == repo.OwnerDID {
		canContribute := true
		return &backend.RepoPermissionsResult{
			RepoDID:            repoDID,
			Viewer:             viewerDID,
			Role:               "owner",
			CanPush:            true,
			CanContribute:      &canContribute,
			ContributionPolicy: policy,
		}, nil
	}
	reader, err := s.KnotReader(ctx, repo)
	if err != nil {
		return nil, err
	}
	_, err = reader.GetRecord(ctx, repoDID, tangled.CollaboratorCollection, viewerDID)
	if err == nil {
		canContribute := true
		return &backend.RepoPermissionsResult{
			RepoDID:            repoDID,
			Viewer:             viewerDID,
			Role:               "collaborator",
			CanPush:            true,
			CanContribute:      &canContribute,
			ContributionPolicy: policy,
		}, nil
	}
	if !backend.IsRecordNotFound(err) {
		return nil, fmt.Errorf("check collaborator record on knot: %w", err)
	}
	var canContribute *bool
	switch policy {
	case "anyone":
		v := true
		canContribute = &v
	case "collaborators":
		v := false
		canContribute = &v
	}
	return &backend.RepoPermissionsResult{
		RepoDID:            repoDID,
		Viewer:             viewerDID,
		Role:               "reader",
		CanPush:            false,
		CanContribute:      canContribute,
		ContributionPolicy: policy,
	}, nil
}

// Actions reported by RepoDefaultRemoteResult.
const (
	DefaultRemoteActionInspect = "inspect"
	DefaultRemoteActionSet     = "set"
	DefaultRemoteActionUnset   = "unset"
)

// InspectDefaultRemote inspects the checkout's persisted preferred Git remote
// and lists candidate Tangled remotes in priority order.
func (s *Service) InspectDefaultRemote(ctx context.Context) (*backend.RepoDefaultRemoteResult, error) {
	inspection, err := s.Git.InspectRemotes(ctx)
	if err != nil {
		return nil, fmt.Errorf("inspect git remotes: %w", err)
	}
	result := &backend.RepoDefaultRemoteResult{
		Action:     DefaultRemoteActionInspect,
		Candidates: make([]backend.RepoDefaultRemoteCandidate, 0, len(inspection.Remotes)),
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
func (s *Service) SetDefaultRemote(ctx context.Context, remote string) (*backend.RepoDefaultRemoteResult, error) {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		return nil, errors.New("remote name is required")
	}
	inspection, err := s.Git.InspectRemotes(ctx)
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
	cleared, err := s.Git.SetPreferredRemote(ctx, remote)
	if err != nil {
		return nil, err
	}
	return &backend.RepoDefaultRemoteResult{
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
func (s *Service) UnsetDefaultRemote(ctx context.Context) (*backend.RepoDefaultRemoteResult, error) {
	cleared, err := s.Git.UnsetPreferredRemote(ctx)
	if err != nil {
		return nil, err
	}
	result := &backend.RepoDefaultRemoteResult{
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

func plausibleRemoteCandidate(info gitutil.RemoteInfo) (backend.RepoDefaultRemoteCandidate, bool) {
	// Prefer hosted Tangled URLs over unverified custom hosts when a remote has
	// multiple URLs so inspection matches set-default and detection.
	for _, candidate := range info.Candidates {
		if candidate.Context.KnotHost == "" {
			return backend.RepoDefaultRemoteCandidate{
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
		return backend.RepoDefaultRemoteCandidate{
			Remote:    info.Name,
			Target:    candidateTarget(candidate.Context),
			Host:      candidateHost(candidate.Context),
			URL:       gitutil.SanitizeRemoteURL(candidate.URL),
			Preferred: info.Preferred,
		}, true
	}
	return backend.RepoDefaultRemoteCandidate{}, false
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

func (s *Service) validateDefaultRemote(ctx context.Context, info gitutil.RemoteInfo) (backend.RepoDefaultRemoteCandidate, error) {
	var failures []string
	for _, candidate := range info.Candidates {
		if candidate.Context.KnotHost == "" && candidate.Context.RepoDID == "" {
			return backend.RepoDefaultRemoteCandidate{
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
		return backend.RepoDefaultRemoteCandidate{}, fmt.Errorf("git remote %q does not match a Tangled repository record: %s", info.Name, strings.Join(failures, "; "))
	}
	return backend.RepoDefaultRemoteCandidate{}, fmt.Errorf("git remote %q does not point to a Tangled repository", info.Name)
}

func (s *Service) verifyRemoteCandidate(ctx context.Context, remote string, candidate gitutil.RemoteCandidate) (backend.RepoDefaultRemoteCandidate, error) {
	if candidate.Context.RepoDID != "" {
		target, _, err := s.ResolveRepoDID(ctx, candidate.Context.RepoDID, candidate.Context.KnotHost)
		if err != nil {
			return backend.RepoDefaultRemoteCandidate{}, fmt.Errorf("%s: %w", candidate.Context.RepoDID, err)
		}
		return backend.RepoDefaultRemoteCandidate{
			Remote:    remote,
			Target:    target.String(),
			Host:      candidateHost(candidate.Context),
			URL:       gitutil.SanitizeRemoteURL(candidate.URL),
			Preferred: true,
		}, nil
	}
	if !isHandleOrDID(candidate.Context.Handle) {
		return backend.RepoDefaultRemoteCandidate{}, fmt.Errorf("%s/%s: %q is not a valid ATProto handle or DID", candidate.Context.Handle, candidate.Context.Repo, candidate.Context.Handle)
	}
	target := backend.Target{Handle: candidate.Context.Handle, Repo: candidate.Context.Repo}
	repo, err := s.ResolveRepo(ctx, target)
	if err != nil {
		return backend.RepoDefaultRemoteCandidate{}, fmt.Errorf("%s: %w", target, err)
	}
	candidateAuthority, candidateErr := backend.KnotAuthorityFromHost(candidate.Context.KnotHost)
	recordAuthority, recordErr := backend.KnotAuthorityFromHost(repo.Value.Knot)
	if candidateErr != nil || recordErr != nil || candidateAuthority != recordAuthority {
		return backend.RepoDefaultRemoteCandidate{}, fmt.Errorf("%s: remote Knot %q does not match repository record Knot %q", target, candidate.Context.KnotHost, repo.Value.Knot)
	}
	return backend.RepoDefaultRemoteCandidate{
		Remote:    remote,
		Target:    target.String(),
		Host:      candidateAuthority,
		URL:       gitutil.SanitizeRemoteURL(candidate.URL),
		Preferred: true,
	}, nil
}

// SetRepoDefaultBranch sets the default branch of the authenticated user's repo.
func (s *Service) SetRepoDefaultBranch(ctx context.Context, t backend.Target, branch string) (*backend.RepoDefaultBranchResult, error) {
	atClient, did, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := s.RequireOwnedRepo(ctx, t, did)
	if err != nil {
		return nil, err
	}
	if repo.Value.Knot == "" {
		return nil, fmt.Errorf("repo %q has no knot", t.String())
	}
	repoDID := backend.StringValue(repo.Value.RepoDid)
	if repoDID == "" {
		return nil, fmt.Errorf("repo %q has no repository DID", t.String())
	}
	if err := s.setKnotDefaultBranch(ctx, atClient, repo.Value.Knot, repoDID, branch); err != nil {
		return nil, err
	}
	return &backend.RepoDefaultBranchResult{URI: repo.URI, Branch: branch}, nil
}

func (s *Service) setKnotDefaultBranch(ctx context.Context, atClient backend.PDSClient, knotHost, repoDID, branch string) error {
	token, err := atClient.GetServiceAuth(ctx, repoDID, "org.tangled.git.setDefaultBranch")
	if err != nil {
		return fmt.Errorf("get knot authorization: %w", err)
	}
	return s.Knot.New(knotHost, token).SetDefaultBranch(ctx, knot.SetDefaultBranchInput{
		Repo:          repoDID,
		DefaultBranch: branch,
	})
}
