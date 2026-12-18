package gitutil

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
)

// PullBase separates the immutable revision used to generate a patch from the
// canonical target branch stored in a pull request record.
type PullBase struct {
	Revision string
	Branch   string
}

// CurrentBranch returns the checked-out Git branch or nearest unambiguous jj
// bookmark at dir; errors if HEAD is detached or no bookmark is found.
func (c *Client) CurrentBranch(ctx context.Context, dir string) (string, error) {
	dir = c.workingDir(dir)
	repo, found, err := discoverRepo(dir)
	if err != nil {
		return "", fmt.Errorf("discover repository in %q: %w", dir, err)
	}
	if found && repo.Kind == RepoKindJJ {
		return c.currentJJBookmark(ctx, &repo)
	}

	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--abbrev-ref", "HEAD")
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	_, stderr := c.writers()
	cmd.Stderr = stderr
	if runErr := cmd.Run(); runErr != nil {
		return "", fmt.Errorf("get current branch in %q: %w", dir, runErr)
	}
	branch := strings.TrimSpace(out.String())
	if branch == "" || branch == "HEAD" {
		return "", fmt.Errorf("no current branch (detached HEAD) in %q", dir)
	}
	return branch, nil
}

func (c *Client) currentJJBookmark(ctx context.Context, repo *LocalRepo) (string, error) {
	groups, err := c.jjStackBookmarkGroups(ctx, repo, "")
	if err != nil {
		return "", fmt.Errorf("get current jj bookmark in %q: %w", repo.Root, err)
	}
	if len(groups) == 0 {
		return "", fmt.Errorf("no jj bookmark found on @ or its ancestors in %q", repo.Root)
	}
	if len(groups[0]) > 1 {
		return "", fmt.Errorf("multiple jj bookmarks on the nearest bookmarked commit (%s) in %q", strings.Join(groups[0], ", "), repo.Root)
	}
	return groups[0][0], nil
}

// CandidateBranches returns candidate source branches or bookmarks for dir.
// In a Git checkout this is the checked-out branch (or empty if HEAD is
// detached). In a jj workspace this is the local bookmarks on @ or its
// ancestors above onto (stopping at local or remote onto), nearest first.
func (c *Client) CandidateBranches(ctx context.Context, dir, onto string) ([]string, error) {
	dir = c.workingDir(dir)
	repo, found, err := discoverRepo(dir)
	if err != nil {
		return nil, fmt.Errorf("discover repository in %q: %w", dir, err)
	}
	if found && repo.Kind == RepoKindJJ {
		return c.jjStackBookmarks(ctx, &repo, onto)
	}

	cmd := exec.CommandContext(ctx, "git", "symbolic-ref", "--quiet", "--short", "HEAD")
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	_, stderr := c.writers()
	cmd.Stderr = stderr
	if runErr := cmd.Run(); runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) && exitErr.ExitCode() == 1 {
			return nil, nil
		}
		return nil, fmt.Errorf("get current branch in %q: %w", dir, runErr)
	}
	branch := strings.TrimSpace(out.String())
	if branch == "" {
		return nil, nil
	}
	return []string{branch}, nil
}

// ResolveCommit resolves revision to its full commit SHA.
func (c *Client) ResolveCommit(ctx context.Context, dir, revision string) (string, error) {
	if strings.TrimSpace(revision) == "" || strings.HasPrefix(revision, "-") {
		return "", fmt.Errorf("invalid revision %q", revision)
	}
	dir = c.workingDir(dir)
	repo, found, err := discoverRepo(dir)
	if err != nil {
		return "", fmt.Errorf("discover repository in %q: %w", dir, err)
	}
	if found && repo.Kind == RepoKindJJ {
		return c.resolveJJCommit(ctx, &repo, revision)
	}

	commit, err := c.gitOutput(ctx, dir, "rev-parse", "--verify", "--quiet", "--end-of-options", revision+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("resolve commit %q in %q: %w", revision, dir, err)
	}
	return strings.TrimSpace(string(commit)), nil
}

