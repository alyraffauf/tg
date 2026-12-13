package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/tangled"
)

// LatestCommitOptions configures LatestCommit destination policy.
type LatestCommitOptions struct {
	// PublicOnly restricts direct host requests to public HTTPS endpoints
	// without following redirects.
	PublicOnly bool
}

// ActorProfile fetches an actor's Tangled profile. When actor is empty, it
// defaults to the currently authenticated account.
func (s *Service) ActorProfile(ctx context.Context, actor string) (*ActorProfileResult, error) {
	did, handle, err := s.resolveActorIdentity(ctx, actor)
	if err != nil {
		return nil, err
	}
	record, err := s.appview.GetProfile(ctx, did)
	if err != nil && !errors.Is(err, tangled.ErrProfileNotFound) {
		return nil, err
	}
	result := &ActorProfileResult{
		DID:    did,
		Handle: handle,
	}
	if record == nil {
		return result, nil
	}
	result.HasProfile = true
	result.URI = record.URI
	result.CID = record.CID
	result.Description = record.Value.Description
	result.Location = record.Value.Location
	result.Pronouns = record.Value.Pronouns
	result.Links = record.Value.Links
	result.PinnedRepositories = record.Value.PinnedRepositories
	result.PreferredHandle = record.Value.PreferredHandle
	result.Stats = record.Value.Stats
	result.IsOrganization = record.Value.IsOrganization
	return result, nil
}

// ActorActivity fetches an actor's contribution activity graph from Bobbin.
func (s *Service) ActorActivity(ctx context.Context, actor string, months int) (*ActorActivityResult, error) {
	if months == 0 {
		months = 6
	}
	if months < 1 || months > 12 {
		return nil, errors.New("activity months must be between 1 and 12")
	}
	did, handle, err := s.resolveActorIdentity(ctx, actor)
	if err != nil {
		return nil, err
	}
	raw, err := s.appview.GetProfileActivity(ctx, did, months)
	if err != nil {
		return nil, err
	}
	return &ActorActivityResult{
		DID:       did,
		Handle:    handle,
		Months:    convertActivityMonths(raw.Months),
		Truncated: raw.Truncated,
	}, nil
}

// SearchActors performs handle prefix typeahead search via Bobbin.
func (s *Service) SearchActors(ctx context.Context, prefix string, limit int) (*ActorSearchResult, error) {
	trimmed := strings.TrimSpace(prefix)
	if trimmed == "" || len(trimmed) > 254 {
		return nil, errors.New("search prefix must be between 1 and 254 characters")
	}
	if limit == 0 {
		limit = 10
	}
	if limit < 1 || limit > 100 {
		return nil, errors.New("search limit must be between 1 and 100")
	}
	matches, err := s.appview.SearchActorsTypeahead(ctx, trimmed, limit)
	if err != nil {
		return nil, err
	}
	actors := make([]ActorSearchMatch, 0, len(matches))
	for _, m := range matches {
		actors = append(actors, ActorSearchMatch{
			DID:    m.DID,
			Handle: m.Handle,
			URI:    m.URI,
		})
	}
	return &ActorSearchResult{Actors: actors}, nil
}

// LatestCommit fetches the latest ATProto commit CID, rev, and parsed timestamp
// for an account handle/DID or a repository (handle/repo or repo DID).
func (s *Service) LatestCommit(ctx context.Context, target string, opts ...LatestCommitOptions) (*LatestCommitResult, error) {
	var options LatestCommitOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	trimmed := strings.TrimSpace(target)
	if strings.Contains(trimmed, "/") {
		return s.latestCommitForRepoTarget(ctx, trimmed, options.PublicOnly)
	}
	did, ident, err := s.resolveDIDWithDoc(ctx, trimmed)
	if err != nil {
		return nil, err
	}
	if knotHost := knotHostFromIdentity(ident); knotHost != "" {
		return s.latestCommitOnKnot(ctx, did, knotHost, options.PublicOnly)
	}
	if strings.HasPrefix(trimmed, "did:") && s.appview != nil {
		repo, repoErr := s.resolveRepo(ctx, Target{RepoDID: did})
		if repoErr == nil && repo != nil && repo.Value.Knot != "" {
			return s.latestCommitOnKnot(ctx, did, repo.Value.Knot, options.PublicOnly)
		}
		if repoErr != nil && !isRepoLookupNotFound(repoErr) {
			return nil, fmt.Errorf("check whether %q is a repository DID: %w", did, repoErr)
		}
	}
	pdsURL := pdsURLFromIdentity(ident)
	if pdsURL == "" {
		return nil, fmt.Errorf("%q DID document names neither a knot nor a PDS", did)
	}
	return s.latestCommitOnPDS(ctx, did, pdsURL, options.PublicOnly)
}

