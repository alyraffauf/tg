package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

// ResolveRepoWebURL resolves the Tangled web URL for a repository using the
// configured web base URL. An explicit handle/repo target builds the URL
// directly without network calls; bare repository DIDs resolve repository
// metadata to find the owner and name.
func (s *Service) ResolveRepoWebURL(ctx context.Context, target Target) (string, error) {
	if target.Handle != "" && target.Repo != "" {
		owner := target.Handle
		if _, err := syntax.ParseDID(owner); err == nil {
			owner = s.ownerHandle(ctx, owner)
		}
		return s.RepoWebURL(owner, target.Repo), nil
	}
	if target.RepoDID != "" {
		repo, err := s.resolveRepo(ctx, target)
		if err != nil {
			return "", err
		}
		return s.repoWebURLFromRepo(ctx, target, repo)
	}
	return "", fmt.Errorf("cannot build web URL for %q: missing repository owner or name", target.String())
}

// IssueWebURL verifies that an issue exists and returns its Tangled web URL.
func (s *Service) IssueWebURL(ctx context.Context, target Target, rkey string) (string, error) {
	return s.ticketWebURL(ctx, target, rkey, false)
}

// PullWebURL verifies that a pull request exists and returns its Tangled web URL.
// When rkey is empty and opts are provided, it infers the open pull request for
// the current Git branch using opts.RepoDir and optional fork opts.Source.
func (s *Service) PullWebURL(ctx context.Context, target Target, rkey string, opts ...ViewOptions) (string, error) {
	rkey = strings.TrimSpace(rkey)
	repo, err := s.resolveRepo(ctx, target)
	if err != nil {
		return "", err
	}
	if rkey == "" && len(opts) > 0 {
		inferred, inferErr := s.inferCurrentBranchPull(ctx, target, repo, opts[0].Source, opts[0].RepoDir)
		if inferErr != nil {
			return "", inferErr
		}
		rkey = inferred.rkey
	}
	return s.resolvedTicketWebURL(ctx, target, repo, rkey, true)
}

// PipelineWebURL fetches a pipeline from its Spindle and returns its Tangled web URL.
// Tangled serves pipeline pages at /<owner>/<repo>/pipelines/<id>/workflow/<workflow>;
// when workflow is empty, the first workflow is selected, falling back to /pipelines
// when a pipeline has no workflows.
func (s *Service) PipelineWebURL(ctx context.Context, target Target, pipelineID, workflow string) (string, error) {
	pipelineID = strings.TrimSpace(pipelineID)
	workflow = strings.TrimSpace(workflow)
	if pipelineID == "" {
		return "", errors.New("pipeline ID is required")
	}
	repo, err := s.resolveRepo(ctx, target)
	if err != nil {
		return "", err
	}
	spindleHost, repoDID, err := s.pipelineRepoTarget(ctx, target, repo)
	if err != nil {
		return "", err
	}
	client, err := s.pipelineReadClientForRepo(ctx, repo, spindleHost, repoDID, "org.tangled.ci.getPipeline")
	if err != nil {
		return "", err
	}
	pipeline, err := fetchOwnedPipeline(ctx, client, target, repoDID, pipelineID)
	if err != nil {
		return "", err
	}
	base, err := s.repoWebURLFromRepo(ctx, target, repo)
	if err != nil {
		return "", err
	}
	return buildPipelineWebURL(base, pipeline, pipelineID, workflow)
}

// CommentWebURL resolves a comment by record key or AT-URI and returns its
// anchored Tangled web URL on the parent issue or pull request.
func (s *Service) CommentWebURL(ctx context.Context, target Target, commentRef string) (string, error) {
	target, expectedRepoDID, commentRkey, err := parseCommentWebRef(target, commentRef)
	if err != nil {
		return "", err
	}
	repo, err := s.resolveRepo(ctx, target)
	if err != nil {
		return "", err
	}
	repoDID := stringValue(repo.Value.RepoDid)
	if expectedRepoDID != "" && repoDID != expectedRepoDID {
		return "", fmt.Errorf("comment %q belongs to repository %s, not %s", commentRef, expectedRepoDID, repoDID)
	}
	subjectURI, err := s.readCommentSubjectURI(ctx, repo, repoDID, commentRkey)
	if err != nil {
		return "", err
	}
	ticketURL, err := s.resolveCommentSubjectWebURL(ctx, target, repo, repoDID, commentRkey, subjectURI)
	if err != nil {
		return "", err
	}
	return ticketURL + "#comment-" + url.PathEscape(commentRkey), nil
}

