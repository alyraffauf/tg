package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/bluesky-social/indigo/atproto/atclient"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/tangled"
)

func (s *Service) DeleteRepo(ctx context.Context, t Target) (*RepoDeleteResult, error) {
	pds, actor, err := s.authenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := s.requireOwnedRepo(ctx, t, actor)
	if err != nil {
		if recovered, recoverErr := s.recoverPrivateDelete(ctx, pds, t, actor); recoverErr == nil && recovered != nil {
			return recovered, nil
		}
		return nil, err
	}
	key := strings.ToLower(stringValue(repo.Value.Name))
	repoDID := stringValue(repo.Value.RepoDid)
	if repo.IsPrivate() {
		return s.deletePrivateRepo(ctx, pds, repo, key, repoDID)
	}
	return s.deletePublicRepo(ctx, pds, actor, repo, key, repoDID)
}

func (s *Service) deletePrivateRepo(ctx context.Context, pds pdsClient, repo *tangled.Repo, key, repoDID string) (*RepoDeleteResult, error) {
	found, err := s.getPocketDeclaration(ctx, pds, key)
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
	if err = s.knot.New(repo.Value.Knot, token).DeleteRepo(ctx, knot.DeleteRepoInput{Repo: repoDID}); err != nil && !isRecordNotFound(err) {
		return nil, fmt.Errorf("repository deletion was not confirmed: %w; inspect the repository before retrying", err)
	}
	if err = s.deletePocketRecord(ctx, pds, tangled.DeclarationCollection, key); err != nil {
		return nil, fmt.Errorf("deleted repository %s from Knot %q. Could not remove its declaration from Pocket: %w", repoDID, repo.Value.Knot, err)
	}
	return &RepoDeleteResult{URI: repo.URI}, nil
}

func (s *Service) deletePublicRepo(ctx context.Context, pds pdsClient, actor string, repo *tangled.Repo, key, repoDID string) (*RepoDeleteResult, error) {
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
	token, err := pds.GetServiceAuth(ctx, s.writeTokenAudience(ctx, repo.Value.Knot, repoDID), "org.tangled.repo.deleteRepo")
	if err != nil {
		return nil, err
	}
	if err = pds.DeleteRecord(ctx, atproto.DeleteRecordInput{Repo: actor, Collection: tangled.DeclarationCollection, Rkey: key, SwapRecord: found.CID}); err != nil {
		return nil, err
	}
	if err = s.knot.New(repo.Value.Knot, token).DeleteRepo(ctx, knot.DeleteRepoInput{Repo: repoDID}); err != nil {
		if isDefiniteRejection(err) {
			if _, _, restore := pds.CreateRecord(ctx, atproto.PutRecordInput{Repo: actor, Collection: tangled.DeclarationCollection, Rkey: key, Record: found.Value}); restore != nil {
				return nil, fmt.Errorf("delete repository: %w; restore declaration: %w", err, restore)
			}
		}
		return nil, fmt.Errorf("repository deletion was not confirmed: %w; inspect the repository before retrying", err)
	}
	return &RepoDeleteResult{URI: repo.URI}, nil
}

func isRecordNotFound(err error) bool {
	var e *atclient.APIError
	if !errors.As(err, &e) {
		return false
	}
	return (e.Name == "RecordNotFound" && (e.StatusCode == http.StatusBadRequest || e.StatusCode == http.StatusNotFound)) || (e.Name == "NotFound" && e.StatusCode == http.StatusNotFound)
}

// recoverPrivateDelete finishes deleting a private repository whose Knot delete
// already succeeded (so Bobbin can no longer resolve it) but whose Pocket
// declaration remained behind.
func (s *Service) recoverPrivateDelete(ctx context.Context, pds pdsClient, t Target, actor string) (*RepoDeleteResult, error) {
	if t.Repo == "" {
		return nil, errors.New("repository name required")
	}
	ownerDID, err := s.targetOwnerDID(ctx, t)
	if err != nil || ownerDID != actor {
		return nil, errors.New("not owner")
	}
	key := strings.ToLower(t.Repo)
	found, err := s.getPocketDeclaration(ctx, pds, key)
	if err != nil {
		return nil, err
	}
	var declaration struct {
		Repo string `json:"repo"`
	}
	if err = json.Unmarshal(found.Value, &declaration); err != nil || declaration.Repo == "" {
		return nil, errors.New("invalid private declaration")
	}
	ident, err := s.resolver.ResolveDID(ctx, declaration.Repo)
	if err != nil {
		return nil, err
	}
	recordURL, err := repositoryKnotServiceURL(ident)
	if err != nil {
		return nil, err
	}
	endpoint, err := parseKnotServiceEndpoint(recordURL)
	if err != nil {
		return nil, err
	}
	token, err := pds.GetServiceAuth(ctx, declaration.Repo, "org.tangled.repo.deleteRepo")
	if err != nil {
		return nil, err
	}
	if err = s.knot.New(endpoint.Authority, token).DeleteRepo(ctx, knot.DeleteRepoInput{Repo: declaration.Repo}); err != nil && !isRecordNotFound(err) {
		return nil, err
	}
	if err = s.deletePocketRecord(ctx, pds, tangled.DeclarationCollection, key); err != nil {
		return nil, err
	}
	return &RepoDeleteResult{URI: "at://" + declaration.Repo + "/" + tangled.RepoCollection + "/self"}, nil
}
