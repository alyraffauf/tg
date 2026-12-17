package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

const commitBatchSize = 25

// PipelineListOptions filters and limits pipeline listings.
type PipelineListOptions struct {
	Commits     []string
	Revisions   []string
	UseLocalGit bool
	Triggers    []string
	Limit       int
}

// ListPipelines returns pipelines for a repository, optionally filtered by
// commits, revisions, triggers, or result limit.
func (s *Service) ListPipelines(ctx context.Context, target Target, opts ...PipelineListOptions) ([]Pipeline, error) {
	var options PipelineListOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	if options.Limit < 0 {
		return nil, errors.New("pipeline limit must be positive")
	}
	triggers, err := normalizePipelineTriggers(options.Triggers)
	if err != nil {
		return nil, err
	}
	commits, err := normalizeCommitFilters(options.Commits)
	if err != nil {
		return nil, err
	}
	revisions, err := normalizeRevisionFilters(options.Revisions)
	if err != nil {
		return nil, err
	}
	repo, err := s.resolveRepo(ctx, target)
	if err != nil {
		return nil, err
	}
	spindleHost, repoDID, err := s.pipelineRepoTarget(ctx, target, repo)
	if err != nil {
		return nil, err
	}
	if len(revisions) > 0 {
		var resolved []string
		resolved, err = s.resolvePipelineListRevisions(ctx, target, repo, repoDID, revisions, options.UseLocalGit)
		if err != nil {
			return nil, err
		}
		commits = appendUniqueCommits(commits, resolved)
	}
	client, err := s.pipelineReadClientForRepo(ctx, repo, spindleHost, repoDID, "org.tangled.ci.queryPipelines")
	if err != nil {
		return nil, err
	}
	if len(commits) > commitBatchSize {
		return listPipelineCommitBatches(ctx, client, repoDID, commits, triggers, options.Limit)
	}
	return listPipelinePagesWithOptions(ctx, client, spindle.QueryPipelinesInput{
		Repo:     repoDID,
		Commits:  commits,
		Triggers: triggers,
	}, options.Limit)
}

func listPipelinePages(ctx context.Context, client pipelineClient, repoDID string) ([]Pipeline, error) {
	return listPipelinePagesWithOptions(ctx, client, spindle.QueryPipelinesInput{Repo: repoDID}, 0)
}

func listPipelinePagesWithOptions(ctx context.Context, client pipelineClient, base spindle.QueryPipelinesInput, maxItems int) ([]Pipeline, error) {
	var pipelines []Pipeline
	cursor := ""
	seenCursors := make(map[string]bool)
	for range maxPipelinePages {
		input := base
		input.Cursor = cursor
		if maxItems > 0 {
			remaining := maxItems - len(pipelines)
			if remaining <= 0 {
				return pipelines, nil
			}
			if input.Limit <= 0 || remaining < input.Limit {
				input.Limit = remaining
			}
		}
		response, err := client.QueryPipelinesWithOptions(ctx, input)
		if err != nil {
			return nil, err
		}
		pipelines = append(pipelines, pipelineItems(response.Pipelines)...)
		if maxItems > 0 && len(pipelines) >= maxItems {
			return pipelines[:maxItems], nil
		}
		if response.Cursor == "" {
			return pipelines, nil
		}
		if seenCursors[response.Cursor] {
			return nil, fmt.Errorf("pipeline pagination repeated cursor %q", response.Cursor)
		}
		seenCursors[response.Cursor] = true
		cursor = response.Cursor
	}
	return nil, fmt.Errorf("exceeded %d pipeline pages without reaching the end of the list", maxPipelinePages)
}

func listPipelineCommitBatches(ctx context.Context, client pipelineClient, repoDID string, commits, triggers []string, maxItems int) ([]Pipeline, error) {
	var all []Pipeline
	for start := 0; start < len(commits); start += commitBatchSize {
		end := min(start+commitBatchSize, len(commits))
		batch, err := listPipelinePagesWithOptions(ctx, client, spindle.QueryPipelinesInput{
			Repo:     repoDID,
			Commits:  commits[start:end],
			Triggers: triggers,
		}, maxItems)
		if err != nil {
			return nil, err
		}
		all = append(all, batch...)
	}
	slices.SortStableFunc(all, comparePipelinesNewestFirst)
	if maxItems > 0 && len(all) > maxItems {
		all = all[:maxItems]
	}
	return all, nil
}

func comparePipelinesNewestFirst(a, b Pipeline) int {
	aTime, aErr := time.Parse(time.RFC3339Nano, a.CreatedAt)
	bTime, bErr := time.Parse(time.RFC3339Nano, b.CreatedAt)
	switch {
	case aErr == nil && bErr == nil:
		if cmp := bTime.Compare(aTime); cmp != 0 {
			return cmp
		}
	case aErr == nil:
		return -1
	case bErr == nil:
		return 1
	}
	if a.CreatedAt > b.CreatedAt {
		return -1
	}
	if a.CreatedAt < b.CreatedAt {
		return 1
	}
	return 0
}