func (s *Service) ticketWebURL(ctx context.Context, target Target, rkey string, pull bool) (string, error) {
	rkey = strings.TrimSpace(rkey)
	repo, err := s.resolveRepo(ctx, target)
	if err != nil {
		return "", err
	}
	return s.resolvedTicketWebURL(ctx, target, repo, rkey, pull)
}

func (s *Service) resolvedTicketWebURL(ctx context.Context, target Target, repo *tangled.Repo, rkey string, pull bool) (string, error) {
	if _, _, err := s.readTicket(ctx, repo, rkey, pull); err != nil {
		return "", err
	}
	base, err := s.repoWebURLFromRepo(ctx, target, repo)
	if err != nil {
		return "", err
	}
	return buildTicketWebURL(base, pull, rkey), nil
}

func (s *Service) repoWebURLFromRepo(ctx context.Context, target Target, repo *tangled.Repo) (string, error) {
	if repo == nil {
		return "", fmt.Errorf("cannot build web URL for %q: missing repository metadata", target.String())
	}
	owner := s.ownerHandle(ctx, repo.OwnerDID)
	if owner == "" {
		owner = target.Handle
	}
	name := stringValue(repo.Value.Name)
	if name == "" {
		name = target.Repo
	}
	if owner == "" || name == "" {
		return "", fmt.Errorf("cannot build web URL for %q: missing repository owner or name", target.String())
	}
	return s.RepoWebURL(owner, name), nil
}

func buildTicketWebURL(repoBase string, pull bool, rkey string) string {
	segment := "issues"
	if pull {
		segment = "pulls"
	}
	return repoBase + "/" + segment + "/" + url.PathEscape(rkey)
}

func buildPipelineWebURL(repoBase string, pipeline *spindle.Pipeline, fallbackID, workflow string) (string, error) {
	id := strings.TrimSpace(pipeline.ID)
	if id == "" {
		id = fallbackID
	}
	selected, err := selectPipelineWorkflowSegment(id, pipeline.Workflows, workflow)
	if err != nil {
		return "", err
	}
	if selected == "" {
		return repoBase + "/pipelines", nil
	}
	return repoBase + "/pipelines/" + url.PathEscape(id) + "/workflow/" + url.PathEscape(selected), nil
}

func selectPipelineWorkflowSegment(pipelineID string, workflows []spindle.Workflow, requested string) (string, error) {
	if requested != "" {
		for _, wf := range workflows {
			if wf.ID == requested || wf.Name == requested {
				if wf.ID != "" {
					return wf.ID, nil
				}
				return wf.Name, nil
			}
		}
		return "", fmt.Errorf("pipeline %q has no workflow %q", pipelineID, requested)
	}
	for _, wf := range workflows {
		if wf.ID != "" {
			return wf.ID, nil
		}
		if wf.Name != "" {
			return wf.Name, nil
		}
	}
	return "", nil
}

func isEmptyTarget(t Target) bool {
	return t.Handle == "" && t.Repo == "" && t.RepoDID == ""
}

