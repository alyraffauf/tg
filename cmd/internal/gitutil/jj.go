package gitutil

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// RepoKind identifies the local version control system of a checkout.
type RepoKind string

const (
	// RepoKindGit identifies a standard Git repository checkout.
	RepoKindGit RepoKind = "git"
	// RepoKindJJ identifies a Jujutsu (jj) workspace, colocated or internal.
	RepoKindJJ RepoKind = "jj"
)

// LocalRepo describes a discovered Git or Jujutsu repository rooted at Root.
type LocalRepo struct {
	Kind   RepoKind
	Root   string
	GitDir string
}

// RepoKind returns the local repository kind discovered from dir (or CWD when
// dir is empty), or an empty RepoKind when outside a Git or jj checkout.
func (c *Client) RepoKind(_ context.Context, dir string) (RepoKind, error) {
	dir = c.workingDir(dir)
	repo, found, err := discoverRepo(dir)
	if err != nil || !found {
		return "", err
	}
	return repo.Kind, nil
}

// discoverRepo walks upward from dir (or CWD if dir is empty) looking for a
// .jj directory or a .git directory/file. When both exist at the same level
// (a colocated jj workspace), jj takes precedence. A nearer .git wins over an
// outer .jj, and a nearer .jj wins over an outer .git.
func discoverRepo(dir string) (LocalRepo, bool, error) {
	start := dir
	if start == "" {
		var err error
		start, err = os.Getwd()
		if err != nil {
			return LocalRepo{}, false, fmt.Errorf("get working directory: %w", err)
		}
	}
	abs, err := filepath.Abs(start)
	if err != nil {
		return LocalRepo{}, false, fmt.Errorf("resolve directory %q: %w", start, err)
	}

	for cur := abs; ; cur = filepath.Dir(cur) {
		jjPath := filepath.Join(cur, ".jj")
		if info, statErr := os.Stat(jjPath); statErr == nil && info.IsDir() {
			gitDir, resolveErr := resolveJJGitDir(cur)
			if resolveErr != nil {
				return LocalRepo{}, false, fmt.Errorf("resolve jj backing git store in %q: %w", cur, resolveErr)
			}
			return LocalRepo{Kind: RepoKindJJ, Root: cur, GitDir: gitDir}, true, nil
		}
		gitPath := filepath.Join(cur, ".git")
		if _, statErr := os.Stat(gitPath); statErr == nil {
			return LocalRepo{Kind: RepoKindGit, Root: cur}, true, nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
	}
	return LocalRepo{}, false, nil
}

// resolveJJGitDir locates the backing Git directory for a jj workspace rooted
// at root. It supports primary workspaces (.jj/repo directory), secondary
// workspaces (.jj/repo pointer file relative to .jj), explicit git_target
// pointers (.jj/repo/store/git_target), internal Git stores
// (.jj/repo/store/git), and colocated .git directories or gitfiles.
func resolveJJGitDir(root string) (string, error) {
	jjDir := filepath.Join(root, ".jj")
	repoDir, err := resolveJJRepoDir(jjDir)
	if err != nil {
		return "", err
	}
	if repoDir != "" {
		gitDir, storeErr := resolveJJStoreGitDir(filepath.Join(repoDir, "store"))
		if storeErr != nil || gitDir != "" {
			return gitDir, storeErr
		}
	}
	colocatedGit := filepath.Join(root, ".git")
	if _, statErr := os.Stat(colocatedGit); statErr == nil {
		return resolveGitDirPath(colocatedGit)
	}
	return "", nil
}

func resolveJJStoreGitDir(storeDir string) (string, error) {
	gitTargetFile := filepath.Join(storeDir, "git_target")
	if info, statErr := os.Stat(gitTargetFile); statErr == nil {
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("unexpected non-regular file at %s", gitTargetFile)
		}
		raw, readErr := os.ReadFile(gitTargetFile) //nolint:gosec // reads workspace-local .jj/repo/store/git_target
		if readErr != nil {
			return "", fmt.Errorf("read %s: %w", gitTargetFile, readErr)
		}
		target := strings.TrimSpace(string(raw))
		if target != "" {
			if !filepath.IsAbs(target) {
				target = filepath.Join(storeDir, target)
			}
			return resolveGitDirPath(filepath.Clean(target))
		}
	}
	internalGit := filepath.Join(storeDir, "git")
	if info, statErr := os.Stat(internalGit); statErr == nil && info.IsDir() {
		return internalGit, nil
	}
	return "", nil
}

