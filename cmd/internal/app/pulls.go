package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/gitutil"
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
	Target      backend.Target
	Source      *backend.Target
	Assignees   []string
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
	if err.LocalCommit == "" {
		return fmt.Sprintf("target branch %s is published at %s, which is not available locally; fetch the target repository and retry: %v", err.Branch, err.PublishedCommit, err.Err)
	}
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
	base, targetTip, err := s.resolvePublishedPullBase(ctx, in, source, target)
	if err != nil {
		return pullRange{}, err
	}
	head, headOID, err := s.resolvePullHead(ctx, in.RepoDir, in.Head, base.Branch, targetTip, source, target)
	if err != nil {
		return pullRange{}, err
	}
	mergeBase, err := s.Git.MergeBase(ctx, in.RepoDir, targetTip, headOID)
	if err != nil {
		return pullRange{}, err
	}
	if mergeBase == headOID {
		return pullRange{}, errors.New("no commits to propose")
	}
	sourceBranch, err := s.verifyPublishedPullSource(ctx, in.RepoDir, source, head, headOID)
	if err != nil {
		return pullRange{}, err
	}
	change := pullRange{Base: mergeBase, Head: headOID, Branch: base.Branch, SourceBranch: sourceBranch, SourceRepo: backend.StringValue(source.Value.RepoDid)}
	if _, err = s.formatPullPatch(ctx, change); err != nil {
		return pullRange{}, err
	}
	return change, nil
}

func (s *Service) resolvePullSourceRepo(ctx context.Context, sourceTarget *backend.Target, target *tangled.Repo) (*tangled.Repo, error) {
	if sourceTarget == nil {
		return target, nil
	}
	return s.ResolveRepo(ctx, *sourceTarget)
}

func (s *Service) resolvePullHead(ctx context.Context, repoDir, head, targetBranch, targetTip string, source, target *tangled.Repo) (string, string, error) {
	var err error
	if head == "" {
		kind, kindErr := s.Git.RepoKind(ctx, repoDir)
		if kindErr == nil && kind == gitutil.RepoKindJJ {
			onto := targetTip
			if !backend.IsFullCommitSHA(onto) {
				onto = targetBranch
			}
			candidates, candErr := s.Git.CandidateBranches(ctx, repoDir, onto)
			if candErr != nil {
				return "", "", candErr
			}
			candidates = filterOutBranch(candidates, targetBranch)
			head, err = s.chooseJJSourceBookmark(ctx, candidates, targetBranch, source, target)
			if err != nil {
				return "", "", err
			}
		} else {
			head, err = s.Git.CurrentBranch(ctx, repoDir)
			if err != nil {
				return "", "", err
			}
		}
	}
	headOID, err := s.Git.ResolveCommit(ctx, repoDir, head)
	if err != nil {
		return "", "", err
	}
	return head, headOID, nil
}

func filterOutBranch(candidates []string, branch string) []string {
	if branch == "" {
		return candidates
	}
	filtered := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate != branch {
			filtered = append(filtered, candidate)
		}
	}
	return filtered
}

func (s *Service) chooseJJSourceBookmark(ctx context.Context, candidates []string, targetBranch string, source, target *tangled.Repo) (string, error) {
	switch len(candidates) {
	case 0:
		if targetBranch != "" {
			return "", fmt.Errorf("no jj bookmark found on @ or its ancestors above %q; create one with `jj bookmark create NAME -r @-` or pass --head", targetBranch)
		}
		return "", errors.New("no jj bookmark found on @ or its ancestors; create one with `jj bookmark create NAME -r @-` or pass --head")
	case 1:
		return candidates[0], nil
	}

	openByBranch, err := s.openPullRkeysBySourceBranch(ctx, target, backend.StringValue(source.Value.RepoDid))
	if err != nil {
		return "", fmt.Errorf("multiple jj bookmarks found on @ and its ancestors above %q (%s); pass --head to choose one", targetBranch, strings.Join(candidates, ", "))
	}

	var withoutOpen []string
	var withOpen []string
	for _, candidate := range candidates {
		if rkeys := openByBranch[candidate]; len(rkeys) > 0 {
			withOpen = append(withOpen, fmt.Sprintf("%s (%s)", candidate, strings.Join(rkeys, ", ")))
		} else {
			withoutOpen = append(withoutOpen, candidate)
		}
	}
	if len(withoutOpen) == 1 {
		return withoutOpen[0], nil
	}
	if len(withoutOpen) > 1 {
		return "", fmt.Errorf("multiple jj bookmarks found on @ and its ancestors above %q without an open pull request (%s); pass --head to choose one", targetBranch, strings.Join(withoutOpen, ", "))
	}
	return "", fmt.Errorf("all jj bookmarks on @ and its ancestors above %q already have open pull requests (%s); create a new bookmark or pass --head", targetBranch, strings.Join(withOpen, ", "))
}

func (s *Service) openPullRkeysBySourceBranch(ctx context.Context, target *tangled.Repo, sourceRepoDID string) (map[string][]string, error) {
	if target == nil || target.URI == "" {
		return nil, errors.New("missing target repository URI")
	}
	list, err := s.Appview.ListPulls(ctx, target.URI, tangled.ListOpts{State: "open"})
	if err != nil {
		return nil, err
	}
	byBranch := make(map[string][]string)
	for _, item := range list.Items {
		patches, patchErr := s.Appview.ListPatches(ctx, item.URI)
		if patchErr != nil {
			return nil, fmt.Errorf("read patches for open pull request %s: %w", backend.ExtractRKey(item.URI), patchErr)
		}
		if len(patches) == 0 {
			continue
		}
		latest := patches[len(patches)-1]
		if latest.Value.Source == nil || latest.Value.Source.Branch == "" {
			continue
		}
		if sourceRepoDID != "" && latest.Value.Source.Repo != "" && latest.Value.Source.Repo != sourceRepoDID {
			continue
		}
		byBranch[latest.Value.Source.Branch] = append(byBranch[latest.Value.Source.Branch], backend.ExtractRKey(item.URI))
	}
	return byBranch, nil
}

func (s *Service) resolvePublishedPullBase(ctx context.Context, in CreatePullInput, source, target *tangled.Repo) (gitutil.PullBase, string, error) {
	base, err := s.resolveLocalPullBase(ctx, in, source, target)
	if err != nil {
		return gitutil.PullBase{}, "", err
	}
	targetTip, err := s.Appview.GetRef(ctx, backend.StringValue(target.Value.RepoDid), "refs/heads/"+base.Branch)
	if err != nil {
		return gitutil.PullBase{}, "", fmt.Errorf("confirm published target branch %s: %w", base.Branch, explainMirrorError(err))
	}
	if targetTip != base.Revision {
		if _, err = s.Git.ResolveCommit(ctx, in.RepoDir, targetTip); err != nil {
			return gitutil.PullBase{}, "", &PullBaseUnavailableError{Branch: base.Branch, LocalCommit: base.Revision, PublishedCommit: targetTip, Err: err}
		}
	}
	return base, targetTip, nil
}