func parseCommentWebRef(target Target, commentRef string) (Target, string, string, error) {
	ref := strings.TrimSpace(commentRef)
	if ref == "" {
		return Target{}, "", "", errors.New("comment record key or AT-URI is required")
	}
	if strings.HasPrefix(ref, "at://") {
		atURI, err := syntax.ParseATURI(ref)
		if err != nil {
			return Target{}, "", "", fmt.Errorf("invalid comment AT-URI %q: %w", ref, err)
		}
		authority := atURI.Authority().String()
		if _, err = syntax.ParseDID(authority); err != nil {
			return Target{}, "", "", fmt.Errorf("comment URI authority must be a DID, got %q", authority)
		}
		if atURI.Collection().String() != tangled.FeedCommentCollection {
			return Target{}, "", "", fmt.Errorf("expected %s URI, got %q", tangled.FeedCommentCollection, atURI.Collection().String())
		}
		rkey := atURI.RecordKey().String()
		if rkey == "" {
			return Target{}, "", "", fmt.Errorf("comment AT-URI %q is missing a record key", ref)
		}
		if isEmptyTarget(target) {
			target = Target{RepoDID: authority}
		}
		return target, authority, rkey, nil
	}
	if _, err := syntax.ParseRecordKey(ref); err != nil {
		return Target{}, "", "", fmt.Errorf("invalid comment record key %q: %w", ref, err)
	}
	if isEmptyTarget(target) {
		return Target{}, "", "", errors.New("repository is required for a comment record key")
	}
	return target, "", ref, nil
}

// readSocialRecord reads a social record from the foster Knot for legacy public
// repositories when configured, falling back to the repository's own Knot.
func (s *Service) readSocialRecord(ctx context.Context, repo *tangled.Repo, repoDID, collection, rkey string) (*atproto.GetRecordOutput, error) {
	if s.fosterKnot != "" && !repo.IsPrivate() {
		if native, err := s.nativeSocial(ctx, repo); err == nil && !native {
			return s.knot.NewPublic(s.fosterKnot).GetRecord(ctx, repoDID, collection, rkey)
		}
	}
	reader, err := s.knotReader(ctx, repo)
	if err != nil {
		return nil, err
	}
	return reader.GetRecord(ctx, repoDID, collection, rkey)
}

func (s *Service) readCommentSubjectURI(ctx context.Context, repo *tangled.Repo, repoDID, commentRkey string) (string, error) {
	expectedURI := "at://" + repoDID + "/" + tangled.FeedCommentCollection + "/" + commentRkey
	found, err := s.readSocialRecord(ctx, repo, repoDID, tangled.FeedCommentCollection, commentRkey)
	if err != nil {
		return "", err
	}
	if found == nil || found.URI != expectedURI {
		return "", errors.New("knot returned a different comment URI")
	}
	raw, err := json.Marshal(found.Value)
	if err != nil {
		return "", err
	}
	var record struct {
		Type    string             `json:"$type"`
		Subject *tangled.StrongRef `json:"subject"`
	}
	if err = json.Unmarshal(raw, &record); err != nil {
		return "", fmt.Errorf("decode comment %q: %w", commentRkey, err)
	}
	if record.Type != "" && record.Type != tangled.FeedCommentCollection {
		return "", fmt.Errorf("unexpected comment record type %q", record.Type)
	}
	if record.Subject == nil || strings.TrimSpace(record.Subject.URI) == "" {
		return "", fmt.Errorf("comment %q has no subject URI", commentRkey)
	}
	return strings.TrimSpace(record.Subject.URI), nil
}