func resolveJJRepoDir(jjDir string) (string, error) {
	repoPath := filepath.Join(jjDir, "repo")
	info, err := os.Stat(repoPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	if info.IsDir() {
		return repoPath, nil
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("unexpected non-regular file at %s", repoPath)
	}
	raw, err := os.ReadFile(repoPath) //nolint:gosec // reads workspace-local .jj/repo pointer file
	if err != nil {
		return "", fmt.Errorf("read %s: %w", repoPath, err)
	}
	target := strings.TrimSpace(string(raw))
	if target == "" {
		return "", nil
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(jjDir, target)
	}
	return filepath.Clean(target), nil
}

// resolveGitDirPath returns path directly when it is a Git directory, or
// resolves the gitdir: target when path is a Git worktree/submodule file.
func resolveGitDirPath(path string) (string, error) {
	info, err := os.Stat(path) //nolint:gosec // resolves local .git/.jj workspace pointer files
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	if info.IsDir() {
		return path, nil
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("unexpected non-regular gitdir file at %s", path)
	}
	raw, err := os.ReadFile(path) //nolint:gosec // reads workspace-local .git gitdir pointer file
	if err != nil {
		return "", fmt.Errorf("read gitdir file %s: %w", path, err)
	}
	line := strings.TrimSpace(string(raw))
	target, ok := strings.CutPrefix(line, "gitdir:")
	if !ok {
		return path, nil
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return "", fmt.Errorf("empty gitdir pointer in %s", path)
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	return filepath.Clean(target), nil
}

func gitArgsForRepo(repo *LocalRepo, args ...string) []string {
	if repo != nil && repo.Kind == RepoKindJJ && repo.GitDir != "" {
		return append([]string{"--git-dir", repo.GitDir}, args...)
	}
	return args
}

func gitDirForRepo(repo *LocalRepo, fallbackDir string) string {
	if repo != nil && repo.Kind == RepoKindJJ && repo.Root != "" {
		return repo.Root
	}
	return fallbackDir
}

func (c *Client) jjOutput(ctx context.Context, root string, args ...string) ([]byte, error) {
	fullArgs := append([]string{"--repository", root, "--no-pager", "--color=never", "--ignore-working-copy"}, args...)
	cmd := exec.CommandContext(ctx, "jj", fullArgs...) //nolint:gosec // executes jj subprocess with controlled arguments
	cmd.Dir = root
	var output bytes.Buffer
	cmd.Stdout = &output
	_, stderr := c.writers()
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, errors.New("jj repository detected, but jj is not installed or not in PATH")
		}
		return nil, fmt.Errorf("jj %s: %w", strings.Join(args, " "), err)
	}
	return output.Bytes(), nil
}

type jjBookmark struct {
	Name       string
	Remote     string
	CommitID   string
	Conflicted bool
}

const jjBookmarkListTemplate = `name ++ "\t" ++ if(remote, remote, "") ++ "\t" ++ if(conflict, "CONFLICT", if(present, normal_target.commit_id(), "")) ++ "\n"`

func (c *Client) jjBookmarks(ctx context.Context, repo *LocalRepo) ([]jjBookmark, error) {
	out, err := c.jjOutput(ctx, repo.Root, "bookmark", "list", "--all-remotes", "-T", jjBookmarkListTemplate)
	if err != nil {
		return nil, err
	}
	var bookmarks []jjBookmark
	for line := range strings.SplitSeq(string(out), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		name := strings.TrimSpace(parts[0])
		remote := strings.TrimSpace(parts[1])
		target := strings.TrimSpace(parts[2])
		if name == "" || remote == "git" {
			continue
		}
		if target == "CONFLICT" {
			bookmarks = append(bookmarks, jjBookmark{Name: name, Remote: remote, Conflicted: true})
			continue
		}
		if target == "" {
			continue
		}
		bookmarks = append(bookmarks, jjBookmark{Name: name, Remote: remote, CommitID: target})
	}
	return bookmarks, nil
}

func (c *Client) jjLocalBookmarkTip(ctx context.Context, repo *LocalRepo, name string) (commitID string, found bool, err error) {
	bookmarks, err := c.jjBookmarks(ctx, repo)
	if err != nil {
		return "", false, err
	}
	for _, b := range bookmarks {
		if b.Remote != "" || b.Name != name {
			continue
		}
		if b.Conflicted {
			return "", true, fmt.Errorf("bookmark %q is conflicted", name)
		}
		return b.CommitID, true, nil
	}
	return "", false, nil
}

