package app

import (
	"context"
	"fmt"
	"net/url"

	"github.com/alyraffauf/tg/tangled"
)

// ViewRepo fetches a single repository record.
func (s *Service) ViewRepo(ctx context.Context, t Target) (*RepoItem, error) {
	tangledRepo, err := s.resolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	name := stringValue(tangledRepo.Value.Name)
	if name == "" {
		name = t.Repo
	}
	repoDID := stringValue(tangledRepo.Value.RepoDid)
	labels := []Label{}
	var warnings []string
	if repoDID != "" && s.readVia != "knot" {
		catalog, catalogWarnings := s.loadDisplayLabelCatalog(ctx, repoDID)
		labels = catalog.definitionLabels()
		for _, warning := range catalogWarnings {
			warnings = append(warnings, formatRecordWarning(warning))
		}
	}
	return &RepoItem{
		Labels:             labels,
		Warnings:           warnings,
		Name:               name,
		Author:             s.ownerHandle(ctx, tangledRepo.OwnerDID),
		URI:                tangledRepo.URI,
		Knot:               tangledRepo.Value.Knot,
		Description:        stringValue(tangledRepo.Value.Description),
		Website:            stringValue(tangledRepo.Value.Website),
		Spindle:            stringValue(tangledRepo.Value.Spindle),
		Topics:             tangledRepo.Value.Topics,
		ContributionPolicy: tangledRepo.Manifest.ContributionPolicy,
		Source:             repoSourceFromManifest(tangledRepo.Manifest.Source),
		CreatedAt:          tangledRepo.Value.CreatedAt,
		RepoDid:            repoDID,
		Private:            tangledRepo.IsPrivate(),
	}, nil
}

func repoSourceFromManifest(source *tangled.ManifestSource) *RepoSource {
	if source == nil {
		return nil
	}
	switch source.Type {
	case "org.tangled.repo.defs#sourceTangled":
		if source.DID == "" {
			return nil
		}
		return &RepoSource{Kind: "tangled", Repo: source.DID}
	case "org.tangled.repo.defs#sourceExternal":
		u, err := url.Parse(source.URI)
		if err != nil || source.URI == "" {
			return nil
		}
		u.User = nil
		return &RepoSource{Kind: "external", URL: u.String()}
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

func (s *Service) RepoReadme(ctx context.Context, t Target) (string, error) {
	if s.readVia == "knot" {
		return "", nil
	}
	repo, err := s.resolveRepo(ctx, t)
	if err != nil {
		return "", err
	}
	repoDID := stringValue(repo.Value.RepoDid)
	if repoDID == "" {
		return "", fmt.Errorf("repository %q has no DID", t.String())
	}

	for _, name := range readmeNames {
		contents, err := s.appview.GetBlob(ctx, repoDID, name)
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