func (c *Client) resolveJJCommit(ctx context.Context, repo *LocalRepo, revision string) (string, error) {
	if isHexOID(revision) && repo.GitDir != "" {
		if commit, ok := c.gitRevParseCommit(ctx, repo, revision); ok {
			return commit, nil
		}
	}
	if name, ok := strings.CutPrefix(revision, "refs/heads/"); ok {
		return c.resolveJJHeadRefCommit(ctx, repo, revision, name)
	}
	if shortRef, ok := strings.CutPrefix(revision, "refs/remotes/"); ok {
		return c.resolveJJRemoteRefCommit(ctx, repo, revision, shortRef)
	}
	if commit, handled, err := c.resolveJJBookmarkCommit(ctx, repo, revision); handled {
		return commit, err
	}
	commit, logErr := c.jjResolveLogCommit(ctx, repo, revision)
	if logErr == nil {
		return commit, nil
	}
	if repo.GitDir != "" && revision != "HEAD" {
		if fallback, ok := c.gitRevParseCommit(ctx, repo, revision); ok {
			return fallback, nil
		}
	}
	return "", fmt.Errorf("resolve commit %q in %q: %w", revision, repo.Root, logErr)
}

func (c *Client) gitRevParseCommit(ctx context.Context, repo *LocalRepo, revision string) (string, bool) {
	if repo.GitDir == "" {
		return "", false
	}
	out, err := c.gitOutputForRepo(ctx, repo, "rev-parse", "--verify", "--end-of-options", revision+"^{commit}")
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(out)), true
}

func (c *Client) resolveJJHeadRefCommit(ctx context.Context, repo *LocalRepo, revision, name string) (string, error) {
	commit, found, err := c.jjLocalBookmarkTip(ctx, repo, name)
	if found {
		return commit, err
	}
	if fallback, ok := c.gitRevParseCommit(ctx, repo, revision); ok {
		return fallback, nil
	}
	if err != nil {
		return "", fmt.Errorf("resolve commit %q in %q: %w", revision, repo.Root, err)
	}
	return "", fmt.Errorf("resolve commit %q in %q: bookmark %q not found", revision, repo.Root, name)
}

func (c *Client) resolveJJRemoteRefCommit(ctx context.Context, repo *LocalRepo, revision, shortRef string) (string, error) {
	if fallback, ok := c.gitRevParseCommit(ctx, repo, revision); ok {
		return fallback, nil
	}
	remote, branch, err := c.splitRemoteBranchForRepo(ctx, repo, shortRef)
	if err == nil && remote != "" {
		commit, found, bmErr := c.jjRemoteBookmarkTip(ctx, repo, branch, remote)
		if found {
			return commit, bmErr
		}
	}
	return "", fmt.Errorf("resolve commit %q in %q: remote bookmark not found", revision, repo.Root)
}

func (c *Client) resolveJJBookmarkCommit(ctx context.Context, repo *LocalRepo, revision string) (commit string, handled bool, err error) {
	if revision == "HEAD" || strings.HasPrefix(revision, "@") {
		return "", false, nil
	}
	commit, found, err := c.jjLocalBookmarkTip(ctx, repo, revision)
	if found {
		return commit, true, err
	}
	if bm, rem, ok := splitJJRemoteBookmark(revision); ok {
		rCommit, rFound, rErr := c.jjRemoteBookmarkTip(ctx, repo, bm, rem)
		if rFound {
			return rCommit, true, rErr
		}
	}
	return "", false, nil
}

// ResolvePullBase resolves a local branch/bookmark or configured
// remote-tracking branch/bookmark to the commit used for patch generation and
// the target branch name.
func (c *Client) ResolvePullBase(ctx context.Context, dir, value string) (PullBase, error) {
	dir = c.workingDir(dir)
	repo, found, err := discoverRepo(dir)
	if err != nil {
		return PullBase{}, fmt.Errorf("discover repository in %q: %w", dir, err)
	}
	if found && repo.Kind == RepoKindJJ {
		return c.resolveJJPullBase(ctx, &repo, value)
	}
	return c.resolveGitPullBase(ctx, dir, value)
}

func (c *Client) resolveGitPullBase(ctx context.Context, dir, value string) (PullBase, error) {
	output, err := c.gitOutput(ctx, dir, "rev-parse", "--symbolic-full-name", "--verify", value)
	ref := strings.TrimSpace(string(output))
	if err != nil || ref == "" {
		return PullBase{}, fmt.Errorf("base %q is not an unambiguous local branch or configured remote-tracking branch", value)
	}

	branch, err := c.gitPullBaseBranch(ctx, dir, value, ref)
	if err != nil {
		return PullBase{}, err
	}
	revision, err := c.ResolveCommit(ctx, dir, ref)
	if err != nil {
		return PullBase{}, err
	}
	return PullBase{Revision: revision, Branch: branch}, nil
}

