package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/alyraffauf/tg/tangled"
)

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
	Target       Target
	Source       *Target
}

func (s *Service) UpdatePullRound(ctx context.Context, in UpdatePullRoundInput) (*PRUpdateResult, error) {
	sourceBranch, err := validatePullRoundInput(in)
	if err != nil {
		return nil, err
	}
	repo, err := s.resolveRepo(ctx, in.Target)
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
	targetDID := stringValue(repo.Value.RepoDid)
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
	lookupCtx, cancel := context.WithTimeout(ctx, s.requestTimeout())
	defer cancel()
	version := s.resolveSubmittedPatchVersion(lookupCtx, repo, item.URI, receipt.URI, len(patches))
	return &PRUpdateResult{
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
	item, ticket, err := s.readTicket(ctx, repo, rkey, true)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	if ticket.State != pullStateOpen {
		return nil, tangled.Ticket{}, fmt.Errorf("cannot update %s pull request; only open pull requests can be updated", normalizeViewTicketState(ticket.State, true))
	}
	if s.readVia == "knot" {
		return item, ticket, nil
	}
	reader, err := s.knotReader(ctx, repo)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	found, err := reader.GetRecord(ctx, stringValue(repo.Value.RepoDid), tangled.IssueCollection, rkey)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	raw, err := json.Marshal(found.Value)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	authoritative, err := decodeTicket(raw, true)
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
	targetRepoDID := stringValue(target.Value.RepoDid)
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

func (s *Service) resolvePullRoundSourceRepo(ctx context.Context, source *Target, latest *tangled.Patch, targetRepoDID string) (string, error) {
	if source != nil {
		resolved, err := s.resolveRepo(ctx, *source)
		if err != nil {
			return "", err
		}
		return stringValue(resolved.Value.RepoDid), nil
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
	oid, err := s.appview.GetRef(ctx, sourceRepoDID, "refs/heads/"+sourceBranch)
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
	targetTip, err := s.appview.GetRef(ctx, targetRepoDID, "refs/heads/"+targetBranch)
	if err != nil {
		return "", fmt.Errorf("confirm published target branch %s: %w", targetBranch, explainMirrorError(err))
	}
	repos := []string{sourceRepoDID}
	if sourceRepoDID != targetRepoDID {
		repos = append(repos, targetRepoDID)
	}
	baseOID, err := s.appview.GetMergeBase(ctx, repos, strings.ToLower(strings.TrimSpace(targetTip)), headOID)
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
	oid, err := s.git.ResolveCommit(ctx, repoDir, rev)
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