func normalizePipelineTriggers(triggers []string) ([]string, error) {
	if len(triggers) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(triggers))
	normalized := make([]string, 0, len(triggers))
	for _, raw := range triggers {
		value := strings.TrimSpace(raw)
		switch value {
		case "push", "org.tangled.event.push":
			value = "org.tangled.event.push"
		case "pr", "pull", "pull-request", "org.tangled.event.pullRequest":
			value = "org.tangled.event.pullRequest"
		case "manual", "org.tangled.ci.trigger.manual":
			value = "org.tangled.ci.trigger.manual"
		case "schedule", "org.tangled.ci.trigger.schedule":
			value = "org.tangled.ci.trigger.schedule"
		default:
			return nil, fmt.Errorf("invalid pipeline trigger %q (valid: push, pr, manual, schedule, or full NSID)", raw)
		}
		if !seen[value] {
			seen[value] = true
			normalized = append(normalized, value)
		}
	}
	return normalized, nil
}

func normalizeCommitFilters(commits []string) ([]string, error) {
	if len(commits) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(commits))
	normalized := make([]string, 0, len(commits))
	for _, raw := range commits {
		commit := strings.ToLower(strings.TrimSpace(raw))
		if !isHexCommit(commit) {
			return nil, fmt.Errorf("invalid commit SHA %q (expected 40- or 64-character hex)", raw)
		}
		if !seen[commit] {
			seen[commit] = true
			normalized = append(normalized, commit)
		}
	}
	return normalized, nil
}

func normalizeRevisionFilters(revisions []string) ([]string, error) {
	if len(revisions) == 0 {
		return nil, nil
	}
	normalized := make([]string, 0, len(revisions))
	for _, raw := range revisions {
		rev := strings.TrimSpace(raw)
		if rev == "" {
			return nil, errors.New("revision filter cannot be empty")
		}
		normalized = append(normalized, rev)
	}
	return normalized, nil
}

func (s *Service) resolvePipelineListRevisions(ctx context.Context, target Target, repo *tangled.Repo, repoDID string, revisions []string, useLocalGit bool) ([]string, error) {
	var (
		remoteRefs *knot.GitRefs
		remoteErr  error
		remoteDone bool
	)
	loadRemoteRefs := func() (*knot.GitRefs, error) {
		if remoteDone {
			return remoteRefs, remoteErr
		}
		remoteDone = true
		reader, err := s.knotReader(ctx, repo)
		if err != nil {
			remoteErr = err
			return nil, err
		}
		remoteRefs, remoteErr = reader.GetGitRefs(ctx, repoDID)
		return remoteRefs, remoteErr
	}

	resolved := make([]string, 0, len(revisions))
	for _, rev := range revisions {
		commit, err := s.resolveSinglePipelineRevision(ctx, target, repo, repoDID, rev, useLocalGit, loadRemoteRefs)
		if err != nil {
			return nil, err
		}
		resolved = append(resolved, commit)
	}
	return resolved, nil
}

func (s *Service) resolveSinglePipelineRevision(ctx context.Context, target Target, repo *tangled.Repo, repoDID, rev string, useLocalGit bool, loadRemoteRefs func() (*knot.GitRefs, error)) (string, error) {
	if lower := strings.ToLower(rev); isHexCommit(lower) {
		return lower, nil
	}
	if useLocalGit {
		return s.resolveLocalOrRemoteRevision(ctx, target, repo, repoDID, rev, loadRemoteRefs)
	}
	return s.resolveRemoteRevision(ctx, target, repo, repoDID, rev, loadRemoteRefs)
}

func (s *Service) resolveLocalOrRemoteRevision(ctx context.Context, target Target, repo *tangled.Repo, repoDID, rev string, loadRemoteRefs func() (*knot.GitRefs, error)) (string, error) {
	commit, localErr := s.git.ResolveCommit(ctx, "", rev)
	if localErr == nil {
		return normalizeResolvedCommit(rev, commit)
	}
	refs, refsErr := loadRemoteRefs()
	if refsErr != nil {
		return "", fmt.Errorf("resolve revision %q locally (%w) or remotely for %s: %w", rev, localErr, target.String(), refsErr)
	}
	remoteCommit, found, lookupErr := s.resolveRemoteGitRevisionCommit(ctx, target, repo, repoDID, refs, rev)
	if lookupErr != nil {
		return "", lookupErr
	}
	if found {
		return normalizeResolvedCommit(rev, remoteCommit)
	}
	return "", fmt.Errorf("resolve revision %q: %w", rev, localErr)
}

func (s *Service) resolveRemoteRevision(ctx context.Context, target Target, repo *tangled.Repo, repoDID, rev string, loadRemoteRefs func() (*knot.GitRefs, error)) (string, error) {
	refs, refsErr := loadRemoteRefs()
	if refsErr != nil {
		return "", fmt.Errorf("resolve revision %q for %s: %w", rev, target.String(), refsErr)
	}
	remoteCommit, found, lookupErr := s.resolveRemoteGitRevisionCommit(ctx, target, repo, repoDID, refs, rev)
	if lookupErr != nil {
		return "", lookupErr
	}
	if !found {
		return "", fmt.Errorf("revision %q not found in remote refs for %s (pass a full commit SHA or run inside a checkout)", rev, target.String())
	}
	return normalizeResolvedCommit(rev, remoteCommit)
}

