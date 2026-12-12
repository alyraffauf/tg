package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/internal/gitutil"
	"github.com/alyraffauf/tg/tangled"
)

// CloneRepoInput configures a repository clone.
type CloneRepoInput struct {
	KnotHost    string
	SSHPort     int
	Protocol    string
	Handle      string
	Repo        string
	RepoDID     string
	Destination string
}

// CloneRepo clones a Tangled repository into Destination.
func (s *Service) CloneRepo(ctx context.Context, in CloneRepoInput) (*RepoCloneResult, error) {
	cloneProtocol, err := validateCloneProtocol(in.Protocol)
	if err != nil {
		return nil, err
	}
	in.Protocol = cloneProtocol
	if in.Protocol == "ssh" {
		if in.SSHPort == 0 {
			in.SSHPort = 22
		}
		if in.SSHPort < 1 || in.SSHPort > 65535 {
			return nil, errors.New("SSH port must be between 1 and 65535")
		}
	}
	if in.RepoDID != "" && (in.Handle != "" || in.Repo != "") {
		return nil, errors.New("repository DID cannot be combined with a handle or repository name")
	}
	if in.RepoDID == "" && (in.Handle == "" || in.Repo == "") {
		return nil, errors.New("clone requires either a repository DID or both a handle and repository name")
	}
	resolved, err := s.resolveCloneRepo(ctx, in)
	if err != nil {
		return nil, err
	}
	return s.cloneResolvedRepo(ctx, resolved)
}

type resolvedCloneRepoInput struct {
	KnotHost    string
	SSHPort     int
	Protocol    string
	Handle      string
	Repo        string
	RepoDID     string
	Destination string
	Private     bool
	Warnings    []string
}

func (s *Service) resolveCloneRepo(ctx context.Context, in CloneRepoInput) (resolvedCloneRepoInput, error) {
	resolved := resolvedCloneRepoInput{
		KnotHost: in.KnotHost, SSHPort: in.SSHPort, Protocol: in.Protocol,
		Handle: in.Handle, Repo: in.Repo, RepoDID: in.RepoDID, Destination: in.Destination,
	}
	var err error
	if in.RepoDID != "" {
		err = s.resolveCloneByDID(ctx, in, &resolved)
	} else {
		err = s.resolveCloneByTarget(ctx, in, &resolved)
	}
	if err != nil {
		return resolvedCloneRepoInput{}, err
	}
	if resolved.Destination == "" {
		resolved.Destination = resolved.Repo
		if err = validateDefaultCloneDestination(resolved.Destination); err != nil {
			return resolvedCloneRepoInput{}, err
		}
	}
	return resolved, nil
}

func (s *Service) resolveCloneByDID(ctx context.Context, in CloneRepoInput, resolved *resolvedCloneRepoInput) error {
	target, repo, err := s.resolveRepoDID(ctx, in.RepoDID, in.KnotHost)
	if err != nil {
		return err
	}
	resolved.Handle = target.Handle
	resolved.Repo = target.Repo
	if repo.IsPrivate() {
		resolved.Private = true
		if resolved.KnotHost == "" {
			resolved.KnotHost = repo.Value.Knot
		}
	}
	return nil
}

func (s *Service) resolveCloneByTarget(ctx context.Context, in CloneRepoInput, resolved *resolvedCloneRepoInput) error {
	repo, err := s.resolveRepo(ctx, Target{Handle: in.Handle, Repo: in.Repo})
	if err != nil {
		if in.Protocol != "ssh" {
			return fmt.Errorf("resolve repository Knot: %w", err)
		}
		resolved.Warnings = append(resolved.Warnings, fmt.Sprintf("could not resolve repository DID. Using handle-based remote: %v", err))
		return nil
	}
	return applyResolvedCloneRepo(in.Protocol, repo, resolved)
}