func (s *Service) resolveLocalPullBase(ctx context.Context, in CreatePullInput, source, target *tangled.Repo) (gitutil.PullBase, error) {
	if in.Base != "" {
		return s.Git.ResolvePullBase(ctx, in.RepoDir, in.Base)
	}
	if backend.StringValue(source.Value.RepoDid) != backend.StringValue(target.Value.RepoDid) {
		return gitutil.PullBase{}, errForkPullBaseRequired
	}
	base, err := s.Git.DefaultPullBase(ctx, in.RepoDir)
	if err == nil {
		return base, nil
	}
	if kind, kindErr := s.Git.RepoKind(ctx, in.RepoDir); kindErr == nil && kind == gitutil.RepoKindJJ {
		if remoteBase, remoteErr := s.defaultBranchPullBase(ctx, target); remoteErr == nil {
			return remoteBase, nil
		}
	}
	return gitutil.PullBase{}, err
}

func (s *Service) defaultBranchPullBase(ctx context.Context, target *tangled.Repo) (gitutil.PullBase, error) {
	reader, err := s.KnotReader(ctx, target)
	if err != nil {
		return gitutil.PullBase{}, err
	}
	defaultBranch, err := reader.GetDefaultBranch(ctx, backend.StringValue(target.Value.RepoDid))
	if err != nil {
		return gitutil.PullBase{}, err
	}
	if defaultBranch == nil || defaultBranch.Name == "" {
		return gitutil.PullBase{}, errors.New("repository has no default branch")
	}
	return gitutil.PullBase{Branch: defaultBranch.Name}, nil
}

func (s *Service) verifyPublishedPullSource(ctx context.Context, repoDir string, source *tangled.Repo, head, headOID string) (string, error) {
	sourceBranch := strings.TrimPrefix(head, "refs/heads/")
	remoteHead, err := s.Appview.GetRef(ctx, backend.StringValue(source.Value.RepoDid), "refs/heads/"+sourceBranch)
	if err != nil {
		return "", fmt.Errorf("confirm published source branch %s: %w; retry once the source repository is available in the Git mirror", sourceBranch, err)
	}
	if remoteHead != headOID {
		if kind, kindErr := s.Git.RepoKind(ctx, repoDir); kindErr == nil && kind == gitutil.RepoKindJJ {
			return "", fmt.Errorf("source commit %s is not the published tip of bookmark %s; run `jj git push --bookmark %s` and wait for the Git mirror before submitting the PR", headOID, sourceBranch, sourceBranch)
		}
		return "", fmt.Errorf("source commit %s is not the published tip of %s; push that branch to the source Tangled repository and wait for the Git mirror before submitting the PR", headOID, sourceBranch)
	}
	return sourceBranch, nil
}

