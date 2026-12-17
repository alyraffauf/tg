package gitutil

import (
	"context"
	"errors"
	"fmt"
	"net/url"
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
// default Knot and callers without a selected Knot use the hosted proxy unless
// direct is true. repoPath may be a handle/repo pair or a repository DID.
func knotRemoteURL(knotHost string, sshPort int, repoPath string, direct bool) string {
	gitHost := knotHost
	if gitHost == "" || (!direct && gitHost == knot.DefaultKnot) {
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
		return knotRemoteURL(remote.KnotHost, remote.SSHPort, remote.RepoDID, remote.Direct), nil
	case "https":
		host := remote.KnotHost
		if host == "" || (!remote.Direct && host == knot.DefaultKnot) {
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

// DetectRepoCandidatesFromCWD scans the git remotes in the current directory
// for hosted Tangled URLs and untrusted custom-Knot SSH or HTTPS candidates.
// When a preferred remote is configured via remote.<name>.tangled-resolved,
// only that remote is used; otherwise the default remote is checked first.
func (c *Client) DetectRepoCandidatesFromCWD(ctx context.Context) ([]RepoContext, error) {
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
	var candidates []RepoContext
	for _, name := range originFirst(remotes) {
		remoteURLs, urlErr := c.remoteURLs(ctx, name)
		if urlErr != nil {
			return nil, fmt.Errorf("get URLs for remote %q: %w", name, urlErr)
		}
		for _, raw := range remoteURLs {
			if candidate, ok := parseRepoCandidate(raw, resolveSSH); ok {
				candidates = append(candidates, *candidate)
			}
		}
	}
	urls, err := c.branchRemoteURLs(ctx, remotes)
	if err != nil {
		return nil, err
	}
	for _, raw := range urls {
		if candidate, ok := parseRepoCandidate(raw, resolveSSH); ok {
			candidates = append(candidates, *candidate)
		}
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("no Tangled remote candidate found among %d remote(s) %q or the current branch's remote settings; pass the repository as handle/repo", len(remotes), remotes)
	}
	return candidates, nil
}

func (c *Client) detectPreferredRepoCandidates(ctx context.Context, remotes, preferred []string, resolveSSH func(*url.URL) string) ([]RepoContext, error) {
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
		remoteURLs, urlErr := c.remoteURLs(ctx, name)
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
	remotes, err := c.gitLinesIn(ctx, dir, "remote")
	if err != nil {
		return nil, fmt.Errorf("list git remotes: %w", err)
	}
	resolveSSH, err := c.newSSHAliasResolverIn(ctx, dir)
	if err != nil {
		return nil, err
	}
	dest, err := c.pushDestination(ctx, dir, branch, remotes)
	if err != nil {
		return nil, err
	}
	rawURLs, err := c.pushDestinationURLs(ctx, dir, dest, remotes)
	if err != nil {
		return nil, err
	}
	var candidates []RepoContext
	for _, raw := range rawURLs {
		if candidate, ok := parseRepoCandidate(raw, resolveSSH); ok && !slices.Contains(candidates, *candidate) {
			candidates = append(candidates, *candidate)
		}
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("push destination %q for branch %q has no Tangled repository URL", dest, branch)
	}
	return candidates, nil
}

func (c *Client) pushDestination(ctx context.Context, dir, branch string, remotes []string) (string, error) {
	keys := []string{
		"branch." + branch + ".pushRemote",
		"remote.pushDefault",
		"branch." + branch + ".remote",
	}
	for _, key := range keys {
		values, err := c.gitOptionalLinesIn(ctx, dir, "config", "--get-all", key)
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

func (c *Client) pushDestinationURLs(ctx context.Context, dir, dest string, remotes []string) ([]string, error) {
	if !slices.Contains(remotes, dest) {
		return []string{dest}, nil
	}
	rawURLs, err := c.gitLinesIn(ctx, dir, "remote", "get-url", "--push", "--all", "--", dest)
	if err != nil {
		return nil, fmt.Errorf("get push URLs for remote %q: %w", dest, err)
	}
	return rawURLs, nil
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
	return c.gitOptionalLinesIn(ctx, "", args...)
}

// gitOptionalLinesIn is gitLinesIn that treats exit status 1 (unset key, detached HEAD) as no lines.
func (c *Client) gitOptionalLinesIn(ctx context.Context, dir string, args ...string) ([]string, error) {
	lines, err := c.gitLinesIn(ctx, dir, args...)
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return nil, nil
	}
	return lines, err
}

// gitLines runs git with the given args and returns non-empty output lines.
func (c *Client) gitLines(ctx context.Context, args ...string) ([]string, error) {
	return c.gitLinesIn(ctx, "", args...)
}

// gitLinesIn runs git in dir with the given args and returns non-empty output lines.
func (c *Client) gitLinesIn(ctx context.Context, dir string, args ...string) ([]string, error) {
	// Output is intentionally captured; diagnostics still go to the client's sink.
	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // executes git subprocess with controlled arguments
	cmd.Dir = dir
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
