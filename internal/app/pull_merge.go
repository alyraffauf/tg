package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/tangled"
)

func (s *Service) MergePull(ctx context.Context, t Target, rkey string) (*MergePullResult, error) {
	repo, err := s.resolveVerifiedRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	knotDesc, err := s.requireNativeDescription(ctx, repo)
	if err != nil {
		return nil, err
	}
	did := stringValue(repo.Value.RepoDid)
	item, ticket, err := s.confirmMergeablePull(ctx, repo, did, rkey)
	if err != nil {
		return nil, err
	}
	patch, err := s.latestPullPatch(ctx, item.URI)
	if err != nil {
		return nil, err
	}
	head := patch.Value.Head.OID
	source := did
	if patch.Value.Source != nil && patch.Value.Source.Repo != "" {
		source = patch.Value.Source.Repo
	}
	targetHead, err := s.appview.GetRef(ctx, did, "refs/heads/"+ticket.TargetBranch)
	if err != nil {
		return nil, err
	}
	pds, _, err := s.authenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	token, err := pds.GetServiceAuth(ctx, writeTokenAudienceFor(knotDesc, repo.Value.Knot, did), "org.tangled.git.receivePack")
	if err != nil {
		return nil, err
	}
	if err = s.appview.Merge(ctx, token, mergeCommitInput(did, ticket.TargetBranch, targetHead, source, head)); err != nil {
		return nil, fmt.Errorf("merge request failed; inspect the target branch before retrying: %w", explainMirrorError(err))
	}
	result := &MergePullResult{Rkey: rkey, Merged: true}
	result.StatusRecorded, result.Warnings = s.completeMergedPull(ctx, t, rkey, item, patch)
	return result, nil
}

func (s *Service) confirmMergeablePull(ctx context.Context, repo *tangled.Repo, did, rkey string) (*tangled.ListItem, tangled.Ticket, error) {
	item, ticket, err := s.readTicket(ctx, repo, rkey, true)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	if _, err = syntax.ParseCID(item.CID); err != nil {
		return nil, tangled.Ticket{}, fmt.Errorf("ticket has no valid CID: %w", err)
	}
	if item.State != "open" {
		return nil, tangled.Ticket{}, errors.New("only an open pull request can be merged")
	}
	reader, err := s.knotReader(ctx, repo)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	found, err := reader.GetRecord(ctx, did, tangled.IssueCollection, rkey)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	if found.URI != item.URI || found.CID == nil || found.CID.String() != item.CID {
		return nil, tangled.Ticket{}, errors.New("ticket changed or its authoritative version could not be confirmed; read it before merging")
	}
	raw, err := json.Marshal(found.Value)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	authoritative, err := decodeTicket(raw, true)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	if authoritative.State != "open" {
		return nil, tangled.Ticket{}, errors.New("only an open pull request can be merged")
	}
	return item, ticket, nil
}

func (s *Service) latestPullPatch(ctx context.Context, itemURI string) (tangled.Patch, error) {
	patches, err := s.appview.ListPatches(ctx, itemURI)
	if err != nil {
		return tangled.Patch{}, err
	}
	if len(patches) == 0 {
		return tangled.Patch{}, errors.New("pull request has no patch")
	}
	return patches[len(patches)-1], nil
}

func mergeCommitInput(did, targetBranch, targetHead, source, head string) map[string]any {
	const method = "org.tangled.temp.git.mergeCommit"
	return map[string]any{
		"target": map[string]string{
			"$type":  method + "#target",
			"repo":   did,
			"branch": targetBranch,
			"commit": targetHead,
		},
		"source": map[string]string{
			"$type":  method + "#source",
			"repo":   source,
			"commit": head,
		},
		"style": map[string]any{
			"$type": method + "#mergeStyleRebase",
		},
	}
}

func (s *Service) completeMergedPull(ctx context.Context, t Target, rkey string, item *tangled.ListItem, patch tangled.Patch) (bool, []string) {
	latest, err := s.appview.ListPatches(ctx, item.URI)
	if err != nil || len(latest) == 0 || latest[len(latest)-1].CID != patch.CID || latest[len(latest)-1].Value.Head.OID != patch.Value.Head.OID {
		return false, []string{"merged code, but the latest PR round changed or could not be confirmed; ticket completion was skipped"}
	}
	updated, err := s.editTicket(ctx, ticketEditInput{Target: t, Rkey: rkey, State: "completed", Pull: true, ExpectedCID: item.CID})
	if err != nil {
		return false, []string{fmt.Sprintf("merged code, but could not complete ticket: %v", err)}
	}
	return true, updated.Warnings
}
