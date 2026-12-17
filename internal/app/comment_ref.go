package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/tangled"
)

// CommentRef identifies a comment by record key and an optional repository
// target extracted from an AT-URI or Tangled comment web URL.
type CommentRef struct {
	Rkey   string
	Target *Target
}

// ParseCommentRef parses a comment record key, an org.tangled.feed.comment
// AT-URI, or a Tangled issue/PR web URL ending in #comment-<rkey>.
func ParseCommentRef(raw string) (CommentRef, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return CommentRef{}, errors.New("comment identifier must not be empty")
	}
	if strings.HasPrefix(value, "at://") {
		return parseCommentATURI(value)
	}
	if strings.HasPrefix(value, "https://") || strings.HasPrefix(value, "http://") {
		return parseCommentWebURL(value)
	}
	if _, err := syntax.ParseRecordKey(value); err != nil {
		return CommentRef{}, fmt.Errorf("invalid comment identifier %q: %w", raw, err)
	}
	return CommentRef{Rkey: value}, nil
}

func parseCommentATURI(raw string) (CommentRef, error) {
	uri, err := syntax.ParseATURI(raw)
	if err != nil {
		return CommentRef{}, fmt.Errorf("invalid comment AT-URI %q: %w", raw, err)
	}
	if uri.Collection().String() != tangled.FeedCommentCollection {
		return CommentRef{}, fmt.Errorf("AT-URI %q is collection %q, expected %s", raw, uri.Collection().String(), tangled.FeedCommentCollection)
	}
	did, err := syntax.ParseDID(uri.Authority().String())
	if err != nil {
		return CommentRef{}, fmt.Errorf("comment AT-URI %q must use a repository DID authority", raw)
	}
	rkey := uri.RecordKey().String()
	if _, err := syntax.ParseRecordKey(rkey); err != nil {
		return CommentRef{}, fmt.Errorf("invalid comment record key in %q: %w", raw, err)
	}
	return CommentRef{
		Rkey:   rkey,
		Target: &Target{RepoDID: did.String()},
	}, nil
}

func parseCommentWebURL(raw string) (CommentRef, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return CommentRef{}, fmt.Errorf("invalid comment URL %q", raw)
	}
	rkey, ok := strings.CutPrefix(parsed.Fragment, "comment-")
	if !ok || rkey == "" {
		return CommentRef{}, fmt.Errorf("comment URL %q must end with #comment-<record-key>", raw)
	}
	if _, err := syntax.ParseRecordKey(rkey); err != nil {
		return CommentRef{}, fmt.Errorf("invalid comment record key in %q: %w", raw, err)
	}
	segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(segments) < 4 || (segments[2] != "issues" && segments[2] != "pulls") || segments[3] == "" {
		return CommentRef{}, fmt.Errorf("comment URL %q must match /<owner>/<repo>/(issues|pulls)/<ticket>...#comment-<rkey>", raw)
	}
	owner := strings.TrimPrefix(segments[0], "@")
	repoName := segments[1]
	if owner == "" || repoName == "" {
		return CommentRef{}, fmt.Errorf("comment URL %q is missing repository owner or name", raw)
	}
	return CommentRef{
		Rkey:   rkey,
		Target: &Target{Handle: owner, Repo: repoName},
	}, nil
}

func targetIsEmpty(t Target) bool {
	return t.Handle == "" && t.Repo == "" && t.RepoDID == ""
}

func (s *Service) resolveCommentRepo(ctx context.Context, target Target, ref CommentRef, nativeOnly bool) (*tangled.Repo, error) {
	effective := target
	if targetIsEmpty(effective) {
		if ref.Target == nil {
			return nil, errors.New("repository target is required")
		}
		effective = *ref.Target
	}
	var (
		repo *tangled.Repo
		err  error
	)
	if nativeOnly {
		repo, err = s.resolveNativeSocialRepo(ctx, effective)
	} else {
		repo, err = s.resolveRepo(ctx, effective)
	}
	if err != nil {
		return nil, err
	}
	if !targetIsEmpty(target) && ref.Target != nil {
		if err := s.verifyCommentTargetMatches(ctx, repo, *ref.Target); err != nil {
			return nil, err
		}
	}
	return repo, nil
}

func (s *Service) verifyCommentTargetMatches(ctx context.Context, repo *tangled.Repo, refTarget Target) error {
	repoDID := stringValue(repo.Value.RepoDid)
	if refTarget.RepoDID != "" {
		if repoDID != refTarget.RepoDID {
			return fmt.Errorf("comment belongs to repository %s, not %s", refTarget.RepoDID, repoDID)
		}
		return nil
	}
	if s.readVia == "knot" {
		return s.verifyCommentWebTargetDirect(ctx, repo, refTarget)
	}
	refRepo, err := s.resolveRepo(ctx, refTarget)
	if err != nil {
		return fmt.Errorf("verify comment URL repository %s: %w", refTarget.String(), err)
	}
	refDID := stringValue(refRepo.Value.RepoDid)
	if repoDID != refDID {
		return fmt.Errorf("comment belongs to repository %s (%s), not %s", refTarget.String(), refDID, repoDID)
	}
	return nil
}

func (s *Service) verifyCommentWebTargetDirect(ctx context.Context, repo *tangled.Repo, refTarget Target) error {
	ownerDID, err := s.targetOwnerDID(ctx, refTarget)
	if err != nil {
		return fmt.Errorf("verify comment URL owner %s: %w", refTarget.Handle, err)
	}
	if ownerDID != repo.OwnerDID || !strings.EqualFold(stringValue(repo.Value.Name), refTarget.Repo) {
		return fmt.Errorf("comment belongs to repository %s, not %s", refTarget.String(), stringValue(repo.Value.RepoDid))
	}
	return nil
}
