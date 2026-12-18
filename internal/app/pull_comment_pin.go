package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/tangled"
)

const (
	commitEmbedType     = "org.tangled.embed.commit"
	commitEmbedViewType = "org.tangled.embed.commit#view"
	gitOIDType          = "org.tangled.git.oid"
)

// PinPullCommentInput configures pinning, moving, or removing a commit pin on a
// pull request comment.
type PinPullCommentInput struct {
	Target      Target
	Comment     string
	Revision    string
	Unpin       bool
	RepoDir     string
	ExpectedCID string
}

// PinPullComment sets, moves, or removes the commit pin on a pull request
// comment without altering its body, subject, or reply reference.
func (s *Service) PinPullComment(ctx context.Context, in PinPullCommentInput) (*UpdatedRecordResult, error) {
	commitOID, err := s.resolveCommentPinChange(ctx, in)
	if err != nil {
		return nil, err
	}
	target, commentRef, err := resolveCommentPinTarget(in.Target, in.Comment)
	if err != nil {
		return nil, err
	}
	repo, err := s.resolveNativeSocialRepo(ctx, target)
	if err != nil {
		return nil, err
	}
	repoDID := stringValue(repo.Value.RepoDid)
	rkey, err := parseCommentRecordKey(commentRef, repoDID)
	if err != nil {
		return nil, err
	}
	reader, err := s.knotReader(ctx, repo)
	if err != nil {
		return nil, err
	}
	record, swapCID, err := loadEditableCommentRecord(ctx, reader, repoDID, rkey, in.ExpectedCID)
	if err != nil {
		return nil, err
	}
	if err = verifyCommentOnPullRequest(ctx, reader, repoDID, rkey, record); err != nil {
		return nil, err
	}
	changed, err := applyCommentCommitPin(record, repoDID, commitOID, in.Unpin)
	if err != nil {
		return nil, err
	}
	uri := "at://" + repoDID + "/" + tangled.FeedCommentCollection + "/" + rkey
	if !changed {
		return &UpdatedRecordResult{Rkey: rkey, URI: uri, CID: swapCID}, nil
	}

	normalizeCommentRecordTypes(record)
	receipt, warnings, err := s.socialProcedure(ctx, repo, "com.atproto.repo.putRecord", map[string]any{
		"collection": tangled.FeedCommentCollection,
		"rkey":       rkey,
		"swapRecord": swapCID,
		"record":     record,
	})
	if err != nil {
		return nil, err
	}
	return &UpdatedRecordResult{Rkey: rkey, URI: receipt.URI, CID: receipt.CID, Warnings: warnings}, nil
}

func (s *Service) resolveCommentPinChange(ctx context.Context, in PinPullCommentInput) (string, error) {
	revision := strings.TrimSpace(in.Revision)
	if revision != "" && in.Unpin {
		return "", errors.New("cannot specify both a revision and unpin")
	}
	if revision == "" && !in.Unpin {
		return "", errors.New("provide a revision to pin or set unpin")
	}
	if revision == "" {
		return "", nil
	}
	return s.resolveCommitRevision(ctx, in.RepoDir, revision)
}

func resolveCommentPinTarget(target Target, comment string) (Target, string, error) {
	trimmed := strings.TrimSpace(comment)
	if trimmed == "" {
		return Target{}, "", errors.New("comment record key or at:// URI is required")
	}
	if target.Handle != "" || target.Repo != "" || target.RepoDID != "" {
		return target, trimmed, nil
	}
	if !strings.HasPrefix(trimmed, "at://") {
		return Target{}, "", errors.New("repository target is required when passing a bare comment record key")
	}
	uri, err := syntax.ParseATURI(trimmed)
	if err != nil {
		return Target{}, "", fmt.Errorf("invalid comment URI %q: %w", trimmed, err)
	}
	authority := uri.Authority().String()
	if _, err := syntax.ParseDID(authority); err != nil {
		return Target{}, "", fmt.Errorf("comment URI authority must be a repository DID, got %q", authority)
	}
	return Target{RepoDID: authority}, trimmed, nil
}

