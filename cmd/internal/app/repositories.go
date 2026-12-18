package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/gitutil"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

type provisionRepoInput struct {
	Source             string
	ExternalSource     string
	ContributionPolicy string
	KnotHost           string
	Name               string
	Description        string
	Website            string
	Topics             []string
	DefaultBranch      string
	Spindle            string
	Private            bool
}

type provisionedRepo struct {
	URI      string
	RepoDID  string
	Handle   string
	KnotHost string
	Warnings []string
	Declared bool
	Private  bool
}

// CreateRepoInput configures provisioning and optional local setup.
type CreateRepoInput struct {
	ContributionPolicy string
	KnotHost           string
	SSHPort            int
	Name               string
	Description        string
	Website            string
	Topics             []string
	DefaultBranch      string
	Spindle            string
	Private            bool
	Clone              bool
	CloneProtocol      string
	PushPath           string
	RemoteName         string
}

func ParseRepoCreateSSHPort(sshPort, knotHost, cloneProtocol string, clone bool, pushPath string) (int, error) {
	usesDirectSSH := knotHost != "" && (pushPath != "" || clone && cloneProtocol == "ssh")
	if !usesDirectSSH {
		return 0, nil
	}
	parsedSSHPort, err := strconv.Atoi(sshPort)
	if err != nil {
		return 0, fmt.Errorf("invalid SSH port %q: %w", sshPort, err)
	}
	return parsedSSHPort, nil
}

// CreateRepo provisions a repository and performs requested local Git setup.
func (s *Service) CreateRepo(ctx context.Context, in CreateRepoInput) (*backend.RepoCreateResult, error) {
	directKnot, err := normalizeCreateRepoInput(&in)
	if err != nil {
		return nil, err
	}
	provisioned, err := s.provisionRepo(ctx, provisionRepoInput{
		KnotHost: in.KnotHost, Name: in.Name, Description: in.Description, Website: in.Website, Topics: in.Topics, DefaultBranch: in.DefaultBranch, Spindle: in.Spindle, ContributionPolicy: in.ContributionPolicy, Private: in.Private,
	})
	if provisioned == nil {
		return nil, err
	}
	result := &backend.RepoCreateResult{
		RepoDID: provisioned.RepoDID, Declared: provisioned.Declared, Private: provisioned.Private,
		Handle: provisioned.Handle, Name: in.Name, URI: provisioned.URI,
		Knot: provisioned.KnotHost, DefaultBranch: in.DefaultBranch, Warnings: provisioned.Warnings,
	}
	if err != nil {
		return result, err
	}
	if err = s.setupCreatedRepoLocalGit(ctx, in, directKnot, provisioned, result); err != nil {
		return result, err
	}
	return result, nil
}

func normalizeCreateRepoInput(in *CreateRepoInput) (bool, error) {
	if _, err := syntax.ParseRecordKey(in.Name); err != nil {
		return false, fmt.Errorf("invalid repository name %q: %w", in.Name, err)
	}
	if in.PushPath != "" && in.DefaultBranch != "" {
		return false, errors.New("--push cannot be combined with --default-branch")
	}
	if in.Clone {
		cloneProtocol, err := validateCloneProtocol(in.CloneProtocol)
		if err != nil {
			return false, err
		}
		in.CloneProtocol = cloneProtocol
	}
	directKnot := in.KnotHost != ""
	if directKnot && ((in.Clone && in.CloneProtocol == "ssh") || in.PushPath != "") && (in.SSHPort < 1 || in.SSHPort > 65535) {
		return false, errors.New("SSH port must be between 1 and 65535")
	}
	if err := normalizeCreateRepoEndpoints(in); err != nil {
		return false, err
	}
	if err := normalizeCreateRepoMetadata(in); err != nil {
		return false, err
	}
	return directKnot, nil
}

func normalizeCreateRepoMetadata(in *CreateRepoInput) error {
	website, err := normalizeRepoWebsite(in.Website)
	if err != nil {
		return err
	}
	in.Website = website

	if len(in.Topics) == 0 {
		in.Topics = nil
		return nil
	}
	topics, err := normalizeReplacementTopics(in.Topics)
	if err != nil {
		return err
	}
	in.Topics = topics
	return nil
}

func normalizeRepoWebsite(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if !utf8.ValidString(raw) {
		return "", errors.New("website URI must be valid UTF-8")
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("invalid website URI %q: must not be blank", raw)
	}
	scheme, rest, hasColon := strings.Cut(trimmed, ":")
	if !hasColon || scheme == "" {
		return "", fmt.Errorf("invalid website URI %q: must include a scheme", raw)
	}
	normalized := strings.ToLower(scheme) + ":" + rest
	if _, err := syntax.ParseURI(normalized); err != nil {
		return "", fmt.Errorf("invalid website URI %q: %w", raw, err)
	}
	parsed, err := url.Parse(normalized)
	if err != nil || parsed.Scheme == "" {
		return "", fmt.Errorf("invalid website URI %q: must include a scheme", raw)
	}
	if (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Hostname() == "" {
		return "", fmt.Errorf("invalid website URI %q: missing host", raw)
	}
	if port := parsed.Port(); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return "", fmt.Errorf("invalid website URI %q: invalid port %q", raw, port)
		}
	}
	return normalized, nil
}

func normalizeCreateRepoEndpoints(in *CreateRepoInput) error {
	if in.KnotHost != "" {
		knotHost, err := backend.ParseKnotHostname(in.KnotHost)
		if err != nil {
			return err
		}
		in.KnotHost = knotHost
	}
	if in.Spindle != "" {
		spindleDID, err := normalizeSpindleValue(in.Spindle)
		if err != nil {
			return err
		}
		in.Spindle = spindleDID
	}
	return nil
}

func (s *Service) setupCreatedRepoLocalGit(
	ctx context.Context,
	in CreateRepoInput,
	directKnot bool,
	provisioned *provisionedRepo,
	result *backend.RepoCreateResult,
) error {
	remoteKnotHost := ""
	remoteSSHPort := 22
	if directKnot || provisioned.Private {
		remoteKnotHost = provisioned.KnotHost
		if in.SSHPort > 0 {
			remoteSSHPort = in.SSHPort
		}
	}
	if in.Clone {
		if _, err := s.cloneResolvedRepo(ctx, resolvedCloneRepoInput{
			KnotHost: remoteKnotHost, SSHPort: remoteSSHPort,
			Protocol: in.CloneProtocol, Handle: provisioned.Handle, Repo: in.Name, RepoDID: provisioned.RepoDID, Destination: in.Name, Private: provisioned.Private,
		}); err != nil {
			return fmt.Errorf("repository %s was created, but cloning failed: %w", result.URI, err)
		}
		result.Cloned = true
	}
	if in.PushPath == "" {
		return nil
	}
	pushResult, err := s.pushNewRepo(ctx, PushNewRepoInput{
		KnotHost: provisioned.KnotHost, RemoteKnotHost: remoteKnotHost, SSHPort: remoteSSHPort,
		RepoDID: provisioned.RepoDID, Dir: in.PushPath,
		RemoteName: in.RemoteName, Direct: provisioned.Private,
	})
	if pushResult.defaultBranchWarning != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("could not set default branch: %v", pushResult.defaultBranchWarning))
	}
	if err != nil {
		return fmt.Errorf("repository %s was created, but pushing failed: %w", result.URI, err)
	}
	result.Pushed = true
	result.DefaultBranch = pushResult.defaultBranch
	return nil
}