func (c *Client) gitPullBaseBranch(ctx context.Context, dir, value, ref string) (string, error) {
	branch, local := strings.CutPrefix(ref, "refs/heads/")
	if local {
		if value != branch && value != ref {
			return "", fmt.Errorf("base %q is not an unambiguous local branch or configured remote-tracking branch", value)
		}
	} else {
		shortRef, remote := strings.CutPrefix(ref, "refs/remotes/")
		if !remote {
			return "", fmt.Errorf("base %q is not an unambiguous local branch or configured remote-tracking branch", value)
		}
		var err error
		branch, err = c.remoteBranch(ctx, dir, shortRef)
		if err != nil {
			return "", err
		}
		if branch == "" || (value != shortRef && value != ref) {
			return "", fmt.Errorf("base %q is not an unambiguous local branch or configured remote-tracking branch", value)
		}
	}
	if branch == "HEAD" {
		return "", fmt.Errorf("base %q resolves to reserved branch name HEAD", value)
	}
	return branch, nil
}

func jjAmbiguousBaseError(value string) error {
	return fmt.Errorf("base %q is not an unambiguous local bookmark or configured remote-tracking bookmark", value)
}

func (c *Client) resolveJJPullBase(ctx context.Context, repo *LocalRepo, value string) (PullBase, error) {
	if value == "" || value == "HEAD" || strings.HasPrefix(value, "@") {
		return PullBase{}, jjAmbiguousBaseError(value)
	}
	if name, ok := strings.CutPrefix(value, "refs/heads/"); ok {
		return c.resolveJJHeadBase(ctx, repo, value, name)
	}
	if shortRef, ok := strings.CutPrefix(value, "refs/remotes/"); ok {
		return c.resolveJJRemoteRefBase(ctx, repo, value, shortRef)
	}
	remotes, err := c.remoteNamesForRepo(ctx, repo)
	if err != nil {
		return PullBase{}, err
	}
	if branch, remote, ok := splitJJRemoteBookmark(value); ok && slices.Contains(remotes, remote) {
		return c.resolveJJExplicitRemoteBase(ctx, repo, value, branch, remote)
	}
	return c.resolveJJUnqualifiedBase(ctx, repo, remotes, value)
}

func (c *Client) resolveJJHeadBase(ctx context.Context, repo *LocalRepo, value, name string) (PullBase, error) {
	if name == "HEAD" {
		return PullBase{}, fmt.Errorf("base %q resolves to reserved branch name HEAD", value)
	}
	oid, found, err := c.jjLocalBookmarkOrGitRef(ctx, repo, name)
	if err != nil {
		return PullBase{}, err
	}
	if !found {
		return PullBase{}, jjAmbiguousBaseError(value)
	}
	return PullBase{Revision: oid, Branch: name}, nil
}

func (c *Client) resolveJJRemoteRefBase(ctx context.Context, repo *LocalRepo, value, shortRef string) (PullBase, error) {
	remote, branch, err := c.splitRemoteBranchForRepo(ctx, repo, shortRef)
	if err != nil {
		return PullBase{}, err
	}
	if remote == "" {
		return PullBase{}, jjAmbiguousBaseError(value)
	}
	return c.resolveJJExplicitRemoteBase(ctx, repo, value, branch, remote)
}

func (c *Client) resolveJJExplicitRemoteBase(ctx context.Context, repo *LocalRepo, value, branch, remote string) (PullBase, error) {
	if branch == "HEAD" {
		return PullBase{}, fmt.Errorf("base %q resolves to reserved branch name HEAD", value)
	}
	oid, found, err := c.jjRemoteBookmarkOrGitRef(ctx, repo, branch, remote)
	if err != nil {
		return PullBase{}, err
	}
	if !found {
		return PullBase{}, jjAmbiguousBaseError(value)
	}
	return PullBase{Revision: oid, Branch: branch}, nil
}

