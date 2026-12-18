package backend

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/gitutil"
	"github.com/alyraffauf/tg/knot"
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
func (s *Client) TargetFromCWD(ctx context.Context) (Target, error) {
	target, _, err := s.targetFromCWD(ctx, false)
	return target, err
}

func (s *Client) RepoFromCWD(ctx context.Context) (Target, *tangled.Repo, error) {
	return s.targetFromCWD(ctx, true)
}

func (s *Client) targetFromCWD(ctx context.Context, resolveHosted bool) (Target, *tangled.Repo, error) {
	candidates, err := s.Git.DetectRepoCandidatesFromCWD(ctx)
	if err != nil {
		return Target{}, nil, fmt.Errorf("detect repo from current directory: %w", err)
	}
	var failures []string
	for _, candidate := range candidates {
		target, repo, resolveErr := s.ResolveRepoCandidate(ctx, candidate, resolveHosted)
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

func (s *Client) ResolveRepoCandidate(ctx context.Context, candidate gitutil.RepoContext, resolveHosted bool) (Target, *tangled.Repo, error) {
	if candidate.RepoDID != "" {
		target, repo, err := s.ResolveRepoDID(ctx, candidate.RepoDID, candidate.KnotHost)
		if err != nil {
			return Target{}, nil, fmt.Errorf("%s: %w", candidate.RepoDID, err)
		}
		return target, repo, nil
	}
	target := Target{Handle: candidate.Handle, Repo: candidate.Repo}
	if candidate.KnotHost == "" && !resolveHosted {
		return target, nil, nil
	}
	repo, err := s.ResolveRepo(ctx, target)
	if err != nil {
		return Target{}, nil, fmt.Errorf("%s: %w", target, err)
	}
	if candidate.KnotHost != "" {
		candidateHost, candidateErr := KnotAuthorityFromHost(candidate.KnotHost)
		recordHost, recordErr := KnotAuthorityFromHost(repo.Value.Knot)
		if candidateErr != nil || recordErr != nil || candidateHost != recordHost {
			return Target{}, nil, fmt.Errorf("%s: remote Knot %q does not match repository record Knot %q", target, candidate.KnotHost, repo.Value.Knot)
		}
	}
	return target, repo, nil
}

func (s *Client) ResolveRepoDID(ctx context.Context, did, remoteHost string) (Target, *tangled.Repo, error) {
	repo, err := s.ResolveRepo(ctx, Target{RepoDID: did})
	if err != nil {
		return Target{}, nil, err
	}
	endpoint, err := ParseKnotServiceEndpoint(repo.RecordURL)
	if err != nil {
		return Target{}, nil, err
	}
	if remoteHost != "" {
		host, e := KnotAuthorityFromHost(remoteHost)
		if e != nil || host != endpoint.Authority {
			return Target{}, nil, fmt.Errorf("remote Knot %q does not match repository DID Knot %q", remoteHost, endpoint.Authority)
		}
	}
	target, err := s.targetFromRepoDIDRecord(ctx, did, endpoint.Authority, repo)
	return target, repo, err
}

func RepositoryKnotServiceURL(ident *identity.Identity) (string, error) {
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

func ParseKnotServiceEndpoint(raw string) (knotServiceEndpoint, error) {
	serviceURL, err := url.Parse(raw)
	if err != nil {
		return knotServiceEndpoint{}, fmt.Errorf("parse service endpoint %q: %w", raw, err)
	}
	if !isValidKnotServiceURL(serviceURL) {
		return knotServiceEndpoint{}, fmt.Errorf("repository DID service endpoint must be an HTTPS Knot URL, got %q", raw)
	}
	hostname, err := ParseKnotHostname(serviceURL.Hostname())
	if err != nil {
		return knotServiceEndpoint{}, err
	}
	authority, err := formatKnotAuthority(hostname, serviceURL.Port())
	if err != nil {
		return knotServiceEndpoint{}, err
	}
	return knotServiceEndpoint{Hostname: hostname, Authority: authority}, nil
}

// ParseTangledKnotServiceEndpoint parses a #tangled_knot service endpoint URL,
// which may be a bare Knot origin (https://knot.example) or a repository-scoped
// path (https://knot.example/repo/<tag>) minted by knot2.
func ParseTangledKnotServiceEndpoint(raw string) (knotServiceEndpoint, error) {
	serviceURL, err := url.Parse(raw)
	if err != nil {
		return knotServiceEndpoint{}, fmt.Errorf("parse service endpoint %q: %w", raw, err)
	}
	if !isValidTangledKnotServiceURL(serviceURL) {
		return knotServiceEndpoint{}, fmt.Errorf("repository DID service endpoint must be an HTTPS Knot URL, got %q", raw)
	}
	hostname, err := ParseKnotHostname(serviceURL.Hostname())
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
	return isValidTangledKnotServiceURL(serviceURL) && (path == "" || path == "/")
}

func isValidTangledKnotServiceURL(serviceURL *url.URL) bool {
	return serviceURL.Scheme == "https" &&
		serviceURL.Hostname() != "" &&
		serviceURL.User == nil &&
		serviceURL.RawQuery == "" &&
		!serviceURL.ForceQuery &&
		serviceURL.Fragment == ""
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

func KnotAuthorityFromHost(raw string) (string, error) {
	endpoint, err := ParseKnotServiceEndpoint("https://" + raw)
	if err != nil {
		return "", err
	}
	return endpoint.Authority, nil
}

func (s *Client) targetFromRepoDIDRecord(ctx context.Context, did, host string, repo *tangled.Repo) (Target, error) {
	if repo == nil || repo.OwnerDID == "" || StringValue(repo.Value.RepoDid) != did {
		return Target{}, fmt.Errorf("repository metadata does not match DID %q", did)
	}
	if repo.Value.Knot != host {
		return Target{}, fmt.Errorf("repository Knot %q does not match DID Knot %q", repo.Value.Knot, host)
	}
	return Target{Handle: s.OwnerHandle(ctx, repo.OwnerDID), Repo: StringValue(repo.Value.Name), RepoDID: did, ownerDID: repo.OwnerDID}, nil
}

func (s *Client) ResolveRepo(ctx context.Context, t Target) (*tangled.Repo, error) {
	if s.logger != nil {
		s.logger.DebugContext(ctx, "resolving repository", "target", t.String(), "via", s.effectiveReadVia())
	}
	if s.ReadVia == "knot" {
		return s.ResolveRepoDirectViaKnot(ctx, t)
	}
	repo, err := s.fetchAppviewRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	did := StringValue(repo.Value.RepoDid)
	ident, err := s.Resolver.ResolveDID(ctx, did)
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
	repo.DeclarationURI = "at://" + repo.OwnerDID + "/" + tangled.DeclarationCollection + "/" + strings.ToLower(StringValue(repo.Value.Name))
	if s.logger != nil {
		s.logger.Log(ctx, LevelTrace, "resolved repository", "target", t.String(), "repo_did", did, "knot", endpoint.Authority, "private", repo.IsPrivate())
	}
	return repo, nil
}

func (s *Client) effectiveReadVia() string {
	if s != nil && s.ReadVia != "" {
		return s.ReadVia
	}
	return "bobbin"
}

func (s *Client) fetchAppviewRepo(ctx context.Context, t Target) (*tangled.Repo, error) {
	var repo *tangled.Repo
	var err error
	var expectedOwner string
	if t.RepoDID != "" {
		repo, err = s.Appview.GetRepoByDID(ctx, t.RepoDID)
	} else {
		var owner string
		owner, err = s.TargetOwnerDID(ctx, t)
		if err != nil {
			return nil, err
		}
		expectedOwner = owner
		repo, err = s.Appview.GetRepo(ctx, "at://"+owner+"/"+tangled.DeclarationCollection+"/"+strings.ToLower(t.Repo))
	}
	if err != nil {
		return nil, err
	}
	if repo == nil || StringValue(repo.Value.RepoDid) == "" {
		return nil, errors.New("appview returned no repository DID")
	}
	if expectedOwner != "" && (repo.OwnerDID != expectedOwner || !strings.EqualFold(StringValue(repo.Value.Name), t.Repo)) {
		return nil, errors.New("appview returned a different repository declaration")
	}
	if t.RepoDID != "" && t.RepoDID != StringValue(repo.Value.RepoDid) {
		return nil, errors.New("appview returned a different repository DID")
	}
	return repo, nil
}

func resolveRepositoryEndpoints(ident *identity.Identity, did string) (knotServiceEndpoint, string, error) {
	recordURL, err := RepositoryKnotServiceURL(ident)
	if err != nil {
		return knotServiceEndpoint{}, "", err
	}
	endpoint, err := ParseKnotServiceEndpoint(recordURL)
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
	gitKnot, err := ParseTangledKnotServiceEndpoint(gitEndpoint)
	if err != nil || gitKnot.Authority != endpoint.Authority {
		return knotServiceEndpoint{}, "", fmt.Errorf("invalid or mismatched repository Git endpoint %q", gitEndpoint)
	}
	return endpoint, gitEndpoint, nil
}

func (s *Client) VerifyRepositoryClaim(ctx context.Context, repo *tangled.Repo) error {
	did := StringValue(repo.Value.RepoDid)
	name := StringValue(repo.Value.Name)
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

func (s *Client) verifyPrivateRepositoryClaim(ctx context.Context, repo *tangled.Repo, did, name string) error {
	pds, actor, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return err
	}
	if actor == repo.OwnerDID {
		var claim *tangled.PocketRecord
		claim, err = s.GetPocketDeclaration(ctx, pds, strings.ToLower(name))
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
	client, err := s.KnotReader(ctx, repo)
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

func (s *Client) ResolveVerifiedRepo(ctx context.Context, t Target) (*tangled.Repo, error) {
	repo, err := s.ResolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	if err := s.VerifyRepositoryClaim(ctx, repo); err != nil {
		return nil, err
	}
	return repo, nil
}

func (s *Client) TargetOwnerDID(ctx context.Context, t Target) (string, error) {
	if t.ownerDID != "" {
		return t.ownerDID, nil
	}
	if did, err := syntax.ParseDID(t.Handle); err == nil {
		return did.String(), nil
	}
	ident, err := s.Resolver.ResolveHandle(ctx, t.Handle)
	if err != nil {
		return "", err
	}
	return ident.DID.String(), nil
}

func (s *Client) RepoDID(ctx context.Context, t Target) (string, error) {
	repo, err := s.ResolveRepo(ctx, t)
	if err != nil {
		return "", err
	}
	return StringValue(repo.Value.RepoDid), nil
}

func (s *Client) RequireOwnedRepo(ctx context.Context, t Target, did string) (*tangled.Repo, error) {
	repo, err := s.ResolveVerifiedRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	if repo.OwnerDID != did {
		return nil, fmt.Errorf("repository %q is not owned by the active account", t.String())
	}
	return repo, nil
}

func (s *Client) RepositoryHost(ctx context.Context, did string) (string, error) {
	ident, err := s.Resolver.ResolveDID(ctx, did)
	if err != nil {
		return "", err
	}
	raw, err := RepositoryKnotServiceURL(ident)
	if err != nil {
		return "", err
	}
	endpoint, err := ParseKnotServiceEndpoint(raw)
	if err != nil {
		return "", err
	}
	return endpoint.Authority, nil
}

func (s *Client) ResolveRepoDirectViaKnot(ctx context.Context, t Target) (*tangled.Repo, error) {
	if t.RepoDID == "" {
		return nil, errors.New("direct knot mode (--via knot) requires a repository DID (did:plc:...)")
	}
	ident, err := s.Resolver.ResolveDID(ctx, t.RepoDID)
	if err != nil {
		return nil, fmt.Errorf("resolve repository DID: %w", err)
	}
	endpoint, gitURL, err := resolveRepositoryEndpoints(ident, t.RepoDID)
	if err != nil {
		return nil, err
	}
	output, err := s.readKnotRecord(ctx, endpoint.Authority, t.RepoDID, tangled.RepoCollection, "self", false)
	if err != nil {
		return nil, fmt.Errorf("read manifest from knot %q: %w", endpoint.Authority, err)
	}
	rawManifest, err := json.Marshal(output.Value)
	if err != nil {
		return nil, err
	}
	var manifest tangled.Manifest
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		return nil, fmt.Errorf("decode repository manifest: %w", err)
	}
	if _, err := syntax.ParseDID(manifest.Declaration.Owner); err != nil {
		return nil, fmt.Errorf("invalid repository owner: %w", err)
	}
	if manifest.Declaration.Name == "" {
		return nil, errors.New("repository manifest is missing declaration.name")
	}
	repoDID := t.RepoDID
	name := manifest.Declaration.Name
	cidStr := ""
	if output.CID != nil {
		cidStr = output.CID.String()
	}
	return &tangled.Repo{
		URI:            output.URI,
		CID:            cidStr,
		OwnerDID:       manifest.Declaration.Owner,
		Manifest:       manifest,
		RecordURL:      "https://" + endpoint.Authority,
		GitURL:         gitURL,
		DeclarationURI: "at://" + manifest.Declaration.Owner + "/" + tangled.DeclarationCollection + "/" + strings.ToLower(name),
		Value: tangled.RepoMetadata{
			Name:        &name,
			Knot:        endpoint.Authority,
			RepoDid:     &repoDID,
			Spindle:     manifest.Spindle,
			Description: manifest.Description,
			Website:     manifest.Website,
			Topics:      manifest.Topics,
			CreatedAt:   manifest.CreatedAt,
		},
	}, nil
}

func isKnotPrivateReadFallbackError(err error) bool {
	if tangled.IsNotFound(err) {
		return true
	}
	var apiErr *atclient.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.StatusCode == http.StatusBadRequest && (apiErr.Name == "RepoNotFound" || apiErr.Name == "RecordNotFound")
}

func (s *Client) canFallbackPrivateKnotRead(publicOnly bool, err error) bool {
	return !publicOnly && s.ReadAuthModeValue() != tangled.ReadAuthNone && isKnotPrivateReadFallbackError(err)
}

func (s *Client) fallbackPrivateKnotReader(ctx context.Context, host, repoDID, method string, publicOnly bool, origErr error) (KnotClient, error) {
	if !s.canFallbackPrivateKnotRead(publicOnly, origErr) {
		return nil, origErr
	}
	authed, authErr := s.KnotReaderForHost(ctx, host, repoDID, true, method)
	if authErr != nil {
		if errors.Is(authErr, ErrNotAuthenticated) {
			return nil, origErr
		}
		return nil, authErr
	}
	return authed, nil
}

func (s *Client) readKnotRecord(ctx context.Context, host, repoDID, collection, rkey string, publicOnly bool) (*atproto.GetRecordOutput, error) {
	output, err := s.knotProbeClient(host, publicOnly).GetRecord(ctx, repoDID, collection, rkey)
	if err == nil {
		return output, nil
	}
	authed, fallbackErr := s.fallbackPrivateKnotReader(ctx, host, repoDID, "com.atproto.repo.getRecord", publicOnly, err)
	if fallbackErr != nil {
		return nil, fallbackErr
	}
	return authed.GetRecord(ctx, repoDID, collection, rkey)
}

func (s *Client) readTicketRecordDirectViaKnot(ctx context.Context, repo *tangled.Repo, uri, rkey string) (*tangled.ListItem, tangled.Ticket, error) {
	repoDID := StringValue(repo.Value.RepoDid)
	found, err := s.ReadSocialRecord(ctx, repo, repoDID, tangled.IssueCollection, rkey)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	if found == nil || found.URI != uri {
		return nil, tangled.Ticket{}, errors.New("knot returned a different ticket URI")
	}
	raw, err := json.Marshal(found.Value)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	ticket, err := decodeAnyTicket(raw)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	cidStr := ""
	if found.CID != nil {
		cidStr = found.CID.String()
	}
	author := extractKnotEditor(raw)
	if verReader, verReaderErr := s.KnotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "org.tangled.repo.listRecordVersions"); verReaderErr == nil {
		if versions, verErr := collectAllRecordVersions(ctx, verReader, found.URI); verErr == nil && len(versions) > 0 {
			if creator := versions[len(versions)-1].Editor; creator != "" {
				author = creator
			}
		}
	}
	item := &tangled.ListItem{
		URI:    found.URI,
		CID:    cidStr,
		Value:  raw,
		Author: author,
		State:  ticket.State,
	}
	return item, ticket, nil
}

func (s *Client) ListTicketsDirectViaKnot(ctx context.Context, t Target, listOptions tangled.ListOpts, pull bool) (*tangled.List, error) {
	repo, err := s.ResolveRepoDirectViaKnot(ctx, t)
	if err != nil {
		return nil, err
	}
	return s.ListTicketsForKnotRepo(ctx, repo, listOptions, pull)
}

func (s *Client) ListTicketsForKnotRepo(ctx context.Context, repo *tangled.Repo, listOptions tangled.ListOpts, pull bool) (*tangled.List, error) {
	repoDID := StringValue(repo.Value.RepoDid)
	reader, err := s.KnotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "com.atproto.repo.listRecords")
	if err != nil {
		return nil, err
	}
	entries, err := collectMatchingKnotTickets(ctx, reader, repoDID, listOptions.State, pull)
	if err != nil {
		return nil, err
	}
	sortDirectKnotTickets(entries, listOptions.Order)
	items := make([]tangled.ListItem, 0, len(entries))
	for _, entry := range entries {
		items = append(items, entry.item)
		if listOptions.MaxItems > 0 && int64(len(items)) >= listOptions.MaxItems {
			break
		}
	}
	return &tangled.List{Items: items}, nil
}

type directTicketEntry struct {
	item      tangled.ListItem
	createdAt time.Time
	hasTime   bool
}

func collectMatchingKnotTickets(
	ctx context.Context,
	reader KnotClient,
	repoDID, wantState string,
	pull bool,
) ([]directTicketEntry, error) {
	var entries []directTicketEntry
	seenCursors := make(map[string]bool)
	cursor := ""
	for range MaxRecordHistoryPages {
		page, pageErr := reader.ListRecords(ctx, repoDID, tangled.IssueCollection, atproto.ListRecordsOpts{
			Limit:  100,
			Cursor: cursor,
		})
		if pageErr != nil {
			return nil, pageErr
		}
		for _, rec := range page.Records {
			if entry, ok := directKnotTicketItem(rec, wantState, pull); ok {
				entries = append(entries, entry)
			}
		}
		nextCursor, done, cursorErr := NextPaginationCursor(page.Cursor, len(page.Records), seenCursors, "knot ticket")
		if cursorErr != nil {
			return nil, cursorErr
		}
		if done {
			return entries, nil
		}
		cursor = nextCursor
	}
	return nil, fmt.Errorf("knot ticket list exceeded %d pages and could not be completely sorted", MaxRecordHistoryPages)
}

func sortDirectKnotTickets(entries []directTicketEntry, order string) {
	asc := order == "asc"
	slices.SortStableFunc(entries, func(a, b directTicketEntry) int {
		if a.hasTime && b.hasTime {
			if c := a.createdAt.Compare(b.createdAt); c != 0 {
				if asc {
					return c
				}
				return -c
			}
		} else if a.hasTime != b.hasTime {
			if a.hasTime {
				return -1
			}
			return 1
		}
		if asc {
			return cmp.Compare(a.item.URI, b.item.URI)
		}
		return cmp.Compare(b.item.URI, a.item.URI)
	})
}

func directKnotTicketItem(rec atproto.RecordItem, wantState string, pull bool) (directTicketEntry, bool) {
	rawVal, err := json.Marshal(rec.Value)
	if err != nil {
		return directTicketEntry{}, false
	}
	ticket, err := DecodeTicket(rawVal, pull)
	if err != nil {
		return directTicketEntry{}, false
	}
	state := ticket.State
	if pull && state == "completed" {
		state = "merged"
	}
	if wantState != "" && wantState != "all" && state != wantState {
		return directTicketEntry{}, false
	}
	parsedTime, timeErr := time.Parse(time.RFC3339Nano, ticket.CreatedAt)
	return directTicketEntry{
		item: tangled.ListItem{
			URI:    rec.URI,
			CID:    rec.CID,
			Value:  rawVal,
			Author: extractKnotEditor(rawVal),
			State:  state,
		},
		createdAt: parsedTime,
		hasTime:   timeErr == nil,
	}, true
}

func (s *Client) ListKnotPatches(ctx context.Context, repo *tangled.Repo, ticketURI string) ([]tangled.Patch, error) {
	byTicket, err := s.ListAllKnotPatches(ctx, repo)
	if err != nil {
		return nil, err
	}
	return byTicket[ExtractRKey(ticketURI)], nil
}

func (s *Client) ListAllKnotPatches(ctx context.Context, repo *tangled.Repo) (map[string][]tangled.Patch, error) {
	repoDID := StringValue(repo.Value.RepoDid)
	reader, err := s.KnotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "com.atproto.repo.listRecords")
	if err != nil {
		return nil, err
	}
	byTicket := make(map[string][]tangled.Patch)
	seenCursors := make(map[string]bool)
	cursor := ""
	for range MaxRecordHistoryPages {
		page, pageErr := reader.ListRecords(ctx, repoDID, tangled.PatchCollection, atproto.ListRecordsOpts{
			Limit:  100,
			Cursor: cursor,
		})
		if pageErr != nil {
			return nil, pageErr
		}
		appendGroupedKnotPatches(byTicket, page.Records, repoDID)
		nextCursor, done, cursorErr := NextPaginationCursor(page.Cursor, len(page.Records), seenCursors, "knot patch")
		if cursorErr != nil {
			return nil, cursorErr
		}
		if done {
			for ticketKey := range byTicket {
				sortKnotPatches(byTicket[ticketKey])
			}
			return byTicket, nil
		}
		cursor = nextCursor
	}
	return nil, fmt.Errorf("knot patch list exceeded %d pages", MaxRecordHistoryPages)
}

func appendGroupedKnotPatches(byTicket map[string][]tangled.Patch, records []atproto.RecordItem, repoDID string) {
	for _, rec := range records {
		rawVal, err := json.Marshal(rec.Value)
		if err != nil {
			continue
		}
		var patch tangled.Patch
		patch.URI = rec.URI
		patch.CID = rec.CID
		if err := json.Unmarshal(rawVal, &patch.Value); err != nil {
			continue
		}
		ticketKey, ok := knotPatchTicketKey(patch.Value.Ticket, repoDID)
		if !ok {
			continue
		}
		byTicket[ticketKey] = append(byTicket[ticketKey], patch)
	}
}

func knotPatchTicketKey(ticket, repoDID string) (string, bool) {
	if ticket == "" {
		return "", false
	}
	if strings.HasPrefix(ticket, "at://") {
		prefix := "at://" + repoDID + "/" + tangled.IssueCollection + "/"
		rkey, ok := strings.CutPrefix(ticket, prefix)
		return rkey, ok && rkey != "" && !strings.Contains(rkey, "/")
	}
	if strings.Contains(ticket, "/") {
		return "", false
	}
	return ticket, true
}

func sortKnotPatches(patches []tangled.Patch) {
	slices.SortStableFunc(patches, func(a, b tangled.Patch) int {
		ta, errA := time.Parse(time.RFC3339Nano, a.Value.CreatedAt)
		tb, errB := time.Parse(time.RFC3339Nano, b.Value.CreatedAt)
		if errA == nil && errB == nil {
			if c := ta.Compare(tb); c != 0 {
				return c
			}
		}
		return cmp.Compare(a.URI, b.URI)
	})
}

func NextPaginationCursor(cursor *string, recordCount int, seen map[string]bool, label string) (string, bool, error) {
	if cursor == nil || *cursor == "" || recordCount == 0 {
		return "", true, nil
	}
	next := *cursor
	if seen[next] {
		return "", false, fmt.Errorf("%s pagination repeated cursor %q", label, next)
	}
	seen[next] = true
	return next, false, nil
}

func extractKnotEditor(raw json.RawMessage) string {
	var envelope struct {
		Editor string `json:"x-tngl-editor"`
	}
	_ = json.Unmarshal(raw, &envelope)
	return envelope.Editor
}

// OwnerHandle resolves a DID to its handle, falling back to the raw DID.
func (s *Client) OwnerHandle(ctx context.Context, did string) string {
	if ident, err := s.Resolver.ResolveDID(ctx, did); err == nil {
		if handle := ident.Handle; handle.String() != "" && !handle.IsInvalidHandle() {
			return handle.String()
		}
	}
	return did
}

// ParseKnotHostname normalizes a Knot hostname argument.
func ParseKnotHostname(raw string) (string, error) {
	hostname, err := syntax.ParseHandle(raw)
	if err != nil {
		return "", fmt.Errorf("invalid Knot hostname %q: %w", raw, err)
	}
	return hostname.Normalize().String(), nil
}

func ServiceDID(host string) string { return "did:web:" + strings.ReplaceAll(host, ":", "%3A") }

func IsRecordNotFound(err error) bool {
	var e *atclient.APIError
	if !errors.As(err, &e) {
		return false
	}
	return (e.Name == "RecordNotFound" && (e.StatusCode == http.StatusBadRequest || e.StatusCode == http.StatusNotFound)) || (e.Name == "NotFound" && e.StatusCode == http.StatusNotFound)
}

// ReadSocialRecord reads a social record from the foster Knot for legacy public
// repositories when configured, falling back to the repository's own Knot.
func (s *Client) ReadSocialRecord(ctx context.Context, repo *tangled.Repo, repoDID, collection, rkey string) (*atproto.GetRecordOutput, error) {
	if s.FosterKnot != "" && !repo.IsPrivate() {
		if native, err := s.NativeSocial(ctx, repo); err == nil && !native {
			return s.Knot.NewPublic(s.FosterKnot).GetRecord(ctx, repoDID, collection, rkey)
		}
	}
	reader, err := s.KnotReader(ctx, repo)
	if err != nil {
		return nil, err
	}
	return reader.GetRecord(ctx, repoDID, collection, rkey)
}

func (s *Client) DescribeOriginKnot(ctx context.Context, repo *tangled.Repo) (*knot.Description, error) {
	description, err := s.Knot.NewPublic(repo.Value.Knot).DescribeKnot(ctx)
	if err != nil {
		return nil, fmt.Errorf("probe origin knot capabilities: %w", err)
	}
	return description, nil
}

func (s *Client) NativeSocial(ctx context.Context, repo *tangled.Repo) (bool, error) {
	description, err := s.DescribeOriginKnot(ctx, repo)
	if err != nil {
		return false, err
	}
	return description.HasCapability(knot.CapabilitySocialWrites), nil
}

func decodeAnyTicket(raw json.RawMessage) (tangled.Ticket, error) {
	var ticket tangled.Ticket
	if err := json.Unmarshal(raw, &ticket); err != nil {
		return tangled.Ticket{}, err
	}
	if ticket.Type != tangled.IssueCollection {
		return tangled.Ticket{}, fmt.Errorf("unexpected ticket type %q", ticket.Type)
	}
	return ticket, nil
}

func DecodeTicket(raw json.RawMessage, pull bool) (tangled.Ticket, error) {
	ticket, err := decodeAnyTicket(raw)
	if err != nil {
		return tangled.Ticket{}, err
	}
	if (ticket.TargetBranch != "") != pull {
		return tangled.Ticket{}, errors.New("ticket is not the requested resource kind")
	}
	return ticket, nil
}

func (s *Client) ReadTicketRecord(ctx context.Context, repo *tangled.Repo, rkey string) (*tangled.ListItem, tangled.Ticket, error) {
	if _, err := syntax.ParseRecordKey(rkey); err != nil {
		return nil, tangled.Ticket{}, err
	}
	uri := "at://" + StringValue(repo.Value.RepoDid) + "/" + tangled.IssueCollection + "/" + rkey
	if s.ReadVia == "knot" {
		return s.readTicketRecordDirectViaKnot(ctx, repo, uri, rkey)
	}
	item, err := s.Appview.GetTicket(ctx, uri)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	if item == nil || item.URI != uri {
		return nil, tangled.Ticket{}, errors.New("appview returned a different ticket URI")
	}
	result := *item
	if s.FosterKnot != "" {
		if err = s.applyFosterTicketOverride(ctx, repo, uri, rkey, &result); err != nil {
			return nil, tangled.Ticket{}, err
		}
	}
	ticket, err := decodeAnyTicket(result.Value)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	result.State = ticket.State
	return &result, ticket, nil
}

func (s *Client) ReadTicket(ctx context.Context, repo *tangled.Repo, rkey string, pull bool) (*tangled.ListItem, tangled.Ticket, error) {
	item, ticket, err := s.ReadTicketRecord(ctx, repo, rkey)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	if (ticket.TargetBranch != "") != pull {
		return nil, tangled.Ticket{}, errors.New("ticket is not the requested resource kind")
	}
	return item, ticket, nil
}

func (s *Client) applyFosterTicketOverride(ctx context.Context, repo *tangled.Repo, uri, rkey string, result *tangled.ListItem) error {
	native, err := s.NativeSocial(ctx, repo)
	if err != nil {
		return err
	}
	if native {
		return nil
	}
	found, err := s.Knot.NewPublic(s.FosterKnot).GetRecord(ctx, StringValue(repo.Value.RepoDid), tangled.IssueCollection, rkey)
	if err != nil {
		return err
	}
	if found.URI != uri {
		return errors.New("foster returned a different ticket URI")
	}
	result.Value, err = json.Marshal(found.Value)
	if err != nil {
		return err
	}
	// The foster version replaces both the body and its version identifier.
	result.CID = ""
	if found.CID != nil {
		result.CID = found.CID.String()
	}
	return nil
}

// TicketKind identifies whether a ticket argument refers to an issue or a pull
// request.
type TicketKind string

const (
	TicketKindIssue TicketKind = "issue"
	TicketKindPull  TicketKind = "pull"
)

func (k TicketKind) noun() string {
	switch k {
	case TicketKindIssue:
		return "issue"
	case TicketKindPull:
		return "pull request"
	}
	return "ticket"
}

func (k TicketKind) pathSegment() string {
	switch k {
	case TicketKindIssue:
		return "issues"
	case TicketKindPull:
		return "pulls"
	}
	return ""
}

// TicketRef is a parsed issue or pull request reference. Target is non-nil when
// the input embedded a repository via a Tangled web URL or AT URI.
type TicketRef struct {
	Target *Target
	Rkey   string
}

// ParseTicketRef parses an issue or pull request argument from a plain record
// key (with optional leading '#'), a Tangled web URL, or an
// org.tangled.track.ticket AT URI.
func ParseTicketRef(raw string, kind TicketKind) (TicketRef, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return TicketRef{}, fmt.Errorf("expected %s record key, Tangled URL, or at:// URI", kind.noun())
	}
	if hasATURIPrefix(trimmed) {
		return parseTicketATURI(trimmed, kind)
	}
	if strings.Contains(trimmed, "://") {
		return parseTicketWebURL(trimmed, kind)
	}
	rkey := strings.TrimPrefix(trimmed, "#")
	if _, err := syntax.ParseRecordKey(rkey); err != nil {
		return TicketRef{}, fmt.Errorf("invalid %s reference %q: expected a record key, Tangled URL, or at:// URI", kind.noun(), trimmed)
	}
	return TicketRef{Rkey: rkey}, nil
}

func hasATURIPrefix(raw string) bool {
	return len(raw) >= len("at://") && strings.EqualFold(raw[:len("at://")], "at://")
}

func parseTicketATURI(raw string, kind TicketKind) (TicketRef, error) {
	aturi, err := syntax.ParseATURI(raw)
	if err != nil {
		return TicketRef{}, fmt.Errorf("invalid %s AT URI %q: %w", kind.noun(), raw, err)
	}
	did, err := aturi.Authority().AsDID()
	if err != nil {
		return TicketRef{}, fmt.Errorf("%s AT URI %q must use a repository DID", kind.noun(), raw)
	}
	collection := aturi.Collection().String()
	if collection == "" {
		return TicketRef{}, fmt.Errorf("AT URI %q is missing the %s collection", raw, tangled.IssueCollection)
	}
	if collection != tangled.IssueCollection {
		return TicketRef{}, fmt.Errorf("AT URI %q has collection %q, expected %s", raw, collection, tangled.IssueCollection)
	}
	rkey := aturi.RecordKey().String()
	if rkey == "" {
		return TicketRef{}, fmt.Errorf("AT URI %q is missing a record key", raw)
	}
	if _, err := syntax.ParseRecordKey(rkey); err != nil {
		return TicketRef{}, fmt.Errorf("AT URI %q has invalid record key %q: %w", raw, rkey, err)
	}
	target := Target{RepoDID: did.String()}
	return TicketRef{Target: &target, Rkey: rkey}, nil
}

func parseTicketWebURL(raw string, kind TicketKind) (TicketRef, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		// Omit the raw URL from parse errors because it may contain userinfo credentials.
		var urlErr *url.Error
		if errors.As(err, &urlErr) && urlErr.Err != nil {
			return TicketRef{}, fmt.Errorf("invalid %s URL: %w", kind.noun(), urlErr.Err)
		}
		return TicketRef{}, fmt.Errorf("invalid %s URL", kind.noun())
	}
	if err = validateTicketWebURLAuthority(parsed, kind); err != nil {
		return TicketRef{}, err
	}
	safeURL := parsed.Redacted()
	segments, err := splitTicketWebURLPath(parsed, safeURL, kind)
	if err != nil {
		return TicketRef{}, err
	}
	if len(segments) >= 4 && isTicketPathKind(segments[1]) && isTicketPathKind(segments[2]) {
		if _, err := syntax.ParseDID(segments[0]); err == nil {
			return TicketRef{}, fmt.Errorf("ambiguous DID URL %q; pass an at:// URI instead", safeURL)
		}
	}
	if len(segments) >= 4 && isTicketPathKind(segments[2]) {
		return parseNamedTicketURL(safeURL, segments[0], segments[1], segments[2], segments[3], kind)
	}
	if len(segments) >= 3 && isTicketPathKind(segments[1]) {
		return parseDIDTicketURL(safeURL, segments[0], segments[1], segments[2], kind)
	}
	return TicketRef{}, fmt.Errorf("URL %q does not point to a Tangled %s", safeURL, kind.noun())
}

