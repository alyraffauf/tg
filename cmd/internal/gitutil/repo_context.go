package gitutil

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/knot"
)

// HostedGitHost is Tangled's hosted Git proxy.
const HostedGitHost = "tangled.org"

// defaultRemote is the conventional name of the primary git remote.
const defaultRemote = "origin"

// knotRemoteURL builds an SSH URL for a repository on knotHost. Tangled's
// default Knot serves SSH through tangled.org (knot1.tangled.sh is behind
// Cloudflare and does not accept SSH connections), for both public and private
// repositories. repoPath may be a handle/repo pair or a repository DID.
func knotRemoteURL(knotHost string, sshPort int, repoPath string) string {
	gitHost := knotHost
	if gitHost == "" || strings.EqualFold(gitHost, knot.DefaultKnot) {
		gitHost = HostedGitHost
	}
	if sshPort != 22 {
		return fmt.Sprintf("ssh://git@%s:%d/%s", gitHost, sshPort, repoPath)
	}
	return "git@" + gitHost + ":" + repoPath
}

type repositoryDIDRemote struct {
	Protocol string
	KnotHost string
	SSHPort  int
	RepoDID  string
	Direct   bool
}

func repositoryDIDRemoteURL(remote repositoryDIDRemote) (string, error) {
	if _, err := syntax.ParseDID(remote.RepoDID); err != nil {
		return "", fmt.Errorf("invalid repository DID %q: %w", remote.RepoDID, err)
	}
	switch remote.Protocol {
	case "ssh":
		return knotRemoteURL(remote.KnotHost, remote.SSHPort, remote.RepoDID), nil
	case "https":
		host := remote.KnotHost
		if host == "" || (!remote.Direct && strings.EqualFold(host, knot.DefaultKnot)) {
			host = HostedGitHost
		}
		return "https://" + host + "/" + remote.RepoDID, nil
	default:
		return "", fmt.Errorf("unsupported clone protocol %q", remote.Protocol)
	}
}

// RepoContext holds an untrusted repository candidate parsed from a git remote
// URL. KnotHost is empty for Tangled's hosted Git endpoint; otherwise callers
// must verify it against the repository record before trusting the candidate.
// PreferredRemote is populated when the candidate came from a checkout's
// persisted preferred Git remote (remote.<name>.tangled-resolved).
type RepoContext struct {
	KnotHost        string
	Handle          string
	Repo            string
	RepoDID         string
	PreferredRemote string
}

// DetectRepoCandidatesFromCWD scans the Git or jj remotes in the current
// directory for hosted Tangled URLs and untrusted custom-Knot SSH or HTTPS
// candidates. When a preferred remote is configured via
// remote.<name>.tangled-resolved, only that remote is used; otherwise the
// default remote is checked first.
func (c *Client) DetectRepoCandidatesFromCWD(ctx context.Context) ([]RepoContext, error) {
	repo, found, err := discoverRepo(c.Dir)
	if err != nil {
		return nil, fmt.Errorf("discover local repository: %w", err)
	}
	if found && repo.Kind == RepoKindJJ {
		return c.detectJJRepoCandidates(ctx, &repo)
	}

	remotes, err := c.gitLines(ctx, "remote")
	if err != nil {
		return nil, fmt.Errorf("list git remotes: %w", err)
	}
	preferred, _, err := c.readEffectivePreferredRemotes(ctx)
	if err != nil {
		return nil, err
	}
	resolveSSH, err := c.newSSHAliasResolver(ctx)
	if err != nil {
		return nil, err
	}
	if len(preferred) > 0 {
		return c.detectPreferredRepoCandidates(ctx, remotes, preferred, resolveSSH)
	}
	candidates, err := c.collectRemoteCandidates(ctx, nil, remotes, resolveSSH)
	if err != nil {
		return nil, err
	}
	urls, err := c.branchRemoteURLs(ctx, remotes)
	if err != nil {
		return nil, err
	}
	candidates = appendParsedCandidates(candidates, urls, resolveSSH)
	if len(candidates) == 0 {
		return nil, fmt.Errorf("no Tangled remote candidate found among %d remote(s) %q or the current branch's remote settings; pass the repository as handle/repo", len(remotes), remotes)
	}
	return candidates, nil
}