func (c *Client) resolveJJUnqualifiedBase(ctx context.Context, repo *LocalRepo, remotes []string, value string) (PullBase, error) {
	localOID, localFound, err := c.jjLocalBookmarkOrGitRef(ctx, repo, value)
	if err != nil {
		return PullBase{}, err
	}
	remoteOID, remoteBranchName, remoteFound, err := c.lookupJJRemoteSlashBase(ctx, repo, remotes, value)
	if err != nil {
		return PullBase{}, err
	}
	if localFound && remoteFound {
		return PullBase{}, jjAmbiguousBaseError(value)
	}
	if localFound {
		return PullBase{Revision: localOID, Branch: value}, nil
	}
	if !remoteFound {
		return PullBase{}, jjAmbiguousBaseError(value)
	}
	if remoteBranchName == "HEAD" {
		return PullBase{}, fmt.Errorf("base %q resolves to reserved branch name HEAD", value)
	}
	return PullBase{Revision: remoteOID, Branch: remoteBranchName}, nil
}

func (c *Client) lookupJJRemoteSlashBase(ctx context.Context, repo *LocalRepo, remotes []string, value string) (oid, branch string, found bool, err error) {
	matchedRemote, matchedBranch, err := splitRemoteBranchFromList(remotes, value)
	if err != nil || matchedRemote == "" {
		return "", "", false, err
	}
	oid, found, err = c.jjRemoteBookmarkOrGitRef(ctx, repo, matchedBranch, matchedRemote)
	if err != nil || !found {
		return "", "", false, err
	}
	return oid, matchedBranch, true, nil
}

func (c *Client) jjLocalBookmarkOrGitRef(ctx context.Context, repo *LocalRepo, name string) (string, bool, error) {
	oid, found, err := c.jjLocalBookmarkTip(ctx, repo, name)
	if found {
		return oid, true, err
	}
	if fallback, ok := c.gitRevParseCommit(ctx, repo, "refs/heads/"+name); ok {
		return fallback, true, nil
	}
	return "", false, err
}

func (c *Client) jjRemoteBookmarkOrGitRef(ctx context.Context, repo *LocalRepo, branch, remote string) (string, bool, error) {
	oid, found, err := c.jjRemoteBookmarkTip(ctx, repo, branch, remote)
	if found {
		return oid, true, err
	}
	if fallback, ok := c.gitRevParseCommit(ctx, repo, "refs/remotes/"+remote+"/"+branch); ok {
		return fallback, true, nil
	}
	return "", false, err
}

func (c *Client) remoteNamesForRepo(ctx context.Context, repo *LocalRepo) ([]string, error) {
	if repo != nil && repo.Kind == RepoKindJJ {
		if repo.GitDir != "" {
			return c.gitLinesForRepo(ctx, repo, "remote")
		}
		remotes, _, err := c.jjRemotes(ctx, repo)
		return remotes, err
	}
	return c.gitLines(ctx, "remote")
}

func (c *Client) splitRemoteBranchForRepo(ctx context.Context, repo *LocalRepo, remoteAndBranch string) (remote, branch string, err error) {
	remotes, err := c.remoteNamesForRepo(ctx, repo)
	if err != nil {
		return "", "", fmt.Errorf("list Git remotes: %w", err)
	}
	return splitRemoteBranchFromList(remotes, remoteAndBranch)
}

func splitRemoteBranchFromList(remotes []string, remoteAndBranch string) (remote, branch string, err error) {
	for _, r := range remotes {
		candidate, found := strings.CutPrefix(remoteAndBranch, r+"/")
		if !found || candidate == "" {
			continue
		}
		if branch != "" {
			return "", "", fmt.Errorf("base %q matches multiple configured remotes", remoteAndBranch)
		}
		remote = r
		branch = candidate
	}
	return remote, branch, nil
}