func parseCommentRecordKey(comment, repoDID string) (string, error) {
	trimmed := strings.TrimSpace(comment)
	if strings.HasPrefix(trimmed, "at://") {
		uri, err := syntax.ParseATURI(trimmed)
		if err != nil {
			return "", fmt.Errorf("invalid comment URI %q: %w", trimmed, err)
		}
		if uri.Collection().String() != tangled.FeedCommentCollection {
			return "", fmt.Errorf("expected a %s record URI, got collection %q", tangled.FeedCommentCollection, uri.Collection().String())
		}
		if uri.Authority().String() != repoDID {
			return "", fmt.Errorf("comment URI %q belongs to a different repository (expected %s)", trimmed, repoDID)
		}
		rkey := uri.RecordKey().String()
		if _, err := syntax.ParseRecordKey(rkey); err != nil {
			return "", fmt.Errorf("invalid comment record key %q: %w", rkey, err)
		}
		return rkey, nil
	}
	if _, err := syntax.ParseRecordKey(trimmed); err != nil {
		return "", fmt.Errorf("invalid comment record key %q: %w", trimmed, err)
	}
	return trimmed, nil
}

func loadEditableCommentRecord(ctx context.Context, reader knotClient, repoDID, rkey, expectedCID string) (map[string]any, string, error) {
	found, err := reader.GetRecord(ctx, repoDID, tangled.FeedCommentCollection, rkey)
	if err != nil {
		return nil, "", err
	}
	if found.CID == nil {
		return nil, "", errors.New("knot response omitted comment record CID")
	}
	swapCID := found.CID.String()
	if expectedCID != "" && swapCID != expectedCID {
		return nil, "", errors.New("comment changed since the expected CID; read it before retrying")
	}
	data, err := json.Marshal(found.Value)
	if err != nil {
		return nil, "", err
	}
	var record map[string]any
	if err = json.Unmarshal(data, &record); err != nil {
		return nil, "", err
	}
	if record["$type"] != tangled.FeedCommentCollection {
		return nil, "", errors.New("record is not a comment")
	}
	return record, swapCID, nil
}

func verifyCommentOnPullRequest(ctx context.Context, reader knotClient, repoDID, commentRkey string, record map[string]any) error {
	subject, _ := record["subject"].(map[string]any)
	subjectURI, _ := subject["uri"].(string)
	parsed, err := syntax.ParseATURI(subjectURI)
	if err != nil {
		return fmt.Errorf("comment %s has invalid subject URI %q: %w", commentRkey, subjectURI, err)
	}
	if parsed.Authority().String() != repoDID {
		return fmt.Errorf("comment %s subject belongs to a different repository", commentRkey)
	}
	switch parsed.Collection().String() {
	case tangled.PatchCollection:
		return nil
	case tangled.IssueCollection:
		ticketRkey := parsed.RecordKey().String()
		found, err := reader.GetRecord(ctx, repoDID, tangled.IssueCollection, ticketRkey)
		if err != nil {
			return fmt.Errorf("read comment subject ticket %s: %w", ticketRkey, err)
		}
		raw, err := json.Marshal(found.Value)
		if err != nil {
			return err
		}
		var ticket tangled.Ticket
		if err := json.Unmarshal(raw, &ticket); err != nil {
			return fmt.Errorf("decode comment subject ticket %s: %w", ticketRkey, err)
		}
		if ticket.Type != tangled.IssueCollection {
			return fmt.Errorf("comment %s subject is not a ticket", commentRkey)
		}
		if strings.TrimSpace(ticket.TargetBranch) == "" {
			return fmt.Errorf("comment %s is on issue %s; commit pins are only supported on pull requests", commentRkey, ticketRkey)
		}
		return nil
	default:
		return fmt.Errorf("comment %s subject collection %q does not support commit pins", commentRkey, parsed.Collection().String())
	}
}

func applyCommentCommitPin(record map[string]any, repoDID, commitOID string, unpin bool) (bool, error) {
	existing, hasEmbed := record["embed"]
	var currentRepo, currentOID string
	var hasCommitPin bool
	if hasEmbed && existing != nil {
		var ok bool
		currentRepo, currentOID, ok = storedCommitEmbed(existing)
		if !ok {
			return false, errors.New("comment has a non-commit embed that cannot be modified by commit pinning")
		}
		hasCommitPin = true
	}

	if unpin {
		if !hasCommitPin {
			return false, nil
		}
		delete(record, "embed")
		return true, nil
	}

	if hasCommitPin && currentRepo == repoDID && strings.EqualFold(currentOID, commitOID) {
		return false, nil
	}
	record["embed"] = commitPinEmbed(repoDID, commitOID)
	return true, nil
}

