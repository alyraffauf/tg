package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/internal/gitutil"
	"github.com/alyraffauf/tg/tangled"
)

// Target identifies a repository by owner handle (or DID) and repo name.
type Target struct {
	Handle  string
	Repo    string
	RepoDID string
	// ownerDID preserves the verified owner when a repository DID was resolved.
	ownerDID string
}

func (t Target) String() string {
	if t.Handle == "" && t.Repo == "" && t.RepoDID != "" {
		return t.RepoDID
	}
	return t.Handle + "/" + t.Repo
}

// ParseTarget parses a "handle/repo", "did:plc:.../repo", or bare repository
// DID ("did:plc:...") argument.
func ParseTarget(arg string) (Target, error) {
	if !strings.Contains(arg, "/") {
		if did, err := syntax.ParseDID(arg); err == nil {
			return Target{RepoDID: did.String()}, nil
		}
		return Target{}, fmt.Errorf("expected handle/repo or repository DID, got %q", arg)
	}
	parts := strings.SplitN(arg, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" || strings.Contains(parts[1], "/") {
		return Target{}, fmt.Errorf("expected handle/repo or repository DID, got %q", arg)
	}
	return Target{Handle: parts[0], Repo: parts[1]}, nil
}

// TargetFromCWD detects the target using the service's Git client.
func (s *Service) TargetFromCWD(ctx context.Context) (Target, error) {
	target, _, err := s.targetFromCWD(ctx, false)
	return target, err
}

func (s *Service) repoFromCWD(ctx context.Context) (Target, *tangled.Repo, error) {
	return s.targetFromCWD(ctx, true)
}

func (s *Service) targetFromCWD(ctx context.Context, resolveHosted bool) (Target, *tangled.Repo, error) {
	candidates, err := s.git.DetectRepoCandidatesFromCWD(ctx)
	if err != nil {
		return Target{}, nil, fmt.Errorf("detect repo from current directory: %w", err)
	}
	var failures []string
	for _, candidate := range candidates {
		target, repo, resolveErr := s.resolveRepoCandidate(ctx, candidate, resolveHosted)
		if resolveErr != nil {
			failures = append(failures, resolveErr.Error())
			continue
		}
		return target, repo, nil
	}
	if len(candidates) > 0 && candidates[0].PreferredRemote != "" {
		return Target{}, nil, fmt.Errorf("preferred Git remote %q does not match a Tangled repository record: %s; run \"tg repo set-default --unset\" or pass the repository as handle/repo", candidates[0].PreferredRemote, strings.Join(failures, "; "))
	}
	return Target{}, nil, fmt.Errorf("no Git remote matches a Tangled repository record: %s; pass the repository as handle/repo", strings.Join(failures, "; "))
}

func (s *Service) resolveRepoCandidate(ctx context.Context, candidate gitutil.RepoContext, resolveHosted bool) (Target, *tangled.Repo, error) {
	if candidate.RepoDID != "" {
		target, repo, err := s.resolveRepoDID(ctx, candidate.RepoDID, candidate.KnotHost)
		if err != nil {
			return Target{}, nil, fmt.Errorf("%s: %w", candidate.RepoDID, err)
		}
		return target, repo, nil
	}
	target := Target{Handle: candidate.Handle, Repo: candidate.Repo}
	if candidate.KnotHost == "" && !resolveHosted {
		return target, nil, nil
	}
	repo, err := s.resolveRepo(ctx, target)
	if err != nil {
		return Target{}, nil, fmt.Errorf("%s: %w", target, err)
	}
	if candidate.KnotHost != "" {
		candidateHost, candidateErr := knotAuthorityFromHost(candidate.KnotHost)
		recordHost, recordErr := knotAuthorityFromHost(repo.Value.Knot)
		if candidateErr != nil || recordErr != nil || candidateHost != recordHost {
			return Target{}, nil, fmt.Errorf("%s: remote Knot %q does not match repository record Knot %q", target, candidate.KnotHost, repo.Value.Knot)
		}
	}
	return target, repo, nil
}