func (s *Service) provisionRepo(ctx context.Context, in provisionRepoInput) (*provisionedRepo, error) {
	if err := validateContributionPolicy(in.ContributionPolicy); err != nil {
		return nil, err
	}
	pds, actor, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	host := in.KnotHost
	if host == "" {
		host = backend.DefaultKnot
	}
	key := strings.ToLower(in.Name)
	if err = s.checkRepoCreationPreconditions(ctx, pds, actor, host, key, in.Private); err != nil {
		return nil, err
	}
	token, err := pds.GetServiceAuth(ctx, backend.ServiceDID(host), "org.tangled.repo.createRepo")
	if err != nil {
		return nil, err
	}
	did, err := s.Knot.New(host, token).CreateRepo(ctx, knot.CreateRepoInput{
		Name:           in.Name,
		Description:    in.Description,
		Website:        in.Website,
		Topics:         in.Topics,
		DefaultBranch:  in.DefaultBranch,
		Spindle:        in.Spindle,
		Source:         in.Source,
		ExternalSource: in.ExternalSource,
		Private:        in.Private,
	})
	if err != nil {
		return nil, err
	}
	provisioned := &provisionedRepo{
		URI:      "at://" + did + "/" + tangled.RepoCollection + "/self",
		RepoDID:  did,
		Handle:   s.OwnerHandle(ctx, actor),
		KnotHost: host,
		Private:  in.Private,
	}
	deleted, err := s.applyInitialContributionPolicy(ctx, pds, host, did, in, provisioned)
	if err != nil {
		if deleted {
			return nil, err
		}
		return provisioned, err
	}
	provisioned, err = s.declareProvisionedRepo(ctx, pds, actor, host, did, key, in.Private, provisioned)
	if err != nil {
		return provisioned, err
	}
	if in.Private && in.Spindle != "" {
		if spindleErr := s.DeclarePrivateRepoOnSpindle(ctx, pds, in.Spindle, did); spindleErr != nil {
			provisioned.Warnings = append(provisioned.Warnings, fmt.Sprintf("private repository created, but registering with Spindle failed: %v", spindleErr))
		}
	}
	return provisioned, nil
}

func (s *Service) checkRepoCreationPreconditions(ctx context.Context, pds backend.PDSClient, actor, host, key string, private bool) error {
	if private {
		if err := s.RequirePrivateReposCapability(ctx, host); err != nil {
			return err
		}
	}
	if _, err := pds.GetRecord(ctx, actor, tangled.DeclarationCollection, key); err == nil {
		return fmt.Errorf("repository declaration %q already exists", key)
	} else if !backend.IsRecordNotFound(err) {
		return fmt.Errorf("check repository declaration: %w", err)
	}
	if private {
		if _, err := s.GetPocketDeclaration(ctx, pds, key); err == nil {
			return fmt.Errorf("private repository declaration %q already exists", key)
		} else if !backend.IsRecordNotFound(err) {
			return fmt.Errorf("check private repository declaration: %w", err)
		}
	}
	return nil
}

func (s *Service) applyInitialContributionPolicy(
	ctx context.Context,
	pds backend.PDSClient,
	host, did string,
	in provisionRepoInput,
	provisioned *provisionedRepo,
) (bool, error) {
	if in.ContributionPolicy == "" {
		return false, nil
	}
	repo := &tangled.Repo{Value: tangled.RepoMetadata{Knot: host, RepoDid: &did, Name: &in.Name}}
	if in.Private {
		repo.Manifest.Visibility = "private"
	}
	policyWarnings, err := s.editManifest(ctx, repo, false, func(record map[string]any) error {
		record["contributionPolicy"] = in.ContributionPolicy
		return nil
	})
	if err == nil {
		provisioned.Warnings = append(provisioned.Warnings, policyWarnings...)
		return false, nil
	}
	if backend.IsDefiniteRejection(err) {
		if cleanup := s.deleteProvisionedRepo(ctx, pds, host, in.Private, knot.DeleteRepoInput{Repo: did}); cleanup != nil {
			return false, fmt.Errorf("repository %s policy was rejected: %w; cleanup failed: %w", did, err, cleanup)
		}
		return true, fmt.Errorf("repository %s policy was rejected and the repository was deleted: %w", did, err)
	}
	return false, fmt.Errorf("repository %s was created without a declaration; policy setup could not be confirmed: %w; inspect it before retrying", did, err)
}

func (s *Service) declareProvisionedRepo(
	ctx context.Context,
	pds backend.PDSClient,
	actor, host, did, key string,
	private bool,
	provisioned *provisionedRepo,
) (*provisionedRepo, error) {
	record := map[string]any{"$type": tangled.DeclarationCollection, "repo": did, "createdAt": backend.NowString()}
	if private {
		return s.declarePrivateProvisionedRepo(ctx, pds, host, did, key, record, provisioned)
	}
	return s.declarePublicProvisionedRepo(ctx, pds, actor, host, did, key, record, provisioned)
}

func (s *Service) declarePrivateProvisionedRepo(
	ctx context.Context,
	pds backend.PDSClient,
	host, did, key string,
	record map[string]any,
	provisioned *provisionedRepo,
) (*provisionedRepo, error) {
	if err := s.PutPocketRecord(ctx, pds, tangled.DeclarationCollection, key, record); err != nil {
		return s.handleDeclarationWriteFailure(ctx, pds, host, did, true, "write private declaration", err, provisioned)
	}
	provisioned.Declared = true
	if err := s.RefreshPrivateLease(ctx, pds, host, did); err != nil {
		provisioned.Warnings = append(provisioned.Warnings, fmt.Sprintf("private repository created, but indexer lease refresh failed: %v", err))
	}
	indexCtx, cancel := context.WithTimeout(ctx, s.RequestTimeout())
	defer cancel()
	if err := s.AwaitPrivateRepoIndexed(indexCtx, did); err != nil {
		provisioned.Warnings = append(provisioned.Warnings, fmt.Sprintf("private repository created. It may take time to appear in Tangled: %v", err))
	}
	return provisioned, nil
}

func (s *Service) declarePublicProvisionedRepo(
	ctx context.Context,
	pds backend.PDSClient,
	actor, host, did, key string,
	record map[string]any,
	provisioned *provisionedRepo,
) (*provisionedRepo, error) {
	uri, cid, err := pds.CreateRecord(ctx, atproto.PutRecordInput{Repo: actor, Collection: tangled.DeclarationCollection, Rkey: key, Record: record})
	if err != nil {
		return s.handleDeclarationWriteFailure(ctx, pds, host, did, false, "write declaration", err, provisioned)
	}
	provisioned.Declared = true
	indexCtx, cancel := context.WithTimeout(ctx, s.RequestTimeout())
	defer cancel()
	if err = s.Appview.AwaitRecord(indexCtx, uri, cid); err != nil {
		provisioned.Warnings = append(provisioned.Warnings, fmt.Sprintf("repository saved, but indexing is pending: %v", err))
	}
	return provisioned, nil
}

func (s *Service) handleDeclarationWriteFailure(
	ctx context.Context,
	pds backend.PDSClient,
	host, did string,
	private bool,
	action string,
	err error,
	provisioned *provisionedRepo,
) (*provisionedRepo, error) {
	if backend.IsDefiniteRejection(err) {
		if cleanup := s.deleteProvisionedRepo(ctx, pds, host, private, knot.DeleteRepoInput{Repo: did}); cleanup != nil {
			return provisioned, fmt.Errorf("%s: %w; repository %s cleanup failed: %w; inspect it before retrying", action, err, did, cleanup)
		}
		return nil, fmt.Errorf("%s: %w; repository %s was deleted", action, err, did)
	}
	return provisioned, fmt.Errorf("%s for repository %s: %w; inspect it before retrying", action, did, err)
}