func (s *Service) resolveCommentSubjectWebURL(ctx context.Context, target Target, repo *tangled.Repo, repoDID, commentRkey, subjectURI string) (string, error) {
	subjectATURI, err := syntax.ParseATURI(subjectURI)
	if err != nil {
		return "", fmt.Errorf("comment %q has invalid subject URI %q: %w", commentRkey, subjectURI, err)
	}
	subjectDID := subjectATURI.Authority().String()
	if _, err = syntax.ParseDID(subjectDID); err != nil {
		return "", fmt.Errorf("comment %q subject authority must be a DID, got %q", commentRkey, subjectDID)
	}
	if subjectDID != repoDID {
		return "", fmt.Errorf("comment %q subject belongs to repository %s, not %s", commentRkey, subjectDID, repoDID)
	}
	subjectRkey := subjectATURI.RecordKey().String()
	if subjectRkey == "" {
		return "", fmt.Errorf("comment %q subject URI %q is missing a record key", commentRkey, subjectURI)
	}
	switch subjectATURI.Collection().String() {
	case tangled.IssueCollection:
		_, ticket, readErr := s.readTicketRecord(ctx, repo, subjectRkey)
		if readErr != nil {
			return "", readErr
		}
		base, baseErr := s.repoWebURLFromRepo(ctx, target, repo)
		if baseErr != nil {
			return "", baseErr
		}
		return buildTicketWebURL(base, ticket.TargetBranch != "", subjectRkey), nil
	case tangled.PatchCollection:
		return s.resolvePatchSubjectWebURL(ctx, target, repo, repoDID, subjectRkey, subjectURI)
	default:
		return "", fmt.Errorf("cannot build web URL for comment %q: unsupported subject %q", commentRkey, subjectURI)
	}
}

func (s *Service) resolvePatchSubjectWebURL(ctx context.Context, target Target, repo *tangled.Repo, repoDID, patchRkey, expectedPatchURI string) (string, error) {
	ticketRef, err := s.readPatchTicketRef(ctx, repo, repoDID, patchRkey, expectedPatchURI)
	if err != nil {
		return "", err
	}
	ticketRkey, err := parsePatchTicketRkey(repoDID, patchRkey, ticketRef)
	if err != nil {
		return "", err
	}
	if _, _, err = s.readTicket(ctx, repo, ticketRkey, true); err != nil {
		return "", err
	}
	base, err := s.repoWebURLFromRepo(ctx, target, repo)
	if err != nil {
		return "", err
	}
	return buildTicketWebURL(base, true, ticketRkey), nil
}

func (s *Service) readPatchTicketRef(ctx context.Context, repo *tangled.Repo, repoDID, patchRkey, expectedPatchURI string) (string, error) {
	found, err := s.readSocialRecord(ctx, repo, repoDID, tangled.PatchCollection, patchRkey)
	if err != nil {
		return "", err
	}
	if found == nil || found.URI != expectedPatchURI {
		return "", errors.New("knot returned a different patch URI")
	}
	raw, err := json.Marshal(found.Value)
	if err != nil {
		return "", err
	}
	var patch struct {
		Ticket string `json:"ticket"`
	}
	if err = json.Unmarshal(raw, &patch); err != nil {
		return "", fmt.Errorf("decode patch %q: %w", patchRkey, err)
	}
	ticketRef := strings.TrimSpace(patch.Ticket)
	if ticketRef == "" {
		return "", fmt.Errorf("patch %q has no ticket reference", patchRkey)
	}
	return ticketRef, nil
}

func parsePatchTicketRkey(repoDID, patchRkey, ticketRef string) (string, error) {
	if !strings.HasPrefix(ticketRef, "at://") {
		return ticketRef, nil
	}
	ticketATURI, err := syntax.ParseATURI(ticketRef)
	if err != nil {
		return "", fmt.Errorf("patch %q has invalid ticket URI %q: %w", patchRkey, ticketRef, err)
	}
	if ticketATURI.Collection().String() != tangled.IssueCollection {
		return "", fmt.Errorf("patch %q ticket URI has unexpected collection %q", patchRkey, ticketATURI.Collection().String())
	}
	ticketDID := ticketATURI.Authority().String()
	if _, err = syntax.ParseDID(ticketDID); err != nil {
		return "", fmt.Errorf("patch %q ticket authority must be a DID, got %q", patchRkey, ticketDID)
	}
	if ticketDID != repoDID {
		return "", fmt.Errorf("patch %q ticket belongs to repository %s, not %s", patchRkey, ticketDID, repoDID)
	}
	ticketRkey := ticketATURI.RecordKey().String()
	if ticketRkey == "" {
		return "", fmt.Errorf("patch %q ticket URI %q is missing a record key", patchRkey, ticketRef)
	}
	return ticketRkey, nil
}
