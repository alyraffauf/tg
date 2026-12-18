package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/alyraffauf/tg/internal/gitutil"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/tangled"
)

type CreatePullInput struct {
	ImageDir    string
	Attachments []string
	RepoDir     string
	Title       string
	TitleSet    bool
	Body        string
	BodySet     bool
	Fill        bool
	Base        string
	Head        string
	Labels      []string
	Target      Target
	Source      *Target
}

var errForkPullBaseRequired = errors.New("fork pull requests require --base; pass the target remote branch, for example --base upstream/main")

// PullBaseUnavailableError means the published target tip is absent locally.
type PullBaseUnavailableError struct {
	Branch          string
	LocalCommit     string
	PublishedCommit string
	Err             error
}

func (err *PullBaseUnavailableError) Error() string {
	return fmt.Sprintf("target branch %s is published at %s, but local base %s cannot provide that commit; fetch the target repository and retry: %v", err.Branch, err.PublishedCommit, err.LocalCommit, err.Err)
}

func (err *PullBaseUnavailableError) Unwrap() error { return err.Err }

type pullRange struct {
	Base         string
	Head         string
	Branch       string
	SourceBranch string
	SourceRepo   string
}

func (s *Service) resolvePullRange(ctx context.Context, in CreatePullInput, target *tangled.Repo) (pullRange, error) {
	source, err := s.resolvePullSourceRepo(ctx, in.Source, target)
	if err != nil {
		return pullRange{}, err
	}
	head, headOID, err := s.resolvePullHead(ctx, in.RepoDir, in.Head)
	if err != nil {
		return pullRange{}, err
	}
	base, targetTip, err := s.resolvePublishedPullBase(ctx, in, source, target)
	if err != nil {
		return pullRange{}, err
	}
	mergeBase, err := s.git.MergeBase(ctx, in.RepoDir, targetTip, headOID)
	if err != nil {
		return pullRange{}, err
	}
	if mergeBase == headOID {
		return pullRange{}, errors.New("no commits to propose")
	}
	sourceBranch, err := s.verifyPublishedPullSource(ctx, source, head, headOID)
	if err != nil {
		return pullRange{}, err
	}
	change := pullRange{Base: mergeBase, Head: headOID, Branch: base.Branch, SourceBranch: sourceBranch, SourceRepo: stringValue(source.Value.RepoDid)}
	if _, err = s.formatPullPatch(ctx, change); err != nil {
		return pullRange{}, err
	}
	return change, nil
}

func (s *Service) resolvePullSourceRepo(ctx context.Context, sourceTarget *Target, target *tangled.Repo) (*tangled.Repo, error) {
	if sourceTarget == nil {
		return target, nil
	}
	return s.resolveRepo(ctx, *sourceTarget)
}

func (s *Service) resolvePullHead(ctx context.Context, repoDir, head string) (string, string, error) {
	var err error
	if head == "" {
		head, err = s.git.CurrentBranch(ctx, repoDir)
		if err != nil {
			return "", "", err
		}
	}
	headOID, err := s.git.ResolveCommit(ctx, repoDir, head)
	if err != nil {
		return "", "", err
	}
	return head, headOID, nil
}

func (s *Service) resolvePublishedPullBase(ctx context.Context, in CreatePullInput, source, target *tangled.Repo) (gitutil.PullBase, string, error) {
	var base gitutil.PullBase
	var err error
	if in.Base != "" {
		base, err = s.git.ResolvePullBase(ctx, in.RepoDir, in.Base)
	} else {
		if stringValue(source.Value.RepoDid) != stringValue(target.Value.RepoDid) {
			return gitutil.PullBase{}, "", errForkPullBaseRequired
		}
		base, err = s.git.DefaultPullBase(ctx, in.RepoDir)
	}
	if err != nil {
		return gitutil.PullBase{}, "", err
	}
	targetTip, err := s.appview.GetRef(ctx, stringValue(target.Value.RepoDid), "refs/heads/"+base.Branch)
	if err != nil {
		return gitutil.PullBase{}, "", fmt.Errorf("confirm published target branch %s: %w", base.Branch, explainMirrorError(err))
	}
	if targetTip != base.Revision {
		if _, err = s.git.ResolveCommit(ctx, in.RepoDir, targetTip); err != nil {
			return gitutil.PullBase{}, "", &PullBaseUnavailableError{Branch: base.Branch, LocalCommit: base.Revision, PublishedCommit: targetTip, Err: err}
		}
	}
	return base, targetTip, nil
}

func (s *Service) verifyPublishedPullSource(ctx context.Context, source *tangled.Repo, head, headOID string) (string, error) {
	sourceBranch := strings.TrimPrefix(head, "refs/heads/")
	remoteHead, err := s.appview.GetRef(ctx, stringValue(source.Value.RepoDid), "refs/heads/"+sourceBranch)
	if err != nil {
		return "", fmt.Errorf("confirm published source branch %s: %w; retry once the source repository is available in the Git mirror", sourceBranch, err)
	}
	if remoteHead != headOID {
		return "", fmt.Errorf("source commit %s is not the published tip of %s; push that branch to the source Tangled repository and wait for the Git mirror before submitting the PR", headOID, sourceBranch)
	}
	return sourceBranch, nil
}

func (s *Service) submitPullPatch(ctx context.Context, repo *tangled.Repo, ticket string, change pullRange) (*knot.Receipt, []string, error) {
	patch := map[string]any{
		"ticket":     extractRKey(ticket),
		"base":       map[string]string{"oid": change.Base},
		"head":       map[string]string{"oid": change.Head},
		"sourceRepo": change.SourceRepo,
	}
	if change.SourceBranch != "" {
		patch["sourceBranch"] = change.SourceBranch
	}
	receipt, warnings, err := s.socialProcedure(ctx, repo, "org.tangled.review.submitPatch", map[string]any{"patch": patch})
	return receipt, warnings, err
}

