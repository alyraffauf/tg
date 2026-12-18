package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"

	comatproto "github.com/bluesky-social/indigo/api/atproto"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/tangled"
)

// CommentRef identifies a comment by record key and an optional repository
// target extracted from an AT-URI or Tangled comment web URL.
type CommentRef struct {
	Rkey   string
	Target *backend.Target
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
		Target: &backend.Target{RepoDID: did.String()},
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
		Target: &backend.Target{Handle: owner, Repo: repoName},
	}, nil
}

func targetIsEmpty(t backend.Target) bool {
	return t.Handle == "" && t.Repo == "" && t.RepoDID == ""
}

func (s *Service) resolveCommentRepo(ctx context.Context, target backend.Target, ref CommentRef, nativeOnly bool) (*tangled.Repo, error) {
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
		repo, err = s.ResolveRepo(ctx, effective)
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

func (s *Service) verifyCommentTargetMatches(ctx context.Context, repo *tangled.Repo, refTarget backend.Target) error {
	repoDID := backend.StringValue(repo.Value.RepoDid)
	if refTarget.RepoDID != "" {
		if repoDID != refTarget.RepoDID {
			return fmt.Errorf("comment belongs to repository %s, not %s", refTarget.RepoDID, repoDID)
		}
		return nil
	}
	if s.ReadVia == "knot" {
		return s.verifyCommentWebTargetDirect(ctx, repo, refTarget)
	}
	refRepo, err := s.ResolveRepo(ctx, refTarget)
	if err != nil {
		return fmt.Errorf("verify comment URL repository %s: %w", refTarget.String(), err)
	}
	refDID := backend.StringValue(refRepo.Value.RepoDid)
	if repoDID != refDID {
		return fmt.Errorf("comment belongs to repository %s (%s), not %s", refTarget.String(), refDID, repoDID)
	}
	return nil
}

func (s *Service) verifyCommentWebTargetDirect(ctx context.Context, repo *tangled.Repo, refTarget backend.Target) error {
	ownerDID, err := s.TargetOwnerDID(ctx, refTarget)
	if err != nil {
		return fmt.Errorf("verify comment URL owner %s: %w", refTarget.Handle, err)
	}
	if ownerDID != repo.OwnerDID || !strings.EqualFold(backend.StringValue(repo.Value.Name), refTarget.Repo) {
		return fmt.Errorf("comment belongs to repository %s, not %s", refTarget.String(), backend.StringValue(repo.Value.RepoDid))
	}
	return nil
}

// EditCommentInput configures an edit to an existing issue or PR comment.
type EditCommentInput struct {
	Target                  backend.Target
	Comment                 string
	Body                    *string
	ImageDir                string
	Attachments             []string
	ExplicitAttachmentsOnly bool
	Revision                string
	Unpin                   bool
	RepoDir                 string
	ExpectedCID             string
}

// DeleteCommentInput identifies an issue or PR comment to delete.
type DeleteCommentInput struct {
	Target      backend.Target
	Comment     string
	ExpectedCID string
}

// ViewComment fetches an individual issue or PR comment directly from the
// repository's Knot and enriches it with best-effort subject ticket metadata.
func (s *Service) ViewComment(ctx context.Context, t backend.Target, commentRef string) (*backend.CommentViewResult, error) {
	ref, err := ParseCommentRef(commentRef)
	if err != nil {
		return nil, err
	}
	repo, err := s.resolveCommentRepo(ctx, t, ref, false)
	if err != nil {
		return nil, err
	}
	found, record, err := s.loadCommentRecord(ctx, repo, ref.Rkey)
	if err != nil {
		return nil, err
	}
	return s.buildCommentView(ctx, repo, found, record), nil
}

// EditComment updates a comment's body (with optional local image/video
// attachments) and/or its pinned PR commit embed.
func (s *Service) EditComment(ctx context.Context, input EditCommentInput) (*backend.UpdatedRecordResult, error) {
	if err := validateEditCommentInput(input); err != nil {
		return nil, err
	}
	ref, err := ParseCommentRef(input.Comment)
	if err != nil {
		return nil, err
	}
	commitOID, err := s.resolveOptionalCommentCommit(ctx, input.RepoDir, input.Revision)
	if err != nil {
		return nil, err
	}
	repo, err := s.resolveCommentRepo(ctx, input.Target, ref, true)
	if err != nil {
		return nil, err
	}
	found, record, err := s.loadCommentRecord(ctx, repo, ref.Rkey)
	if err != nil {
		return nil, err
	}
	swapCID, err := commentSwapCID(found, input.ExpectedCID)
	if err != nil {
		return nil, err
	}
	delete(record, KnotEditorField)
	normalizeCommentRecordTypes(record)
	originalBody := cloneJSONValue(record["body"])
	originalEmbed := cloneJSONValue(record["embed"])

	if err = s.applyCommentPinEdit(ctx, repo, ref.Rkey, record, commitOID, input.Unpin); err != nil {
		return nil, err
	}
	if err = s.applyCommentBodyEdit(ctx, repo, record, input); err != nil {
		return nil, err
	}
	if reflect.DeepEqual(originalBody, record["body"]) && reflect.DeepEqual(originalEmbed, record["embed"]) {
		return &backend.UpdatedRecordResult{Rkey: ref.Rkey, URI: found.URI, CID: swapCID}, nil
	}
	receipt, warnings, err := s.socialProcedure(ctx, repo, "com.atproto.repo.putRecord", map[string]any{
		"collection": tangled.FeedCommentCollection,
		"rkey":       ref.Rkey,
		"swapRecord": swapCID,
		"record":     record,
	})
	if err != nil {
		return nil, err
	}
	return &backend.UpdatedRecordResult{Rkey: ref.Rkey, URI: receipt.URI, CID: receipt.CID, Warnings: warnings}, nil
}

// DeleteComment deletes an individual issue or PR comment from the repository's
// Knot with optimistic concurrency protection via swapRecord.
func (s *Service) DeleteComment(ctx context.Context, input DeleteCommentInput) (*backend.CommentDeleteResult, error) {
	ref, err := ParseCommentRef(input.Comment)
	if err != nil {
		return nil, err
	}
	repo, err := s.resolveCommentRepo(ctx, input.Target, ref, true)
	if err != nil {
		return nil, err
	}
	if repo.DeclarationURI != "" {
		if err = s.VerifyRepositoryClaim(ctx, repo); err != nil {
			return nil, err
		}
	}
	found, _, err := s.loadCommentRecord(ctx, repo, ref.Rkey)
	if err != nil {
		return nil, err
	}
	swapCID, err := commentSwapCID(found, input.ExpectedCID)
	if err != nil {
		return nil, err
	}
	if err = s.deleteKnotComment(ctx, repo, ref.Rkey, swapCID); err != nil {
		return nil, err
	}
	warnings := s.awaitDeletedComment(ctx, found.URI)
	return &backend.CommentDeleteResult{Rkey: ref.Rkey, URI: found.URI, Warnings: warnings}, nil
}

func validateEditCommentInput(input EditCommentInput) error {
	if input.Revision != "" && input.Unpin {
		return errors.New("--revision and --unpin cannot be used together")
	}
	if input.Body == nil && len(input.Attachments) == 0 && input.Revision == "" && !input.Unpin {
		return errors.New("nothing to edit")
	}
	if input.Body != nil && len(input.Attachments) == 0 && strings.TrimSpace(*input.Body) == "" {
		return errors.New("comment body must not be empty")
	}
	return nil
}

func (s *Service) resolveOptionalCommentCommit(ctx context.Context, repoDir, revision string) (string, error) {
	rev := strings.TrimSpace(revision)
	if rev == "" {
		return "", nil
	}
	return s.resolveCommitRevision(ctx, repoDir, rev)
}

func (s *Service) loadCommentRecord(ctx context.Context, repo *tangled.Repo, rkey string) (*atproto.GetRecordOutput, map[string]any, error) {
	repoDID := backend.StringValue(repo.Value.RepoDid)
	expectedURI := "at://" + repoDID + "/" + tangled.FeedCommentCollection + "/" + rkey
	reader, err := s.KnotReader(ctx, repo)
	if err != nil {
		return nil, nil, err
	}
	found, err := reader.GetRecord(ctx, repoDID, tangled.FeedCommentCollection, rkey)
	if err != nil {
		return nil, nil, err
	}
	if found.URI != expectedURI {
		return nil, nil, errors.New("knot returned a different comment URI")
	}
	data, err := json.Marshal(found.Value)
	if err != nil {
		return nil, nil, err
	}
	var record map[string]any
	if err = json.Unmarshal(data, &record); err != nil {
		return nil, nil, err
	}
	if record["$type"] != tangled.FeedCommentCollection {
		return nil, nil, errors.New("record is not a comment")
	}
	return found, record, nil
}

func commentSwapCID(found *atproto.GetRecordOutput, expectedCID string) (string, error) {
	if found.CID == nil {
		return "", errors.New("knot response omitted record CID")
	}
	swapCID := found.CID.String()
	if expectedCID != "" && swapCID != expectedCID {
		return "", errors.New("comment changed since the expected CID; read it before retrying")
	}
	return swapCID, nil
}

func (s *Service) applyCommentPinEdit(ctx context.Context, repo *tangled.Repo, rkey string, record map[string]any, commitOID string, unpin bool) error {
	if commitOID == "" && !unpin {
		return nil
	}
	reader, err := s.KnotReader(ctx, repo)
	if err != nil {
		return err
	}
	repoDID := backend.StringValue(repo.Value.RepoDid)
	if err = verifyCommentOnPullRequest(ctx, reader, repoDID, rkey, record); err != nil {
		return err
	}
	_, err = applyCommentCommitPin(record, repoDID, commitOID, unpin)
	return err
}

func (s *Service) applyCommentBodyEdit(ctx context.Context, repo *tangled.Repo, record map[string]any, input EditCommentInput) error {
	if input.Body == nil && len(input.Attachments) == 0 {
		return nil
	}
	existingBody, _ := record["body"].(map[string]any)
	existingText := extractCommentBodyText(record)
	baseText := existingText
	var skipDestinations map[string]bool
	if input.Body != nil {
		baseText = *input.Body
		skipDestinations = localMarkdownImageDestinations(existingText)
	}
	processed, err := s.UploadMarkdownMedia(ctx, repo, &tangled.Markdown{
		Type: "org.tangled.markup.markdown",
		Text: baseText,
	}, MarkdownMediaOptions{
		ImageDir:         input.ImageDir,
		Attachments:      input.Attachments,
		AutoImages:       input.Body != nil && !input.ExplicitAttachmentsOnly,
		SkipBodyScan:     input.Body == nil,
		SkipDestinations: skipDestinations,
	})
	if err != nil {
		return err
	}
	if strings.TrimSpace(processed.Text) == "" {
		return errors.New("comment body must not be empty")
	}
	if err = validateMarkdownTextLimits(processed.Text); err != nil {
		return err
	}
	updatedBody := map[string]any{
		"$type": "org.tangled.markup.markdown",
		"text":  processed.Text,
	}
	if blobs := mergeMarkdownBlobs(existingBody, processed.Text, processed.Blobs); len(blobs) > 0 {
		updatedBody["blobs"] = blobs
	}
	if mentions := mergeMarkdownMentions(processed.Text, existingBody, input.Body == nil); len(mentions) > 0 {
		updatedBody["mentions"] = mentions
	}
	record["body"] = updatedBody
	return nil
}

func (s *Service) buildCommentView(ctx context.Context, repo *tangled.Repo, found *atproto.GetRecordOutput, record map[string]any) *backend.CommentViewResult {
	cidStr := ""
	if found.CID != nil {
		cidStr = found.CID.String()
	}
	subjectURI, subjectCID := commentSubjectRef(record)
	subjectRkey := ""
	if subjectURI != "" {
		subjectRkey = backend.ExtractRKey(subjectURI)
	}
	authorDID, _ := record[KnotEditorField].(string)
	if authorDID == "" {
		authorDID = backend.ExtractDID(found.URI)
	}
	createdAt, _ := record["createdAt"].(string)
	view := &backend.CommentViewResult{
		Rkey:        backend.ExtractRKey(found.URI),
		URI:         found.URI,
		CID:         cidStr,
		SubjectURI:  subjectURI,
		SubjectCID:  subjectCID,
		SubjectRkey: subjectRkey,
		Author:      s.ResolveAuthor(ctx, authorDID),
		Body:        extractCommentBodyText(record),
		ReplyTo:     extractCommentReplyTo(record),
		Commit:      extractCommentCommit(record),
		CreatedAt:   createdAt,
	}
	if kind, title, ok := s.lookupCommentSubjectSummary(ctx, repo, subjectURI); ok {
		view.SubjectKind = kind
		view.SubjectTitle = title
	}
	return view
}

func (s *Service) lookupCommentSubjectSummary(ctx context.Context, repo *tangled.Repo, subjectURI string) (kind, title string, ok bool) {
	repoDID := backend.StringValue(repo.Value.RepoDid)
	ticketRkey, err := commentTicketRkey(repoDID, subjectURI)
	if err != nil {
		return "", "", false
	}
	var raw json.RawMessage
	if s.ReadVia == "knot" {
		reader, readerErr := s.KnotReader(ctx, repo)
		if readerErr != nil {
			return "", "", false
		}
		found, getErr := reader.GetRecord(ctx, repoDID, tangled.IssueCollection, ticketRkey)
		if getErr != nil {
			return "", "", false
		}
		marshaled, marshalErr := json.Marshal(found.Value)
		if marshalErr != nil {
			return "", "", false
		}
		raw = marshaled
	} else {
		item, getErr := s.Appview.GetTicket(ctx, subjectURI)
		if getErr != nil || item == nil {
			return "", "", false
		}
		raw = item.Value
	}
	var ticket tangled.Ticket
	if err := json.Unmarshal(raw, &ticket); err != nil || ticket.Type != tangled.IssueCollection {
		return "", "", false
	}
	if ticket.TargetBranch != "" {
		return "pull", ticket.Title.Text, true
	}
	return "issue", ticket.Title.Text, true
}

func commentSubjectRef(record map[string]any) (uri, cid string) {
	subject, ok := record["subject"].(map[string]any)
	if !ok {
		return "", ""
	}
	uri, _ = subject["uri"].(string)
	cid, _ = subject["cid"].(string)
	return uri, cid
}

func commentTicketRkey(repoDID, subjectURI string) (string, error) {
	parsed, err := syntax.ParseATURI(subjectURI)
	if err != nil {
		return "", fmt.Errorf("comment subject has invalid URI %q: %w", subjectURI, err)
	}
	if parsed.Authority().String() != repoDID || parsed.Collection().String() != tangled.IssueCollection {
		return "", fmt.Errorf("comment subject %q is not a ticket in this repository", subjectURI)
	}
	return parsed.RecordKey().String(), nil
}

func extractCommentBodyText(record map[string]any) string {
	switch body := record["body"].(type) {
	case string:
		return body
	case map[string]any:
		text, _ := body["text"].(string)
		return text
	default:
		return ""
	}
}

func extractCommentReplyTo(record map[string]any) string {
	replyTo, ok := record["replyTo"].(map[string]any)
	if !ok {
		return ""
	}
	uri, _ := replyTo["uri"].(string)
	return uri
}

func extractCommentCommit(record map[string]any) string {
	embed, ok := record["embed"].(map[string]any)
	if !ok {
		return ""
	}
	if embedType, _ := embed["$type"].(string); embedType != "" && embedType != CommitEmbedType && embedType != commitEmbedViewType {
		return ""
	}
	switch commit := embed["commit"].(type) {
	case string:
		return commit
	case map[string]any:
		oid, _ := commit["oid"].(string)
		return oid
	default:
		return ""
	}
}

func (s *Service) deleteKnotComment(ctx context.Context, repo *tangled.Repo, rkey, swapCID string) error {
	pds, _, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return err
	}
	repoDID := backend.StringValue(repo.Value.RepoDid)
	method := "com.atproto.repo.deleteRecord"
	token, err := pds.GetServiceAuth(ctx, repoDID, method)
	if err != nil {
		return fmt.Errorf("authorize %s; renew OAuth grants with tg auth login if needed: %w", method, err)
	}
	return s.Knot.New(repo.Value.Knot, token).Procedure(ctx, method, map[string]any{
		"repo":       repoDID,
		"collection": tangled.FeedCommentCollection,
		"rkey":       rkey,
		"swapRecord": swapCID,
	}, nil)
}