// DefaultPullBase resolves origin's local default-branch reference.
func (c *Client) DefaultPullBase(ctx context.Context, dir string) (PullBase, error) {
	dir = c.workingDir(dir)
	repo, found, err := discoverRepo(dir)
	if err != nil {
		return PullBase{}, fmt.Errorf("discover repository in %q: %w", dir, err)
	}
	if found && repo.Kind == RepoKindJJ {
		return c.defaultJJPullBase(ctx, &repo)
	}

	output, err := c.gitOutput(ctx, dir, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD")
	if err != nil {
		return PullBase{}, fmt.Errorf("read origin default branch: %w", err)
	}
	ref := strings.TrimSpace(string(output))
	branch, ok := strings.CutPrefix(ref, "refs/remotes/origin/")
	if !ok || branch == "" {
		return PullBase{}, fmt.Errorf("origin default branch reference is invalid: %q", ref)
	}
	revision, err := c.ResolveCommit(ctx, dir, ref)
	if err != nil {
		return PullBase{}, err
	}
	return PullBase{Revision: revision, Branch: branch}, nil
}

func (c *Client) defaultJJPullBase(ctx context.Context, repo *LocalRepo) (PullBase, error) {
	if repo.GitDir == "" {
		return PullBase{}, errors.New("read origin default branch: no backing Git store found in jj workspace")
	}
	output, err := c.gitOutputForRepo(ctx, repo, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD")
	if err != nil {
		return PullBase{}, fmt.Errorf("read origin default branch: %w", err)
	}
	ref := strings.TrimSpace(string(output))
	branch, ok := strings.CutPrefix(ref, "refs/remotes/origin/")
	if !ok || branch == "" {
		return PullBase{}, fmt.Errorf("origin default branch reference is invalid: %q", ref)
	}
	oid, resolved, err := c.jjRemoteBookmarkOrGitRef(ctx, repo, branch, "origin")
	if err != nil {
		return PullBase{}, err
	}
	if !resolved {
		return PullBase{}, fmt.Errorf("resolve origin default branch %q: commit not found", branch)
	}
	return PullBase{Revision: oid, Branch: branch}, nil
}

// remoteBranch returns the branch portion of remoteAndBranch when its prefix
// is exactly one configured remote name.
func (c *Client) remoteBranch(ctx context.Context, dir, remoteAndBranch string) (string, error) {
	output, err := c.gitOutput(ctx, dir, "remote")
	if err != nil {
		return "", fmt.Errorf("list Git remotes: %w", err)
	}
	_, branch, err := splitRemoteBranchFromList(strings.Fields(string(output)), remoteAndBranch)
	return branch, err
}

// MergeBase returns the common ancestor used for a commit-based pull request.
func (c *Client) MergeBase(ctx context.Context, dir, base, head string) (string, error) {
	dir = c.workingDir(dir)
	repo, found, err := discoverRepo(dir)
	if err != nil {
		return "", fmt.Errorf("discover repository in %q: %w", dir, err)
	}
	if found && repo.Kind == RepoKindJJ {
		return c.jjMergeBase(ctx, &repo, base, head)
	}

	data, err := c.gitOutput(ctx, dir, "merge-base", base, head)
	if err != nil {
		return "", fmt.Errorf("find pull request merge base: %w", err)
	}
	return strings.TrimSpace(string(data)), nil
}

func (c *Client) jjMergeBase(ctx context.Context, repo *LocalRepo, base, head string) (string, error) {
	if repo.GitDir != "" {
		data, err := c.gitOutputForRepo(ctx, repo, "merge-base", base, head)
		if err != nil {
			return "", fmt.Errorf("find pull request merge base: %w", err)
		}
		return strings.TrimSpace(string(data)), nil
	}
	revset := fmt.Sprintf("fork_point(%s | %s)", quoteJJString(base), quoteJJString(head))
	commit, err := c.jjResolveLogCommit(ctx, repo, revset)
	if err != nil {
		return "", fmt.Errorf("find pull request merge base: %w", err)
	}
	return commit, nil
}

// CommitMessage returns the raw commit message of revision.
func (c *Client) CommitMessage(ctx context.Context, dir, revision string) (string, error) {
	commit, err := c.ResolveCommit(ctx, dir, revision)
	if err != nil {
		return "", err
	}
	dir = c.workingDir(dir)
	repo, found, err := discoverRepo(dir)
	if err != nil {
		return "", fmt.Errorf("discover repository in %q: %w", dir, err)
	}
	var data []byte
	if found && repo.Kind == RepoKindJJ {
		if repo.GitDir != "" {
			data, err = c.gitOutputForRepo(ctx, &repo, "show", "-s", "--no-notes", "--no-show-signature", "--format=%B", commit)
		} else {
			data, err = c.jjOutput(ctx, repo.Root, "log", "--no-graph", "-r", quoteJJString(commit), "-T", "description")
		}
	} else {
		data, err = c.gitOutput(ctx, dir, "show", "-s", "--no-notes", "--no-show-signature", "--format=%B", commit)
	}
	if err != nil {
		return "", fmt.Errorf("read commit message for %q in %q: %w", revision, dir, err)
	}
	return strings.TrimSuffix(string(data), "\n"), nil
}