func (c *Client) detectPreferredRepoCandidates(ctx context.Context, remotes, preferred []string, resolveSSH func(*url.URL) string) ([]RepoContext, error) {
	return c.detectPreferredRepoCandidatesForRepo(ctx, nil, remotes, preferred, resolveSSH)
}

func (c *Client) detectPreferredRepoCandidatesForRepo(ctx context.Context, repo *LocalRepo, remotes, preferred []string, resolveSSH func(*url.URL) string) ([]RepoContext, error) {
	ordered := orderPreferredNames(preferred, remotes)
	var existing []string
	for _, name := range ordered {
		if slices.Contains(remotes, name) {
			existing = append(existing, name)
		}
	}
	if len(existing) == 0 {
		return nil, fmt.Errorf("preferred Git remote %q does not exist in this checkout; run \"tg repo set-default --unset\" or choose another remote with \"tg repo set-default <remote>\"", ordered[0])
	}
	var candidates []RepoContext
	for _, name := range existing {
		remoteURLs, urlErr := c.remoteURLsForRepo(ctx, repo, name)
		if urlErr != nil {
			return nil, fmt.Errorf("get URLs for remote %q: %w", name, urlErr)
		}
		for _, raw := range remoteURLs {
			if candidate, ok := parseRepoCandidate(raw, resolveSSH); ok {
				candidate.PreferredRemote = name
				candidates = append(candidates, *candidate)
			}
		}
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("preferred Git remote %q has no Tangled repository URL; run \"tg repo set-default --unset\" or choose another remote with \"tg repo set-default <remote>\"", existing[0])
	}
	return candidates, nil
}

// DetectPushRepoCandidates resolves the configured push destination for branch
// in dir following Git's push precedence (branch.<name>.pushRemote,
// remote.pushDefault, branch.<name>.remote, then origin) and parses its push
// URLs into deduplicated Tangled repository candidates. Unlike
// DetectRepoCandidatesFromCWD, this intentionally ignores
// remote.<name>.tangled-resolved so a preferred target remote (e.g. upstream)
// does not override the branch's push source repository (e.g. fork).
func (c *Client) DetectPushRepoCandidates(ctx context.Context, dir, branch string) ([]RepoContext, error) {
	dir = c.workingDir(dir)
	repo, found, err := discoverRepo(dir)
	if err != nil {
		return nil, fmt.Errorf("discover local repository in %q: %w", dir, err)
	}
	if found && repo.Kind == RepoKindJJ {
		return c.detectJJPushRepoCandidates(ctx, &repo, branch)
	}
	return c.detectGitPushRepoCandidates(ctx, nil, dir, branch)
}

func (c *Client) detectJJPushRepoCandidates(ctx context.Context, repo *LocalRepo, branch string) ([]RepoContext, error) {
	if repo.GitDir != "" {
		return c.detectGitPushRepoCandidates(ctx, repo, repo.Root, branch)
	}
	remotes, urlsByRemote, err := c.jjRemotes(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("list jj remotes: %w", err)
	}
	if !slices.Contains(remotes, defaultRemote) {
		return nil, fmt.Errorf("no push remote configured for branch %q", branch)
	}
	var resolveSSH func(*url.URL) string
	if os.Getenv("GIT_SSH_COMMAND") == "" && os.Getenv("GIT_SSH") == "" {
		aliases := make(sshAliases)
		resolveSSH = func(u *url.URL) string { return aliases.hostname(ctx, u) }
	}
	candidates := appendUniqueParsedCandidates(nil, urlsByRemote[defaultRemote], resolveSSH)
	if len(candidates) == 0 {
		return nil, fmt.Errorf("push destination %q for branch %q has no Tangled repository URL", defaultRemote, branch)
	}
	return candidates, nil
}

