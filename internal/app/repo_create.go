package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/internal/gitutil"
	"github.com/alyraffauf/tg/knot"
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

// CreateRepo provisions a repository and performs requested local Git setup.
func (s *Service) CreateRepo(ctx context.Context, in CreateRepoInput) (*RepoCreateResult, error) {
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
	result := &RepoCreateResult{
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
		knotHost, err := parseKnotHostname(in.KnotHost)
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
	result *RepoCreateResult,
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
	pds, actor, err := s.authenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	host := in.KnotHost
	if host == "" {
		host = DefaultKnot
	}
	key := strings.ToLower(in.Name)
	if err = s.checkRepoCreationPreconditions(ctx, pds, actor, host, key, in.Private); err != nil {
		return nil, err
	}
	token, err := pds.GetServiceAuth(ctx, serviceDID(host), "org.tangled.repo.createRepo")
	if err != nil {
		return nil, err
	}
	did, err := s.knot.New(host, token).CreateRepo(ctx, knot.CreateRepoInput{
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
		Handle:   s.ownerHandle(ctx, actor),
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
		if spindleErr := s.declarePrivateRepoOnSpindle(ctx, pds, in.Spindle, did); spindleErr != nil {
			provisioned.Warnings = append(provisioned.Warnings, fmt.Sprintf("private repository created, but registering with Spindle failed: %v", spindleErr))
		}
	}
	return provisioned, nil
}

func (s *Service) checkRepoCreationPreconditions(ctx context.Context, pds pdsClient, actor, host, key string, private bool) error {
	if private {
		if err := s.requirePrivateReposCapability(ctx, host); err != nil {
			return err
		}
	}
	if _, err := pds.GetRecord(ctx, actor, tangled.DeclarationCollection, key); err == nil {
		return fmt.Errorf("repository declaration %q already exists", key)
	} else if !isRecordNotFound(err) {
		return fmt.Errorf("check repository declaration: %w", err)
	}
	if private {
		if _, err := s.getPocketDeclaration(ctx, pds, key); err == nil {
			return fmt.Errorf("private repository declaration %q already exists", key)
		} else if !isRecordNotFound(err) {
			return fmt.Errorf("check private repository declaration: %w", err)
		}
	}
	return nil
}

func (s *Service) applyInitialContributionPolicy(
	ctx context.Context,
	pds pdsClient,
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
	if isDefiniteRejection(err) {
		if cleanup := s.deleteProvisionedRepo(ctx, pds, host, in.Private, knot.DeleteRepoInput{Repo: did}); cleanup != nil {
			return false, fmt.Errorf("repository %s policy was rejected: %w; cleanup failed: %w", did, err, cleanup)
		}
		return true, fmt.Errorf("repository %s policy was rejected and the repository was deleted: %w", did, err)
	}
	return false, fmt.Errorf("repository %s was created without a declaration; policy setup could not be confirmed: %w; inspect it before retrying", did, err)
}

func (s *Service) declareProvisionedRepo(
	ctx context.Context,
	pds pdsClient,
	actor, host, did, key string,
	private bool,
	provisioned *provisionedRepo,
) (*provisionedRepo, error) {
	record := map[string]any{"$type": tangled.DeclarationCollection, "repo": did, "createdAt": nowString()}
	if private {
		return s.declarePrivateProvisionedRepo(ctx, pds, host, did, key, record, provisioned)
	}
	return s.declarePublicProvisionedRepo(ctx, pds, actor, host, did, key, record, provisioned)
}

func (s *Service) declarePrivateProvisionedRepo(
	ctx context.Context,
	pds pdsClient,
	host, did, key string,
	record map[string]any,
	provisioned *provisionedRepo,
) (*provisionedRepo, error) {
	if err := s.putPocketRecord(ctx, pds, tangled.DeclarationCollection, key, record); err != nil {
		return s.handleDeclarationWriteFailure(ctx, pds, host, did, true, "write private declaration", err, provisioned)
	}
	provisioned.Declared = true
	if err := s.refreshPrivateLease(ctx, pds, host, did); err != nil {
		provisioned.Warnings = append(provisioned.Warnings, fmt.Sprintf("private repository created, but indexer lease refresh failed: %v", err))
	}
	indexCtx, cancel := context.WithTimeout(ctx, s.requestTimeout())
	defer cancel()
	if err := s.awaitPrivateRepoIndexed(indexCtx, did); err != nil {
		provisioned.Warnings = append(provisioned.Warnings, fmt.Sprintf("private repository created. It may take time to appear in Tangled: %v", err))
	}
	return provisioned, nil
}

func (s *Service) declarePublicProvisionedRepo(
	ctx context.Context,
	pds pdsClient,
	actor, host, did, key string,
	record map[string]any,
	provisioned *provisionedRepo,
) (*provisionedRepo, error) {
	uri, cid, err := pds.CreateRecord(ctx, atproto.PutRecordInput{Repo: actor, Collection: tangled.DeclarationCollection, Rkey: key, Record: record})
	if err != nil {
		return s.handleDeclarationWriteFailure(ctx, pds, host, did, false, "write declaration", err, provisioned)
	}
	provisioned.Declared = true
	indexCtx, cancel := context.WithTimeout(ctx, s.requestTimeout())
	defer cancel()
	if err = s.appview.AwaitRecord(indexCtx, uri, cid); err != nil {
		provisioned.Warnings = append(provisioned.Warnings, fmt.Sprintf("repository saved, but indexing is pending: %v", err))
	}
	return provisioned, nil
}

func (s *Service) handleDeclarationWriteFailure(
	ctx context.Context,
	pds pdsClient,
	host, did string,
	private bool,
	action string,
	err error,
	provisioned *provisionedRepo,
) (*provisionedRepo, error) {
	if isDefiniteRejection(err) {
		if cleanup := s.deleteProvisionedRepo(ctx, pds, host, private, knot.DeleteRepoInput{Repo: did}); cleanup != nil {
			return provisioned, fmt.Errorf("%s: %w; repository %s cleanup failed: %w; inspect it before retrying", action, err, did, cleanup)
		}
		return nil, fmt.Errorf("%s: %w; repository %s was deleted", action, err, did)
	}
	return provisioned, fmt.Errorf("%s for repository %s: %w; inspect it before retrying", action, did, err)
}

func (s *Service) deleteProvisionedRepo(ctx context.Context, pds pdsClient, host string, private bool, in knot.DeleteRepoInput) error {
	audience := in.Repo
	if !private || audience == "" {
		audience = s.writeTokenAudience(ctx, host, in.Repo)
	}
	token, err := pds.GetServiceAuth(ctx, audience, "org.tangled.repo.deleteRepo")
	if err != nil {
		return err
	}
	return s.knot.New(host, token).DeleteRepo(ctx, in)
}

func (s *Service) setDefaultBranchFromDir(ctx context.Context, knotHost, repoDID, dir string) (string, error) {
	atClient, _, err := s.authenticatedPDS(ctx)
	if err != nil {
		return "", err
	}
	branch, err := s.git.CurrentBranch(ctx, dir)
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
	if err := s.git.PushNewRepo(ctx, gitutil.PushNewRepoParams{
		Dir: in.Dir, KnotHost: in.RemoteKnotHost, SSHPort: in.SSHPort,
		RepoDID: in.RepoDID, RemoteName: in.RemoteName, Direct: in.Direct,
	}); err != nil {
		return result, fmt.Errorf("push to new repository: %w", err)
	}
	return result, nil
}