func validateTicketWebURLAuthority(parsed *url.URL, kind TicketKind) error {
	if parsed.User != nil {
		return fmt.Errorf("invalid %s URL: userinfo is not allowed", kind.noun())
	}
	safeURL := parsed.Redacted()
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return fmt.Errorf("unsupported URL scheme %q in %q; expected https://, http://, or at://", parsed.Scheme, safeURL)
	}
	if parsed.Hostname() == "" {
		return fmt.Errorf("invalid %s URL %q: missing host", kind.noun(), safeURL)
	}
	if port := parsed.Port(); port != "" {
		portNumber, err := strconv.Atoi(port)
		if err != nil || portNumber < 1 || portNumber > 65535 {
			return fmt.Errorf("invalid %s URL %q: invalid port %q", kind.noun(), safeURL, port)
		}
	}
	return nil
}

func splitTicketWebURLPath(parsed *url.URL, raw string, kind TicketKind) ([]string, error) {
	escaped := strings.TrimPrefix(parsed.EscapedPath(), "/")
	escaped = strings.TrimSuffix(escaped, "/")
	if escaped == "" {
		return nil, fmt.Errorf("URL %q does not point to a Tangled %s", raw, kind.noun())
	}
	rawSegments := strings.Split(escaped, "/")
	segments := make([]string, len(rawSegments))
	for i, seg := range rawSegments {
		if seg == "" {
			return nil, fmt.Errorf("URL %q does not point to a Tangled %s", raw, kind.noun())
		}
		decoded, err := url.PathUnescape(seg)
		if err != nil {
			return nil, fmt.Errorf("invalid %s URL %q: %w", kind.noun(), raw, err)
		}
		segments[i] = decoded
	}
	return segments, nil
}