func isRepoLookupNotFound(err error) bool {
	if tangled.IsNotFound(err) {
		return true
	}
	if apiErr, ok := errors.AsType[*atclient.APIError](err); ok {
		return apiErr.Name == "NotFound" || apiErr.Name == "RepoNotFound"
	}
	return false
}

func (s *Service) latestCommitForRepoTarget(ctx context.Context, raw string, publicOnly bool) (*LatestCommitResult, error) {
	parsed, err := ParseTarget(raw)
	if err != nil {
		return nil, err
	}
	repo, err := s.resolveRepo(ctx, parsed)
	if err != nil {
		return nil, err
	}
	repoDID := stringValue(repo.Value.RepoDid)
	if repoDID == "" {
		return nil, fmt.Errorf("repository %q has no DID", parsed.String())
	}
	if repo.Value.Knot == "" {
		return nil, fmt.Errorf("repository %q has no knot host", parsed.String())
	}
	return s.latestCommitOnKnot(ctx, repoDID, repo.Value.Knot, publicOnly)
}

func (s *Service) latestCommitOnKnot(ctx context.Context, did, knotHost string, publicOnly bool) (*LatestCommitResult, error) {
	hostURL := normalizeServiceOrigin(knotHost)
	var commit *atproto.LatestCommit
	var err error
	if publicOnly {
		if checkErr := requireHTTPSOrigin(hostURL); checkErr != nil {
			return nil, checkErr
		}
		commit, err = atproto.NewPublic(hostURL, atproto.NewPublicHTTPClient(s.requestTimeout())).GetLatestCommit(ctx, did)
	} else {
		commit, err = s.knot.NewPublic(knotHost).GetLatestCommit(ctx, did)
	}
	if err != nil {
		return nil, err
	}
	return &LatestCommitResult{
		DID:      did,
		HostKind: "knot",
		Host:     hostURL,
		CID:      commit.CID,
		Rev:      commit.Rev,
		Time:     commit.Time,
	}, nil
}

func (s *Service) latestCommitOnPDS(ctx context.Context, did, pdsURL string, publicOnly bool) (*LatestCommitResult, error) {
	hostURL := strings.TrimRight(strings.TrimSpace(pdsURL), "/")
	var commit *atproto.LatestCommit
	var err error
	if publicOnly {
		if checkErr := requireHTTPSOrigin(hostURL); checkErr != nil {
			return nil, checkErr
		}
		commit, err = atproto.NewPublic(hostURL, atproto.NewPublicHTTPClient(s.requestTimeout())).GetLatestCommit(ctx, did)
	} else {
		pds, _, pdsErr := s.sessions.PublicPDS(ctx, did)
		if pdsErr != nil {
			return nil, pdsErr
		}
		commit, err = pds.GetLatestCommit(ctx, did)
	}
	if err != nil {
		return nil, err
	}
	return &LatestCommitResult{
		DID:      did,
		HostKind: "pds",
		Host:     hostURL,
		CID:      commit.CID,
		Rev:      commit.Rev,
		Time:     commit.Time,
	}, nil
}

func (s *Service) resolveActorIdentity(ctx context.Context, raw string) (did, handle string, err error) {
	did, ident, err := s.resolveDIDWithDoc(ctx, raw)
	if err != nil {
		return "", "", err
	}
	if ident != nil && !ident.Handle.IsInvalidHandle() && ident.Handle.String() != "" {
		handle = ident.Handle.String()
	}
	return did, handle, nil
}