func (s *Service) submitPullPatch(ctx context.Context, repo *tangled.Repo, ticket string, change pullRange) (*knot.Receipt, []string, error) {
	patch := map[string]any{
		"ticket":     backend.ExtractRKey(ticket),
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
	message, err := s.Git.CommitMessage(ctx, in.RepoDir, headOID)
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

func (s *Service) CreatePull(ctx context.Context, in CreatePullInput) (*backend.PRCreateResult, error) {
	hasTitle := in.TitleSet || in.Title != ""
	if (!in.Fill || hasTitle) && strings.TrimSpace(in.Title) == "" {
		return nil, errors.New("title must not be empty")
	}
	assignees, err := s.resolveAssignees(ctx, in.Assignees)
	if err != nil {
		return nil, err
	}
	repo, err := s.ResolveRepo(ctx, in.Target)
	if err != nil {
		return nil, err
	}
	if err = s.requireNative(ctx, repo); err != nil {
		return nil, err
	}
	labelTokens, err := s.ResolveCreateTicketLabels(ctx, backend.StringValue(repo.Value.RepoDid), in.Labels)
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
	record := TicketRecord(title, body, change.Branch)
	record.TangledLabels = labelTokens
	record.Assignees = assignees
	record.Body, err = s.UploadMarkdownMedia(ctx, repo, record.Body, MarkdownMediaOptions{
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
	result := &backend.PRCreateResult{PatchStatus: backend.PatchSubmitted, URI: receipt.URI, CID: receipt.CID, Title: title, Base: change.Branch, Head: change.SourceBranch, Warnings: warnings}
	_, patchWarnings, err := s.submitPullPatch(ctx, repo, receipt.URI, change)
	if err == nil {
		result.Warnings = append(result.Warnings, patchWarnings...)
		return result, nil
	}
	return s.handleCreatePullPatchError(ctx, repo, receipt, result, err)
}

func (s *Service) handleCreatePullPatchError(ctx context.Context, repo *tangled.Repo, receipt *knot.Receipt, result *backend.PRCreateResult, err error) (*backend.PRCreateResult, error) {
	// A transport failure, uncertain submission, or failed patch rollback may
	// leave the patch on the knot. Check those before HTTP status inspection so
	// a wrapped 4xx attestation/rollback error never deletes the ticket.
	if _, rollbackFailed := errors.AsType[*backend.AttestationRollbackFailedError](err); rollbackFailed {
		result.PatchStatus = backend.PatchUnknown
		return result, fmt.Errorf("submit patch for %s: %w; inspect this ticket before retrying", receipt.URI, err)
	}
	if _, maybeWritten := errors.AsType[*backend.MaybeWrittenError](err); maybeWritten {
		result.PatchStatus = backend.PatchUnknown
		return result, fmt.Errorf("submit patch for %s: %w; inspect this ticket before retrying", receipt.URI, err)
	}
	_, rolledBack := errors.AsType[*backend.AttestationRolledBackError](err)
	if !rolledBack && !backend.IsDefiniteRejection(err) {
		result.PatchStatus = backend.PatchUnknown
		return result, fmt.Errorf("submit patch for %s: %w; inspect this ticket before retrying", receipt.URI, err)
	}
	if cleanupErr := s.eraseSocial(ctx, repo, *receipt); cleanupErr != nil {
		result.PatchStatus = backend.PatchRejected
		return result, fmt.Errorf("submit patch for %s: %w; the ticket could not be removed: %w", receipt.URI, err, cleanupErr)
	}
	return nil, fmt.Errorf("submit patch: %w; ticket %s was removed", err, receipt.URI)
}

// CheckoutPullInput configures reconstructing a pull request in a local
// repository. Target may be empty, in which case the current repository is
// used.
type CheckoutPullInput struct {
	RepoDir string
	Rkey    string
	Target  *backend.Target
	Branch  string
	Force   bool
}

// CheckoutPull downloads and applies the latest pull request patch.
func (s *Service) CheckoutPull(ctx context.Context, in CheckoutPullInput) (*backend.PRCheckoutResult, error) {
	target, targetRecord, targetRepoDID, err := s.resolveCheckoutTarget(ctx, in.Target)
	if err != nil {
		return nil, err
	}

	patch, err := s.PullPatch(ctx, target, in.Rkey)
	if err != nil {
		return nil, err
	}
	if patch.TargetBranch == "" {
		return nil, fmt.Errorf("pull request %q has no target branch", in.Rkey)
	}

	branch := in.Branch
	if branch == "" {
		branch = "pr-" + in.Rkey
	}
	authHost, authToken, err := s.privateCheckoutAuth(ctx, targetRecord, targetRepoDID)
	if err != nil {
		return nil, err
	}
	if err = s.Git.CheckoutPatch(ctx, gitutil.CheckoutPatchParams{
		RepoDir:      in.RepoDir,
		Branch:       branch,
		TargetBranch: patch.TargetBranch,
		Patch:        patch.Patch,
		Force:        in.Force,
		AuthHost:     authHost,
		AuthToken:    authToken,
	}); err != nil {
		return nil, err
	}
	return &backend.PRCheckoutResult{Rkey: in.Rkey, Branch: branch}, nil
}

func (s *Service) resolveCheckoutTarget(ctx context.Context, requested *backend.Target) (backend.Target, *tangled.Repo, string, error) {
	localTarget, localRecord, err := s.RepoFromCWD(ctx)
	if err != nil {
		return backend.Target{}, nil, "", fmt.Errorf("detect local repository: %w", err)
	}

	target := localTarget
	if requested != nil {
		target = *requested
	}
	targetRecord := localRecord
	if target != localTarget {
		targetRecord, err = s.ResolveRepo(ctx, target)
		if err != nil {
			return backend.Target{}, nil, "", err
		}
	}
	localRepoDID := backend.StringValue(localRecord.Value.RepoDid)
	if localRepoDID == "" {
		return backend.Target{}, nil, "", fmt.Errorf("repository %q has no repository DID", localTarget.String())
	}
	targetRepoDID := backend.StringValue(targetRecord.Value.RepoDid)
	if targetRepoDID == "" {
		return backend.Target{}, nil, "", fmt.Errorf("repository %q has no repository DID", target.String())
	}
	if targetRepoDID != localRepoDID {
		return backend.Target{}, nil, "", fmt.Errorf("pull request target %s does not match the current repository", target)
	}
	return target, targetRecord, targetRepoDID, nil
}

func (s *Service) privateCheckoutAuth(ctx context.Context, targetRecord *tangled.Repo, targetRepoDID string) (string, string, error) {
	if !targetRecord.IsPrivate() {
		return "", "", nil
	}
	pds, _, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return "", "", err
	}
	host, err := backend.KnotAuthorityFromHost(targetRecord.Value.Knot)
	if err != nil {
		return "", "", fmt.Errorf("verify private repository Knot: %w", err)
	}
	token, err := pds.GetServiceAuth(ctx, targetRepoDID, "org.tangled.git.uploadPack")
	if err != nil {
		return "", "", backend.WrapPrivateAuthError("could not authorize HTTPS fetch of private repository", err)
	}
	return host, token, nil
}

const currentBranchPullLookupConcurrency = 8

type inferredBranchPull struct {
	rkey      string
	sourceDID string
	branch    string
}

// inferCurrentBranchPull finds the sole open pull request in repo whose latest
// patch round comes from source (or the checkout's repository when source is
// nil) and the currently checked-out Git branch in repoDir.
func (s *Service) inferCurrentBranchPull(
	ctx context.Context,
	target backend.Target,
	repo *tangled.Repo,
	source *backend.Target,
	repoDir string,
) (inferredBranchPull, error) {
	rawBranch, err := s.Git.CurrentBranch(ctx, repoDir)
	if err != nil {
		return inferredBranchPull{}, fmt.Errorf("infer pull request from current branch: %w; pass a pull request record key", err)
	}
	branch := strings.TrimPrefix(rawBranch, "refs/heads/")

	sourceTarget, sourceRepo, err := s.resolveInferredPullSource(ctx, source, repoDir, branch)
	if err != nil {
		return inferredBranchPull{}, err
	}

	openItems, err := s.listOpenPullItems(ctx, repo)
	if err != nil {
		return inferredBranchPull{}, fmt.Errorf("list open pull requests for %s: %w", formatPullRepoLabel(target, repo), err)
	}

	targetDID := backend.StringValue(repo.Value.RepoDid)
	wantSourceDID := backend.StringValue(sourceRepo.Value.RepoDid)

	matches, err := s.matchingBranchPullKeys(ctx, repo, openItems, targetDID, wantSourceDID, branch)
	if err != nil {
		return inferredBranchPull{}, err
	}

	repoLabel := formatPullRepoLabel(target, repo)
	switch len(matches) {
	case 0:
		if wantSourceDID != targetDID {
			return inferredBranchPull{}, fmt.Errorf("no open pull request for branch %q from %s in %s; pass a pull request record key", branch, formatPullRepoLabel(sourceTarget, sourceRepo), repoLabel)
		}
		return inferredBranchPull{}, fmt.Errorf("no open pull request for branch %q in %s; pass a pull request record key", branch, repoLabel)
	case 1:
		return inferredBranchPull{
			rkey:      matches[0],
			sourceDID: wantSourceDID,
			branch:    branch,
		}, nil
	default:
		if wantSourceDID != targetDID {
			return inferredBranchPull{}, fmt.Errorf("multiple open pull requests for branch %q from %s in %s: %s; pass a pull request record key", branch, formatPullRepoLabel(sourceTarget, sourceRepo), repoLabel, strings.Join(matches, ", "))
		}
		return inferredBranchPull{}, fmt.Errorf("multiple open pull requests for branch %q in %s: %s; pass a pull request record key", branch, repoLabel, strings.Join(matches, ", "))
	}
}

func (s *Service) resolveInferredPullSource(ctx context.Context, source *backend.Target, repoDir, branch string) (backend.Target, *tangled.Repo, error) {
	if source != nil {
		resolved, err := s.ResolveRepo(ctx, *source)
		if err != nil {
			return backend.Target{}, nil, err
		}
		return *source, resolved, nil
	}
	candidates, err := s.Git.DetectPushRepoCandidates(ctx, repoDir, branch)
	if err != nil {
		return backend.Target{}, nil, fmt.Errorf("infer source repository from checkout: %w; pass --source-repo or a pull request record key", err)
	}
	var resolvedTarget backend.Target
	var resolvedRepo *tangled.Repo
	for _, candidate := range candidates {
		target, repo, resolveErr := s.ResolveRepoCandidate(ctx, candidate, true)
		if resolveErr != nil {
			return backend.Target{}, nil, fmt.Errorf("infer source repository from checkout: %w; pass --source-repo or a pull request record key", resolveErr)
		}
		if resolvedRepo == nil {
			resolvedTarget, resolvedRepo = target, repo
			continue
		}
		if backend.StringValue(repo.Value.RepoDid) != backend.StringValue(resolvedRepo.Value.RepoDid) {
			return backend.Target{}, nil, fmt.Errorf("push destination for branch %q resolves to multiple Tangled repositories (%s, %s); pass --source-repo or a pull request record key", branch, formatPullRepoLabel(resolvedTarget, resolvedRepo), formatPullRepoLabel(target, repo))
		}
	}
	if resolvedRepo == nil {
		return backend.Target{}, nil, fmt.Errorf("infer source repository from checkout: no Tangled push repository found for branch %q; pass --source-repo or a pull request record key", branch)
	}
	return resolvedTarget, resolvedRepo, nil
}

func (s *Service) listOpenPullItems(ctx context.Context, repo *tangled.Repo) ([]tangled.ListItem, error) {
	var list *tangled.List
	var err error
	if s.ReadVia == "knot" {
		list, err = s.ListTicketsForKnotRepo(ctx, repo, tangled.ListOpts{State: pullStateOpen}, true)
	} else {
		list, err = s.Appview.ListPulls(ctx, backend.StringValue(repo.Value.RepoDid), tangled.ListOpts{
			State: pullStateOpen,
			Limit: backend.DefaultListLimit,
		})
	}
	if err != nil {
		return nil, err
	}
	if list == nil {
		return []tangled.ListItem{}, nil
	}
	open := make([]tangled.ListItem, 0, len(list.Items))
	for _, item := range list.Items {
		if item.State != "" && item.State != pullStateOpen {
			continue
		}
		open = append(open, item)
	}
	return open, nil
}

func (s *Service) matchingBranchPullKeys(
	ctx context.Context,
	repo *tangled.Repo,
	openItems []tangled.ListItem,
	targetDID, wantSourceDID, branch string,
) ([]string, error) {
	if len(openItems) == 0 {
		return []string{}, nil
	}
	if s.ReadVia == "knot" {
		return s.matchingKnotBranchPullKeys(ctx, repo, openItems, targetDID, wantSourceDID, branch)
	}
	return s.matchingAppviewBranchPullKeys(ctx, openItems, targetDID, wantSourceDID, branch)
}

func (s *Service) matchingKnotBranchPullKeys(
	ctx context.Context,
	repo *tangled.Repo,
	openItems []tangled.ListItem,
	targetDID, wantSourceDID, branch string,
) ([]string, error) {
	patchesByTicket, err := s.ListAllKnotPatches(ctx, repo)
	if err != nil {
		return nil, err
	}
	var matches []string
	for _, item := range openItems {
		rkey := backend.ExtractRKey(item.URI)
		if latestPatchMatchesBranch(patchesByTicket[rkey], targetDID, wantSourceDID, branch) {
			matches = append(matches, rkey)
		}
	}
	return matches, nil
}

func (s *Service) matchingAppviewBranchPullKeys(
	ctx context.Context,
	openItems []tangled.ListItem,
	targetDID, wantSourceDID, branch string,
) ([]string, error) {
	matched := make([]bool, len(openItems))
	lookupCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	workers := min(len(openItems), currentBranchPullLookupConcurrency)
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for i := range jobs {
				ok, err := s.appviewPullMatchesBranch(lookupCtx, openItems[i].URI, targetDID, wantSourceDID, branch)
				if err != nil {
					cancel(err)
					continue
				}
				matched[i] = ok
			}
		})
	}
	enqueueLookupIndices(lookupCtx, jobs, len(openItems))
	close(jobs)
	wg.Wait()

	if err := context.Cause(lookupCtx); err != nil {
		return nil, err
	}
	var matches []string
	for i, ok := range matched {
		if ok {
			matches = append(matches, backend.ExtractRKey(openItems[i].URI))
		}
	}
	return matches, nil
}