func (s *Service) awaitDeletedComment(ctx context.Context, uri string) []string {
	if s.ReadVia == "knot" {
		return nil
	}
	awaitCtx, cancel := context.WithTimeout(ctx, s.RequestTimeout())
	defer cancel()
	if err := s.Appview.AwaitRecord(awaitCtx, uri, ""); err != nil {
		return []string{fmt.Sprintf("deleted %s, but Bobbin has not confirmed indexing: %v", uri, err)}
	}
	return nil
}

func cloneJSONValue(value any) any {
	if value == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return value
	}
	var cloned any
	if err = json.Unmarshal(data, &cloned); err != nil {
		return value
	}
	return cloned
}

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

func (s *Service) createFeedComment(ctx context.Context, repo *tangled.Repo, item tangled.ListItem, body string, options CommentOptions, commitOID string) (*backend.CreatedRecordResult, error) {
	if strings.TrimSpace(body) == "" && len(options.Attachments) == 0 {
		return nil, errors.New("comment body must not be empty")
	}
	subject, err := commentSubjectFromListItem(item)
	if err != nil {
		return nil, err
	}
	repoDID := backend.StringValue(repo.Value.RepoDid)
	if backend.ExtractDID(item.URI) != repoDID {
		return nil, errors.New("comment subject belongs to a different repository")
	}
	var replyRef *comatproto.RepoStrongRef
	if replyTo := strings.TrimSpace(options.ReplyTo); replyTo != "" {
		replyRef, err = s.resolveCommentReplyRef(ctx, item.URI, replyTo)
		if err != nil {
			return nil, err
		}
	}
	markdownBody, err := s.UploadMarkdownMedia(ctx, repo, &tangled.Markdown{
		Type: "org.tangled.markup.markdown",
		Text: body,
	}, MarkdownMediaOptions{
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
		"createdAt": backend.NowString(),
	}
	if replyRef != nil {
		record["replyTo"] = replyRef
	}
	if commitOID != "" {
		record["embed"] = CommitPinEmbed(repoDID, commitOID)
	}
	receipt, warnings, err := s.socialProcedure(ctx, repo, "com.atproto.repo.createRecord", map[string]any{"collection": tangled.FeedCommentCollection, "record": record})
	if err != nil {
		return nil, err
	}
	return &backend.CreatedRecordResult{URI: receipt.URI, CID: receipt.CID, Rkey: backend.ExtractRKey(receipt.URI), Warnings: warnings}, nil
}

func (s *Service) resolveCommentReplyRef(ctx context.Context, subjectURI, replyTo string) (*comatproto.RepoStrongRef, error) {
	comments, err := s.Appview.ListComments(ctx, subjectURI)
	if err != nil {
		return nil, fmt.Errorf("look up parent comment %q: %w", replyTo, err)
	}
	var matched []tangled.CommentView
	for _, comment := range comments {
		if comment.URI == replyTo {
			matched = []tangled.CommentView{comment}
			break
		}
		if backend.ExtractRKey(comment.URI) == replyTo {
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

const (
	CommitEmbedType     = "org.tangled.embed.commit"
	commitEmbedViewType = "org.tangled.embed.commit#view"
	GitOIDType          = "org.tangled.git.oid"
)

// PinPullCommentInput configures pinning, moving, or removing a commit pin on a
// pull request comment.
type PinPullCommentInput struct {
	Target      backend.Target
	Comment     string
	Revision    string
	Unpin       bool
	RepoDir     string
	ExpectedCID string
}

// PinPullComment sets, moves, or removes the commit pin on a pull request
// comment without altering its body, subject, or reply reference.
func (s *Service) PinPullComment(ctx context.Context, in PinPullCommentInput) (*backend.UpdatedRecordResult, error) {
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
	repoDID := backend.StringValue(repo.Value.RepoDid)
	rkey, err := parseCommentRecordKey(commentRef, repoDID)
	if err != nil {
		return nil, err
	}
	reader, err := s.KnotReader(ctx, repo)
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
		return &backend.UpdatedRecordResult{Rkey: rkey, URI: uri, CID: swapCID}, nil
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
	return &backend.UpdatedRecordResult{Rkey: rkey, URI: receipt.URI, CID: receipt.CID, Warnings: warnings}, nil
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

func resolveCommentPinTarget(target backend.Target, comment string) (backend.Target, string, error) {
	trimmed := strings.TrimSpace(comment)
	if trimmed == "" {
		return backend.Target{}, "", errors.New("comment record key or at:// URI is required")
	}
	if target.Handle != "" || target.Repo != "" || target.RepoDID != "" {
		return target, trimmed, nil
	}
	if !strings.HasPrefix(trimmed, "at://") {
		return backend.Target{}, "", errors.New("repository target is required when passing a bare comment record key")
	}
	uri, err := syntax.ParseATURI(trimmed)
	if err != nil {
		return backend.Target{}, "", fmt.Errorf("invalid comment URI %q: %w", trimmed, err)
	}
	authority := uri.Authority().String()
	if _, err := syntax.ParseDID(authority); err != nil {
		return backend.Target{}, "", fmt.Errorf("comment URI authority must be a repository DID, got %q", authority)
	}
	return backend.Target{RepoDID: authority}, trimmed, nil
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

func loadEditableCommentRecord(ctx context.Context, reader backend.KnotClient, repoDID, rkey, expectedCID string) (map[string]any, string, error) {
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

func verifyCommentOnPullRequest(ctx context.Context, reader backend.KnotClient, repoDID, commentRkey string, record map[string]any) error {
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
	record["embed"] = CommitPinEmbed(repoDID, commitOID)
	return true, nil
}

func storedCommitEmbed(value any) (repoDID, oid string, ok bool) {
	embed, isMap := value.(map[string]any)
	if !isMap {
		return "", "", false
	}
	embedType, _ := embed["$type"].(string)
	if embedType != CommitEmbedType {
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

func CommitPinEmbed(repoDID, commitOID string) map[string]any {
	return map[string]any{
		"$type": CommitEmbedType,
		"repo":  repoDID,
		"commit": map[string]any{
			"$type": GitOIDType,
			"oid":   commitOID,
		},
	}
}

func decodeCommentCommitEmbed(raw json.RawMessage) *backend.CommentCommit {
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
	if envelope.Type != "" && envelope.Type != commitEmbedViewType && envelope.Type != CommitEmbedType {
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
	return &backend.CommentCommit{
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
	resolved, err := s.Git.ResolveCommit(ctx, repoDir, trimmed)
	if err != nil {
		return "", fmt.Errorf("resolve revision %q (supply a full 40- or 64-character commit SHA outside a checkout): %w", trimmed, err)
	}
	resolved = strings.ToLower(strings.TrimSpace(resolved))
	if !isFullCommitOID(resolved) {
		return "", fmt.Errorf("resolved revision %q to invalid commit SHA %q", trimmed, resolved)
	}
	return resolved, nil
}

// CommentIssue adds a comment to the issue identified by rkey.
func (s *Service) CommentIssue(ctx context.Context, t backend.Target, rkey, body string, opts ...CommentOptions) (*backend.CreatedRecordResult, error) {
	var options CommentOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	if options.Revision != "" {
		return nil, errors.New("commit pins are only supported on pull request comments")
	}
	repo, err := s.ResolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	issue, _, err := s.ReadTicket(ctx, repo, rkey, false)
	if err != nil {
		return nil, err
	}
	return s.createFeedComment(ctx, repo, *issue, body, options, "")
}

func (s *Service) CommentPull(ctx context.Context, t backend.Target, rkey, body string, opts ...CommentOptions) (*backend.CreatedRecordResult, error) {
	var options CommentOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	var commitOID string
	if options.Revision != "" {
		resolved, err := s.resolveCommitRevision(ctx, options.RepoDir, options.Revision)
		if err != nil {
			return nil, err
		}
		commitOID = resolved
	}
	repo, err := s.ResolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	item, _, err := s.ReadTicket(ctx, repo, rkey, true)
	if err != nil {
		return nil, err
	}
	return s.createFeedComment(ctx, repo, *item, body, options, commitOID)
}

// ReactionOption describes one emoji supported by org.tangled.feed.reaction.
type ReactionOption struct {
	Emoji string
	Name  string
}

var supportedReactions = []ReactionOption{
	{Emoji: "👍", Name: "thumbs_up"},
	{Emoji: "👎", Name: "thumbs_down"},
	{Emoji: "😆", Name: "laugh"},
	{Emoji: "🎉", Name: "hooray"},
	{Emoji: "🫤", Name: "confused"},
	{Emoji: "❤️", Name: "heart"},
	{Emoji: "🚀", Name: "rocket"},
	{Emoji: "👀", Name: "eyes"},
}

var reactionLookup = map[string]string{
	"👍":           "👍",
	"thumbs_up":   "👍",
	"thumbs-up":   "👍",
	"+1":          "👍",
	"👎":           "👎",
	"thumbs_down": "👎",
	"thumbs-down": "👎",
	"-1":          "👎",
	"😆":           "😆",
	"laugh":       "😆",
	"🎉":           "🎉",
	"hooray":      "🎉",
	"tada":        "🎉",
	"🫤":           "🫤",
	"confused":    "🫤",
	"❤️":          "❤️",
	"❤":           "❤️",
	"heart":       "❤️",
	"🚀":           "🚀",
	"rocket":      "🚀",
	"👀":           "👀",
	"eyes":        "👀",
}

// SupportedReactions returns the emoji reactions accepted by Tangled.
func SupportedReactions() []ReactionOption {
	out := make([]ReactionOption, len(supportedReactions))
	copy(out, supportedReactions)
	return out
}

// ParseReaction normalizes an emoji or reaction name to its canonical
// org.tangled.feed.reaction enum value.
func ParseReaction(raw string) (string, error) {
	if emoji, ok := parseReactionOptional(raw); ok {
		return emoji, nil
	}
	return "", fmt.Errorf("unsupported reaction %q; expected one of %s", strings.TrimSpace(raw), supportedReactionSummary())
}

func parseReactionOptional(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	if emoji, ok := reactionLookup[trimmed]; ok {
		return emoji, true
	}
	emoji, ok := reactionLookup[strings.ToLower(trimmed)]
	return emoji, ok
}

func supportedReactionSummary() string {
	parts := make([]string, 0, len(supportedReactions))
	for _, opt := range supportedReactions {
		parts = append(parts, opt.Emoji+" ("+opt.Name+")")
	}
	return strings.Join(parts, ", ")
}

// ReactionTargetImpliesRepo reports whether raw carries its own repository
// identifier (an at:// URI or an HTTP(S) URL).
func ReactionTargetImpliesRepo(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	return strings.HasPrefix(trimmed, "at://") || isHTTPURL(trimmed)
}

// CreateReactionInput identifies the reaction and the ticket or comment it targets.
type CreateReactionInput struct {
	Reaction string
	Ticket   string
	Comment  string
}

// DeleteReactionInput identifies a reaction to remove either directly by record
// key / at:// URI, or by emoji/name together with a target ticket or comment.
type DeleteReactionInput struct {
	Reaction string
	Ticket   string
	Comment  string
}

type parsedRecordRef struct {
	target           backend.Target
	hasTarget        bool
	collection       string
	rkey             string
	parentTicketRkey string
}

type standingRecord struct {
	uri   string
	cid   string
	value []byte
}

type verifiedReactionMatch struct {
	rkey string
	uri  string
	cid  string
}

// CreateReaction creates an emoji reaction on a ticket (issue or pull request)
// or comment in a repository with native knot social writes.
func (s *Service) CreateReaction(ctx context.Context, t backend.Target, input CreateReactionInput) (*backend.ReactionCreateResult, error) {
	emoji, err := ParseReaction(input.Reaction)
	if err != nil {
		return nil, err
	}
	ref, err := parseReactionTargetFlags(input.Ticket, input.Comment)
	if err != nil {
		return nil, err
	}
	repo, err := s.resolveReactionRepo(ctx, t, ref)
	if err != nil {
		return nil, err
	}
	subject, err := s.readVerifiedSubjectRecord(ctx, repo, ref)
	if err != nil {
		return nil, err
	}
	record := map[string]any{
		"$type": tangled.FeedReactionCollection,
		"subject": &comatproto.RepoStrongRef{
			LexiconTypeID: "com.atproto.repo.strongRef",
			Uri:           subject.uri,
			Cid:           subject.cid,
		},
		"reaction":  emoji,
		"createdAt": backend.NowString(),
	}
	receipt, warnings, err := s.socialProcedure(ctx, repo, "com.atproto.repo.createRecord", map[string]any{
		"collection": tangled.FeedReactionCollection,
		"record":     record,
	})
	if err != nil {
		return nil, err
	}
	return &backend.ReactionCreateResult{
		Rkey:     backend.ExtractRKey(receipt.URI),
		URI:      receipt.URI,
		CID:      receipt.CID,
		Subject:  subject.uri,
		Reaction: emoji,
		Warnings: warnings,
	}, nil
}

// DeleteReaction removes an emoji reaction either by reaction record key / at:// URI
// or by matching the active account's emoji reaction on a ticket or comment.
func (s *Service) DeleteReaction(ctx context.Context, t backend.Target, input DeleteReactionInput) (*backend.ReactionDeleteResult, error) {
	if input.Ticket != "" && strings.TrimSpace(input.Ticket) == "" {
		return nil, errors.New("--on must not be empty")
	}
	if input.Comment != "" && strings.TrimSpace(input.Comment) == "" {
		return nil, errors.New("--on-comment must not be empty")
	}
	ticket := strings.TrimSpace(input.Ticket)
	comment := strings.TrimSpace(input.Comment)
	if ticket != "" && comment != "" {
		return nil, errors.New("pass only one of --on or --on-comment")
	}
	if ticket != "" || comment != "" {
		return s.deleteReactionByTarget(ctx, t, input.Reaction, ticket, comment)
	}
	return s.deleteReactionByReference(ctx, t, input.Reaction)
}

func (s *Service) deleteReactionByReference(ctx context.Context, t backend.Target, raw string) (*backend.ReactionDeleteResult, error) {
	ref, err := parseReactionReference(raw)
	if err != nil {
		return nil, err
	}
	repo, err := s.resolveReactionRepo(ctx, t, ref)
	if err != nil {
		return nil, err
	}
	standing, err := s.readStandingRecord(ctx, repo, tangled.FeedReactionCollection, ref.rkey)
	if err != nil {
		return nil, err
	}
	warnings, err := s.deleteReactionRecord(ctx, repo, tangled.FeedReactionCollection, ref.rkey, standing.cid)
	if err != nil {
		return nil, err
	}
	return &backend.ReactionDeleteResult{Rkey: ref.rkey, URI: standing.uri, Warnings: warnings}, nil
}

func (s *Service) deleteReactionByTarget(ctx context.Context, t backend.Target, rawReaction, ticket, comment string) (*backend.ReactionDeleteResult, error) {
	emoji, err := ParseReaction(rawReaction)
	if err != nil {
		return nil, err
	}
	if s.ReadVia == "knot" {
		return nil, errors.New("removing a reaction by emoji requires Bobbin (pass the reaction record key or at:// URI, or omit --via knot)")
	}
	ref, err := parseReactionTargetFlags(ticket, comment)
	if err != nil {
		return nil, err
	}
	repo, err := s.resolveReactionRepo(ctx, t, ref)
	if err != nil {
		return nil, err
	}
	if repo.IsPrivate() && s.ReadAuthModeValue() == tangled.ReadAuthNone {
		return nil, errors.New("removing a reaction by emoji on a private repository requires authenticated Bobbin reads (omit --anonymous / --read-auth none, or pass the reaction record key or at:// URI)")
	}
	subjectURI := "at://" + backend.StringValue(repo.Value.RepoDid) + "/" + ref.collection + "/" + ref.rkey
	if ref.parentTicketRkey != "" {
		if _, err = s.readVerifiedSubjectRecord(ctx, repo, ref); err != nil {
			return nil, err
		}
	}
	pds, actor, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	match, err := s.resolveStandingActorReaction(ctx, repo, subjectURI, actor, emoji)
	if err != nil {
		return nil, err
	}
	warnings, err := s.deleteReactionRecordWithPDS(ctx, pds, repo, tangled.FeedReactionCollection, match.rkey, match.cid)
	if err != nil {
		return nil, err
	}
	return &backend.ReactionDeleteResult{Rkey: match.rkey, URI: match.uri, Warnings: warnings}, nil
}

func (s *Service) resolveStandingActorReaction(ctx context.Context, repo *tangled.Repo, subjectURI, actor, emoji string) (verifiedReactionMatch, error) {
	repoDID := backend.StringValue(repo.Value.RepoDid)
	candidates, err := s.findActorReactionRkeys(ctx, repoDID, subjectURI, actor, emoji)
	if err != nil {
		return verifiedReactionMatch{}, err
	}
	var matches []verifiedReactionMatch
	for _, rkey := range candidates {
		match, ok, verifyErr := s.verifyStandingReactionCandidate(ctx, repo, rkey, subjectURI, actor, emoji)
		if verifyErr != nil {
			return verifiedReactionMatch{}, verifyErr
		}
		if ok {
			matches = append(matches, match)
		}
	}
	if len(matches) == 0 {
		if repo.IsPrivate() {
			return verifiedReactionMatch{}, fmt.Errorf("no %s reaction by %s found on %s in Bobbin; for private repositories that are not mirrored or lack viewer auth, pass the reaction record key or at:// URI directly", emoji, actor, subjectURI)
		}
		return verifiedReactionMatch{}, fmt.Errorf("no %s reaction by %s found on %s", emoji, actor, subjectURI)
	}
	if len(matches) > 1 {
		return verifiedReactionMatch{}, fmt.Errorf("multiple %s reactions by %s found on %s; pass the reaction record key or at:// URI", emoji, actor, subjectURI)
	}
	return matches[0], nil
}

func (s *Service) findActorReactionRkeys(ctx context.Context, repoDID, subjectURI, actor, emoji string) ([]string, error) {
	reactions, err := s.Appview.ListReactions(ctx, subjectURI)
	if err != nil {
		return nil, fmt.Errorf("list reactions on %s: %w", subjectURI, err)
	}
	seen := make(map[string]bool)
	var rkeys []string
	for _, item := range reactions {
		if item.Value.Reaction != emoji || item.Value.Editor != actor || item.Value.Subject.URI != subjectURI {
			continue
		}
		parsed, err := syntax.ParseATURI(item.URI)
		if err != nil {
			continue
		}
		rkey := parsed.RecordKey().String()
		if rkey == "" || parsed.Authority().String() != repoDID || parsed.Collection().String() != tangled.FeedReactionCollection {
			continue
		}
		if _, err := syntax.ParseRecordKey(rkey); err != nil || seen[rkey] {
			continue
		}
		seen[rkey] = true
		rkeys = append(rkeys, rkey)
	}
	return rkeys, nil
}

func (s *Service) verifyStandingReactionCandidate(ctx context.Context, repo *tangled.Repo, rkey, subjectURI, actor, emoji string) (verifiedReactionMatch, bool, error) {
	standing, err := s.readStandingRecord(ctx, repo, tangled.FeedReactionCollection, rkey)
	if err != nil {
		if backend.IsRecordNotFound(err) {
			return verifiedReactionMatch{}, false, nil
		}
		return verifiedReactionMatch{}, false, err
	}
	var value tangled.ReactionValue
	if err := json.Unmarshal(standing.value, &value); err != nil {
		return verifiedReactionMatch{}, false, err
	}
	if value.Subject.URI != subjectURI || value.Reaction != emoji || value.Editor != actor {
		return verifiedReactionMatch{}, false, nil
	}
	return verifiedReactionMatch{rkey: rkey, uri: standing.uri, cid: standing.cid}, true, nil
}

func (s *Service) readVerifiedSubjectRecord(ctx context.Context, repo *tangled.Repo, ref parsedRecordRef) (standingRecord, error) {
	standing, err := s.readStandingRecord(ctx, repo, ref.collection, ref.rkey)
	if err != nil {
		return standingRecord{}, err
	}
	if ref.parentTicketRkey != "" {
		wantParentURI := "at://" + backend.StringValue(repo.Value.RepoDid) + "/" + tangled.IssueCollection + "/" + ref.parentTicketRkey
		if err := verifyCommentParentTicket(standing.value, ref.rkey, ref.parentTicketRkey, wantParentURI); err != nil {
			return standingRecord{}, err
		}
	}
	return standing, nil
}

func verifyCommentParentTicket(raw []byte, commentRkey, parentTicketRkey, wantParentURI string) error {
	var envelope struct {
		Subject struct {
			URI string `json:"uri"`
		} `json:"subject"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return err
	}
	if envelope.Subject.URI != wantParentURI {
		return fmt.Errorf("comment %q does not belong to ticket %q", commentRkey, parentTicketRkey)
	}
	return nil
}

func (s *Service) deleteReactionRecord(ctx context.Context, repo *tangled.Repo, collection, rkey, swapCID string) ([]string, error) {
	pds, _, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	return s.deleteReactionRecordWithPDS(ctx, pds, repo, collection, rkey, swapCID)
}

func (s *Service) deleteReactionRecordWithPDS(ctx context.Context, pds backend.PDSClient, repo *tangled.Repo, collection, rkey, swapCID string) ([]string, error) {
	if repo.DeclarationURI != "" {
		if err := s.VerifyRepositoryClaim(ctx, repo); err != nil {
			return nil, err
		}
	}
	if err := s.requireNative(ctx, repo); err != nil {
		return nil, err
	}
	repoDID := backend.StringValue(repo.Value.RepoDid)
	const method = "com.atproto.repo.deleteRecord"
	token, err := pds.GetServiceAuth(ctx, repoDID, method)
	if err != nil {
		return nil, fmt.Errorf("authorize %s; renew OAuth grants with tg auth login if needed: %w", method, err)
	}
	input := map[string]any{
		"repo":       repoDID,
		"collection": collection,
		"rkey":       rkey,
		"swapRecord": swapCID,
	}
	if err := s.Knot.New(repo.Value.Knot, token).Procedure(ctx, method, input, nil); err != nil {
		return nil, err
	}
	uri := "at://" + repoDID + "/" + collection + "/" + rkey
	return s.finishDelete(ctx, uri), nil
}

func (s *Service) finishDelete(ctx context.Context, uri string) []string {
	awaitCtx, cancel := context.WithTimeout(ctx, s.RequestTimeout())
	defer cancel()
	if err := s.Appview.AwaitRecord(awaitCtx, uri, ""); err != nil {
		return []string{fmt.Sprintf("deleted %s, but Bobbin has not confirmed deletion: %v", uri, err)}
	}
	return nil
}

func (s *Service) resolveReactionRepo(ctx context.Context, explicit backend.Target, ref parsedRecordRef) (*tangled.Repo, error) {
	hasExplicit := explicit != (backend.Target{})
	if !hasExplicit && !ref.hasTarget {
		return nil, errors.New("target repository is required; pass --repo or run inside a Tangled checkout")
	}
	primary := explicit
	if !hasExplicit {
		primary = ref.target
	}
	repo, err := s.resolveNativeSocialRepo(ctx, primary)
	if err != nil {
		return nil, err
	}
	if hasExplicit && ref.hasTarget {
		if err := s.verifyReactionRepoMatch(ctx, repo, ref.target); err != nil {
			return nil, err
		}
	}
	return repo, nil
}

func (s *Service) verifyReactionRepoMatch(ctx context.Context, repo *tangled.Repo, refTarget backend.Target) error {
	repoDID := backend.StringValue(repo.Value.RepoDid)
	if refTarget.RepoDID != "" {
		if refTarget.RepoDID != repoDID {
			return errors.New("target repository does not match the subject's repository")
		}
		return nil
	}
	refRepo, err := s.ResolveRepo(ctx, refTarget)
	if err != nil {
		return err
	}
	if backend.StringValue(refRepo.Value.RepoDid) != repoDID {
		return errors.New("target repository does not match the subject's repository")
	}
	return nil
}

func (s *Service) readStandingRecord(ctx context.Context, repo *tangled.Repo, collection, rkey string) (standingRecord, error) {
	repoDID := backend.StringValue(repo.Value.RepoDid)
	expectedURI := "at://" + repoDID + "/" + collection + "/" + rkey
	reader, err := s.KnotReader(ctx, repo)
	if err != nil {
		return standingRecord{}, err
	}
	found, err := reader.GetRecord(ctx, repoDID, collection, rkey)
	if err != nil {
		return standingRecord{}, err
	}
	if found.URI != expectedURI {
		return standingRecord{}, fmt.Errorf("knot returned unexpected record URI %q", found.URI)
	}
	if found.CID == nil {
		return standingRecord{}, errors.New("knot response omitted record CID")
	}
	cidStr := found.CID.String()
	if _, err = syntax.ParseCID(cidStr); err != nil {
		return standingRecord{}, fmt.Errorf("knot response returned invalid CID %q: %w", cidStr, err)
	}
	raw, err := marshalAndVerifyRecordType(found.Value, collection)
	if err != nil {
		return standingRecord{}, err
	}
	return standingRecord{uri: expectedURI, cid: cidStr, value: raw}, nil
}

func marshalAndVerifyRecordType(value any, expectedCollection string) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Type string `json:"$type"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, err
	}
	if envelope.Type != expectedCollection {
		return nil, fmt.Errorf("record is not a %s (got %q)", expectedCollection, envelope.Type)
	}
	return data, nil
}

func parseReactionTargetFlags(ticket, comment string) (parsedRecordRef, error) {
	if ticket != "" && strings.TrimSpace(ticket) == "" {
		return parsedRecordRef{}, errors.New("--on must not be empty")
	}
	if comment != "" && strings.TrimSpace(comment) == "" {
		return parsedRecordRef{}, errors.New("--on-comment must not be empty")
	}
	ticket = strings.TrimSpace(ticket)
	comment = strings.TrimSpace(comment)
	switch {
	case ticket != "" && comment != "":
		return parsedRecordRef{}, errors.New("pass only one of --on or --on-comment")
	case ticket != "":
		return parseReactionSubject(ticket, tangled.IssueCollection)
	case comment != "":
		return parseReactionSubject(comment, tangled.FeedCommentCollection)
	default:
		return parsedRecordRef{}, errors.New("pass --on <ticket> or --on-comment <comment>")
	}
}

func parseReactionSubject(raw, expectedCollection string) (parsedRecordRef, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return parsedRecordRef{}, errors.New("reaction target must not be empty")
	}
	if strings.HasPrefix(trimmed, "at://") {
		return parseSubjectATURI(trimmed, expectedCollection)
	}
	if isHTTPURL(trimmed) {
		return parseSubjectURL(trimmed, expectedCollection)
	}
	if _, err := syntax.ParseRecordKey(trimmed); err != nil {
		return parsedRecordRef{}, fmt.Errorf("invalid record key %q: %w", trimmed, err)
	}
	return parsedRecordRef{collection: expectedCollection, rkey: trimmed}, nil
}

func parseSubjectATURI(raw, expectedCollection string) (parsedRecordRef, error) {
	uri, err := syntax.ParseATURI(raw)
	if err != nil {
		return parsedRecordRef{}, fmt.Errorf("invalid AT-URI %q: %w", raw, err)
	}
	did, err := uri.Authority().AsDID()
	if err != nil {
		return parsedRecordRef{}, fmt.Errorf("AT-URI %q authority must be a repository DID", raw)
	}
	collection := uri.Collection().String()
	if collection != expectedCollection {
		if expectedCollection == tangled.IssueCollection && collection == tangled.FeedCommentCollection {
			return parsedRecordRef{}, errors.New("comment AT-URI passed to --on; use --on-comment")
		}
		if expectedCollection == tangled.FeedCommentCollection && collection == tangled.IssueCollection {
			return parsedRecordRef{}, errors.New("ticket AT-URI passed to --on-comment; use --on")
		}
		return parsedRecordRef{}, fmt.Errorf("expected %s AT-URI, got %s", expectedCollection, collection)
	}
	rkey := uri.RecordKey().String()
	if rkey == "" {
		return parsedRecordRef{}, fmt.Errorf("AT-URI %q must include a record key", raw)
	}
	if _, err := syntax.ParseRecordKey(rkey); err != nil {
		return parsedRecordRef{}, fmt.Errorf("invalid record key %q in AT-URI %q: %w", rkey, raw, err)
	}
	return parsedRecordRef{
		target:     backend.Target{RepoDID: did.String()},
		hasTarget:  true,
		collection: expectedCollection,
		rkey:       rkey,
	}, nil
}

func parseSubjectURL(raw, expectedCollection string) (parsedRecordRef, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return parsedRecordRef{}, fmt.Errorf("invalid Tangled URL %q", raw)
	}
	if !isSupportedTangledWebURL(parsed) {
		return parsedRecordRef{}, fmt.Errorf("unsupported Tangled URL %q; expected an https://tangled.org URL", raw)
	}
	segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(segments) != 4 || (segments[2] != "issues" && segments[2] != "pulls") {
		return parsedRecordRef{}, fmt.Errorf("unsupported Tangled URL %q; expected /<owner>/<repo>/issues/<key> or /<owner>/<repo>/pulls/<key>", raw)
	}
	owner := strings.TrimPrefix(segments[0], "@")
	target, err := backend.ParseTarget(owner + "/" + segments[1])
	if err != nil {
		return parsedRecordRef{}, fmt.Errorf("invalid repository in URL %q: %w", raw, err)
	}
	ticketKey := segments[3]
	if _, err := syntax.ParseRecordKey(ticketKey); err != nil {
		return parsedRecordRef{}, fmt.Errorf("invalid ticket record key %q in URL %q: %w", ticketKey, raw, err)
	}
	if expectedCollection == tangled.FeedCommentCollection {
		commentKey, ok := strings.CutPrefix(parsed.Fragment, "comment-")
		if !ok || commentKey == "" {
			return parsedRecordRef{}, fmt.Errorf("comment URL %q must end with #comment-<rkey>", raw)
		}
		if _, err := syntax.ParseRecordKey(commentKey); err != nil {
			return parsedRecordRef{}, fmt.Errorf("invalid comment record key %q in URL %q: %w", commentKey, raw, err)
		}
		return parsedRecordRef{
			target:           target,
			hasTarget:        true,
			collection:       tangled.FeedCommentCollection,
			rkey:             commentKey,
			parentTicketRkey: ticketKey,
		}, nil
	}
	if strings.HasPrefix(parsed.Fragment, "comment-") {
		return parsedRecordRef{}, errors.New("comment URL passed to --on; use --on-comment")
	}
	return parsedRecordRef{target: target, hasTarget: true, collection: tangled.IssueCollection, rkey: ticketKey}, nil
}

func isSupportedTangledWebURL(u *url.URL) bool {
	if !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host != "tangled.org" && host != "www.tangled.org" {
		return false
	}
	port := u.Port()
	return port == "" || port == "443"
}

func parseReactionReference(raw string) (parsedRecordRef, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return parsedRecordRef{}, errors.New("reaction record key or at:// URI is required")
	}
	if strings.HasPrefix(trimmed, "at://") {
		return parseSubjectATURI(trimmed, tangled.FeedReactionCollection)
	}
	if _, err := syntax.ParseRecordKey(trimmed); err != nil {
		if _, ok := parseReactionOptional(trimmed); ok {
			return parsedRecordRef{}, fmt.Errorf("to remove reaction %q by emoji, pass --on <ticket> or --on-comment <comment>; otherwise pass the reaction record key or at:// URI", trimmed)
		}
		return parsedRecordRef{}, fmt.Errorf("invalid reaction record key %q: %w", trimmed, err)
	}
	return parsedRecordRef{collection: tangled.FeedReactionCollection, rkey: trimmed}, nil
}

func isHTTPURL(raw string) bool {
	lower := strings.ToLower(raw)
	return strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://")
}