func applyResolvedCloneRepo(protocol string, repo *tangled.Repo, resolved *resolvedCloneRepoInput) error {
	resolved.RepoDID = stringValue(repo.Value.RepoDid)
	if repo.IsPrivate() {
		if err := applyPrivateCloneKnot(repo.Value.Knot, resolved); err != nil {
			return err
		}
	}
	if resolved.RepoDID == "" {
		resolved.Warnings = append(resolved.Warnings, "repository record has no repository DID. Using handle-based remote")
		if protocol == "https" {
			host, err := parseKnotHostname(repo.Value.Knot)
			if err != nil {
				return err
			}
			resolved.KnotHost = host
		}
		return nil
	}
	if _, err := syntax.ParseDID(resolved.RepoDID); err != nil {
		return fmt.Errorf("invalid repository DID %q: %w", resolved.RepoDID, err)
	}
	return nil
}

func applyPrivateCloneKnot(repoKnot string, resolved *resolvedCloneRepoInput) error {
	resolved.Private = true
	verifiedAuthority, err := knotAuthorityFromHost(repoKnot)
	if err != nil {
		return fmt.Errorf("verify private repository Knot: %w", err)
	}
	if resolved.KnotHost != "" {
		requestedAuthority, err := knotAuthorityFromHost(resolved.KnotHost)
		if err != nil {
			return fmt.Errorf("invalid Knot host %q: %w", resolved.KnotHost, err)
		}
		if requestedAuthority != verifiedAuthority {
			return fmt.Errorf("knot host %q does not match repository's verified Knot %q", resolved.KnotHost, verifiedAuthority)
		}
	}
	resolved.KnotHost = verifiedAuthority
	return nil
}

func validateDefaultCloneDestination(destination string) error {
	unsafe := destination == "" ||
		filepath.IsAbs(destination) ||
		destination == "." ||
		destination == ".." ||
		strings.ContainsRune(destination, filepath.Separator) ||
		strings.ContainsRune(destination, '\x00') ||
		strings.HasPrefix(destination, "-")
	if unsafe {
		return fmt.Errorf("repository name %q cannot be used as the default clone directory; provide an explicit directory", destination)
	}
	return nil
}

func (s *Service) cloneResolvedRepo(ctx context.Context, in resolvedCloneRepoInput) (*RepoCloneResult, error) {
	if in.RepoDID != "" {
		if _, err := syntax.ParseDID(in.RepoDID); err != nil {
			return nil, fmt.Errorf("invalid repository DID %q: %w", in.RepoDID, err)
		}
	}
	authToken := ""
	if in.Private && in.Protocol == "https" {
		pds, _, err := s.authenticatedPDS(ctx)
		if err != nil {
			return nil, err
		}
		audience := in.RepoDID
		if audience == "" {
			audience = serviceDID(in.KnotHost)
		}
		authToken, err = pds.GetServiceAuth(ctx, audience, "org.tangled.git.uploadPack")
		if err != nil {
			return nil, wrapPrivateAuthError("could not authorize HTTPS clone of private repository", err)
		}
	}
	if err := s.git.CloneRepo(ctx, gitutil.CloneRepoParams{
		KnotHost:  in.KnotHost,
		SSHPort:   in.SSHPort,
		Protocol:  in.Protocol,
		Handle:    in.Handle,
		Repo:      in.Repo,
		RepoDID:   in.RepoDID,
		RepoDir:   in.Destination,
		Direct:    in.Private,
		AuthToken: authToken,
	}); err != nil {
		return nil, err
	}
	return &RepoCloneResult{
		Handle:      in.Handle,
		Repo:        in.Repo,
		RepoDID:     in.RepoDID,
		Destination: in.Destination,
		Warnings:    in.Warnings,
	}, nil
}

func validateCloneProtocol(protocol string) (string, error) {
	if protocol == "" {
		return "ssh", nil
	}
	if protocol != "ssh" && protocol != "https" {
		return "", fmt.Errorf("clone protocol must be \"ssh\" or \"https\", got %q", protocol)
	}
	return protocol, nil
}
