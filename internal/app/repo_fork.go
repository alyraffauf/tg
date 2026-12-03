package app

import (
	"context"
	"fmt"

	"github.com/alyraffauf/tg/knot"
	"github.com/bluesky-social/indigo/atproto/syntax"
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
	host := in.KnotHost
	if host == "" {
		host = repo.Value.Knot
	} else {
		host, err = parseKnotHostname(host)
		if err != nil {
			return nil, err
		}
	}
	makePrivate := in.Private || repo.IsPrivate()
	provision := provisionRepoInput{
		KnotHost: host,
		Name:     in.Name,
		Source:   stringValue(repo.Value.RepoDid),
		Private:  makePrivate,
	}
	if repo.IsPrivate() && host != repo.Value.Knot {
		sourceDesc, err := s.knot.NewPublic(repo.Value.Knot).DescribeKnot(ctx)
		if err != nil {
			return nil, fmt.Errorf("fork repository: probe source knot %q: %w", repo.Value.Knot, err)
		}
		if !sourceDesc.HasCapability(knot.CapabilityLink) {
			return nil, fmt.Errorf("fork repository: source Knot %q cannot fork a private repository to another Knot; omit --knot to fork on the source Knot", repo.Value.Knot)
		}
		pds, _, err := s.authenticatedPDS(ctx)
		if err != nil {
			return nil, fmt.Errorf("fork repository: %w", err)
		}
		sourceDID := stringValue(repo.Value.RepoDid)
		linkToken, err := pds.GetServiceAuth(ctx, sourceDID, "org.tangled.repo.mintLink")
		if err != nil {
			return nil, fmt.Errorf("fork repository: authorize private read link: %w", err)
		}
		link, err := s.knot.New(repo.Value.Knot, linkToken).MintLink(ctx, sourceDID, "org.tangled.git.uploadPack", nil)
		if err != nil {
			return nil, fmt.Errorf("fork repository: mint read link on %q: %w", repo.Value.Knot, err)
		}
		provision.Source = ""
		provision.ExternalSource = link.URL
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
	statusReader, err := s.knotReaderForHost(ctx, host, result.RepoDID, result.Private, "org.tangled.repo.getImportStatus")
	if err != nil {
		out.Warnings = append(out.Warnings, fmt.Sprintf("repository created, but import status is unavailable: %v", err))
		return out, nil
	}
	status, err := statusReader.GetImportStatus(ctx, result.RepoDID)
	if err != nil {
		out.Warnings = append(out.Warnings, fmt.Sprintf("repository created, but import status is unavailable: %v", err))
	} else {
		out.ImportStatus, out.ImportReason = status.Status, status.Reason
		if status.Status != "present" {
			out.Warnings = append(out.Warnings, fmt.Sprintf("repository created; import status %q: %s", status.Status, status.Reason))
		}
	}

	return out, nil
}