func (s *Service) appviewPullMatchesBranch(
	ctx context.Context,
	ticketURI, targetDID, wantSourceDID, branch string,
) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	patches, err := s.Appview.ListPatches(ctx, ticketURI)
	if err != nil {
		if tangled.IsNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("read patches for pull request %s: %w", backend.ExtractRKey(ticketURI), err)
	}
	return latestPatchMatchesBranch(patches, targetDID, wantSourceDID, branch), nil
}

func enqueueLookupIndices(ctx context.Context, jobs chan<- int, count int) {
	for i := range count {
		if ctx.Err() != nil {
			return
		}
		select {
		case jobs <- i:
		case <-ctx.Done():
			return
		}
	}
}

func latestPatchMatchesBranch(patches []tangled.Patch, targetDID, wantSourceDID, branch string) bool {
	if len(patches) == 0 {
		return false
	}
	latest := patches[len(patches)-1]
	if latest.Value.Source == nil || latest.Value.Source.Branch != branch {
		return false
	}
	patchSourceDID := latest.Value.Source.Repo
	if patchSourceDID == "" {
		patchSourceDID = targetDID
	}
	return patchSourceDID == wantSourceDID
}

func formatPullRepoLabel(target backend.Target, repo *tangled.Repo) string {
	if label := target.String(); label != "" && label != "/" {
		return label
	}
	if repo != nil {
		if did := backend.StringValue(repo.Value.RepoDid); did != "" {
			return did
		}
	}
	return "repository"
}

// MaxMergeCommitMessageBytes matches the org.tangled.temp.git.mergeCommit
// lexicon maxLength for commitContent.message.
const MaxMergeCommitMessageBytes = 1_000_000

// MergeStyle selects how Tangled integrates a pull request onto its target branch.
type MergeStyle string

const (
	MergeStyleMerge  MergeStyle = "merge"
	MergeStyleSquash MergeStyle = "squash"
	MergeStyleRebase MergeStyle = "rebase"
)

// MergeAuthor overrides the author signature of a merge or squash commit.
type MergeAuthor struct {
	Name  string
	Email string
	When  time.Time
}

// MergePullInput configures a pull request merge operation.
type MergePullInput struct {
	Target  backend.Target
	Rkey    string
	Style   MergeStyle
	Message string
	Author  *MergeAuthor
}

type normalizedMergeInput struct {
	style   MergeStyle
	message string
	author  *MergeAuthor
}

// ParseMergeAuthor parses a Git-style "Name <email>" author string.
func ParseMergeAuthor(raw string) (*MergeAuthor, error) {
	if strings.ContainsAny(raw, "\r\n\x00") {
		return nil, errors.New(`author must use "Name <email>" format`)
	}
	trimmed := strings.TrimSpace(raw)
	name, rest, ok := strings.Cut(trimmed, "<")
	if !ok {
		return nil, errors.New(`author must use "Name <email>" format`)
	}
	email, ok := strings.CutSuffix(rest, ">")
	if !ok {
		return nil, errors.New(`author must use "Name <email>" format`)
	}
	return validateMergeAuthor(MergeAuthor{
		Name:  name,
		Email: email,
	})
}

