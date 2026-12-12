package app

import (
	"context"
	"fmt"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/tangled"
)

type ForkRepoInput struct {
	Source   Target
	Name     string
	KnotHost string
	Private  bool
}

func (s *Service) ForkRepo(ctx context.Context, source Target, name string) (*RepoForkResult, error) {
	return s.ForkRepoWithOptions(ctx, ForkRepoInput{Source: source, Name: name})
}

func (s *Service) ForkRepoWithOptions(ctx context.Context, in ForkRepoInput) (*RepoForkResult, error) {
	if _, err := syntax.ParseRecordKey(in.Name); err != nil {
		return nil, err
	}
	repo, err := s.resolveRepo(ctx, in.Source)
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
		Source:   stringValue(repo.Value.RepoDid),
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
	out := &RepoForkResult{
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
	return parseKnotHostname(requested)
}

func (s *Service) mintCrossKnotForkLink(ctx context.Context, repo *tangled.Repo) (string, error) {
	sourceDesc, err := s.knot.NewPublic(repo.Value.Knot).DescribeKnot(ctx)
	if err != nil {
		return "", fmt.Errorf("fork repository: probe source knot %q: %w", repo.Value.Knot, err)
	}
	if !sourceDesc.HasCapability(knot.CapabilityLink) {
		return "", fmt.Errorf("fork repository: source Knot %q cannot fork a private repository to another Knot; omit --knot to fork on the source Knot", repo.Value.Knot)
	}
	pds, _, err := s.authenticatedPDS(ctx)
	if err != nil {
		return "", fmt.Errorf("fork repository: %w", err)
	}
	sourceDID := stringValue(repo.Value.RepoDid)
	linkToken, err := pds.GetServiceAuth(ctx, sourceDID, "org.tangled.repo.mintLink")
	if err != nil {
		return "", fmt.Errorf("fork repository: authorize private read link: %w", err)
	}
	link, err := s.knot.New(repo.Value.Knot, linkToken).MintLink(ctx, sourceDID, "org.tangled.git.uploadPack", nil)
	if err != nil {
		return "", fmt.Errorf("fork repository: mint read link on %q: %w", repo.Value.Knot, err)
	}
	return link.URL, nil
}

func (s *Service) recordForkImportStatus(ctx context.Context, host, repoDID string, private bool, out *RepoForkResult) {
	statusReader, err := s.knotReaderForHost(ctx, host, repoDID, private, "org.tangled.repo.getImportStatus")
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