type remoteGitRefMatch struct {
	oid     string
	fullRef string
	isTag   bool
}

func (s *Service) resolveRemoteGitRevisionCommit(ctx context.Context, target Target, repo *tangled.Repo, repoDID string, refs *knot.GitRefs, rev string) (string, bool, error) {
	match, found, err := lookupRemoteGitRef(refs, rev, target)
	if err != nil || !found {
		return "", found, err
	}
	if !match.isTag {
		return match.oid, true, nil
	}
	peeled, err := s.peelRemoteTag(ctx, target, repo, repoDID, rev, match.fullRef)
	if err != nil {
		return "", false, err
	}
	return peeled, true, nil
}

func (s *Service) peelRemoteTag(ctx context.Context, target Target, repo *tangled.Repo, repoDID, rev, fullRef string) (string, error) {
	if s.readVia == "knot" {
		reader, err := s.knotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "org.tangled.git.listCommits")
		if err != nil {
			return "", fmt.Errorf("resolve tag %q to a commit for %s: %w", rev, target.String(), err)
		}
		list, err := reader.ListCommits(ctx, repoDID, fullRef, "", 1)
		if err != nil {
			return "", fmt.Errorf("resolve tag %q to a commit for %s: %w", rev, target.String(), err)
		}
		if list == nil || len(list.Commits) == 0 || list.Commits[0].EffectiveOID() == "" {
			return "", fmt.Errorf("tag %q in %s did not resolve to a commit", rev, target.String())
		}
		return list.Commits[0].EffectiveOID(), nil
	}
	commit, err := s.appview.GetRef(ctx, repoDID, fullRef)
	if err != nil {
		return "", fmt.Errorf("resolve tag %q to a commit for %s: %w", rev, target.String(), err)
	}
	return commit, nil
}

func lookupRemoteGitRef(refs *knot.GitRefs, rev string, target Target) (remoteGitRefMatch, bool, error) {
	if refs == nil {
		return remoteGitRefMatch{}, false, nil
	}
	if rev == "HEAD" {
		if refs.DefaultBranch == "" {
			return remoteGitRefMatch{}, false, fmt.Errorf("revision %q could not be resolved for %s: repository has no default branch", rev, target.String())
		}
		hash, ok := refs.BranchHash(refs.DefaultBranch)
		if !ok {
			return remoteGitRefMatch{}, false, fmt.Errorf("revision %q could not be resolved for %s: default branch %q has no commits", rev, target.String(), refs.DefaultBranch)
		}
		return remoteGitRefMatch{oid: hash, fullRef: "refs/heads/" + refs.DefaultBranch}, true, nil
	}
	if strings.HasPrefix(rev, "refs/") {
		hash, ok := refs.Refs[rev]
		if !ok || hash == "" {
			return remoteGitRefMatch{}, false, nil
		}
		return remoteGitRefMatch{oid: hash, fullRef: rev, isTag: strings.HasPrefix(rev, "refs/tags/")}, true, nil
	}
	branchHash, hasBranch := refs.BranchHash(rev)
	tagRef := "refs/tags/" + rev
	tagHash, hasTag := refs.Refs[tagRef]
	hasTag = hasTag && tagHash != ""
	if hasBranch && hasTag {
		return remoteGitRefMatch{}, false, fmt.Errorf("revision %q is ambiguous in %s (matches both refs/heads/%s and refs/tags/%s); pass the full ref name", rev, target.String(), rev, rev)
	}
	if hasBranch {
		return remoteGitRefMatch{oid: branchHash, fullRef: "refs/heads/" + rev}, true, nil
	}
	if hasTag {
		return remoteGitRefMatch{oid: tagHash, fullRef: tagRef, isTag: true}, true, nil
	}
	return remoteGitRefMatch{}, false, nil
}

func normalizeResolvedCommit(rev, raw string) (string, error) {
	commit := strings.ToLower(strings.TrimSpace(raw))
	if !isHexCommit(commit) {
		return "", fmt.Errorf("revision %q resolved to invalid commit SHA %q", rev, raw)
	}
	return commit, nil
}

func appendUniqueCommits(base, extra []string) []string {
	seen := make(map[string]bool, len(base)+len(extra))
	merged := make([]string, 0, len(base)+len(extra))
	for _, commit := range base {
		if !seen[commit] {
			seen[commit] = true
			merged = append(merged, commit)
		}
	}
	for _, commit := range extra {
		if !seen[commit] {
			seen[commit] = true
			merged = append(merged, commit)
		}
	}
	return merged
}

func isHexCommit(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for i := range len(value) {
		ch := value[i]
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
			return false
		}
	}
	return true
}