func isTicketPathKind(segment string) bool {
	return segment == "issues" || segment == "pulls"
}

func checkTicketURLKind(raw, pathKind string, kind TicketKind) error {
	if pathKind == kind.pathSegment() {
		return nil
	}
	if pathKind == "issues" {
		return fmt.Errorf("URL %q points to an issue, not a %s", raw, kind.noun())
	}
	return fmt.Errorf("URL %q points to a pull request, not an %s", raw, kind.noun())
}

func parseNamedTicketURL(raw, rawOwner, repoName, pathKind, rkey string, kind TicketKind) (TicketRef, error) {
	owner, ok := parseNamedTicketOwner(rawOwner)
	if !ok {
		return TicketRef{}, fmt.Errorf("URL %q has invalid repository owner %q", raw, rawOwner)
	}
	if _, err := syntax.ParseRecordKey(repoName); err != nil {
		return TicketRef{}, fmt.Errorf("URL %q has invalid repository name %q", raw, repoName)
	}
	if err := checkTicketURLKind(raw, pathKind, kind); err != nil {
		return TicketRef{}, err
	}
	if _, err := syntax.ParseRecordKey(rkey); err != nil {
		return TicketRef{}, fmt.Errorf("URL %q has invalid %s record key %q: %w", raw, kind.noun(), rkey, err)
	}
	target := Target{Handle: owner, Repo: repoName}
	return TicketRef{Target: &target, Rkey: rkey}, nil
}