func storedCommitEmbed(value any) (repoDID, oid string, ok bool) {
	embed, isMap := value.(map[string]any)
	if !isMap {
		return "", "", false
	}
	embedType, _ := embed["$type"].(string)
	if embedType != commitEmbedType {
		return "", "", false
	}
	repoDID, _ = embed["repo"].(string)
	commit, isCommitMap := embed["commit"].(map[string]any)
	if !isCommitMap {
		return "", "", false
	}
	oid, _ = commit["oid"].(string)
	if repoDID == "" || strings.TrimSpace(oid) == "" {
		return "", "", false
	}
	return repoDID, strings.TrimSpace(oid), true
}

func normalizeCommentRecordTypes(record map[string]any) {
	normalizeStrongRefField(record, "subject")
	normalizeStrongRefField(record, "replyTo")
	if body, ok := record["body"].(map[string]any); ok {
		if _, hasType := body["$type"]; !hasType {
			body["$type"] = "org.tangled.markup.markdown"
		}
	}
}

func normalizeStrongRefField(record map[string]any, field string) {
	ref, ok := record[field].(map[string]any)
	if !ok {
		return
	}
	if _, hasType := ref["$type"]; !hasType {
		ref["$type"] = "com.atproto.repo.strongRef"
	}
	if link, isLink := ref["cid"].(map[string]any); isLink {
		if cid, isStr := link["$link"].(string); isStr && cid != "" {
			ref["cid"] = cid
		}
	}
}

func commitPinEmbed(repoDID, commitOID string) map[string]any {
	return map[string]any{
		"$type": commitEmbedType,
		"repo":  repoDID,
		"commit": map[string]any{
			"$type": gitOIDType,
			"oid":   commitOID,
		},
	}
}

func decodeCommentCommitEmbed(raw json.RawMessage) *CommentCommit {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var envelope struct {
		Type   string          `json:"$type"`
		Repo   string          `json:"repo"`
		Commit json.RawMessage `json:"commit"`
		Change string          `json:"change"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil
	}
	if envelope.Type != "" && envelope.Type != commitEmbedViewType && envelope.Type != commitEmbedType {
		return nil
	}
	var oid string
	var commitStr string
	if err := json.Unmarshal(envelope.Commit, &commitStr); err == nil {
		oid = strings.TrimSpace(commitStr)
	} else {
		var commitObj struct {
			OID string `json:"oid"`
		}
		if err := json.Unmarshal(envelope.Commit, &commitObj); err == nil {
			oid = strings.TrimSpace(commitObj.OID)
		}
	}
	if oid == "" {
		return nil
	}
	return &CommentCommit{
		Repo:   envelope.Repo,
		OID:    oid,
		Change: envelope.Change,
	}
}

func (s *Service) resolveCommitRevision(ctx context.Context, repoDir, revision string) (string, error) {
	trimmed := strings.TrimSpace(revision)
	if trimmed == "" {
		return "", errors.New("revision must not be empty")
	}
	if strings.HasPrefix(trimmed, "-") {
		return "", fmt.Errorf("invalid revision %q: must not start with '-'", trimmed)
	}
	if isFullCommitOID(trimmed) {
		return strings.ToLower(trimmed), nil
	}
	if strings.TrimSpace(repoDir) == "" {
		return "", fmt.Errorf("revision %q is not a full 40- or 64-character commit SHA and no local checkout is available", trimmed)
	}
	resolved, err := s.git.ResolveCommit(ctx, repoDir, trimmed)
	if err != nil {
		return "", fmt.Errorf("resolve revision %q (supply a full 40- or 64-character commit SHA outside a checkout): %w", trimmed, err)
	}
	resolved = strings.ToLower(strings.TrimSpace(resolved))
	if !isFullCommitOID(resolved) {
		return "", fmt.Errorf("resolved revision %q to invalid commit SHA %q", trimmed, resolved)
	}
	return resolved, nil
}