func validateMergeAuthor(author MergeAuthor) (*MergeAuthor, error) {
	if invalidGitSignatureField(author.Name) || invalidGitSignatureField(author.Email) {
		return nil, errors.New(`author must use "Name <email>" format`)
	}
	name := strings.TrimSpace(author.Name)
	email := strings.TrimSpace(author.Email)
	if name == "" || email == "" {
		return nil, errors.New(`author must use "Name <email>" format`)
	}
	return &MergeAuthor{
		Name:  name,
		Email: email,
		When:  author.When,
	}, nil
}

func invalidGitSignatureField(value string) bool {
	return strings.ContainsAny(value, "<>\r\n\x00")
}

func normalizeMergePullInput(input MergePullInput, now func() time.Time) (normalizedMergeInput, error) {
	style := MergeStyle(strings.ToLower(strings.TrimSpace(string(input.Style))))
	if style == "" {
		style = MergeStyleMerge
	}
	switch style {
	case MergeStyleMerge, MergeStyleSquash, MergeStyleRebase:
	default:
		return normalizedMergeInput{}, fmt.Errorf("unsupported merge style %q: must be merge, squash, or rebase", input.Style)
	}
	if style == MergeStyleRebase {
		if input.Message != "" {
			return normalizedMergeInput{}, errors.New("custom commit message is not supported with rebase merges")
		}
		if input.Author != nil {
			return normalizedMergeInput{}, errors.New("custom commit author is not supported with rebase merges")
		}
		return normalizedMergeInput{style: style}, nil
	}
	if strings.ContainsRune(input.Message, 0) {
		return normalizedMergeInput{}, errors.New("commit message must not contain NUL bytes")
	}
	if len(input.Message) > MaxMergeCommitMessageBytes {
		return normalizedMergeInput{}, fmt.Errorf("commit message exceeds %d bytes", MaxMergeCommitMessageBytes)
	}
	var author *MergeAuthor
	if input.Author != nil {
		var err error
		author, err = validateMergeAuthor(*input.Author)
		if err != nil {
			return normalizedMergeInput{}, err
		}
		if author.When.IsZero() {
			author.When = now().UTC()
		}
	}
	return normalizedMergeInput{
		style:   style,
		message: input.Message,
		author:  author,
	}, nil
}

func defaultMergeMessage(rkey, title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return "Merge pull request #" + rkey
	}
	return fmt.Sprintf("Merge pull request #%s\n\n%s", rkey, title)
}

func (s *Service) MergePull(ctx context.Context, input MergePullInput) (*backend.MergePullResult, error) {
	normalized, err := normalizeMergePullInput(input, s.WatchTime)
	if err != nil {
		return nil, err
	}
	repo, err := s.ResolveVerifiedRepo(ctx, input.Target)
	if err != nil {
		return nil, err
	}
	knotDesc, err := s.requireNativeDescription(ctx, repo)
	if err != nil {
		return nil, err
	}
	did := backend.StringValue(repo.Value.RepoDid)
	item, ticket, err := s.confirmMergeablePull(ctx, repo, did, input.Rkey)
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
	targetHead, err := s.Appview.GetRef(ctx, did, "refs/heads/"+ticket.TargetBranch)
	if err != nil {
		return nil, err
	}
	pds, _, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	audience := backend.WriteTokenAudienceFor(knotDesc, repo.Value.Knot, did)
	message := normalized.message
	if normalized.style != MergeStyleRebase && strings.TrimSpace(message) == "" {
		message = defaultMergeMessage(input.Rkey, ticket.Title.Text)
	}
	payload := mergeCommitInput(did, ticket.TargetBranch, targetHead, source, head, normalized.style, message, normalized.author)
	if err = s.mergeCommitWithRetry(ctx, pds, audience, payload); err != nil {
		return nil, fmt.Errorf("merge request failed; inspect the target branch before retrying: %w", explainMirrorError(err))
	}
	result := &backend.MergePullResult{Rkey: input.Rkey, Style: string(normalized.style), Merged: true}
	result.StatusRecorded, result.Warnings = s.completeMergedPull(ctx, input.Target, input.Rkey, item, patch)
	return result, nil
}

func (s *Service) mergeCommitWithRetry(ctx context.Context, pds backend.PDSClient, audience string, payload map[string]any) error {
	const method = "org.tangled.temp.git.mergeCommit"
	policy := s.WritePolicy()
	var (
		lastRPC          bool
		lastNeverReached bool
	)
	err := s.RetryWrite(
		ctx,
		policy.Attempts,
		policy,
		func(_ error, neverReached bool) bool { return neverReached },
		func(int) (string, bool, error) {
			lastRPC = false
			lastNeverReached = true
			attemptTimeoutCtx, cancel := context.WithTimeout(ctx, s.RequestTimeout())
			defer cancel()
			tokenCtx, tokenMeta := atproto.WithWriteAttemptMeta(attemptTimeoutCtx)
			token, authErr := pds.GetServiceAuth(tokenCtx, audience, "org.tangled.git.receivePack")
			if authErr != nil {
				return tokenMeta.RetryAfter(), true, authErr
			}
			attemptCtx, meta := atproto.WithWriteAttemptMeta(attemptTimeoutCtx)
			rpcErr := s.Appview.Merge(attemptCtx, token, payload)
			if rpcErr != nil {
				lastRPC = true
				lastNeverReached = backend.ErrorNeverReachedServer(rpcErr, meta)
				return meta.RetryAfter(), lastNeverReached, rpcErr
			}
			return "", false, nil
		},
	)
	if err != nil && lastRPC && !lastNeverReached && backend.IsAmbiguousWriteError(ctx, err) {
		return &backend.MaybeWrittenError{Method: method, Err: err}
	}
	return err
}

func (s *Service) confirmMergeablePull(ctx context.Context, repo *tangled.Repo, did, rkey string) (*tangled.ListItem, tangled.Ticket, error) {
	item, _, err := s.ReadTicket(ctx, repo, rkey, true)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	if _, err = syntax.ParseCID(item.CID); err != nil {
		return nil, tangled.Ticket{}, fmt.Errorf("ticket has no valid CID: %w", err)
	}
	if item.State != "open" {
		return nil, tangled.Ticket{}, errors.New("only an open pull request can be merged")
	}
	reader, err := s.KnotReader(ctx, repo)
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
	authoritative, err := backend.DecodeTicket(raw, true)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	if authoritative.State != "open" {
		return nil, tangled.Ticket{}, errors.New("only an open pull request can be merged")
	}
	return item, authoritative, nil
}

func (s *Service) latestPullPatch(ctx context.Context, itemURI string) (tangled.Patch, error) {
	patches, err := s.Appview.ListPatches(ctx, itemURI)
	if err != nil {
		return tangled.Patch{}, err
	}
	if len(patches) == 0 {
		return tangled.Patch{}, errors.New("pull request has no patch")
	}
	return patches[len(patches)-1], nil
}