func (s *Service) resolvePullText(ctx context.Context, in CreatePullInput, headOID string) (string, string, bool, error) {
	hasTitle := in.TitleSet || in.Title != ""
	hasBody := in.BodySet || in.Body != ""
	if !in.Fill || (hasTitle && hasBody) {
		return in.Title, in.Body, false, nil
	}
	message, err := s.git.CommitMessage(ctx, in.RepoDir, headOID)
	if err != nil {
		return "", "", false, err
	}
	filledTitle, filledBody := splitCommitMessage(message)
	title, body := in.Title, in.Body
	if !hasTitle {
		title = filledTitle
	}
	bodyFromCommit := false
	if !hasBody {
		body = filledBody
		bodyFromCommit = true
	}
	if strings.TrimSpace(title) == "" {
		return "", "", false, errors.New("last commit message is empty; provide --title")
	}
	return title, body, bodyFromCommit, nil
}

func splitCommitMessage(message string) (string, string) {
	message = strings.ReplaceAll(message, "\r\n", "\n")
	message = trimLeadingBlankLines(message)
	subject, rest, _ := strings.Cut(message, "\n")
	title := strings.TrimSpace(subject)
	body := strings.TrimRightFunc(trimLeadingBlankLines(rest), unicode.IsSpace)
	return title, body
}

func trimLeadingBlankLines(text string) string {
	for text != "" {
		line, rest, hasNewline := strings.Cut(text, "\n")
		if strings.TrimSpace(line) != "" {
			return text
		}
		if !hasNewline {
			return ""
		}
		text = rest
	}
	return ""
}

func (s *Service) CreatePull(ctx context.Context, in CreatePullInput) (*PRCreateResult, error) {
	hasTitle := in.TitleSet || in.Title != ""
	if (!in.Fill || hasTitle) && strings.TrimSpace(in.Title) == "" {
		return nil, errors.New("title must not be empty")
	}
	repo, err := s.resolveRepo(ctx, in.Target)
	if err != nil {
		return nil, err
	}
	if err = s.requireNative(ctx, repo); err != nil {
		return nil, err
	}
	labelTokens, err := s.resolveCreateTicketLabels(ctx, stringValue(repo.Value.RepoDid), in.Labels)
	if err != nil {
		return nil, err
	}
	change, err := s.resolvePullRange(ctx, in, repo)
	if err != nil {
		return nil, err
	}
	title, body, bodyFromCommit, err := s.resolvePullText(ctx, in, change.Head)
	if err != nil {
		return nil, err
	}
	record := ticketRecord(title, body, change.Branch)
	record.TangledLabels = labelTokens
	record.Body, err = s.uploadMarkdownMedia(ctx, repo, record.Body, markdownMediaOptions{
		ImageDir:     in.ImageDir,
		Attachments:  in.Attachments,
		AutoImages:   !bodyFromCommit,
		SkipBodyScan: bodyFromCommit,
	})
	if err != nil {
		return nil, err
	}
	receipt, warnings, err := s.socialProcedure(ctx, repo, "com.atproto.repo.createRecord", map[string]any{"collection": tangled.IssueCollection, "record": record})
	if err != nil {
		return nil, err
	}
	result := &PRCreateResult{PatchStatus: PatchSubmitted, URI: receipt.URI, CID: receipt.CID, Title: title, Base: change.Branch, Head: change.SourceBranch, Warnings: warnings}
	_, patchWarnings, err := s.submitPullPatch(ctx, repo, receipt.URI, change)
	if err == nil {
		result.Warnings = append(result.Warnings, patchWarnings...)
		return result, nil
	}
	return s.handleCreatePullPatchError(ctx, repo, receipt, result, err)
}

func (s *Service) handleCreatePullPatchError(ctx context.Context, repo *tangled.Repo, receipt *knot.Receipt, result *PRCreateResult, err error) (*PRCreateResult, error) {
	// A transport failure, uncertain submission, or failed patch rollback may
	// leave the patch on the knot. Check those before HTTP status inspection so
	// a wrapped 4xx attestation/rollback error never deletes the ticket.
	if _, rollbackFailed := errors.AsType[*AttestationRollbackFailedError](err); rollbackFailed {
		result.PatchStatus = PatchUnknown
		return result, fmt.Errorf("submit patch for %s: %w; inspect this ticket before retrying", receipt.URI, err)
	}
	if _, maybeWritten := errors.AsType[*MaybeWrittenError](err); maybeWritten {
		result.PatchStatus = PatchUnknown
		return result, fmt.Errorf("submit patch for %s: %w; inspect this ticket before retrying", receipt.URI, err)
	}
	_, rolledBack := errors.AsType[*AttestationRolledBackError](err)
	if !rolledBack && !isDefiniteRejection(err) {
		result.PatchStatus = PatchUnknown
		return result, fmt.Errorf("submit patch for %s: %w; inspect this ticket before retrying", receipt.URI, err)
	}
	if cleanupErr := s.eraseSocial(ctx, repo, *receipt); cleanupErr != nil {
		result.PatchStatus = PatchRejected
		return result, fmt.Errorf("submit patch for %s: %w; the ticket could not be removed: %w", receipt.URI, err, cleanupErr)
	}
	return nil, fmt.Errorf("submit patch: %w; ticket %s was removed", err, receipt.URI)
}