func (c *Client) detectGitPushRepoCandidates(ctx context.Context, repo *LocalRepo, dir, branch string) ([]RepoContext, error) {
	remotes, err := c.gitLinesWith(ctx, repo, dir, "remote")
	if err != nil {
		return nil, fmt.Errorf("list git remotes: %w", err)
	}
	resolveSSH, err := c.pushSSHResolver(ctx, repo, dir)
	if err != nil {
		return nil, err
	}
	dest, err := c.pushDestinationForRepo(ctx, repo, dir, branch, remotes)
	if err != nil {
		return nil, err
	}
	rawURLs, err := c.pushDestinationURLsForRepo(ctx, repo, dir, dest, remotes)
	if err != nil {
		return nil, err
	}
	candidates := appendUniqueParsedCandidates(nil, rawURLs, resolveSSH)
	if len(candidates) == 0 {
		return nil, fmt.Errorf("push destination %q for branch %q has no Tangled repository URL", dest, branch)
	}
	return candidates, nil
}

func (c *Client) pushSSHResolver(ctx context.Context, repo *LocalRepo, dir string) (func(*url.URL) string, error) {
	if repo != nil {
		sshCfg, err := c.sshAliasResolver(ctx, repo)
		if err != nil {
			return nil, err
		}
		return sshCfg.resolve, nil
	}
	return c.newSSHAliasResolverIn(ctx, dir)
}

func appendUniqueParsedCandidates(candidates []RepoContext, urls []string, resolveSSH func(*url.URL) string) []RepoContext {
	for _, raw := range urls {
		if candidate, ok := parseRepoCandidate(raw, resolveSSH); ok && !slices.Contains(candidates, *candidate) {
			candidates = append(candidates, *candidate)
		}
	}
	return candidates
}

func (c *Client) pushDestinationForRepo(ctx context.Context, repo *LocalRepo, dir, branch string, remotes []string) (string, error) {
	keys := []string{
		"branch." + branch + ".pushRemote",
		"remote.pushDefault",
		"branch." + branch + ".remote",
	}
	for _, key := range keys {
		values, err := c.gitOptionalLinesWith(ctx, repo, dir, "config", "--get-all", key)
		if err != nil {
			return "", fmt.Errorf("read git config %s: %w", key, err)
		}
		if len(values) > 0 {
			// Git uses the last value when a single-valued config key is set multiple times.
			return values[len(values)-1], nil
		}
	}
	if slices.Contains(remotes, defaultRemote) {
		return defaultRemote, nil
	}
	return "", fmt.Errorf("no push remote configured for branch %q", branch)
}

func (c *Client) pushDestinationURLsForRepo(ctx context.Context, repo *LocalRepo, dir, dest string, remotes []string) ([]string, error) {
	if !slices.Contains(remotes, dest) {
		return []string{dest}, nil
	}
	rawURLs, err := c.gitLinesWith(ctx, repo, dir, "remote", "get-url", "--push", "--all", "--", dest)
	if err != nil {
		return nil, fmt.Errorf("get push URLs for remote %q: %w", dest, err)
	}
	return rawURLs, nil
}

func (c *Client) detectJJRepoCandidates(ctx context.Context, repo *LocalRepo) ([]RepoContext, error) {
	if repo.GitDir != "" {
		return c.detectJJBackingGitCandidates(ctx, repo)
	}
	remotes, urlsByRemote, err := c.jjRemotes(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("list jj remotes: %w", err)
	}
	var resolveSSH func(*url.URL) string
	if os.Getenv("GIT_SSH_COMMAND") == "" && os.Getenv("GIT_SSH") == "" {
		aliases := make(sshAliases)
		resolveSSH = func(u *url.URL) string { return aliases.hostname(ctx, u) }
	}
	var candidates []RepoContext
	for _, name := range originFirst(remotes) {
		candidates = appendParsedCandidates(candidates, urlsByRemote[name], resolveSSH)
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("no Tangled remote candidate found among %d jj remote(s) %q; pass the repository as handle/repo", len(remotes), remotes)
	}
	return candidates, nil
}