func (s *Service) deleteProvisionedRepo(ctx context.Context, pds backend.PDSClient, host string, private bool, in knot.DeleteRepoInput) error {
	audience := in.Repo
	if !private || audience == "" {
		audience = s.WriteTokenAudience(ctx, host, in.Repo)
	}
	token, err := pds.GetServiceAuth(ctx, audience, "org.tangled.repo.deleteRepo")
	if err != nil {
		return err
	}
	return s.Knot.New(host, token).DeleteRepo(ctx, in)
}

func (s *Service) setDefaultBranchFromDir(ctx context.Context, knotHost, repoDID, dir string) (string, error) {
	atClient, _, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return "", err
	}
	branch, err := s.Git.CurrentBranch(ctx, dir)
	if err != nil {
		return "", err
	}
	if err := s.setKnotDefaultBranch(ctx, atClient, knotHost, repoDID, branch); err != nil {
		return branch, err
	}
	return branch, nil
}

type pushNewRepoResult struct {
	defaultBranch        string
	defaultBranchWarning error
}

// PushNewRepoInput configures pushing a newly created repository.
type PushNewRepoInput struct {
	KnotHost       string
	RemoteKnotHost string
	SSHPort        int
	RepoDID        string
	Dir            string
	RemoteName     string
	Direct         bool
}