func parseDIDTicketURL(raw, rawDID, pathKind, rkey string, kind TicketKind) (TicketRef, error) {
	did, err := syntax.ParseDID(rawDID)
	if err != nil {
		return TicketRef{}, fmt.Errorf("URL %q does not point to a Tangled %s", raw, kind.noun())
	}
	if err := checkTicketURLKind(raw, pathKind, kind); err != nil {
		return TicketRef{}, err
	}
	if _, err := syntax.ParseRecordKey(rkey); err != nil {
		return TicketRef{}, fmt.Errorf("URL %q has invalid %s record key %q: %w", raw, kind.noun(), rkey, err)
	}
	target := Target{RepoDID: did.String()}
	return TicketRef{Target: &target, Rkey: rkey}, nil
}

func parseNamedTicketOwner(rawOwner string) (string, bool) {
	if handle, ok := strings.CutPrefix(rawOwner, "@"); ok {
		_, err := syntax.ParseHandle(handle)
		return handle, err == nil
	}
	if _, err := syntax.ParseDID(rawOwner); err == nil {
		return rawOwner, true
	}
	_, err := syntax.ParseHandle(rawOwner)
	return rawOwner, err == nil
}

// ResolveTicketRef parses an issue or pull request reference, resolves its
// repository target from repoFlag, rawArg, or the current Git checkout, and
// rejects conflicts when both repoFlag and rawArg name different repositories.
func (s *Client) ResolveTicketRef(ctx context.Context, repoFlag, rawArg string, kind TicketKind) (Target, string, error) {
	target, rkey, err := s.ResolveOptionalTicketRef(ctx, repoFlag, rawArg, kind)
	if err != nil {
		return Target{}, "", err
	}
	if target != nil {
		return *target, rkey, nil
	}
	detected, err := s.TargetFromCWD(ctx)
	if err != nil {
		return Target{}, "", err
	}
	return detected, rkey, nil
}