func (s *Service) resolveRepoDID(ctx context.Context, did, remoteHost string) (Target, *tangled.Repo, error) {
	repo, err := s.resolveRepo(ctx, Target{RepoDID: did})
	if err != nil {
		return Target{}, nil, err
	}
	endpoint, err := parseKnotServiceEndpoint(repo.RecordURL)
	if err != nil {
		return Target{}, nil, err
	}
	if remoteHost != "" {
		host, e := knotAuthorityFromHost(remoteHost)
		if e != nil || host != endpoint.Authority {
			return Target{}, nil, fmt.Errorf("remote Knot %q does not match repository DID Knot %q", remoteHost, endpoint.Authority)
		}
	}
	target, err := s.targetFromRepoDIDRecord(ctx, did, endpoint.Authority, repo)
	return target, repo, err
}

func repositoryKnotServiceURL(ident *identity.Identity) (string, error) {
	if ident == nil {
		return "", errors.New("missing repository identity")
	}
	service := ident.Services["atproto_pds"]
	if service.Type != "AtprotoPersonalDataServer" || service.URL == "" {
		return "", errors.New("repository DID has no AtprotoPersonalDataServer endpoint")
	}
	return service.URL, nil
}

type knotServiceEndpoint struct {
	Hostname  string
	Authority string
}

func parseKnotServiceEndpoint(raw string) (knotServiceEndpoint, error) {
	serviceURL, err := url.Parse(raw)
	if err != nil {
		return knotServiceEndpoint{}, fmt.Errorf("parse service endpoint %q: %w", raw, err)
	}
	if !isValidKnotServiceURL(serviceURL) {
		return knotServiceEndpoint{}, fmt.Errorf("repository DID service endpoint must be an HTTPS Knot URL, got %q", raw)
	}
	hostname, err := parseKnotHostname(serviceURL.Hostname())
	if err != nil {
		return knotServiceEndpoint{}, err
	}
	authority, err := formatKnotAuthority(hostname, serviceURL.Port())
	if err != nil {
		return knotServiceEndpoint{}, err
	}
	return knotServiceEndpoint{Hostname: hostname, Authority: authority}, nil
}

func isValidKnotServiceURL(serviceURL *url.URL) bool {
	path := serviceURL.EscapedPath()
	return serviceURL.Scheme == "https" &&
		serviceURL.Hostname() != "" &&
		serviceURL.User == nil &&
		serviceURL.RawQuery == "" &&
		!serviceURL.ForceQuery &&
		serviceURL.Fragment == "" &&
		(path == "" || path == "/")
}

func formatKnotAuthority(hostname, port string) (string, error) {
	if port == "" {
		return hostname, nil
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return "", fmt.Errorf("repository DID service endpoint has invalid HTTPS port %q", port)
	}
	if portNumber == 443 {
		return hostname, nil
	}
	return hostname + ":" + strconv.Itoa(portNumber), nil
}

func knotAuthorityFromHost(raw string) (string, error) {
	endpoint, err := parseKnotServiceEndpoint("https://" + raw)
	if err != nil {
		return "", err
	}
	return endpoint.Authority, nil
}

func (s *Service) targetFromRepoDIDRecord(ctx context.Context, did, host string, repo *tangled.Repo) (Target, error) {
	if repo == nil || repo.OwnerDID == "" || stringValue(repo.Value.RepoDid) != did {
		return Target{}, fmt.Errorf("repository metadata does not match DID %q", did)
	}
	if repo.Value.Knot != host {
		return Target{}, fmt.Errorf("repository Knot %q does not match DID Knot %q", repo.Value.Knot, host)
	}
	return Target{Handle: s.ownerHandle(ctx, repo.OwnerDID), Repo: stringValue(repo.Value.Name), RepoDID: did, ownerDID: repo.OwnerDID}, nil
}