func mergeCommitInput(did, targetBranch, targetHead, source, head string, style MergeStyle, message string, author *MergeAuthor) map[string]any {
	const method = "org.tangled.temp.git.mergeCommit"
	var styleValue map[string]any
	switch style {
	case MergeStyleRebase:
		styleValue = map[string]any{
			"$type": method + "#mergeStyleRebase",
		}
	case MergeStyleSquash:
		styleValue = map[string]any{
			"$type":  method + "#mergeStyleSquash",
			"commit": mergeCommitContent(message, author),
		}
	case MergeStyleMerge:
		styleValue = map[string]any{
			"$type":  method + "#mergeStyleMerge",
			"commit": mergeCommitContent(message, author),
		}
	}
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
		"style": styleValue,
	}
}

func mergeCommitContent(message string, author *MergeAuthor) map[string]any {
	commit := map[string]any{
		"message": message,
	}
	if author != nil {
		commit["author"] = map[string]string{
			"name":  author.Name,
			"email": author.Email,
			"when":  author.When.UTC().Format(time.RFC3339),
		}
	}
	return commit
}

func (s *Service) completeMergedPull(ctx context.Context, t backend.Target, rkey string, item *tangled.ListItem, patch tangled.Patch) (bool, []string) {
	latest, err := s.Appview.ListPatches(ctx, item.URI)
	if err != nil || len(latest) == 0 || latest[len(latest)-1].CID != patch.CID || latest[len(latest)-1].Value.Head.OID != patch.Value.Head.OID {
		return false, []string{"merged code, but the latest PR round changed or could not be confirmed; ticket completion was skipped"}
	}
	updated, err := s.editTicket(ctx, ticketEditInput{Target: t, Rkey: rkey, State: "completed", Pull: true, ExpectedCID: item.CID})
	if err != nil {
		return false, []string{fmt.Sprintf("merged code, but could not complete ticket: %v", err)}
	}
	return true, updated.Warnings
}

// PullRoundConflictError reports that --after did not match the latest patch version.
type PullRoundConflictError struct {
	Rkey      string
	Expected  int
	HasLatest bool
	Latest    int
}

func (e *PullRoundConflictError) Error() string {
	if !e.HasLatest {
		return fmt.Sprintf("pull request %s has no patch versions yet (expected latest version %d)", e.Rkey, e.Expected)
	}
	return fmt.Sprintf("pull request %s is at patch version %d, expected %d; inspect it with `tg pr view %s` and retry", e.Rkey, e.Latest, e.Expected, e.Rkey)
}

// PullRoundUnchangedError reports that the requested patch matches the latest round.
type PullRoundUnchangedError struct {
	Rkey         string
	Version      int
	HeadExplicit bool
}

func (e *PullRoundUnchangedError) Error() string {
	if !e.HeadExplicit {
		return fmt.Sprintf("pull request %s already has this patch at version %d; if you just pushed, wait a moment for the Git mirror or pass --head <commit>", e.Rkey, e.Version)
	}
	return fmt.Sprintf("pull request %s already has this patch at version %d; nothing to update", e.Rkey, e.Version)
}

type UpdatePullRoundInput struct {
	RepoDir      string
	Rkey         string
	Base         string
	Head         string
	SourceBranch string
	After        *int
	Target       backend.Target
	Source       *backend.Target
}

func (s *Service) UpdatePullRound(ctx context.Context, in UpdatePullRoundInput) (*backend.PRUpdateResult, error) {
	sourceBranch, err := validatePullRoundInput(in)
	if err != nil {
		return nil, err
	}
	repo, err := s.ResolveRepo(ctx, in.Target)
	if err != nil {
		return nil, err
	}
	rkey, inferred, err := s.resolveUpdatePullKey(ctx, in, repo)
	if err != nil {
		return nil, err
	}
	item, ticket, err := s.confirmOpenPullForUpdate(ctx, repo, rkey)
	if err != nil {
		return nil, err
	}
	patches, err := s.loadPullPatches(ctx, repo, item.URI)
	if err != nil {
		return nil, err
	}
	targetDID := backend.StringValue(repo.Value.RepoDid)
	if err = validateInferredPullMatch(inferred, ticket, patches, targetDID); err != nil {
		return nil, err
	}
	latest, err := checkPullRoundAfter(rkey, patches, in.After)
	if err != nil {
		return nil, err
	}
	change, err := s.resolveUpdatePullRange(ctx, in, rkey, repo, ticket.TargetBranch, latest, effectiveUpdateSourceBranch(sourceBranch, inferred))
	if err != nil {
		return nil, err
	}
	if err = checkPullRoundChanged(rkey, targetDID, len(patches)-1, latest, change, in.Head != ""); err != nil {
		return nil, err
	}
	patchData, err := s.formatPullPatch(ctx, change)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(patchData)) == 0 {
		return nil, errors.New("no commits to propose")
	}
	receipt, warnings, err := s.submitPullPatch(ctx, repo, item.URI, change)
	if err != nil {
		return nil, err
	}
	lookupCtx, cancel := context.WithTimeout(ctx, s.RequestTimeout())
	defer cancel()
	version := s.resolveSubmittedPatchVersion(lookupCtx, repo, item.URI, receipt.URI, len(patches))
	return &backend.PRUpdateResult{
		Rkey:     rkey,
		URI:      receipt.URI,
		CID:      receipt.CID,
		Version:  version,
		Warnings: warnings,
	}, nil
}

func (s *Service) resolveUpdatePullKey(ctx context.Context, in UpdatePullRoundInput, repo *tangled.Repo) (string, *inferredBranchPull, error) {
	if in.Rkey != "" {
		return in.Rkey, nil, nil
	}
	match, err := s.inferCurrentBranchPull(ctx, in.Target, repo, in.Source, in.RepoDir)
	if err != nil {
		return "", nil, err
	}
	return match.rkey, &match, nil
}

func effectiveUpdateSourceBranch(sourceBranch string, inferred *inferredBranchPull) string {
	if sourceBranch == "" && inferred != nil {
		return inferred.branch
	}
	return sourceBranch
}

func checkPullRoundChanged(rkey, targetDID string, latestVersion int, latest *tangled.Patch, change pullRange, headExplicit bool) error {
	if latest != nil && patchMatchesLatest(*latest, targetDID, change) {
		return &PullRoundUnchangedError{
			Rkey:         rkey,
			Version:      latestVersion,
			HeadExplicit: headExplicit,
		}
	}
	return nil
}

func validateInferredPullMatch(inferred *inferredBranchPull, ticket tangled.Ticket, patches []tangled.Patch, targetDID string) error {
	if inferred == nil {
		return nil
	}
	if ticket.State != pullStateOpen {
		return fmt.Errorf("inferred pull request %s is no longer open (state %q); pass a pull request record key", inferred.rkey, normalizeViewTicketState(ticket.State, true))
	}
	if !latestPatchMatchesBranch(patches, targetDID, inferred.sourceDID, inferred.branch) {
		return fmt.Errorf("inferred pull request %s no longer matches branch %q; inspect the pull request and pass its record key explicitly", inferred.rkey, inferred.branch)
	}
	return nil
}

