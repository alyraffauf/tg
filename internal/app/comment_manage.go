package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/tangled"
)

// EditCommentInput configures an edit to an existing issue or PR comment.
type EditCommentInput struct {
	Target                  Target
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
	Target      Target
	Comment     string
	ExpectedCID string
}

// ViewComment fetches an individual issue or PR comment directly from the
// repository's Knot and enriches it with best-effort subject ticket metadata.
func (s *Service) ViewComment(ctx context.Context, t Target, commentRef string) (*CommentViewResult, error) {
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
func (s *Service) EditComment(ctx context.Context, input EditCommentInput) (*UpdatedRecordResult, error) {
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
	delete(record, knotEditorField)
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
		return &UpdatedRecordResult{Rkey: ref.Rkey, URI: found.URI, CID: swapCID}, nil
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
	return &UpdatedRecordResult{Rkey: ref.Rkey, URI: receipt.URI, CID: receipt.CID, Warnings: warnings}, nil
}

// DeleteComment deletes an individual issue or PR comment from the repository's
// Knot with optimistic concurrency protection via swapRecord.
func (s *Service) DeleteComment(ctx context.Context, input DeleteCommentInput) (*CommentDeleteResult, error) {
	ref, err := ParseCommentRef(input.Comment)
	if err != nil {
		return nil, err
	}
	repo, err := s.resolveCommentRepo(ctx, input.Target, ref, true)
	if err != nil {
		return nil, err
	}
	if repo.DeclarationURI != "" {
		if err = s.verifyRepositoryClaim(ctx, repo); err != nil {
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
	return &CommentDeleteResult{Rkey: ref.Rkey, URI: found.URI, Warnings: warnings}, nil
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
	repoDID := stringValue(repo.Value.RepoDid)
	expectedURI := "at://" + repoDID + "/" + tangled.FeedCommentCollection + "/" + rkey
	reader, err := s.knotReader(ctx, repo)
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
	reader, err := s.knotReader(ctx, repo)
	if err != nil {
		return err
	}
	repoDID := stringValue(repo.Value.RepoDid)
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
	processed, err := s.uploadMarkdownMedia(ctx, repo, &tangled.Markdown{
		Type: "org.tangled.markup.markdown",
		Text: baseText,
	}, markdownMediaOptions{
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

func (s *Service) buildCommentView(ctx context.Context, repo *tangled.Repo, found *atproto.GetRecordOutput, record map[string]any) *CommentViewResult {
	cidStr := ""
	if found.CID != nil {
		cidStr = found.CID.String()
	}
	subjectURI, subjectCID := commentSubjectRef(record)
	subjectRkey := ""
	if subjectURI != "" {
		subjectRkey = extractRKey(subjectURI)
	}
	authorDID, _ := record[knotEditorField].(string)
	if authorDID == "" {
		authorDID = extractDID(found.URI)
	}
	createdAt, _ := record["createdAt"].(string)
	view := &CommentViewResult{
		Rkey:        extractRKey(found.URI),
		URI:         found.URI,
		CID:         cidStr,
		SubjectURI:  subjectURI,
		SubjectCID:  subjectCID,
		SubjectRkey: subjectRkey,
		Author:      s.resolveAuthor(ctx, authorDID),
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
	repoDID := stringValue(repo.Value.RepoDid)
	ticketRkey, err := commentTicketRkey(repoDID, subjectURI)
	if err != nil {
		return "", "", false
	}
	var raw json.RawMessage
	if s.readVia == "knot" {
		reader, readerErr := s.knotReader(ctx, repo)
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
		item, getErr := s.appview.GetTicket(ctx, subjectURI)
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
	if embedType, _ := embed["$type"].(string); embedType != "" && embedType != commitEmbedType && embedType != commitEmbedViewType {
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
	pds, _, err := s.authenticatedPDS(ctx)
	if err != nil {
		return err
	}
	repoDID := stringValue(repo.Value.RepoDid)
	method := "com.atproto.repo.deleteRecord"
	token, err := pds.GetServiceAuth(ctx, repoDID, method)
	if err != nil {
		return fmt.Errorf("authorize %s; renew OAuth grants with tg auth login if needed: %w", method, err)
	}
	return s.knot.New(repo.Value.Knot, token).Procedure(ctx, method, map[string]any{
		"repo":       repoDID,
		"collection": tangled.FeedCommentCollection,
		"rkey":       rkey,
		"swapRecord": swapCID,
	}, nil)
}

func (s *Service) awaitDeletedComment(ctx context.Context, uri string) []string {
	if s.readVia == "knot" {
		return nil
	}
	awaitCtx, cancel := context.WithTimeout(ctx, s.requestTimeout())
	defer cancel()
	if err := s.appview.AwaitRecord(awaitCtx, uri, ""); err != nil {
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