func (s *Service) resolveRepo(ctx context.Context, t Target) (*tangled.Repo, error) {
	if s.logger != nil {
		s.logger.DebugContext(ctx, "resolving repository", "target", t.String(), "via", s.effectiveReadVia())
	}
	if s.readVia == "knot" {
		return s.resolveRepoDirectViaKnot(ctx, t)
	}
	repo, err := s.fetchAppviewRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	did := stringValue(repo.Value.RepoDid)
	ident, err := s.resolver.ResolveDID(ctx, did)
	if err != nil {
		return nil, fmt.Errorf("resolve repository DID: %w", err)
	}
	endpoint, gitURL, err := resolveRepositoryEndpoints(ident, did)
	if err != nil {
		return nil, err
	}
	if repo.Value.Knot != "" && repo.Value.Knot != endpoint.Hostname && repo.Value.Knot != endpoint.Authority {
		return nil, errors.New("bobbin Knot does not match repository DID")
	}
	repo.RecordURL = "https://" + endpoint.Authority
	repo.GitURL = gitURL
	repo.Value.Knot = endpoint.Authority
	if _, err = syntax.ParseDID(repo.OwnerDID); err != nil {
		return nil, fmt.Errorf("invalid repository owner: %w", err)
	}
	repo.DeclarationURI = "at://" + repo.OwnerDID + "/" + tangled.DeclarationCollection + "/" + strings.ToLower(stringValue(repo.Value.Name))
	if s.logger != nil {
		s.logger.Log(ctx, LevelTrace, "resolved repository", "target", t.String(), "repo_did", did, "knot", endpoint.Authority, "private", repo.IsPrivate())
	}
	return repo, nil
}

func (s *Service) effectiveReadVia() string {
	if s != nil && s.readVia != "" {
		return s.readVia
	}
	return "bobbin"
}

func (s *Service) fetchAppviewRepo(ctx context.Context, t Target) (*tangled.Repo, error) {
	var repo *tangled.Repo
	var err error
	var expectedOwner string
	if t.RepoDID != "" {
		repo, err = s.appview.GetRepoByDID(ctx, t.RepoDID)
	} else {
		var owner string
		owner, err = s.targetOwnerDID(ctx, t)
		if err != nil {
			return nil, err
		}
		expectedOwner = owner
		repo, err = s.appview.GetRepo(ctx, "at://"+owner+"/"+tangled.DeclarationCollection+"/"+strings.ToLower(t.Repo))
	}
	if err != nil {
		return nil, err
	}
	if repo == nil || stringValue(repo.Value.RepoDid) == "" {
		return nil, errors.New("appview returned no repository DID")
	}
	if expectedOwner != "" && (repo.OwnerDID != expectedOwner || !strings.EqualFold(stringValue(repo.Value.Name), t.Repo)) {
		return nil, errors.New("appview returned a different repository declaration")
	}
	if t.RepoDID != "" && t.RepoDID != stringValue(repo.Value.RepoDid) {
		return nil, errors.New("appview returned a different repository DID")
	}
	return repo, nil
}

func resolveRepositoryEndpoints(ident *identity.Identity, did string) (knotServiceEndpoint, string, error) {
	recordURL, err := repositoryKnotServiceURL(ident)
	if err != nil {
		return knotServiceEndpoint{}, "", err
	}
	endpoint, err := parseKnotServiceEndpoint(recordURL)
	if err != nil {
		return knotServiceEndpoint{}, "", err
	}
	gitService, hasGitService := ident.Services["tangled_knot"]
	gitEndpoint := gitService.URL
	if !hasGitService {
		// Legacy repository DIDs identify their Knot only through atproto_pds.
		gitEndpoint = "https://" + endpoint.Authority + "/" + did
	} else if gitService.Type != "TangledKnot" || gitEndpoint == "" {
		return knotServiceEndpoint{}, "", errors.New("repository DID has no TangledKnot endpoint")
	}
	gitURL, err := url.Parse(gitEndpoint)
	if err != nil || gitURL.Scheme != "https" || gitURL.User != nil || gitURL.RawQuery != "" || gitURL.ForceQuery || gitURL.Fragment != "" {
		return knotServiceEndpoint{}, "", fmt.Errorf("invalid or mismatched repository Git endpoint %q", gitEndpoint)
	}
	gitAuthority, err := knotAuthorityFromHost(gitURL.Host)
	if err != nil || gitAuthority != endpoint.Authority {
		return knotServiceEndpoint{}, "", fmt.Errorf("invalid or mismatched repository Git endpoint %q", gitEndpoint)
	}
	return endpoint, gitURL.String(), nil
}