func validatePullRoundInput(in UpdatePullRoundInput) (string, error) {
	if in.After != nil && *in.After < 0 {
		return "", errors.New("--after must be 0 or greater")
	}
	if in.Head != "" && strings.TrimSpace(in.Head) == "" {
		return "", errors.New("head revision must not be empty")
	}
	if in.Base != "" && strings.TrimSpace(in.Base) == "" {
		return "", errors.New("base revision must not be empty")
	}
	return normalizeOptionalSourceBranch(in.SourceBranch)
}

func normalizeOptionalSourceBranch(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	branch := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "refs/heads/"))
	if branch == "" {
		return "", errors.New("source branch must not be empty")
	}
	return branch, nil
}

func (s *Service) confirmOpenPullForUpdate(ctx context.Context, repo *tangled.Repo, rkey string) (*tangled.ListItem, tangled.Ticket, error) {
	item, ticket, err := s.ReadTicket(ctx, repo, rkey, true)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	if ticket.State != pullStateOpen {
		return nil, tangled.Ticket{}, fmt.Errorf("cannot update %s pull request; only open pull requests can be updated", normalizeViewTicketState(ticket.State, true))
	}
	if s.ReadVia == "knot" {
		return item, ticket, nil
	}
	reader, err := s.KnotReader(ctx, repo)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	found, err := reader.GetRecord(ctx, backend.StringValue(repo.Value.RepoDid), tangled.IssueCollection, rkey)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	raw, err := json.Marshal(found.Value)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	authoritative, err := backend.DecodeTicket(raw, true)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	if authoritative.State != pullStateOpen {
		return nil, tangled.Ticket{}, fmt.Errorf("cannot update %s pull request; only open pull requests can be updated", normalizeViewTicketState(authoritative.State, true))
	}
	return item, authoritative, nil
}

func (s *Service) resolveSubmittedPatchVersion(ctx context.Context, repo *tangled.Repo, ticketURI, patchURI string, fallback int) int {
	patches, err := s.loadPullPatches(ctx, repo, ticketURI)
	if err != nil {
		return fallback
	}
	for i, patch := range patches {
		if patch.URI == patchURI {
			return i
		}
	}
	return fallback
}

func checkPullRoundAfter(rkey string, patches []tangled.Patch, after *int) (*tangled.Patch, error) {
	var latest *tangled.Patch
	if len(patches) > 0 {
		latest = &patches[len(patches)-1]
	}
	if after == nil {
		return latest, nil
	}
	if latest == nil {
		return nil, &PullRoundConflictError{Rkey: rkey, Expected: *after}
	}
	current := len(patches) - 1
	if current != *after {
		return nil, &PullRoundConflictError{Rkey: rkey, Expected: *after, HasLatest: true, Latest: current}
	}
	return latest, nil
}

func (s *Service) resolveUpdatePullRange(ctx context.Context, in UpdatePullRoundInput, rkey string, target *tangled.Repo, targetBranch string, latest *tangled.Patch, explicitSourceBranch string) (pullRange, error) {
	targetRepoDID := backend.StringValue(target.Value.RepoDid)
	sourceRepoDID, err := s.resolvePullRoundSourceRepo(ctx, in.Source, latest, targetRepoDID)
	if err != nil {
		return pullRange{}, err
	}
	sourceBranch := explicitSourceBranch
	if sourceBranch == "" && in.Source == nil && latest != nil && latest.Value.Source != nil {
		sourceBranch = latest.Value.Source.Branch
	}
	headOID, err := s.resolvePullRoundHead(ctx, in, rkey, sourceRepoDID, sourceBranch)
	if err != nil {
		return pullRange{}, err
	}
	baseOID, err := s.resolvePullRoundBase(ctx, in, targetRepoDID, targetBranch, sourceRepoDID, headOID)
	if err != nil {
		return pullRange{}, err
	}
	if baseOID == headOID {
		return pullRange{}, errors.New("no commits to propose")
	}
	return pullRange{
		Base:         baseOID,
		Head:         headOID,
		Branch:       targetBranch,
		SourceBranch: sourceBranch,
		SourceRepo:   sourceRepoDID,
	}, nil
}

func (s *Service) resolvePullRoundSourceRepo(ctx context.Context, source *backend.Target, latest *tangled.Patch, targetRepoDID string) (string, error) {
	if source != nil {
		resolved, err := s.ResolveRepo(ctx, *source)
		if err != nil {
			return "", err
		}
		return backend.StringValue(resolved.Value.RepoDid), nil
	}
	if latest != nil && latest.Value.Source != nil && latest.Value.Source.Repo != "" {
		return latest.Value.Source.Repo, nil
	}
	return targetRepoDID, nil
}

func (s *Service) resolvePullRoundHead(ctx context.Context, in UpdatePullRoundInput, rkey, sourceRepoDID, sourceBranch string) (string, error) {
	if in.Head != "" {
		oid, err := s.resolvePatchRevision(ctx, in.RepoDir, in.Head)
		if err != nil {
			return "", fmt.Errorf("resolve head revision: %w", err)
		}
		return oid, nil
	}
	if sourceBranch == "" {
		return "", fmt.Errorf("pull request %s has no recorded source branch; pass --head or --source-branch", rkey)
	}
	oid, err := s.Appview.GetRef(ctx, sourceRepoDID, "refs/heads/"+sourceBranch)
	if err != nil {
		return "", fmt.Errorf("confirm published source branch %s: %w", sourceBranch, explainMirrorError(err))
	}
	return strings.ToLower(strings.TrimSpace(oid)), nil
}

func (s *Service) resolvePullRoundBase(ctx context.Context, in UpdatePullRoundInput, targetRepoDID, targetBranch, sourceRepoDID, headOID string) (string, error) {
	if in.Base != "" {
		oid, err := s.resolvePatchRevision(ctx, in.RepoDir, in.Base)
		if err != nil {
			return "", fmt.Errorf("resolve base revision: %w", err)
		}
		return oid, nil
	}
	targetTip, err := s.Appview.GetRef(ctx, targetRepoDID, "refs/heads/"+targetBranch)
	if err != nil {
		return "", fmt.Errorf("confirm published target branch %s: %w", targetBranch, explainMirrorError(err))
	}
	repos := []string{sourceRepoDID}
	if sourceRepoDID != targetRepoDID {
		repos = append(repos, targetRepoDID)
	}
	baseOID, err := s.Appview.GetMergeBase(ctx, repos, strings.ToLower(strings.TrimSpace(targetTip)), headOID)
	if err != nil {
		return "", fmt.Errorf("find merge base with target branch %s: %w", targetBranch, explainMirrorError(err))
	}
	return strings.ToLower(strings.TrimSpace(baseOID)), nil
}

func (s *Service) resolvePatchRevision(ctx context.Context, repoDir, raw string) (string, error) {
	rev := strings.TrimSpace(raw)
	if isFullCommitOID(rev) {
		return strings.ToLower(rev), nil
	}
	oid, err := s.Git.ResolveCommit(ctx, repoDir, rev)
	if err != nil {
		return "", fmt.Errorf("resolve revision %q (for a commit outside this checkout, supply its full commit hash): %w", rev, err)
	}
	return strings.ToLower(strings.TrimSpace(oid)), nil
}

