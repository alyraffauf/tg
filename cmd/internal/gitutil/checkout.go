package gitutil

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// CheckoutPatchParams configures a local branch reconstructed from a patch.
type CheckoutPatchParams struct {
	RepoDir      string
	Branch       string
	TargetBranch string
	Patch        []byte
	Force        bool
	AuthHost     string // verified Knot host for ephemeral HTTPS fetch auth
	AuthToken    string // ephemeral Bearer token for HTTPS fetch; never persisted
}

// CheckoutPatch creates a branch at the current target branch and applies a
// pull request patch series to it.
func (c *Client) CheckoutPatch(ctx context.Context, params CheckoutPatchParams) error {
	repo, found, err := discoverRepo(params.RepoDir)
	if err != nil {
		return fmt.Errorf("discover repository: %w", err)
	}
	if found && repo.Kind == RepoKindJJ {
		if _, statErr := os.Stat(filepath.Join(repo.Root, ".git")); statErr != nil {
			return errors.New("pull request checkout requires a Git working tree or colocated jj repository")
		}
	}
	if err := c.requireCleanWorktree(ctx, params.RepoDir); err != nil {
		return err
	}
	if err := c.validateBranch(ctx, params.RepoDir, params.Branch); err != nil {
		return fmt.Errorf("invalid checkout branch %q: %w", params.Branch, err)
	}
	if err := c.validateBranch(ctx, params.RepoDir, params.TargetBranch); err != nil {
		return fmt.Errorf("invalid target branch %q: %w", params.TargetBranch, err)
	}

	targetRef := "refs/remotes/origin/" + params.TargetBranch
	refspec := "+refs/heads/" + params.TargetBranch + ":" + targetRef
	var fetchErr error
	if params.AuthToken != "" && params.AuthHost != "" {
		fetchErr = c.runInWithEnv(ctx, params.RepoDir, httpsBearerEnv(params.AuthHost, params.AuthToken), "git", "fetch", "origin", refspec)
	} else {
		fetchErr = c.gitCommand(ctx, params.RepoDir, "fetch", "origin", refspec)
	}
	if fetchErr != nil {
		return fmt.Errorf("fetch target branch %q: %w", params.TargetBranch, fetchErr)
	}

	switchFlag := "-c"
	if params.Force {
		switchFlag = "-C"
	}
	if err := c.gitCommand(ctx, params.RepoDir, "switch", switchFlag, params.Branch, targetRef); err != nil {
		return fmt.Errorf("check out branch %q: %w", params.Branch, err)
	}
	if err := c.applyPatch(ctx, params.RepoDir, params.Patch); err != nil {
		return fmt.Errorf("apply pull request patch; resolve conflicts with git am --continue or undo with git am --abort: %w", err)
	}
	return nil
}

func CheckoutPatch(ctx context.Context, params CheckoutPatchParams) error {
	return defaultClient.CheckoutPatch(ctx, params)
}

func (c *Client) validateBranch(ctx context.Context, repoDir, branch string) error {
	_, err := c.gitOutput(ctx, repoDir, "check-ref-format", "--branch", branch)
	return err
}

func (c *Client) requireCleanWorktree(ctx context.Context, repoDir string) error {
	status, err := c.gitOutput(ctx, repoDir, "status", "--porcelain")
	if err != nil {
		return fmt.Errorf("inspect worktree: %w", err)
	}
	if len(bytes.TrimSpace(status)) != 0 {
		return errors.New("worktree has uncommitted changes")
	}
	return nil
}

func (c *Client) applyPatch(ctx context.Context, repoDir string, patch []byte) error {
	if err := c.execCommand(ctx, repoDir, nil, bytes.NewReader(patch), "git", "am", "--3way"); err != nil {
		return fmt.Errorf("git am --3way: %w", err)
	}
	return nil
}