func (s *Service) verifyRepositoryClaim(ctx context.Context, repo *tangled.Repo) error {
	did := stringValue(repo.Value.RepoDid)
	name := stringValue(repo.Value.Name)
	if repo.IsPrivate() {
		return s.verifyPrivateRepositoryClaim(ctx, repo, did, name)
	}
	pds, owner, err := s.publicPDS(ctx, repo.OwnerDID)
	if err != nil {
		return err
	}
	claim, err := pds.GetRecord(ctx, owner, tangled.DeclarationCollection, strings.ToLower(name))
	if err != nil {
		return fmt.Errorf("verify repository declaration: %w", err)
	}
	var declaration struct {
		Repo string `json:"repo"`
	}
	data, err := json.Marshal(claim.Value)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(data, &declaration); err != nil {
		return err
	}
	if declaration.Repo != did {
		return errors.New("owner declaration does not point back to repository DID")
	}
	return nil
}

func (s *Service) verifyPrivateRepositoryClaim(ctx context.Context, repo *tangled.Repo, did, name string) error {
	pds, actor, err := s.authenticatedPDS(ctx)
	if err != nil {
		return err
	}
	if actor == repo.OwnerDID {
		var claim *tangled.PocketRecord
		claim, err = s.getPocketDeclaration(ctx, pds, strings.ToLower(name))
		if err != nil {
			return fmt.Errorf("verify private repository declaration: %w", err)
		}
		var declaration struct {
			Repo string `json:"repo"`
		}
		if err = json.Unmarshal(claim.Value, &declaration); err != nil {
			return err
		}
		if declaration.Repo != did {
			return errors.New("owner declaration does not point back to repository DID")
		}
		return nil
	}
	// Collaborators cannot read the owner's Pocket. Verify the manifest on the
	// repository's Knot.
	client, err := s.knotReader(ctx, repo)
	if err != nil {
		return err
	}
	found, err := client.GetRecord(ctx, did, tangled.RepoCollection, "self")
	if err != nil {
		return fmt.Errorf("verify private repository manifest: %w", err)
	}
	data, err := json.Marshal(found.Value)
	if err != nil {
		return err
	}
	var manifest tangled.Manifest
	if err = json.Unmarshal(data, &manifest); err != nil {
		return err
	}
	if manifest.Declaration.Owner != repo.OwnerDID || !strings.EqualFold(manifest.Declaration.Name, name) {
		return errors.New("private repository manifest does not match claimed owner or name")
	}
	return nil
}

func (s *Service) resolveVerifiedRepo(ctx context.Context, t Target) (*tangled.Repo, error) {
	repo, err := s.resolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	if err := s.verifyRepositoryClaim(ctx, repo); err != nil {
		return nil, err
	}
	return repo, nil
}

func (s *Service) targetOwnerDID(ctx context.Context, t Target) (string, error) {
	if t.ownerDID != "" {
		return t.ownerDID, nil
	}
	if did, err := syntax.ParseDID(t.Handle); err == nil {
		return did.String(), nil
	}
	ident, err := s.resolver.ResolveHandle(ctx, t.Handle)
	if err != nil {
		return "", err
	}
	return ident.DID.String(), nil
}

func (s *Service) repoDID(ctx context.Context, t Target) (string, error) {
	repo, err := s.resolveRepo(ctx, t)
	if err != nil {
		return "", err
	}
	return stringValue(repo.Value.RepoDid), nil
}

func (s *Service) requireOwnedRepo(ctx context.Context, t Target, did string) (*tangled.Repo, error) {
	repo, err := s.resolveVerifiedRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	if repo.OwnerDID != did {
		return nil, fmt.Errorf("repository %q is not owned by the active account", t.String())
	}
	return repo, nil
}

func (s *Service) repositoryHost(ctx context.Context, did string) (string, error) {
	ident, err := s.resolver.ResolveDID(ctx, did)
	if err != nil {
		return "", err
	}
	raw, err := repositoryKnotServiceURL(ident)
	if err != nil {
		return "", err
	}
	endpoint, err := parseKnotServiceEndpoint(raw)
	if err != nil {
		return "", err
	}
	return endpoint.Authority, nil
}