func (s *Service) pushNewRepo(ctx context.Context, in PushNewRepoInput) (pushNewRepoResult, error) {
	branch, defaultBranchErr := s.setDefaultBranchFromDir(ctx, in.KnotHost, in.RepoDID, in.Dir)
	result := pushNewRepoResult{defaultBranch: branch, defaultBranchWarning: defaultBranchErr}
	if err := s.Git.PushNewRepo(ctx, gitutil.PushNewRepoParams{
		Dir: in.Dir, KnotHost: in.RemoteKnotHost, SSHPort: in.SSHPort,
		RepoDID: in.RepoDID, RemoteName: in.RemoteName, Direct: in.Direct,
	}); err != nil {
		return result, fmt.Errorf("push to new repository: %w", err)
	}
	return result, nil
}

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
func (s *Service) CloneRepo(ctx context.Context, in CloneRepoInput) (*backend.RepoCloneResult, error) {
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
	target, repo, err := s.ResolveRepoDID(ctx, in.RepoDID, in.KnotHost)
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
	repo, err := s.ResolveRepo(ctx, backend.Target{Handle: in.Handle, Repo: in.Repo})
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
	resolved.RepoDID = backend.StringValue(repo.Value.RepoDid)
	if repo.IsPrivate() {
		if err := applyPrivateCloneKnot(repo.Value.Knot, resolved); err != nil {
			return err
		}
	}
	if resolved.RepoDID == "" {
		resolved.Warnings = append(resolved.Warnings, "repository record has no repository DID. Using handle-based remote")
		if protocol == "https" {
			host, err := backend.ParseKnotHostname(repo.Value.Knot)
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
	verifiedAuthority, err := backend.KnotAuthorityFromHost(repoKnot)
	if err != nil {
		return fmt.Errorf("verify private repository Knot: %w", err)
	}
	if resolved.KnotHost != "" {
		requestedAuthority, err := backend.KnotAuthorityFromHost(resolved.KnotHost)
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

func (s *Service) cloneResolvedRepo(ctx context.Context, in resolvedCloneRepoInput) (*backend.RepoCloneResult, error) {
	if in.RepoDID != "" {
		if _, err := syntax.ParseDID(in.RepoDID); err != nil {
			return nil, fmt.Errorf("invalid repository DID %q: %w", in.RepoDID, err)
		}
	}
	authToken := ""
	if in.Private && in.Protocol == "https" {
		pds, _, err := s.AuthenticatedPDS(ctx)
		if err != nil {
			return nil, err
		}
		audience := in.RepoDID
		if audience == "" {
			audience = backend.ServiceDID(in.KnotHost)
		}
		authToken, err = pds.GetServiceAuth(ctx, audience, "org.tangled.git.uploadPack")
		if err != nil {
			return nil, backend.WrapPrivateAuthError("could not authorize HTTPS clone of private repository", err)
		}
	}
	if err := s.Git.CloneRepo(ctx, gitutil.CloneRepoParams{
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
	return &backend.RepoCloneResult{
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

type ForkRepoInput struct {
	Source   backend.Target
	Name     string
	KnotHost string
	Private  bool
}

func (s *Service) ForkRepo(ctx context.Context, source backend.Target, name string) (*backend.RepoForkResult, error) {
	return s.ForkRepoWithOptions(ctx, ForkRepoInput{Source: source, Name: name})
}

func (s *Service) ForkRepoWithOptions(ctx context.Context, in ForkRepoInput) (*backend.RepoForkResult, error) {
	if _, err := syntax.ParseRecordKey(in.Name); err != nil {
		return nil, err
	}
	repo, err := s.ResolveRepo(ctx, in.Source)
	if err != nil {
		return nil, err
	}
	host, err := resolveForkKnotHost(in.KnotHost, repo.Value.Knot)
	if err != nil {
		return nil, err
	}
	provision := provisionRepoInput{
		KnotHost: host,
		Name:     in.Name,
		Source:   backend.StringValue(repo.Value.RepoDid),
		Private:  in.Private || repo.IsPrivate(),
	}
	if repo.IsPrivate() && host != repo.Value.Knot {
		linkURL, linkErr := s.mintCrossKnotForkLink(ctx, repo)
		if linkErr != nil {
			return nil, linkErr
		}
		provision.Source = ""
		provision.ExternalSource = linkURL
	}
	result, err := s.provisionRepo(ctx, provision)
	if result == nil {
		return nil, fmt.Errorf("fork repository: %w", err)
	}
	out := &backend.RepoForkResult{
		RepoDID: result.RepoDID, Declared: result.Declared, Private: result.Private,
		Handle: result.Handle, Name: in.Name, URI: result.URI, Knot: host, Warnings: result.Warnings,
	}
	if err != nil {
		return out, fmt.Errorf("fork repository: %w", err)
	}
	s.recordForkImportStatus(ctx, host, result.RepoDID, result.Private, out)
	return out, nil
}

func resolveForkKnotHost(requested, sourceKnot string) (string, error) {
	if requested == "" {
		return sourceKnot, nil
	}
	return backend.ParseKnotHostname(requested)
}

func (s *Service) mintCrossKnotForkLink(ctx context.Context, repo *tangled.Repo) (string, error) {
	sourceDesc, err := s.Knot.NewPublic(repo.Value.Knot).DescribeKnot(ctx)
	if err != nil {
		return "", fmt.Errorf("fork repository: probe source knot %q: %w", repo.Value.Knot, err)
	}
	if !sourceDesc.HasCapability(knot.CapabilityLink) {
		return "", fmt.Errorf("fork repository: source Knot %q cannot fork a private repository to another Knot; omit --knot to fork on the source Knot", repo.Value.Knot)
	}
	pds, _, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return "", fmt.Errorf("fork repository: %w", err)
	}
	sourceDID := backend.StringValue(repo.Value.RepoDid)
	linkToken, err := pds.GetServiceAuth(ctx, sourceDID, "org.tangled.repo.mintLink")
	if err != nil {
		return "", fmt.Errorf("fork repository: authorize private read link: %w", err)
	}
	link, err := s.Knot.New(repo.Value.Knot, linkToken).MintLink(ctx, sourceDID, "org.tangled.git.uploadPack", nil)
	if err != nil {
		return "", fmt.Errorf("fork repository: mint read link on %q: %w", repo.Value.Knot, err)
	}
	return link.URL, nil
}

func (s *Service) recordForkImportStatus(ctx context.Context, host, repoDID string, private bool, out *backend.RepoForkResult) {
	statusReader, err := s.KnotReaderForHost(ctx, host, repoDID, private, "org.tangled.repo.getImportStatus")
	if err != nil {
		out.Warnings = append(out.Warnings, fmt.Sprintf("repository created, but import status is unavailable: %v", err))
		return
	}
	status, err := statusReader.GetImportStatus(ctx, repoDID)
	if err != nil {
		out.Warnings = append(out.Warnings, fmt.Sprintf("repository created, but import status is unavailable: %v", err))
		return
	}
	out.ImportStatus, out.ImportReason = status.Status, status.Reason
	if status.Status != "present" {
		out.Warnings = append(out.Warnings, fmt.Sprintf("repository created; import status %q: %s", status.Status, status.Reason))
	}
}

func (s *Service) DeleteRepo(ctx context.Context, t backend.Target) (*backend.RepoDeleteResult, error) {
	pds, actor, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := s.RequireOwnedRepo(ctx, t, actor)
	if err != nil {
		if recovered, recoverErr := s.recoverPrivateDelete(ctx, pds, t, actor); recoverErr == nil && recovered != nil {
			return recovered, nil
		}
		return nil, err
	}
	key := strings.ToLower(backend.StringValue(repo.Value.Name))
	repoDID := backend.StringValue(repo.Value.RepoDid)
	if repo.IsPrivate() {
		return s.deletePrivateRepo(ctx, pds, repo, key, repoDID)
	}
	return s.deletePublicRepo(ctx, pds, actor, repo, key, repoDID)
}

func (s *Service) deletePrivateRepo(ctx context.Context, pds backend.PDSClient, repo *tangled.Repo, key, repoDID string) (*backend.RepoDeleteResult, error) {
	found, err := s.GetPocketDeclaration(ctx, pds, key)
	if err != nil {
		return nil, err
	}
	var declaration struct {
		Repo string `json:"repo"`
	}
	if err = json.Unmarshal(found.Value, &declaration); err != nil {
		return nil, err
	}
	if declaration.Repo != repoDID {
		return nil, errors.New("repository declaration changed while preparing deletion; inspect it before retrying")
	}
	token, err := pds.GetServiceAuth(ctx, repoDID, "org.tangled.repo.deleteRepo")
	if err != nil {
		return nil, err
	}
	if err = s.Knot.New(repo.Value.Knot, token).DeleteRepo(ctx, knot.DeleteRepoInput{Repo: repoDID}); err != nil && !backend.IsRecordNotFound(err) {
		return nil, fmt.Errorf("repository deletion was not confirmed: %w; inspect the repository before retrying", err)
	}
	if err = s.DeletePocketRecord(ctx, pds, tangled.DeclarationCollection, key); err != nil {
		return nil, fmt.Errorf("deleted repository %s from Knot %q. Could not remove its declaration from Pocket: %w", repoDID, repo.Value.Knot, err)
	}
	return &backend.RepoDeleteResult{URI: repo.URI}, nil
}

func (s *Service) deletePublicRepo(ctx context.Context, pds backend.PDSClient, actor string, repo *tangled.Repo, key, repoDID string) (*backend.RepoDeleteResult, error) {
	found, err := pds.GetRecord(ctx, actor, tangled.DeclarationCollection, key)
	if err != nil {
		return nil, err
	}
	if found.CID == nil {
		return nil, errors.New("declaration response has no CID")
	}
	data, err := json.Marshal(found.Value)
	if err != nil {
		return nil, err
	}
	var declaration struct {
		Repo string `json:"repo"`
	}
	if err = json.Unmarshal(data, &declaration); err != nil {
		return nil, err
	}
	if declaration.Repo != repoDID {
		return nil, errors.New("repository declaration changed while preparing deletion; inspect it before retrying")
	}
	token, err := pds.GetServiceAuth(ctx, s.WriteTokenAudience(ctx, repo.Value.Knot, repoDID), "org.tangled.repo.deleteRepo")
	if err != nil {
		return nil, err
	}
	if err = pds.DeleteRecord(ctx, atproto.DeleteRecordInput{Repo: actor, Collection: tangled.DeclarationCollection, Rkey: key, SwapRecord: found.CID}); err != nil {
		return nil, err
	}
	if err = s.Knot.New(repo.Value.Knot, token).DeleteRepo(ctx, knot.DeleteRepoInput{Repo: repoDID}); err != nil {
		if backend.IsDefiniteRejection(err) {
			if _, _, restore := pds.CreateRecord(ctx, atproto.PutRecordInput{Repo: actor, Collection: tangled.DeclarationCollection, Rkey: key, Record: found.Value}); restore != nil {
				return nil, fmt.Errorf("delete repository: %w; restore declaration: %w", err, restore)
			}
		}
		return nil, fmt.Errorf("repository deletion was not confirmed: %w; inspect the repository before retrying", err)
	}
	return &backend.RepoDeleteResult{URI: repo.URI}, nil
}

// recoverPrivateDelete finishes deleting a private repository whose Knot delete
// already succeeded (so Bobbin can no longer resolve it) but whose Pocket
// declaration remained behind.
func (s *Service) recoverPrivateDelete(ctx context.Context, pds backend.PDSClient, t backend.Target, actor string) (*backend.RepoDeleteResult, error) {
	if t.Repo == "" {
		return nil, errors.New("repository name required")
	}
	ownerDID, err := s.TargetOwnerDID(ctx, t)
	if err != nil || ownerDID != actor {
		return nil, errors.New("not owner")
	}
	key := strings.ToLower(t.Repo)
	found, err := s.GetPocketDeclaration(ctx, pds, key)
	if err != nil {
		return nil, err
	}
	var declaration struct {
		Repo string `json:"repo"`
	}
	if err = json.Unmarshal(found.Value, &declaration); err != nil || declaration.Repo == "" {
		return nil, errors.New("invalid private declaration")
	}
	ident, err := s.Resolver.ResolveDID(ctx, declaration.Repo)
	if err != nil {
		return nil, err
	}
	recordURL, err := backend.RepositoryKnotServiceURL(ident)
	if err != nil {
		return nil, err
	}
	endpoint, err := backend.ParseKnotServiceEndpoint(recordURL)
	if err != nil {
		return nil, err
	}
	token, err := pds.GetServiceAuth(ctx, declaration.Repo, "org.tangled.repo.deleteRepo")
	if err != nil {
		return nil, err
	}
	if err = s.Knot.New(endpoint.Authority, token).DeleteRepo(ctx, knot.DeleteRepoInput{Repo: declaration.Repo}); err != nil && !backend.IsRecordNotFound(err) {
		return nil, err
	}
	if err = s.DeletePocketRecord(ctx, pds, tangled.DeclarationCollection, key); err != nil {
		return nil, err
	}
	return &backend.RepoDeleteResult{URI: "at://" + declaration.Repo + "/" + tangled.RepoCollection + "/self"}, nil
}

const (
	MaxRepoTopics = 50
	MaxTopicBytes = 50
)

// EditRepoInput configures repository edits. Pointer fields are nil when the
// corresponding flag was not set. Set Topics to a non-nil empty slice to clear
// all repository topics, or a non-empty slice to replace them.
type EditRepoInput struct {
	ContributionPolicy *string
	Description        *string
	Website            *string
	Spindle            *string
	Visibility         *string
	Topics             *[]string
	AddLabels          []string
	RemoveLabels       []string
}

type publishDeclarationState struct {
	createdAt            string
	hasPublicDeclaration bool
	hasPocketDeclaration bool
}

// EditRepo patches repository fields on the authenticated user's repo t.
func (s *Service) EditRepo(ctx context.Context, t backend.Target, in EditRepoInput) (*backend.RepoEditResult, error) {
	if err := validateAndNormalizeEditRepoInput(&in); err != nil {
		return nil, err
	}
	normalizedSpindle := in.Spindle
	pds, actor, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	wantPublish := in.Visibility != nil && *in.Visibility == "public"
	repo, err := s.resolveEditableRepo(ctx, pds, t, actor, wantPublish)
	if err != nil {
		return nil, err
	}
	if in.Visibility != nil && *in.Visibility == "private" && !repo.IsPrivate() {
		return nil, errors.New("cannot make a public repository private")
	}

	key := strings.ToLower(backend.StringValue(repo.Value.Name))
	repoDID := backend.StringValue(repo.Value.RepoDid)
	publishState, publishing, err := s.preparePublishState(ctx, pds, actor, repo, key, repoDID, wantPublish)
	if err != nil {
		return nil, err
	}

	warnings, err := s.applyAndFinalizeRepoEdit(ctx, pds, actor, repo, key, repoDID, in, normalizedSpindle, publishing, publishState)
	if err != nil {
		return nil, err
	}

	result := &backend.RepoEditResult{URI: repo.URI, Warnings: warnings}
	if in.Description != nil {
		result.Description = *in.Description
	}
	return result, nil
}

func (s *Service) applyAndFinalizeRepoEdit(
	ctx context.Context,
	pds backend.PDSClient,
	actor string,
	repo *tangled.Repo,
	key, repoDID string,
	in EditRepoInput,
	normalizedSpindle *string,
	publishing bool,
	publishState publishDeclarationState,
) ([]string, error) {
	warnings, err := s.applyRepoManifestEdits(ctx, repo, in, normalizedSpindle, publishing)
	var publishAttestErr error
	if err != nil {
		_, rollbackFailed := errors.AsType[*backend.AttestationRollbackFailedError](err)
		if !publishing || !rollbackFailed {
			return nil, err
		}
		// Publication is irreversible on the knot: finish the public
		// declaration transition before surfacing the attestation error.
		publishAttestErr = err
	}

	postWarnings, err := s.finalizeRepoEdit(ctx, pds, actor, repo, key, repoDID, normalizedSpindle, publishing, publishState)
	if err != nil {
		if publishAttestErr != nil {
			return nil, fmt.Errorf("%w; %w", err, publishAttestErr)
		}
		return nil, err
	}
	if publishAttestErr != nil {
		return nil, publishAttestErr
	}
	return append(warnings, postWarnings...), nil
}

func (s *Service) preparePublishState(
	ctx context.Context,
	pds backend.PDSClient,
	actor string,
	repo *tangled.Repo,
	key, repoDID string,
	wantPublish bool,
) (publishDeclarationState, bool, error) {
	if !wantPublish {
		return publishDeclarationState{}, false, nil
	}
	state, err := s.inspectPublishDeclarations(ctx, pds, actor, repo, key, repoDID)
	if err != nil {
		return publishDeclarationState{}, false, err
	}
	publishing := repo.IsPrivate() || state.hasPocketDeclaration || !state.hasPublicDeclaration
	return state, publishing, nil
}

func validateAndNormalizeEditRepoInput(in *EditRepoInput) error {
	if in.ContributionPolicy != nil {
		if err := validateContributionPolicy(*in.ContributionPolicy); err != nil {
			return err
		}
	}
	if in.Visibility != nil {
		if err := validateVisibility(*in.Visibility); err != nil {
			return err
		}
	}
	if in.Spindle != nil {
		value, err := normalizeSpindleValue(*in.Spindle)
		if err != nil {
			return err
		}
		in.Spindle = &value
	}
	return validateAndNormalizeEditRepoTopics(in)
}

func validateAndNormalizeEditRepoTopics(in *EditRepoInput) error {
	if in.Topics != nil && (len(in.AddLabels) > 0 || len(in.RemoveLabels) > 0) {
		return errors.New("cannot combine replacing or clearing topics with adding or removing individual topics")
	}
	if in.Topics != nil {
		topics, err := normalizeReplacementTopics(*in.Topics)
		if err != nil {
			return err
		}
		in.Topics = &topics
	}
	if len(in.AddLabels) > 0 {
		added, err := validateAddedTopics(in.AddLabels)
		if err != nil {
			return err
		}
		in.AddLabels = added
	}
	return nil
}

func (s *Service) inspectPublishDeclarations(
	ctx context.Context,
	pds backend.PDSClient,
	actor string,
	repo *tangled.Repo,
	key, repoDID string,
) (publishDeclarationState, error) {
	var state publishDeclarationState
	hasPublic, err := checkPublicPublishDeclaration(ctx, pds, actor, backend.StringValue(repo.Value.Name), key, repoDID)
	if err != nil {
		return state, err
	}
	state.hasPublicDeclaration = hasPublic

	hasPocket, createdAt, err := s.checkPocketPublishDeclaration(ctx, pds, repo, key, repoDID, hasPublic)
	if err != nil {
		return state, err
	}
	state.hasPocketDeclaration = hasPocket
	if createdAt == "" {
		createdAt = backend.NowString()
	}
	state.createdAt = createdAt
	return state, nil
}

func checkPublicPublishDeclaration(ctx context.Context, pds backend.PDSClient, actor, repoName, key, repoDID string) (bool, error) {
	existingPDS, err := pds.GetRecord(ctx, actor, tangled.DeclarationCollection, key)
	if err != nil {
		if backend.IsRecordNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("check public repository declaration: %w", err)
	}
	var declaration struct {
		Repo string `json:"repo"`
	}
	data, err := json.Marshal(existingPDS.Value)
	if err != nil {
		return false, err
	}
	if err = json.Unmarshal(data, &declaration); err != nil {
		return false, err
	}
	if declaration.Repo != repoDID {
		return false, fmt.Errorf("a public repository named %q already exists in your account", repoName)
	}
	return true, nil
}

func (s *Service) checkPocketPublishDeclaration(
	ctx context.Context,
	pds backend.PDSClient,
	repo *tangled.Repo,
	key, repoDID string,
	hasPublicDeclaration bool,
) (bool, string, error) {
	pocketDecl, pocketErr := s.GetPocketDeclaration(ctx, pds, key)
	switch {
	case pocketErr == nil:
		var declaration struct {
			Repo      string `json:"repo"`
			CreatedAt string `json:"createdAt"`
		}
		if err := json.Unmarshal(pocketDecl.Value, &declaration); err != nil {
			return false, "", err
		}
		if declaration.Repo == repoDID {
			return true, declaration.CreatedAt, nil
		}
		if repo.IsPrivate() || !hasPublicDeclaration {
			return false, "", fmt.Errorf("private repository declaration no longer matches %s", repoDID)
		}
		return false, "", nil
	case !backend.IsRecordNotFound(pocketErr) && (repo.IsPrivate() || !hasPublicDeclaration):
		return false, "", fmt.Errorf("read private repository declaration before publishing: %w", pocketErr)
	case repo.IsPrivate() && !hasPublicDeclaration:
		return false, "", fmt.Errorf("read private repository declaration before publishing: %w", pocketErr)
	default:
		return false, "", nil
	}
}

func (s *Service) applyRepoManifestEdits(
	ctx context.Context,
	repo *tangled.Repo,
	in EditRepoInput,
	normalizedSpindle *string,
	publishing bool,
) ([]string, error) {
	hasMetadataEdits := in.Description != nil || in.Website != nil || normalizedSpindle != nil || in.ContributionPolicy != nil || in.Topics != nil || len(in.AddLabels) > 0 || len(in.RemoveLabels) > 0
	if !hasMetadataEdits && (!publishing || !repo.IsPrivate()) {
		return nil, nil
	}
	// Only pure metadata manifest edits have atomic CAS protection on the knot;
	// publication is irreversible and contributionPolicy/spindle mutate the
	// knot's meta-registry before checking the manifest swap CID.
	allowRollback := !publishing && in.ContributionPolicy == nil && normalizedSpindle == nil
	return s.editManifest(ctx, repo, allowRollback, func(record map[string]any) error {
		return applyRepoManifestFields(record, in, normalizedSpindle, publishing && repo.IsPrivate())
	})
}

func applyRepoManifestFields(record map[string]any, in EditRepoInput, normalizedSpindle *string, publishPrivate bool) error {
	if in.Description != nil {
		setOrDelete(record, "description", *in.Description)
	}
	if in.Website != nil {
		setOrDelete(record, "website", *in.Website)
	}
	if normalizedSpindle != nil {
		setOrDelete(record, "spindle", *normalizedSpindle)
	}
	if in.ContributionPolicy != nil {
		record["contributionPolicy"] = *in.ContributionPolicy
	}
	if publishPrivate {
		record["visibility"] = "public"
		if in.ContributionPolicy == nil {
			record["contributionPolicy"] = "anyone"
		}
	}
	if err := applyRepoManifestTopics(record, in); err != nil {
		return err
	}
	delete(record, "defaultBranch")
	return nil
}

func applyRepoManifestTopics(record map[string]any, in EditRepoInput) error {
	switch {
	case in.Topics != nil:
		setOrDeleteTopics(record, *in.Topics)
		return nil
	case len(in.AddLabels) > 0 || len(in.RemoveLabels) > 0:
		topics, err := mergeRepoTopics(topicsFromRecord(record["topics"]), in.AddLabels, in.RemoveLabels)
		if err != nil {
			return err
		}
		setOrDeleteTopics(record, topics)
		return nil
	default:
		return nil
	}
}

func setOrDeleteTopics(record map[string]any, topics []string) {
	if len(topics) == 0 {
		delete(record, "topics")
		return
	}
	record["topics"] = append([]string(nil), topics...)
}

func mergeRepoTopics(existing, added, removed []string) ([]string, error) {
	topics := append([]string(nil), existing...)
	seen := make(map[string]bool, len(topics)+len(added))
	for _, topic := range topics {
		seen[topic] = true
	}
	for _, topic := range added {
		if !seen[topic] {
			seen[topic] = true
			topics = append(topics, topic)
		}
	}
	if len(removed) > 0 {
		topics = filterOutTopics(topics, removed)
	}
	if len(topics) > MaxRepoTopics {
		return nil, fmt.Errorf("repository cannot have more than %d topics", MaxRepoTopics)
	}
	return topics, nil
}

func filterOutTopics(topics, removed []string) []string {
	gone := make(map[string]bool, len(removed))
	for _, topic := range removed {
		gone[topic] = true
	}
	filtered := topics[:0]
	for _, topic := range topics {
		if !gone[topic] {
			filtered = append(filtered, topic)
		}
	}
	return filtered
}

func (s *Service) finalizeRepoEdit(
	ctx context.Context,
	pds backend.PDSClient,
	actor string,
	repo *tangled.Repo,
	key, repoDID string,
	normalizedSpindle *string,
	publishing bool,
	publishState publishDeclarationState,
) ([]string, error) {
	var warnings []string
	if publishing {
		if !publishState.hasPublicDeclaration {
			declRecord := map[string]any{
				"$type":     tangled.DeclarationCollection,
				"repo":      repoDID,
				"createdAt": publishState.createdAt,
			}
			declURI, declCID, err := pds.CreateRecord(ctx, atproto.PutRecordInput{
				Repo: actor, Collection: tangled.DeclarationCollection, Rkey: key, Record: declRecord,
			})
			if err != nil {
				return nil, fmt.Errorf("repository is already public, but creating public declaration failed: %w", err)
			}
			indexCtx, cancel := context.WithTimeout(ctx, s.RequestTimeout())
			defer cancel()
			if err = s.Appview.AwaitRecord(indexCtx, declURI, declCID); err != nil {
				warnings = append(warnings, fmt.Sprintf("repository published, but public listing indexing is pending: %v", err))
			}
		}
		if publishState.hasPocketDeclaration {
			if err := s.DeletePocketRecord(ctx, pds, tangled.DeclarationCollection, key); err != nil {
				warnings = append(warnings, fmt.Sprintf("repository published, but removing old private declaration failed: %v", err))
			}
		}
		return warnings, nil
	}
	if repo.IsPrivate() && normalizedSpindle != nil && *normalizedSpindle != "" {
		if err := s.DeclarePrivateRepoOnSpindle(ctx, pds, *normalizedSpindle, repoDID); err != nil {
			warnings = append(warnings, fmt.Sprintf("repository settings saved. Could not register the repository with Spindle: %v", err))
		}
	}
	return warnings, nil
}

// resolveEditableRepo verifies ownership, allowing a resumed `--visibility public`
// call to recover when the Knot manifest is already public but the declaration
// still lives in Pocket.
func (s *Service) resolveEditableRepo(ctx context.Context, pds backend.PDSClient, t backend.Target, actor string, resumingPublish bool) (*tangled.Repo, error) {
	repo, err := s.RequireOwnedRepo(ctx, t, actor)
	if err == nil || !resumingPublish {
		return repo, err
	}
	resolved, resolveErr := s.ResolveRepo(ctx, t)
	if resolveErr != nil || resolved.OwnerDID != actor {
		return nil, err
	}
	key := strings.ToLower(backend.StringValue(resolved.Value.Name))
	claim, pocketErr := s.GetPocketDeclaration(ctx, pds, key)
	if pocketErr != nil {
		return nil, err
	}
	var declaration struct {
		Repo string `json:"repo"`
	}
	if unmarshalErr := json.Unmarshal(claim.Value, &declaration); unmarshalErr != nil || declaration.Repo != backend.StringValue(resolved.Value.RepoDid) {
		return nil, err
	}
	return resolved, nil
}

func normalizeSpindleValue(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if !strings.HasPrefix(value, "did:") {
		did, err := spindle.ServiceDID(value)
		if err != nil {
			return "", err
		}
		value = did
	}
	if _, err := syntax.ParseDID(value); err != nil {
		return "", err
	}
	return value, nil
}

func validateVisibility(visibility string) error {
	if visibility != "public" && visibility != "private" {
		return errors.New("visibility must be public or private")
	}
	return nil
}

func validateContributionPolicy(policy string) error {
	if policy != "" && policy != "anyone" && policy != "members" && policy != "collaborators" {
		return errors.New("contribution policy must be anyone, members or collaborators")
	}
	return nil
}

func (s *Service) editManifest(ctx context.Context, repo *tangled.Repo, allowRollback bool, mutate func(map[string]any) error) ([]string, error) {
	reader, err := s.KnotReader(ctx, repo)
	if err != nil {
		return nil, err
	}
	found, err := reader.GetRecord(ctx, backend.StringValue(repo.Value.RepoDid), tangled.RepoCollection, "self")
	if err != nil {
		return nil, err
	}
	if found.CID == nil {
		return nil, errors.New("manifest response omitted CID")
	}
	record, err := repoRecordMap(found.Value)
	if err != nil {
		return nil, err
	}
	var undo socialUndo
	if allowRollback {
		previousRecord, cloneErr := cloneRecordWithoutEditor(record)
		if cloneErr != nil {
			return nil, cloneErr
		}
		undo = socialUndo{kind: undoRestore, collection: tangled.RepoCollection, rkey: "self", previousRecord: previousRecord}
	}
	if err = mutate(record); err != nil {
		return nil, err
	}
	_, warnings, err := s.socialProcedureWithUndo(ctx, repo, "com.atproto.repo.putRecord", map[string]any{"collection": tangled.RepoCollection, "rkey": "self", "swapRecord": found.CID.String(), "record": record}, undo)
	return warnings, err
}

func setOrDelete(record map[string]any, field, value string) {
	if value == "" {
		delete(record, field)
		return
	}
	record[field] = value
}

func repoRecordMap(value any) (map[string]any, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode repository record: %w", err)
	}
	var record map[string]any
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, fmt.Errorf("decode repository record: %w", err)
	}
	if record == nil {
		return nil, errors.New("repository record is not an object")
	}
	return record, nil
}

func validateTopicValue(topic string) error {
	if strings.TrimSpace(topic) == "" {
		return errors.New("topic cannot be empty")
	}
	if !utf8.ValidString(topic) {
		return errors.New("topic must be valid UTF-8")
	}
	if len(topic) > MaxTopicBytes {
		return fmt.Errorf("topic %q exceeds %d bytes", topic, MaxTopicBytes)
	}
	return nil
}

func normalizeReplacementTopics(values []string) ([]string, error) {
	out := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, raw := range values {
		topic := strings.TrimSpace(raw)
		if err := validateTopicValue(topic); err != nil {
			return nil, err
		}
		if seen[topic] {
			continue
		}
		seen[topic] = true
		out = append(out, topic)
	}
	if len(out) > MaxRepoTopics {
		return nil, fmt.Errorf("repository cannot have more than %d topics", MaxRepoTopics)
	}
	return out, nil
}

func validateAddedTopics(values []string) ([]string, error) {
	out := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, topic := range values {
		if err := validateTopicValue(topic); err != nil {
			return nil, err
		}
		if seen[topic] {
			continue
		}
		seen[topic] = true
		out = append(out, topic)
	}
	return out, nil
}

func topicsFromRecord(value any) []string {
	values, ok := value.([]any)
	if !ok {
		return nil
	}
	topics := make([]string, 0, len(values))
	for _, item := range values {
		if topic, ok := item.(string); ok {
			topics = append(topics, topic)
		}
	}
	return topics
}

// ListRepos lists repositories owned by an account handle or DID.
func (s *Service) ListRepos(ctx context.Context, handle string) (*backend.RepoListResult, error) {
	owner, err := s.TargetOwnerDID(ctx, backend.Target{Handle: handle})
	if err != nil {
		return nil, fmt.Errorf("resolve handle %q: %w", handle, err)
	}
	repos, err := s.Appview.ListRepos(ctx, owner)
	if err != nil {
		return nil, fmt.Errorf("list repos for %q: %w", handle, err)
	}
	if len(repos.Items) > 0 && handle == owner {
		handle = s.OwnerHandle(ctx, owner)
	}
	warnings := backend.RecordWarnings(repos.Warnings)
	for index := range repos.Items {
		repo := &repos.Items[index]
		host, err := s.RepositoryHost(ctx, backend.StringValue(repo.Value.RepoDid))
		if err != nil {
			warnings = append(warnings, backend.RecordWarning{URI: repo.URI, Error: err.Error()})
		} else {
			repo.Value.Knot = host
		}
	}
	return &backend.RepoListResult{Items: buildRepoItems(repos.Items, handle), Warnings: warnings}, nil
}

func buildRepoItems(items []tangled.Repo, author string) []backend.RepoItem {
	canonicalRepos := canonicalRepoItems(items)
	result := make([]backend.RepoItem, 0, len(canonicalRepos))
	for _, tangledRepo := range canonicalRepos {
		name := backend.StringValue(tangledRepo.Value.Name)
		if name == "" {
			// Fall back to the rkey segment of the at:// URI.
			if idx := strings.LastIndex(tangledRepo.URI, "/"); idx != -1 {
				name = tangledRepo.URI[idx+1:]
			}
		}
		result = append(result, backend.RepoItem{
			Name:        name,
			URI:         tangledRepo.URI,
			Author:      author,
			Knot:        tangledRepo.Value.Knot,
			Description: backend.StringValue(tangledRepo.Value.Description),
			CreatedAt:   tangledRepo.Value.CreatedAt,
			RepoDid:     backend.StringValue(tangledRepo.Value.RepoDid),
			Private:     tangledRepo.IsPrivate(),
		})
	}
	return result
}

// canonicalRepoItems returns one record per repository DID. Renamed repositories
// retain old records as aliases; the record keyed by its name is current.
func canonicalRepoItems(items []tangled.Repo) []tangled.Repo {
	result := make([]tangled.Repo, 0, len(items))
	indexesByRepoDID := make(map[string]int)
	for _, repo := range items {
		repoDID := backend.StringValue(repo.Value.RepoDid)
		if repoDID == "" {
			result = append(result, repo)
			continue
		}

		resultIndex, found := indexesByRepoDID[repoDID]
		if !found {
			indexesByRepoDID[repoDID] = len(result)
			result = append(result, repo)
			continue
		}
		if isCanonicalRepoRecord(repo) && !isCanonicalRepoRecord(result[resultIndex]) {
			result[resultIndex] = repo
		}
	}
	return result
}

func isCanonicalRepoRecord(repo tangled.Repo) bool {
	name := backend.StringValue(repo.Value.Name)
	return name != "" && backend.ExtractRKey(repo.URI) == "self"
}

// ListCollaborators lists the collaborator grants on a repository.
func (s *Service) ListCollaborators(ctx context.Context, t backend.Target) (*backend.CollaboratorListResult, error) {
	if s.ReadVia == "knot" {
		return s.listCollaboratorsDirectViaKnot(ctx, t)
	}
	repoDID, err := s.RepoDID(ctx, t)
	if err != nil {
		return nil, err
	}
	list, err := s.Appview.ListCollaborators(ctx, repoDID)
	if err != nil {
		return nil, fmt.Errorf("list collaborators for %q: %w", t.String(), err)
	}
	items := make([]backend.Collaborator, 0, len(list.Items))
	for _, entry := range list.Items {
		items = append(items, backend.Collaborator{
			Subject:        s.ResolveAuthor(ctx, entry.Subject),
			AddedBy:        s.ResolveAuthor(ctx, entry.AddedBy),
			CreatedAt:      entry.CreatedAt,
			VerifiedAt:     entry.VerifiedAt,
			EffectiveSince: entry.EffectiveSince,
		})
	}
	return &backend.CollaboratorListResult{
		Items:    items,
		Total:    list.Total,
		Warnings: backend.RecordWarnings(list.Warnings),
	}, nil
}

// AddCollaborator grants collaborator access on a repository owned by the
// active account. Collaborator grants are maintained directly by the Knot and
// are not attested on the owner's PDS.
func (s *Service) AddCollaborator(ctx context.Context, t backend.Target, user string) (*backend.CollaboratorChangeResult, error) {
	return s.changeCollaborator(ctx, t, user, true)
}

// RemoveCollaborator revokes collaborator access on a repository owned by the
// active account.
func (s *Service) RemoveCollaborator(ctx context.Context, t backend.Target, user string) (*backend.CollaboratorChangeResult, error) {
	return s.changeCollaborator(ctx, t, user, false)
}

func (s *Service) changeCollaborator(ctx context.Context, t backend.Target, user string, add bool) (*backend.CollaboratorChangeResult, error) {
	trimmed := strings.TrimPrefix(strings.TrimSpace(user), "@")
	if trimmed == "" {
		return nil, errors.New("collaborator handle or DID is required")
	}
	pds, actor, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := s.RequireOwnedRepo(ctx, t, actor)
	if err != nil {
		return nil, err
	}
	subject, err := s.resolveCollaboratorSubject(ctx, trimmed)
	if err != nil {
		return nil, err
	}
	repoLabel := s.collaboratorRepoLabel(ctx, t, repo)
	if subject.DID == repo.OwnerDID {
		if add {
			return nil, fmt.Errorf("%s is already the owner of %s", subject.Handle, repoLabel)
		}
		return nil, fmt.Errorf("%s is the owner of %s and cannot be removed as a collaborator", subject.Handle, repoLabel)
	}
	if err = s.requireNative(ctx, repo); err != nil {
		return nil, err
	}
	repoDID := backend.StringValue(repo.Value.RepoDid)
	uri := "at://" + repoDID + "/" + tangled.CollaboratorCollection + "/" + subject.DID
	if _, err = syntax.ParseATURI(uri); err != nil {
		return nil, fmt.Errorf("invalid collaborator record URI %q: %w", uri, err)
	}

	method := "com.atproto.repo.deleteRecord"
	action := "removed"
	input := map[string]any{
		"repo":       repoDID,
		"collection": tangled.CollaboratorCollection,
		"rkey":       subject.DID,
	}
	if add {
		method = "com.atproto.repo.createRecord"
		action = "added"
		input["record"] = map[string]any{
			"$type":     tangled.CollaboratorCollection,
			"createdAt": backend.NowString(),
		}
	}

	token, err := pds.GetServiceAuth(ctx, repoDID, method)
	if err != nil {
		return nil, fmt.Errorf("authorize %s; renew OAuth grants with tg auth login if needed: %w", method, err)
	}
	if err = s.Knot.New(repo.Value.Knot, token).Procedure(ctx, method, input, nil); err != nil {
		if !add && isCollaboratorRecordNotFound(err) {
			return nil, fmt.Errorf("%s is not a collaborator of %s: %w", subject.Handle, repoLabel, err)
		}
		if add {
			return nil, fmt.Errorf("add collaborator %s to %s: %w", subject.Handle, repoLabel, err)
		}
		return nil, fmt.Errorf("remove collaborator %s from %s: %w", subject.Handle, repoLabel, err)
	}
	return &backend.CollaboratorChangeResult{
		Repo:    repoLabel,
		RepoDID: repoDID,
		Subject: subject,
		URI:     uri,
		Action:  action,
	}, nil
}

func (s *Service) resolveCollaboratorSubject(ctx context.Context, trimmed string) (backend.Author, error) {
	if strings.HasPrefix(trimmed, "did:") {
		parsed, err := syntax.ParseDID(trimmed)
		if err != nil {
			return backend.Author{}, fmt.Errorf("invalid collaborator DID %q: %w", trimmed, err)
		}
		did := parsed.String()
		if _, err = syntax.ParseRecordKey(did); err != nil {
			return backend.Author{}, fmt.Errorf("collaborator DID %q cannot be used as a record key: %w", did, err)
		}
		return s.ResolveAuthor(ctx, did), nil
	}
	handle, err := syntax.ParseHandle(trimmed)
	if err != nil || handle.IsInvalidHandle() {
		return backend.Author{}, fmt.Errorf("invalid collaborator handle %q", trimmed)
	}
	normalized := handle.Normalize().String()
	ident, err := s.Resolver.ResolveHandle(ctx, normalized)
	if err != nil {
		return backend.Author{}, fmt.Errorf("resolve collaborator %q: %w", normalized, err)
	}
	if ident == nil {
		return backend.Author{}, fmt.Errorf("resolve collaborator %q: empty identity", normalized)
	}
	did, err := syntax.ParseDID(ident.DID.String())
	if err != nil {
		return backend.Author{}, fmt.Errorf("invalid collaborator DID %q: %w", ident.DID.String(), err)
	}
	didStr := did.String()
	if _, err = syntax.ParseRecordKey(didStr); err != nil {
		return backend.Author{}, fmt.Errorf("collaborator DID %q cannot be used as a record key: %w", didStr, err)
	}
	resolvedHandle := normalized
	if !ident.Handle.IsInvalidHandle() && ident.Handle.String() != "" {
		resolvedHandle = ident.Handle.String()
	}
	return backend.Author{DID: didStr, Handle: resolvedHandle}, nil
}

func (s *Service) collaboratorRepoLabel(ctx context.Context, t backend.Target, repo *tangled.Repo) string {
	if t.Handle != "" && t.Repo != "" {
		return t.String()
	}
	if name := backend.StringValue(repo.Value.Name); name != "" {
		return s.OwnerHandle(ctx, repo.OwnerDID) + "/" + name
	}
	return backend.StringValue(repo.Value.RepoDid)
}

func isCollaboratorRecordNotFound(err error) bool {
	var e *atclient.APIError
	if !errors.As(err, &e) {
		return false
	}
	return e.Name == "RecordNotFound" && (e.StatusCode == http.StatusBadRequest || e.StatusCode == http.StatusNotFound)
}

func (s *Service) listCollaboratorsDirectViaKnot(ctx context.Context, t backend.Target) (*backend.CollaboratorListResult, error) {
	repo, err := s.ResolveRepoDirectViaKnot(ctx, t)
	if err != nil {
		return nil, err
	}
	repoDID := backend.StringValue(repo.Value.RepoDid)
	reader, err := s.KnotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "com.atproto.repo.listRecords")
	if err != nil {
		return nil, err
	}
	items := []backend.Collaborator{}
	seenCursors := make(map[string]bool)
	cursor := ""
	for range backend.MaxRecordHistoryPages {
		page, pageErr := reader.ListRecords(ctx, repoDID, tangled.CollaboratorCollection, atproto.ListRecordsOpts{
			Limit:  100,
			Cursor: cursor,
		})
		if pageErr != nil {
			return nil, fmt.Errorf("list collaborators for %q: %w", t.String(), pageErr)
		}
		for _, rec := range page.Records {
			subjectDID, addedByDID, createdAt := decodeKnotCollaborator(rec)
			if subjectDID == "" {
				continue
			}
			items = append(items, backend.Collaborator{
				Subject:   s.ResolveAuthor(ctx, subjectDID),
				AddedBy:   s.ResolveAuthor(ctx, addedByDID),
				CreatedAt: createdAt,
			})
		}
		nextCursor, done, cursorErr := backend.NextPaginationCursor(page.Cursor, len(page.Records), seenCursors, "knot collaborator")
		if cursorErr != nil {
			return nil, cursorErr
		}
		if done {
			total := int64(len(items))
			return &backend.CollaboratorListResult{Items: items, Total: &total}, nil
		}
		cursor = nextCursor
	}
	return nil, fmt.Errorf("knot collaborator list exceeded %d pages", backend.MaxRecordHistoryPages)
}

func decodeKnotCollaborator(rec atproto.RecordItem) (subjectDID, addedByDID, createdAt string) {
	raw, err := json.Marshal(rec.Value)
	if err == nil {
		var payload struct {
			Subject   string `json:"subject"`
			AddedBy   string `json:"addedBy"`
			Editor    string `json:"x-tngl-editor"`
			CreatedAt string `json:"createdAt"`
		}
		if json.Unmarshal(raw, &payload) == nil {
			subjectDID = payload.Subject
			addedByDID = payload.AddedBy
			if addedByDID == "" {
				addedByDID = payload.Editor
			}
			createdAt = payload.CreatedAt
		}
	}
	if subjectDID == "" {
		if idx := strings.LastIndex(rec.URI, "/"); idx >= 0 {
			subjectDID = rec.URI[idx+1:]
		}
	}
	return subjectDID, addedByDID, createdAt
}