func (c *Client) detectJJBackingGitCandidates(ctx context.Context, repo *LocalRepo) ([]RepoContext, error) {
	remotes, err := c.gitLinesForRepo(ctx, repo, "remote")
	if err != nil {
		return nil, fmt.Errorf("list jj git remotes: %w", err)
	}
	preferred, _, err := c.readEffectivePreferredRemotesForRepo(ctx, repo)
	if err != nil {
		return nil, err
	}
	sshCfg, err := c.sshAliasResolver(ctx, repo)
	if err != nil {
		return nil, err
	}
	if len(preferred) > 0 {
		return c.detectPreferredRepoCandidatesForRepo(ctx, repo, remotes, preferred, sshCfg.resolve)
	}
	candidates, err := c.collectRemoteCandidates(ctx, repo, remotes, sshCfg.resolve)
	if err != nil {
		return nil, err
	}
	pushURLs, err := c.pushDefaultURLsForRepo(ctx, repo, remotes)
	if err != nil {
		return nil, err
	}
	candidates = appendParsedCandidates(candidates, pushURLs, sshCfg.resolve)
	if len(candidates) == 0 {
		return nil, fmt.Errorf("no Tangled remote candidate found among %d jj remote(s) %q or remote.pushDefault; pass the repository as handle/repo", len(remotes), remotes)
	}
	return candidates, nil
}

func (c *Client) collectRemoteCandidates(ctx context.Context, repo *LocalRepo, remotes []string, resolveSSH func(*url.URL) string) ([]RepoContext, error) {
	var candidates []RepoContext
	for _, name := range originFirst(remotes) {
		remoteURLs, urlErr := c.remoteURLsForRepo(ctx, repo, name)
		if urlErr != nil {
			return nil, fmt.Errorf("get URLs for remote %q: %w", name, urlErr)
		}
		candidates = appendParsedCandidates(candidates, remoteURLs, resolveSSH)
	}
	return candidates, nil
}

func appendParsedCandidates(candidates []RepoContext, urls []string, resolveSSH func(*url.URL) string) []RepoContext {
	for _, raw := range urls {
		if candidate, ok := parseRepoCandidate(raw, resolveSSH); ok {
			candidates = append(candidates, *candidate)
		}
	}
	return candidates
}

func (c *Client) pushDefaultURLsForRepo(ctx context.Context, repo *LocalRepo, remotes []string) ([]string, error) {
	pushDefaults, err := c.gitOptionalLinesForRepo(ctx, repo, "config", "--get-all", "remote.pushDefault")
	if err != nil {
		return nil, fmt.Errorf("read git config remote.pushDefault: %w", err)
	}
	var pushURLs []string
	for _, value := range pushDefaults {
		if !slices.Contains(remotes, value) && !slices.Contains(pushURLs, value) {
			pushURLs = append(pushURLs, value)
		}
	}
	return pushURLs, nil
}

type sshAliasConfig struct {
	resolve func(*url.URL) string
}

func (c *Client) sshAliasResolver(ctx context.Context, repo *LocalRepo) (sshAliasConfig, error) {
	if os.Getenv("GIT_SSH_COMMAND") != "" || os.Getenv("GIT_SSH") != "" {
		return sshAliasConfig{}, nil
	}
	// A custom transport can use a different configuration. Never run it
	// just to identify the repository.
	command, cmdErr := c.gitOptionalLinesForRepo(ctx, repo, "config", "--get", "core.sshCommand")
	if cmdErr != nil {
		return sshAliasConfig{}, cmdErr
	}
	if len(command) != 0 {
		return sshAliasConfig{}, nil
	}
	aliases := make(sshAliases)
	return sshAliasConfig{resolve: func(u *url.URL) string { return aliases.hostname(ctx, u) }}, nil
}

