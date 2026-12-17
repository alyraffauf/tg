package app

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/alyraffauf/tg/tangled"
)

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
	target Target,
	repo *tangled.Repo,
	source *Target,
	repoDir string,
) (inferredBranchPull, error) {
	rawBranch, err := s.git.CurrentBranch(ctx, repoDir)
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

	targetDID := stringValue(repo.Value.RepoDid)
	wantSourceDID := stringValue(sourceRepo.Value.RepoDid)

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

func (s *Service) resolveInferredPullSource(ctx context.Context, source *Target, repoDir, branch string) (Target, *tangled.Repo, error) {
	if source != nil {
		resolved, err := s.resolveRepo(ctx, *source)
		if err != nil {
			return Target{}, nil, err
		}
		return *source, resolved, nil
	}
	candidates, err := s.git.DetectPushRepoCandidates(ctx, repoDir, branch)
	if err != nil {
		return Target{}, nil, fmt.Errorf("infer source repository from checkout: %w; pass --source-repo or a pull request record key", err)
	}
	var resolvedTarget Target
	var resolvedRepo *tangled.Repo
	for _, candidate := range candidates {
		target, repo, resolveErr := s.resolveRepoCandidate(ctx, candidate, true)
		if resolveErr != nil {
			return Target{}, nil, fmt.Errorf("infer source repository from checkout: %w; pass --source-repo or a pull request record key", resolveErr)
		}
		if resolvedRepo == nil {
			resolvedTarget, resolvedRepo = target, repo
			continue
		}
		if stringValue(repo.Value.RepoDid) != stringValue(resolvedRepo.Value.RepoDid) {
			return Target{}, nil, fmt.Errorf("push destination for branch %q resolves to multiple Tangled repositories (%s, %s); pass --source-repo or a pull request record key", branch, formatPullRepoLabel(resolvedTarget, resolvedRepo), formatPullRepoLabel(target, repo))
		}
	}
	if resolvedRepo == nil {
		return Target{}, nil, fmt.Errorf("infer source repository from checkout: no Tangled push repository found for branch %q; pass --source-repo or a pull request record key", branch)
	}
	return resolvedTarget, resolvedRepo, nil
}

func (s *Service) listOpenPullItems(ctx context.Context, repo *tangled.Repo) ([]tangled.ListItem, error) {
	var list *tangled.List
	var err error
	if s.readVia == "knot" {
		list, err = s.listTicketsForKnotRepo(ctx, repo, tangled.ListOpts{State: pullStateOpen}, true)
	} else {
		list, err = s.appview.ListPulls(ctx, stringValue(repo.Value.RepoDid), tangled.ListOpts{
			State: pullStateOpen,
			Limit: defaultListLimit,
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
	if s.readVia == "knot" {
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
	patchesByTicket, err := s.listAllKnotPatches(ctx, repo)
	if err != nil {
		return nil, err
	}
	var matches []string
	for _, item := range openItems {
		rkey := extractRKey(item.URI)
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
			matches = append(matches, extractRKey(openItems[i].URI))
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
	patches, err := s.appview.ListPatches(ctx, ticketURI)
	if err != nil {
		if tangled.IsNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("read patches for pull request %s: %w", extractRKey(ticketURI), err)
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

func formatPullRepoLabel(target Target, repo *tangled.Repo) string {
	if label := target.String(); label != "" && label != "/" {
		return label
	}
	if repo != nil {
		if did := stringValue(repo.Value.RepoDid); did != "" {
			return did
		}
	}
	return "repository"
}