// ResolveOptionalTicketRef parses an issue or pull request reference and
// reconciles any embedded repository with repoFlag. The returned Target is nil
// when neither repoFlag nor rawArg specifies a repository.
func (s *Client) ResolveOptionalTicketRef(ctx context.Context, repoFlag, rawArg string, kind TicketKind) (*Target, string, error) {
	return resolveOptionalTicketRefWith(ctx, repoFlag, rawArg, kind, s.reconcileTicketTargets)
}

// ResolveTicketRefOffline parses an issue or pull request reference without a
// live Service, checking literal repository equality when both repoFlag and
// rawArg name repositories and falling back to detectCWD when neither does.
func ResolveTicketRefOffline(
	ctx context.Context,
	repoFlag, rawArg string,
	kind TicketKind,
	detectCWD func(context.Context) (Target, error),
) (Target, string, error) {
	target, rkey, err := resolveOptionalTicketRefWith(ctx, repoFlag, rawArg, kind, func(_ context.Context, explicit, embedded Target, k TicketKind) (Target, error) {
		if sameTargetLiteral(explicit, embedded) {
			return explicit, nil
		}
		return Target{}, conflictingTicketRepoError(explicit, embedded, k)
	})
	if err != nil {
		return Target{}, "", err
	}
	if target != nil {
		return *target, rkey, nil
	}
	if detectCWD == nil {
		return Target{}, "", errors.New("repository target is required")
	}
	detected, err := detectCWD(ctx)
	if err != nil {
		return Target{}, "", err
	}
	return detected, rkey, nil
}

