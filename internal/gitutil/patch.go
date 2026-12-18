package gitutil

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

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
