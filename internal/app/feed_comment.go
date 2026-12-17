package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	comatproto "github.com/bluesky-social/indigo/api/atproto"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/tangled"
)

// CommentOptions configures optional metadata and attachments on a newly created comment.
type CommentOptions struct {
	// ReplyTo identifies a parent comment on the same ticket by record key or AT-URI.
	ReplyTo string
	// Revision pins a pull request comment to a commit (a full 40- or 64-char hex
	// SHA, or a local Git revision resolved in RepoDir).
	Revision string
	// RepoDir is the local checkout directory used to resolve non-OID Revision values.
	RepoDir string
	// ImageDir is the base directory for resolving relative local Markdown images.
	ImageDir string
	// Attachments lists explicit local image or MP4 video files to attach.
	Attachments []string
}

func (s *Service) createFeedComment(ctx context.Context, repo *tangled.Repo, item tangled.ListItem, body string, options CommentOptions, commitOID string) (*CreatedRecordResult, error) {
	if strings.TrimSpace(body) == "" && len(options.Attachments) == 0 {
		return nil, errors.New("comment body must not be empty")
	}
	subject, err := commentSubjectFromListItem(item)
	if err != nil {
		return nil, err
	}
	repoDID := stringValue(repo.Value.RepoDid)
	if extractDID(item.URI) != repoDID {
		return nil, errors.New("comment subject belongs to a different repository")
	}
	var replyRef *comatproto.RepoStrongRef
	if replyTo := strings.TrimSpace(options.ReplyTo); replyTo != "" {
		replyRef, err = s.resolveCommentReplyRef(ctx, item.URI, replyTo)
		if err != nil {
			return nil, err
		}
	}
	markdownBody, err := s.uploadMarkdownMedia(ctx, repo, &tangled.Markdown{
		Type: "org.tangled.markup.markdown",
		Text: body,
	}, markdownMediaOptions{
		ImageDir:    options.ImageDir,
		Attachments: options.Attachments,
		AutoImages:  true,
	})
	if err != nil {
		return nil, err
	}
	record := map[string]any{
		"$type":     tangled.FeedCommentCollection,
		"subject":   subject,
		"body":      markdownBody,
		"createdAt": nowString(),
	}
	if replyRef != nil {
		record["replyTo"] = replyRef
	}
	if commitOID != "" {
		record["embed"] = commitPinEmbed(repoDID, commitOID)
	}
	receipt, warnings, err := s.socialProcedure(ctx, repo, "com.atproto.repo.createRecord", map[string]any{"collection": tangled.FeedCommentCollection, "record": record})
	if err != nil {
		return nil, err
	}
	return &CreatedRecordResult{URI: receipt.URI, CID: receipt.CID, Rkey: extractRKey(receipt.URI), Warnings: warnings}, nil
}

func (s *Service) resolveCommentReplyRef(ctx context.Context, subjectURI, replyTo string) (*comatproto.RepoStrongRef, error) {
	comments, err := s.appview.ListComments(ctx, subjectURI)
	if err != nil {
		return nil, fmt.Errorf("look up parent comment %q: %w", replyTo, err)
	}
	var matched []tangled.CommentView
	for _, comment := range comments {
		if comment.URI == replyTo {
			matched = []tangled.CommentView{comment}
			break
		}
		if extractRKey(comment.URI) == replyTo {
			matched = append(matched, comment)
		}
	}
	if len(matched) == 0 {
		return nil, fmt.Errorf("parent comment %q not found on %s", replyTo, subjectURI)
	}
	if len(matched) > 1 {
		return nil, fmt.Errorf("parent comment key %q is ambiguous on %s; pass the full at:// URI", replyTo, subjectURI)
	}
	comment := matched[0]
	if _, err := syntax.ParseATURI(comment.URI); err != nil {
		return nil, fmt.Errorf("parent comment has invalid URI %q: %w", comment.URI, err)
	}
	if _, err := syntax.ParseCID(comment.CID); err != nil {
		return nil, fmt.Errorf("parent comment %q has no valid CID: %w", comment.URI, err)
	}
	return &comatproto.RepoStrongRef{
		LexiconTypeID: "com.atproto.repo.strongRef",
		Uri:           comment.URI,
		Cid:           comment.CID,
	}, nil
}

func commentSubjectFromListItem(item tangled.ListItem) (*comatproto.RepoStrongRef, error) {
	if _, err := syntax.ParseATURI(item.URI); err != nil {
		return nil, err
	}
	if _, err := syntax.ParseCID(item.CID); err != nil {
		return nil, fmt.Errorf("comment subject has no valid CID: %w", err)
	}
	return &comatproto.RepoStrongRef{LexiconTypeID: "com.atproto.repo.strongRef", Uri: item.URI, Cid: item.CID}, nil
}