// GeneratePatch returns a gzipped git format-patch series for commits in head
// that are not in base. The base commit must be an ancestor of head so the
// result can be applied onto the target branch with git am.
func (c *Client) GeneratePatch(ctx context.Context, repoDir, base, head string) ([]byte, error) {
	discovered, found, err := discoverRepo(repoDir)
	if err != nil {
		return nil, fmt.Errorf("discover repository in %q: %w", repoDir, err)
	}
	var repo *LocalRepo
	if found {
		repo = &discovered
	}
	baseRevision, err := c.resolveRevisionForRepo(ctx, repo, repoDir, base)
	if err != nil {
		return nil, fmt.Errorf("resolve base %q: %w", base, err)
	}
	headRevision, err := c.resolveRevisionForRepo(ctx, repo, repoDir, head)
	if err != nil {
		return nil, fmt.Errorf("resolve head %q: %w", head, err)
	}

	if err = c.gitCommandForRepo(ctx, repo, repoDir, "merge-base", "--is-ancestor", baseRevision, headRevision); err != nil {
		return nil, fmt.Errorf("base %q is not an ancestor of head %q", base, head)
	}
	commitCount, err := c.gitOutputForRepoDir(ctx, repo, repoDir, "rev-list", "--count", baseRevision+".."+headRevision)
	if err != nil {
		return nil, fmt.Errorf("count commits from %q to %q: %w", base, head, err)
	}
	count, err := strconv.Atoi(strings.TrimSpace(string(commitCount)))
	if err != nil {
		return nil, fmt.Errorf("parse commit count from %q to %q: %w", base, head, err)
	}
	if count == 0 {
		return nil, fmt.Errorf("no commits between base %q and head %q", base, head)
	}

	patch, err := c.gitOutputForRepoDir(ctx, repo, repoDir, "format-patch", "--stdout", "--binary", "--full-index", baseRevision+".."+headRevision)
	if err != nil {
		return nil, fmt.Errorf("create patch from %q to %q: %w", base, head, err)
	}
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write(patch); err != nil {
		return nil, fmt.Errorf("compress patch: %w", err)
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("finish patch compression: %w", err)
	}
	return compressed.Bytes(), nil
}

func GeneratePatch(ctx context.Context, repoDir, base, head string) ([]byte, error) {
	return defaultClient.GeneratePatch(ctx, repoDir, base, head)
}

func (c *Client) resolveRevisionForRepo(ctx context.Context, repo *LocalRepo, repoDir, revision string) (string, error) {
	if repo != nil && repo.Kind == RepoKindJJ {
		if commit, err := c.resolveJJCommit(ctx, repo, revision); err == nil {
			return commit, nil
		}
		remoteRevision := "origin/" + revision
		if commit, err := c.resolveJJCommit(ctx, repo, remoteRevision); err == nil {
			return commit, nil
		}
		return "", errors.New("commit does not exist locally or at origin")
	}
	if _, err := c.gitOutputForRepoDir(ctx, repo, repoDir, "rev-parse", "--verify", revision+"^{commit}"); err == nil {
		return revision, nil
	}

	remoteRevision := "origin/" + revision
	if _, err := c.gitOutputForRepoDir(ctx, repo, repoDir, "rev-parse", "--verify", remoteRevision+"^{commit}"); err == nil {
		return remoteRevision, nil
	}
	return "", errors.New("commit does not exist locally or at origin")
}

func (c *Client) gitCommand(ctx context.Context, repoDir string, args ...string) error {
	return c.gitCommandForRepo(ctx, nil, repoDir, args...)
}

func (c *Client) gitCommandForRepo(ctx context.Context, repo *LocalRepo, repoDir string, args ...string) error {
	fullArgs := gitArgsForRepo(repo, args...)
	if err := c.execCommand(ctx, gitDirForRepo(repo, repoDir), nil, nil, "git", fullArgs...); err != nil {
		return fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

func (c *Client) gitOutput(ctx context.Context, repoDir string, args ...string) ([]byte, error) {
	return c.gitOutputForRepoDir(ctx, nil, repoDir, args...)
}

func (c *Client) gitOutputForRepo(ctx context.Context, repo *LocalRepo, args ...string) ([]byte, error) {
	return c.gitOutputForRepoDir(ctx, repo, "", args...)
}

func (c *Client) gitOutputForRepoDir(ctx context.Context, repo *LocalRepo, repoDir string, args ...string) ([]byte, error) {
	start := time.Now()
	fullArgs := gitArgsForRepo(repo, args...)
	dir := gitDirForRepo(repo, repoDir)
	cmd := exec.CommandContext(ctx, "git", fullArgs...) //nolint:gosec // executes git subprocess with controlled arguments
	cmd.Dir = dir
	var output bytes.Buffer
	cmd.Stdout = &output
	var captured *boundedBuffer
	if c != nil && c.Quiet {
		captured = &boundedBuffer{limit: maxQuietStderrBytes}
		cmd.Stderr = captured
	} else {
		_, cmd.Stderr = c.writers()
	}
	err := cmd.Run()
	if err != nil && captured != nil {
		if detail := formatQuietStderr(captured.Bytes()); detail != "" {
			err = fmt.Errorf("%w: %s", err, detail)
		}
	}
	c.logRun(ctx, dir, "git", fullArgs, start, err)
	if err != nil {
		return nil, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return output.Bytes(), nil
}