func isFullCommitOID(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for i := range len(value) {
		c := value[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

func patchMatchesLatest(latest tangled.Patch, targetRepoDID string, change pullRange) bool {
	latestRepo := targetRepoDID
	latestBranch := ""
	if latest.Value.Source != nil {
		if latest.Value.Source.Repo != "" {
			latestRepo = latest.Value.Source.Repo
		}
		latestBranch = latest.Value.Source.Branch
	}
	return strings.EqualFold(strings.TrimSpace(latest.Value.Base.OID), change.Base) &&
		strings.EqualFold(strings.TrimSpace(latest.Value.Head.OID), change.Head) &&
		latestRepo == change.SourceRepo &&
		latestBranch == change.SourceBranch
}

type PullPatch struct {
	URI          string
	Title        string
	Body         string
	TargetBranch string
	Patch        []byte
	Base         string
	Head         string
	CID          string
}

func (s *Service) PullPatch(ctx context.Context, t backend.Target, rkey string) (*PullPatch, error) {
	repo, err := s.ResolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	return s.pullPatch(ctx, repo, rkey)
}

func (s *Service) pullPatch(ctx context.Context, repo *tangled.Repo, rkey string) (*PullPatch, error) {
	did := backend.StringValue(repo.Value.RepoDid)
	item, ticket, err := s.ReadTicket(ctx, repo, rkey, true)
	if err != nil {
		return nil, err
	}
	patches, err := s.Appview.ListPatches(ctx, item.URI)
	if err != nil {
		return nil, err
	}
	if len(patches) == 0 {
		return nil, errors.New("pull request has no patch rounds")
	}
	last := patches[len(patches)-1]
	source := did
	if last.Value.Source != nil && last.Value.Source.Repo != "" {
		source = last.Value.Source.Repo
	}
	data, err := s.formatPullPatch(ctx, pullRange{SourceRepo: source, Base: last.Value.Base.OID, Head: last.Value.Head.OID})
	if err != nil {
		return nil, err
	}
	body := ""
	if ticket.Body != nil {
		body = ticket.Body.Text
	}
	return &PullPatch{URI: item.URI, CID: item.CID, Title: ticket.Title.Text, Body: body, TargetBranch: ticket.TargetBranch, Patch: data, Base: last.Value.Base.OID, Head: last.Value.Head.OID}, nil
}

func (s *Service) formatPullPatch(ctx context.Context, change pullRange) ([]byte, error) {
	data, err := s.Appview.FormatPatch(ctx, change.SourceRepo, change.Base, change.Head)
	if err != nil {
		return nil, fmt.Errorf("serve pull request patch from %s to %s in source repository %s: %w", change.Base, change.Head, change.SourceRepo, explainMirrorError(err))
	}
	return data, nil
}

func explainMirrorError(err error) error {
	var apiError *atclient.APIError
	if errors.As(err, &apiError) && apiError.Name == "RevisionNotFound" {
		return fmt.Errorf("the Git mirror has not caught up with this PR's commits; wait a moment and retry: %w", err)
	}
	return err
}

// ErrPullDeleteMerged reports an attempt to delete a merged pull request
// without an explicit override.
var ErrPullDeleteMerged = errors.New("pull request is recorded as merged; pass --force to delete a merged pull request")

// DeletePullInput identifies a pull request to delete and optional safeguards.
type DeletePullInput struct {
	Target      backend.Target
	Rkey        string
	ExpectedCID string
	Force       bool
}

// DeletePull permanently deletes a pull request ticket from its origin Knot.
func (s *Service) DeletePull(ctx context.Context, input DeletePullInput) (*backend.TicketDeleteResult, error) {
	return s.deleteTicket(ctx, ticketDeleteInput{
		ExpectedCID: input.ExpectedCID,
		Target:      input.Target,
		Rkey:        input.Rkey,
		Pull:        true,
		Force:       input.Force,
	})
}

// EditPull edits a ticket's title, body, attachments, or labels. Nil text fields stay unchanged.
func (s *Service) EditPull(ctx context.Context, input EditTicketInput) (*backend.UpdatedRecordResult, error) {
	return s.editTicket(ctx, ticketEditInput{
		ExpectedCID: input.ExpectedCID,
		Target:      input.Target,
		Rkey:        input.Rkey,
		Title:       input.Title,
		Body:        input.Body,
		ImageDir:    input.ImageDir,
		Attachments: input.Attachments,
		Labels:      input.Labels,
		Pull:        true,
	})
}

func (s *Service) SetPullState(ctx context.Context, t backend.Target, rkey, state string, expectedCID ...string) (*backend.StateResult, error) {
	if state != "open" && state != "closed" {
		return nil, fmt.Errorf("unsupported state %q", state)
	}
	result, err := s.editTicket(ctx, ticketEditInput{ExpectedCID: firstCID(expectedCID), Target: t, Rkey: rkey, State: state, Pull: true})
	if err != nil {
		return nil, err
	}
	return &backend.StateResult{Rkey: rkey, State: state, URI: result.URI, CID: result.CID, Warnings: result.Warnings}, nil
}

type MarkPullMergedInput struct {
	Target      backend.Target
	Rkey        string
	ExpectedCID string
}

// MarkPullMerged records completion for code integrated outside tg.
func (s *Service) MarkPullMerged(ctx context.Context, input MarkPullMergedInput) (*backend.StateResult, error) {
	updated, err := s.editTicket(ctx, ticketEditInput{Target: input.Target, Rkey: input.Rkey, State: pullStateCompleted, Pull: true, ExpectedCID: input.ExpectedCID})
	if err != nil {
		return nil, fmt.Errorf("record manual merge: %w", err)
	}
	return &backend.StateResult{Rkey: input.Rkey, State: "merged", URI: updated.URI, CID: updated.CID, Warnings: updated.Warnings}, nil
}

const (
	pullStateOpen      = "open"
	pullStateClosed    = "closed"
	pullStateCompleted = "completed"
)

// ErrPullAlreadyMerged reports an attempt to change a pull request whose
// ticket records a merge. The merge cannot be undone, so the record must not
// claim otherwise.
var ErrPullAlreadyMerged = errors.New("pull request is recorded as merged; its state cannot change")

// checkPullTransition enforces the pull request lifecycle on the authoritative
// ticket state: open and closed may alternate, only an open pull request can
// become completed, and completed is terminal.
func checkPullTransition(current, next string) error {
	if current == pullStateCompleted {
		return ErrPullAlreadyMerged
	}
	switch next {
	case pullStateOpen, pullStateClosed:
		return nil
	case pullStateCompleted:
		if current != pullStateOpen {
			return fmt.Errorf("only an open pull request can be recorded as merged; it is %q", current)
		}
		return nil
	default:
		return fmt.Errorf("unsupported pull request state %q", next)
	}
}