func (s *Service) resolveDIDWithDoc(ctx context.Context, raw string) (string, *identity.Identity, error) {
	trimmed := strings.TrimPrefix(strings.TrimSpace(raw), "@")
	if trimmed == "" {
		currentDID, err := s.sessions.CurrentDID(ctx)
		if err != nil {
			return "", nil, err
		}
		trimmed = currentDID
	}
	if strings.HasPrefix(trimmed, "did:") {
		if _, err := syntax.ParseDID(trimmed); err != nil {
			return "", nil, fmt.Errorf("invalid DID %q: %w", trimmed, err)
		}
		ident, err := s.resolver.ResolveDID(ctx, trimmed)
		if err != nil {
			return "", nil, err
		}
		return ident.DID.String(), ident, nil
	}
	ident, err := s.resolver.ResolveHandle(ctx, trimmed)
	if err != nil {
		return "", nil, err
	}
	return ident.DID.String(), ident, nil
}

func knotHostFromIdentity(ident *identity.Identity) string {
	if ident == nil {
		return ""
	}
	svc, ok := ident.Services["tangled_knot"]
	if !ok || svc.Type != "TangledKnot" || svc.URL == "" {
		return ""
	}
	u, err := url.Parse(svc.URL)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Host
}

func pdsURLFromIdentity(ident *identity.Identity) string {
	if ident == nil {
		return ""
	}
	for _, svc := range ident.Services {
		if svc.Type == "AtprotoPersonalDataServer" && svc.URL != "" {
			return svc.URL
		}
	}
	return ""
}

func normalizeServiceOrigin(host string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(host), "/")
	if strings.Contains(trimmed, "://") {
		return trimmed
	}
	return "https://" + trimmed
}

func requireHTTPSOrigin(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("restricted probe requires an https origin, got %q", rawURL)
	}
	return nil
}

func convertActivityMonths(raw []tangled.ActivityMonth) []ActorActivityMonth {
	months := make([]ActorActivityMonth, 0, len(raw))
	for _, m := range raw {
		months = append(months, ActorActivityMonth{
			Start:           m.Start,
			Commits:         m.Commits,
			CommitRepoCount: m.CommitRepoCount,
			CommitRepos:     convertActivityCommitRepos(m.CommitRepos),
			Issues:          convertActivityTickets(m.Issues),
			Pulls:           convertActivityTickets(m.Pulls),
			Repos:           convertActivityRepos(m.Repos),
		})
	}
	return months
}

func convertActivityRepoRef(ref tangled.ActivityRepoRef) ActorActivityRepoRef {
	return ActorActivityRepoRef{
		DID:         ref.DID,
		Name:        ref.Name,
		OwnerDID:    ref.OwnerDID,
		OwnerHandle: ref.OwnerHandle,
		URI:         ref.URI,
	}
}

func convertActivityCommitRepos(raw []tangled.ActivityCommitRepo) []ActorActivityCommitRepo {
	out := make([]ActorActivityCommitRepo, 0, len(raw))
	for _, cr := range raw {
		recent := make([]ActorActivityCommit, 0, len(cr.Recent))
		for _, c := range cr.Recent {
			recent = append(recent, ActorActivityCommit{SHA: c.SHA, Subject: c.Subject})
		}
		out = append(out, ActorActivityCommitRepo{
			Commits: cr.Commits,
			Recent:  recent,
			Repo:    convertActivityRepoRef(cr.Repo),
		})
	}
	return out
}

func convertActivityTickets(raw []tangled.ActivityTicket) []ActorActivityTicket {
	out := make([]ActorActivityTicket, 0, len(raw))
	for _, t := range raw {
		out = append(out, ActorActivityTicket{
			CommentCount: t.CommentCount,
			CreatedAt:    t.CreatedAt,
			Repo:         convertActivityRepoRef(t.Repo),
			State:        t.State,
			Title:        t.Title,
			URI:          t.URI,
		})
	}
	return out
}

func convertActivityRepos(raw []tangled.ActivityRepo) []ActorActivityRepo {
	out := make([]ActorActivityRepo, 0, len(raw))
	for _, r := range raw {
		out = append(out, ActorActivityRepo{
			Description: r.Description,
			Kind:        r.Kind,
			Repo:        convertActivityRepoRef(r.Repo),
		})
	}
	return out
}