// branchRemoteURLs returns the current branch's remote settings that are URLs rather than remote names.
func (c *Client) branchRemoteURLs(ctx context.Context, remotes []string) ([]string, error) {
	keys := []string{"remote.pushDefault"}
	branch, err := c.gitOptionalLines(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("read current branch: %w", err)
	}
	if len(branch) == 1 {
		keys = []string{"branch." + branch[0] + ".remote", "branch." + branch[0] + ".pushRemote", "remote.pushDefault"}
	}
	var urls []string
	for _, key := range keys {
		values, err := c.gitOptionalLines(ctx, "config", "--get-all", key)
		if err != nil {
			return nil, fmt.Errorf("read git config %s: %w", key, err)
		}
		for _, value := range values {
			if !slices.Contains(remotes, value) && !slices.Contains(urls, value) {
				urls = append(urls, value)
			}
		}
	}
	return urls, nil
}

func DetectRepoCandidatesFromCWD(ctx context.Context) ([]RepoContext, error) {
	return defaultClient.DetectRepoCandidatesFromCWD(ctx)
}

// originFirst returns remotes with the default remote first (if present),
// followed by the rest in their original order.
func originFirst(remotes []string) []string {
	idx := slices.Index(remotes, defaultRemote)
	if idx <= 0 {
		return remotes
	}
	ordered := make([]string, 0, len(remotes))
	ordered = append(ordered, defaultRemote)
	ordered = append(ordered, remotes[:idx]...)
	ordered = append(ordered, remotes[idx+1:]...)
	return ordered
}

// parseRepoCandidate parses a hosted Tangled URL or custom SSH/HTTPS URL into
// an untrusted repository candidate. Custom hosts must be verified by the app
// layer against the repository record.
//
// Tangled's hosted endpoint supports SCP-like, ssh://, git://, https://, and
// http:// URLs. Custom Knot candidates may use SSH or HTTPS.
func parseRepoCandidate(raw string, resolveSSH func(*url.URL) string) (*RepoContext, bool) {
	u, err := parseGitURL(strings.TrimSpace(raw))
	if err != nil {
		return nil, false
	}
	hosted := strings.EqualFold(u.Hostname(), HostedGitHost) && (u.Scheme != "https" || u.Port() == "" || u.Port() == "443")
	if !validateCandidateURL(u, hosted) {
		return nil, false
	}
	path := strings.Trim(strings.TrimPrefix(u.Path, "/"), "/")
	candidate, ok := splitRepoPath(path)
	if !ok {
		return nil, false
	}
	host := u.Hostname()
	if u.Scheme == "ssh" && resolveSSH != nil {
		host = resolveSSH(u)
		hosted = strings.EqualFold(host, HostedGitHost)
	}
	if !hosted {
		candidate.KnotHost = strings.ToLower(host)
		if u.Scheme == "https" && u.Port() != "" {
			candidate.KnotHost = strings.ToLower(u.Host)
		}
	}
	return candidate, true
}

func validateCandidateURL(u *url.URL, hosted bool) bool {
	if !hosted && u.Scheme != "ssh" && u.Scheme != "https" {
		return false
	}
	if u.Hostname() == "" || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery {
		return false
	}
	if u.Scheme != "https" {
		return true
	}
	if u.User != nil {
		return false
	}
	if u.Port() == "" {
		return true
	}
	port, err := strconv.Atoi(u.Port())
	return err == nil && port >= 1 && port <= 65535
}

func splitRepoPath(path string) (*RepoContext, bool) {
	if strings.Contains(path, "/") {
		return splitHandleRepo(path)
	}
	if _, err := syntax.ParseDID(path); err != nil {
		return nil, false
	}
	return &RepoContext{RepoDID: path}, true
}

