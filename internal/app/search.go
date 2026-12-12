package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/alyraffauf/tg/tangled"
)

// SearchRepos searches Tangled's indexed repositories.
func (s *Service) SearchRepos(ctx context.Context, query string, limit int64) (*RepoListResult, error) {
	if query == "" {
		return nil, errors.New("search query cannot be empty")
	}
	if limit < 0 {
		return nil, errors.New("search limit cannot be negative")
	}
	result, err := s.appview.Search(ctx, query, limit)
	if err != nil {
		return nil, err
	}
	items := make([]RepoItem, 0, len(result.Hits))
	var warnings []RecordWarning
	for _, hit := range result.Hits {
		item, warning, include := s.decodeSearchHit(ctx, hit)
		if warning != nil {
			warnings = append(warnings, *warning)
		}
		if include {
			items = append(items, item)
		}
	}
	for i := range items {
		warnings = append(warnings, s.enrichSearchRepoItem(ctx, &items[i])...)
	}
	return &RepoListResult{Items: items, Warnings: warnings}, nil
}

func (s *Service) decodeSearchHit(ctx context.Context, hit tangled.SearchHit) (RepoItem, *RecordWarning, bool) {
	if hit.URI == "" || hit.Value == nil {
		return RepoItem{}, &RecordWarning{URI: hit.URI, Error: "search result is null or malformed"}, false
	}
	if hit.NSID != tangled.RepoCollection {
		return RepoItem{}, nil, false
	}
	data, err := json.Marshal(hit.Value)
	if err != nil {
		return RepoItem{}, &RecordWarning{URI: hit.URI, Error: fmt.Sprintf("encode repository search result: %v", err)}, false
	}
	var record tangled.Manifest
	if err = json.Unmarshal(data, &record); err != nil {
		return RepoItem{}, &RecordWarning{URI: hit.URI, Error: fmt.Sprintf("decode repository search result: %v", err)}, false
	}
	name := record.Declaration.Name
	if name == "" {
		name = extractRKey(hit.URI)
	}
	ownerDID := record.Declaration.Owner
	author := ownerDID
	if ident, resolveErr := s.resolver.ResolveDID(ctx, ownerDID); resolveErr == nil {
		author = ident.Handle.String()
	}
	return RepoItem{
		Name: name, URI: hit.URI, Author: author,
		Description: stringValue(record.Description),
		CreatedAt:   record.CreatedAt, RepoDid: extractDID(hit.URI),
	}, nil, true
}

func (s *Service) enrichSearchRepoItem(ctx context.Context, item *RepoItem) []RecordWarning {
	var warnings []RecordWarning
	host, err := s.repositoryHost(ctx, item.RepoDid)
	if err != nil {
		warnings = append(warnings, RecordWarning{URI: item.URI, Error: err.Error()})
	} else {
		item.Knot = host
	}
	stars, err := s.repoStars(ctx, item.RepoDid)
	if err != nil {
		warnings = append(warnings, RecordWarning{URI: item.URI, Error: fmt.Sprintf("count stars: %v", err)})
		return warnings
	}
	item.Stars = stars
	return warnings
}
