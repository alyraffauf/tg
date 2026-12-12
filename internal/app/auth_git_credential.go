package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/internal/gitutil"
	"github.com/alyraffauf/tg/tangled"
)

// GitPushToken returns credentials for the hosted Git proxy or the current
// repository's recorded Knot.
func (s *Service) GitPushToken(ctx context.Context, requestedHost string) (*GitCredentialResult, error) {
	return s.GitCredential(ctx, requestedHost, "")
}

// GitCredential returns HTTPS Git credentials for requestedHost. When CWD is
// not inside a Tangled repository and requestedPath identifies a repository
// (from Git's credential.useHttpPath), it resolves the repository by path.
func (s *Service) GitCredential(ctx context.Context, requestedHost, requestedPath string) (*GitCredentialResult, error) {
	requestedHost = strings.TrimSpace(requestedHost)
	requestedAuthority, ok := parseOptionalKnotAuthority(requestedHost)
	if !ok {
		return &GitCredentialResult{}, nil
	}
	repo, err := s.resolveCredentialRepo(ctx, requestedAuthority, strings.TrimSpace(requestedPath))
	if err != nil {
		return nil, err
	}
	if err = s.verifyRepositoryClaim(ctx, repo); err != nil {
		return nil, err
	}
	host, err := knotAuthorityFromHost(repo.Value.Knot)
	if err != nil {
		return nil, err
	}
	if requestedAuthority != gitutil.HostedGitHost && requestedAuthority != host {
		return &GitCredentialResult{}, nil
	}
	hasPushScope, isOAuth, err := s.sessions.OAuthSessionHasScope(ctx, "rpc:org.tangled.git.receivePack?aud=*")
	if err != nil {
		return nil, fmt.Errorf("check OAuth push permission: %w", err)
	}
	if isOAuth && !hasPushScope {
		return nil, errors.New("your OAuth session does not authorize HTTPS pushes; run \"tg auth login\" again")
	}
	atClient, did, err := s.authenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	token, err := atClient.GetServiceAuth(ctx, serviceDID(host), "org.tangled.git.receivePack")
	if err != nil {
		return nil, fmt.Errorf("mint push token for %q: %w", host, err)
	}
	return &GitCredentialResult{
		Token:                token,
		Handle:               s.resolveAuthor(ctx, did).Handle,
		MatchesRequestedHost: true,
	}, nil
}

func parseOptionalKnotAuthority(host string) (string, bool) {
	authority, err := knotAuthorityFromHost(host)
	if err != nil {
		return "", false
	}
	return authority, true
}

func (s *Service) resolveCredentialRepo(ctx context.Context, requestedAuthority, requestedPath string) (*tangled.Repo, error) {
	trimmed := strings.Trim(strings.TrimPrefix(requestedPath, "/"), "/")
	if trimmed != "" {
		if !strings.Contains(trimmed, "/") {
			candidate := strings.TrimSuffix(trimmed, ".git")
			if _, err := syntax.ParseDID(candidate); err == nil {
				remoteHost := ""
				if requestedAuthority != gitutil.HostedGitHost {
					remoteHost = requestedAuthority
				}
				_, resolved, err := s.resolveRepoDID(ctx, candidate, remoteHost)
				if err != nil {
					return nil, err
				}
				return resolved, nil
			}
		} else {
			parts := strings.SplitN(trimmed, "/", 2)
			if len(parts) == 2 && parts[0] != "" && parts[1] != "" && !strings.Contains(parts[1], "/") {
				target := Target{Handle: parts[0], Repo: strings.TrimSuffix(parts[1], ".git")}
				return s.resolveRepo(ctx, target)
			}
		}
	}
	_, repo, err := s.repoFromCWD(ctx)
	if err != nil {
		return nil, err
	}
	return repo, nil
}