func resolveOptionalTicketRefWith(
	ctx context.Context,
	repoFlag, rawArg string,
	kind TicketKind,
	reconcile func(context.Context, Target, Target, TicketKind) (Target, error),
) (*Target, string, error) {
	ref, err := ParseTicketRef(rawArg, kind)
	if err != nil {
		return nil, "", err
	}
	if repoFlag == "" {
		return ref.Target, ref.Rkey, nil
	}
	explicit, err := ParseTarget(repoFlag)
	if err != nil {
		return nil, "", err
	}
	if ref.Target != nil {
		reconciled, matchErr := reconcile(ctx, explicit, *ref.Target, kind)
		if matchErr != nil {
			return nil, "", matchErr
		}
		return &reconciled, ref.Rkey, nil
	}
	return &explicit, ref.Rkey, nil
}

func sameTargetLiteral(a, b Target) bool {
	if a.RepoDID != "" || b.RepoDID != "" {
		return a.RepoDID != "" && a.RepoDID == b.RepoDID
	}
	if !strings.EqualFold(a.Repo, b.Repo) {
		return false
	}
	_, aIsDID := syntax.ParseDID(a.Handle)
	_, bIsDID := syntax.ParseDID(b.Handle)
	if aIsDID == nil || bIsDID == nil {
		return a.Handle == b.Handle
	}
	return strings.EqualFold(a.Handle, b.Handle)
}