func (c *Client) jjRemoteBookmarkTip(ctx context.Context, repo *LocalRepo, name, remote string) (commitID string, found bool, err error) {
	bookmarks, err := c.jjBookmarks(ctx, repo)
	if err != nil {
		return "", false, err
	}
	for _, b := range bookmarks {
		if b.Remote != remote || b.Name != name {
			continue
		}
		if b.Conflicted {
			return "", true, fmt.Errorf("remote bookmark %q@%s is conflicted", name, remote)
		}
		return b.CommitID, true, nil
	}
	return "", false, nil
}

// jjStackBookmarkGroups returns local bookmarks on @ and its ancestors above
// onto (stopping at commit OID onto when onto is a full hex OID, or at local
// or remote bookmarks named onto otherwise), grouped by commit with the commit
// nearest to @ first and bookmarks within each commit sorted alphabetically.
func (c *Client) jjStackBookmarkGroups(ctx context.Context, repo *LocalRepo, onto string) ([][]string, error) {
	revset := "::@ & bookmarks()"
	if onto != "" {
		if isHexOID(onto) {
			revset = fmt.Sprintf("(::@ ~ ::%s) & bookmarks()", onto)
		} else {
			quoted := quoteJJString(onto)
			revset = fmt.Sprintf("(::@ ~ ::(bookmarks(exact:%s) | remote_bookmarks(exact:%s))) & bookmarks()", quoted, quoted)
		}
	}
	out, err := c.jjOutput(ctx, repo.Root, "log", "--no-graph", "-r", revset, "-T", `local_bookmarks.map(|b| b.name()).join("\t") ++ "\n"`)
	if err != nil {
		return nil, err
	}
	var groups [][]string
	seen := make(map[string]bool)
	for line := range strings.SplitSeq(string(out), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		var group []string
		for name := range strings.SplitSeq(line, "\t") {
			name = strings.TrimSpace(name)
			if name == "" || name == onto || seen[name] {
				continue
			}
			seen[name] = true
			group = append(group, name)
		}
		if len(group) > 0 {
			slices.Sort(group)
			groups = append(groups, group)
		}
	}
	return groups, nil
}

func (c *Client) jjStackBookmarks(ctx context.Context, repo *LocalRepo, onto string) ([]string, error) {
	groups, err := c.jjStackBookmarkGroups(ctx, repo, onto)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, group := range groups {
		names = append(names, group...)
	}
	return names, nil
}

func (c *Client) jjResolveLogCommit(ctx context.Context, repo *LocalRepo, revision string) (string, error) {
	rev := revision
	if rev == "HEAD" {
		rev = "@-"
	}
	out, err := c.jjOutput(ctx, repo.Root, "log", "--no-graph", "-r", rev, "-T", `commit_id ++ "\n"`)
	if err != nil {
		return "", err
	}
	var commits []string
	for line := range strings.SplitSeq(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			commits = append(commits, line)
		}
	}
	if len(commits) == 0 {
		return "", fmt.Errorf("revision %q matched no commits", revision)
	}
	if len(commits) > 1 {
		return "", fmt.Errorf("revision %q resolved to multiple commits", revision)
	}
	if !isHexOID(commits[0]) {
		return "", fmt.Errorf("jj returned invalid commit ID %q for revision %q", commits[0], revision)
	}
	return commits[0], nil
}

func (c *Client) jjRemotes(ctx context.Context, repo *LocalRepo) ([]string, map[string][]string, error) {
	out, err := c.jjOutput(ctx, repo.Root, "git", "remote", "list")
	if err != nil {
		return nil, nil, err
	}
	var names []string
	urlsByRemote := make(map[string][]string)
	for line := range strings.SplitSeq(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, rawURL, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		rawURL = strings.TrimSpace(rawURL)
		if name == "" || rawURL == "" {
			continue
		}
		if _, exists := urlsByRemote[name]; !exists {
			names = append(names, name)
		}
		urlsByRemote[name] = append(urlsByRemote[name], rawURL)
	}
	return names, urlsByRemote, nil
}

func quoteJJString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func isHexOID(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for i := range len(value) {
		ch := value[i]
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') && (ch < 'A' || ch > 'F') {
			return false
		}
	}
	return true
}

// splitJJRemoteBookmark splits "<bookmark>@<remote>" into bookmark and remote
// when the syntax represents a remote bookmark rather than a jj working-copy
// expression like "@", "@-", or "@+".
func splitJJRemoteBookmark(value string) (bookmark, remote string, ok bool) {
	idx := strings.LastIndex(value, "@")
	if idx <= 0 || idx == len(value)-1 {
		return "", "", false
	}
	bookmark = value[:idx]
	remote = value[idx+1:]
	if strings.Trim(remote, "-+") == "" {
		return "", "", false
	}
	return bookmark, remote, true
}