// parseGitURL parses a git remote URL, including SCP-like syntax
// (e.g. git@host:path), which net/url.Parse does not handle.
func parseGitURL(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, errors.New("empty URL")
	}
	// Schemed URLs (ssh://, git://, https://, etc.) are handled by stdlib.
	if strings.Contains(raw, "://") {
		return url.Parse(raw)
	}
	// SCP-like: [user@]host:path, where ':' comes before any '/'.
	colon := strings.Index(raw, ":")
	slash := strings.Index(raw, "/")
	if colon > 0 && (slash < 0 || colon < slash) {
		user, host, hasUser := strings.Cut(raw[:colon], "@")
		if !hasUser {
			host, user = user, ""
		}
		var builder strings.Builder
		builder.WriteString("ssh://")
		if user != "" {
			builder.WriteString(user)
			builder.WriteString("@")
		}
		builder.WriteString(host)
		builder.WriteString("/")
		builder.WriteString(raw[colon+1:])
		return url.Parse(builder.String())
	}
	// Local path or anything else — let stdlib produce the error.
	return url.Parse(raw)
}

// splitHandleRepo splits "handle/repo" (optionally with a trailing .git).
// Leading/trailing slashes are tolerated; returns ok=false for empty
// segments or paths with extra segments.
func splitHandleRepo(path string) (*RepoContext, bool) {
	path = strings.Trim(path, "/")
	parts := strings.SplitN(path, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, false
	}
	if strings.Contains(parts[1], "/") {
		return nil, false
	}
	return &RepoContext{
		Handle: parts[0],
		Repo:   strings.TrimSuffix(parts[1], ".git"),
	}, true
}

// gitOptionalLines is gitLines that treats exit status 1 (unset key, detached HEAD) as no lines.
func (c *Client) gitOptionalLines(ctx context.Context, args ...string) ([]string, error) {
	return c.gitOptionalLinesWith(ctx, nil, "", args...)
}

// gitOptionalLinesIn is gitLinesIn that treats exit status 1 (unset key, detached HEAD) as no lines.
func (c *Client) gitOptionalLinesIn(ctx context.Context, dir string, args ...string) ([]string, error) {
	return c.gitOptionalLinesWith(ctx, nil, dir, args...)
}

func (c *Client) gitOptionalLinesForRepo(ctx context.Context, repo *LocalRepo, args ...string) ([]string, error) {
	return c.gitOptionalLinesWith(ctx, repo, "", args...)
}

func (c *Client) gitOptionalLinesWith(ctx context.Context, repo *LocalRepo, dir string, args ...string) ([]string, error) {
	lines, err := c.gitLinesWith(ctx, repo, dir, args...)
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return nil, nil
	}
	return lines, err
}

// gitLines runs git with the given args and returns non-empty output lines.
func (c *Client) gitLines(ctx context.Context, args ...string) ([]string, error) {
	return c.gitLinesWith(ctx, nil, "", args...)
}

func (c *Client) gitLinesForRepo(ctx context.Context, repo *LocalRepo, args ...string) ([]string, error) {
	return c.gitLinesWith(ctx, repo, "", args...)
}

func (c *Client) gitLinesWith(ctx context.Context, repo *LocalRepo, dir string, args ...string) ([]string, error) {
	fullArgs := gitArgsForRepo(repo, args...)
	// Output is intentionally captured; diagnostics still go to the client's sink.
	cmd := exec.CommandContext(ctx, "git", fullArgs...) //nolint:gosec // executes git subprocess with controlled arguments
	if repo != nil && repo.Root != "" {
		cmd.Dir = repo.Root
	} else {
		cmd.Dir = c.workingDir(dir)
	}
	var captured strings.Builder
	cmd.Stdout = &captured
	_, stderr := c.writers()
	cmd.Stderr = stderr
	err := cmd.Run()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	var lines []string
	for line := range strings.SplitSeq(captured.String(), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines, nil
}