func (s *Client) reconcileTicketTargets(ctx context.Context, explicit, embedded Target, kind TicketKind) (Target, error) {
	if sameTargetLiteral(explicit, embedded) {
		return explicit, nil
	}
	if explicit.RepoDID != "" && embedded.RepoDID != "" {
		return Target{}, conflictingTicketRepoError(explicit, embedded, kind)
	}
	if explicit.RepoDID == "" && embedded.RepoDID == "" {
		if err := s.verifyNamedTargetsMatch(ctx, explicit, embedded, kind); err != nil {
			return Target{}, err
		}
		return explicit, nil
	}
	var named Target
	var wantDID string
	if explicit.RepoDID != "" {
		wantDID = explicit.RepoDID
		named = embedded
	} else {
		wantDID = embedded.RepoDID
		named = explicit
	}
	if err := s.verifyNamedMatchesRepoDID(ctx, explicit, embedded, named, wantDID, kind); err != nil {
		return Target{}, err
	}
	pinned := explicit
	pinned.RepoDID = wantDID
	return pinned, nil
}

func (s *Client) verifyNamedMatchesRepoDID(ctx context.Context, explicit, embedded, named Target, wantDID string, kind TicketKind) error {
	if s.ReadVia == "knot" {
		repo, err := s.ResolveRepo(ctx, Target{RepoDID: wantDID})
		if err != nil {
			return fmt.Errorf("verify repository %q against %s repository %q: %w", explicit.String(), kind.noun(), embedded.String(), err)
		}
		namedOwner, err := s.TargetOwnerDID(ctx, named)
		if err != nil {
			return fmt.Errorf("verify repository %q against %s repository %q: %w", explicit.String(), kind.noun(), embedded.String(), err)
		}
		if repo.OwnerDID != namedOwner || !strings.EqualFold(StringValue(repo.Value.Name), named.Repo) {
			return conflictingTicketRepoError(explicit, embedded, kind)
		}
		return nil
	}
	resolvedDID, err := s.RepoDID(ctx, named)
	if err != nil {
		return fmt.Errorf("verify repository %q against %s repository %q: %w", explicit.String(), kind.noun(), embedded.String(), err)
	}
	if resolvedDID != wantDID {
		return conflictingTicketRepoError(explicit, embedded, kind)
	}
	return nil
}

func (s *Client) verifyNamedTargetsMatch(ctx context.Context, explicit, embedded Target, kind TicketKind) error {
	if !strings.EqualFold(explicit.Repo, embedded.Repo) {
		return conflictingTicketRepoError(explicit, embedded, kind)
	}
	_, explicitIsDID := syntax.ParseDID(explicit.Handle)
	_, embeddedIsDID := syntax.ParseDID(embedded.Handle)
	if explicitIsDID == nil && embeddedIsDID == nil {
		return conflictingTicketRepoError(explicit, embedded, kind)
	}
	explicitOwner, err := s.TargetOwnerDID(ctx, explicit)
	if err != nil {
		return fmt.Errorf("verify repository %q against %s repository %q: %w", explicit.String(), kind.noun(), embedded.String(), err)
	}
	embeddedOwner, err := s.TargetOwnerDID(ctx, embedded)
	if err != nil {
		return fmt.Errorf("verify repository %q against %s repository %q: %w", explicit.String(), kind.noun(), embedded.String(), err)
	}
	if explicitOwner != embeddedOwner {
		return conflictingTicketRepoError(explicit, embedded, kind)
	}
	return nil
}

func conflictingTicketRepoError(explicit, embedded Target, kind TicketKind) error {
	return fmt.Errorf("repository %q conflicts with %s repository %q", explicit.String(), kind.noun(), embedded.String())
}

func (s *Client) WatchTime() time.Time {
	if s.WatchNow != nil {
		return s.WatchNow()
	}
	return time.Now()
}

// DefaultWebURL is Tangled's default web frontend base URL for generated links.
const DefaultWebURL = "https://tangled.org"

// ValidateWebURL checks that raw is an http:// or https:// base URL without
// credentials, query parameters, or fragments, and returns it normalized with
// a lowercase host and no trailing slashes.
func ValidateWebURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("invalid web URL: must not be empty")
	}
	if strings.ContainsAny(trimmed, " \t\r\n") {
		return "", errors.New("invalid web URL: must not contain whitespace")
	}
	if strings.Contains(trimmed, "#") {
		return "", errors.New("invalid web URL: must not include query parameters or fragments")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid web URL: %w", err)
	}
	if err = validateParsedWebURL(parsed); err != nil {
		return "", err
	}
	parsed.Host = strings.ToLower(parsed.Host)
	return strings.TrimRight(parsed.String(), "/"), nil
}

func validateParsedWebURL(parsed *url.URL) error {
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return errors.New("invalid web URL: must use http or https scheme")
	}
	if parsed.Opaque != "" {
		return errors.New("invalid web URL: must include a host")
	}
	if parsed.User != nil {
		return errors.New("invalid web URL: must not include credentials")
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return errors.New("invalid web URL: must not include query parameters or fragments")
	}
	return validateWebURLHost(parsed)
}

func validateWebURLHost(parsed *url.URL) error {
	hostname := parsed.Hostname()
	if hostname == "" {
		return errors.New("invalid web URL: must include a host")
	}
	if strings.HasPrefix(parsed.Host, "[") {
		addr, err := netip.ParseAddr(hostname)
		if err != nil || !addr.Is6() {
			return fmt.Errorf("invalid web URL: invalid IPv6 host %q", hostname)
		}
	} else if strings.ContainsAny(hostname, ":[]") {
		return fmt.Errorf("invalid web URL: invalid host %q", hostname)
	}
	if strings.HasSuffix(parsed.Host, ":") {
		return errors.New("invalid web URL: empty port")
	}
	if port := parsed.Port(); port != "" {
		portNum, err := strconv.Atoi(port)
		if err != nil || portNum < 1 || portNum > 65535 {
			return fmt.Errorf("invalid web URL: invalid port %q", port)
		}
	}
	return nil
}

// SetWebURL configures the base URL used for generated Tangled web links.
func (s *Client) SetWebURL(raw string) error {
	normalized, err := ValidateWebURL(raw)
	if err != nil {
		return err
	}
	s.webURL = normalized
	return nil
}

// WebURL returns the configured base URL for generated web links, defaulting
// to DefaultWebURL.
func (s *Client) WebURL() string {
	if s == nil || s.webURL == "" {
		return DefaultWebURL
	}
	return s.webURL
}

// RepoWebURL returns the web URL for a repository owned by handle.
func (s *Client) RepoWebURL(handle, name string) string {
	return s.WebURL() + "/" + url.PathEscape(handle) + "/" + url.PathEscape(name)
}

// BlobWebURL returns the hosted web URL for an uploaded blob owned by owner.
func (s *Client) BlobWebURL(owner, cid string) string {
	return s.WebURL() + "/blob/" + url.PathEscape(owner) + "/" + url.PathEscape(cid)
}
