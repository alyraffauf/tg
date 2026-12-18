package gitutil

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
)

const (
	resolvedRemoteConfigPrefix  = "remote."
	resolvedRemoteConfigSuffix  = ".tangled-resolved"
	resolvedRemoteConfigPattern = `^remote\..*\.tangled-resolved$`
	resolvedRemoteConfigValue   = "base"
)

// RemoteCandidate holds a parsed repository candidate together with the raw
// remote URL it came from.
type RemoteCandidate struct {
	URL     string
	Context RepoContext
}

// RemoteInfo describes one named Git remote in the current checkout.
type RemoteInfo struct {
	Name       string
	URLs       []string
	Candidates []RemoteCandidate
	Preferred  bool
}

// RemoteInspection summarizes a checkout's named Git remotes and any
// configured preferred remote(s).
type RemoteInspection struct {
	Preferred []string
	Remotes   []RemoteInfo
}

// PreferredRemoteClear reports which local preferred-remote entries were unset
// and whether any effective preference remains outside local Git config.
type PreferredRemoteClear struct {
	Cleared   []string
	Remaining []string
}

type resolvedRemoteState struct {
	active    bool
	scopeRank int
	scope     string
}

// InspectRemotes returns the checkout's configured preferred remote(s) and all
// named Git remotes with parseable Tangled candidate URLs in priority order.
func (c *Client) InspectRemotes(ctx context.Context) (RemoteInspection, error) {
	remotes, err := c.gitLines(ctx, "remote")
	if err != nil {
		return RemoteInspection{}, fmt.Errorf("list git remotes: %w", err)
	}
	preferred, _, err := c.readEffectivePreferredRemotes(ctx)
	if err != nil {
		return RemoteInspection{}, err
	}
	resolveSSH, err := c.newSSHAliasResolver(ctx)
	if err != nil {
		return RemoteInspection{}, err
	}

	orderedRemotes := orderRemotes(remotes, preferred)
	orderedPreferred := orderPreferredNames(preferred, remotes)
	infos := make([]RemoteInfo, 0, len(orderedRemotes))
	for _, name := range orderedRemotes {
		remoteURLs, urlErr := c.remoteURLs(ctx, name)
		if urlErr != nil {
			return RemoteInspection{}, fmt.Errorf("get URLs for remote %q: %w", name, urlErr)
		}
		isPreferred := slices.Contains(orderedPreferred, name)
		var candidates []RemoteCandidate
		sanitizedURLs := make([]string, 0, len(remoteURLs))
		for _, raw := range remoteURLs {
			sanitized := SanitizeRemoteURL(raw)
			if sanitized != "" {
				sanitizedURLs = append(sanitizedURLs, sanitized)
			}
			if candidate, ok := parseRepoCandidate(raw, resolveSSH); ok {
				if isPreferred {
					candidate.PreferredRemote = name
				}
				candidates = append(candidates, RemoteCandidate{
					URL:     sanitized,
					Context: *candidate,
				})
			}
		}
		infos = append(infos, RemoteInfo{
			Name:       name,
			URLs:       sanitizedURLs,
			Candidates: candidates,
			Preferred:  isPreferred,
		})
	}
	return RemoteInspection{
		Preferred: orderedPreferred,
		Remotes:   infos,
	}, nil
}

// SetPreferredRemote persists remote as the checkout's preferred Git remote in
// local Git config (remote.<name>.tangled-resolved = base) and clears any other
// locally persisted preferred-remote entries.
func (c *Client) SetPreferredRemote(ctx context.Context, remote string) ([]string, error) {
	if err := c.checkHigherScopeOverride(ctx, remote); err != nil {
		return nil, err
	}
	newKey := preferredRemoteConfigKey(remote)
	localKeys, err := c.readLocalPreferredRemoteKeys(ctx)
	if err != nil {
		return nil, err
	}
	if _, setErr := c.gitLines(ctx, "config", "--local", "--replace-all", "--", newKey, resolvedRemoteConfigValue); setErr != nil {
		return nil, fmt.Errorf("persist preferred git remote %q: %w", remote, setErr)
	}
	var cleared []string
	for _, key := range localKeys {
		if key == newKey {
			continue
		}
		if _, unsetErr := c.gitLines(ctx, "config", "--local", "--unset-all", "--", key); unsetErr != nil {
			return cleared, fmt.Errorf("unset previous preferred git remote config %q: %w", key, unsetErr)
		}
		if name, ok := parseResolvedRemoteKey(key); ok && !slices.Contains(cleared, name) {
			cleared = append(cleared, name)
		}
	}
	effective, _, err := c.readEffectivePreferredRemotes(ctx)
	if err != nil {
		return cleared, err
	}
	if !slices.Contains(effective, remote) {
		return cleared, fmt.Errorf("preferred Git remote %q was written to local .git/config, but another Git config scope overrides it", remote)
	}
	return cleared, nil
}

// UnsetPreferredRemote removes all locally persisted remote.<name>.tangled-resolved
// entries and reports any effective preference that still remains outside local config.
func (c *Client) UnsetPreferredRemote(ctx context.Context) (PreferredRemoteClear, error) {
	localKeys, err := c.readLocalPreferredRemoteKeys(ctx)
	if err != nil {
		return PreferredRemoteClear{}, err
	}
	var cleared []string
	for _, key := range localKeys {
		if _, unsetErr := c.gitLines(ctx, "config", "--local", "--unset-all", "--", key); unsetErr != nil {
			return PreferredRemoteClear{Cleared: cleared}, fmt.Errorf("unset preferred git remote config %q: %w", key, unsetErr)
		}
		if name, ok := parseResolvedRemoteKey(key); ok && !slices.Contains(cleared, name) {
			cleared = append(cleared, name)
		}
	}
	remaining, _, err := c.readEffectivePreferredRemotes(ctx)
	if err != nil {
		return PreferredRemoteClear{Cleared: cleared}, err
	}
	return PreferredRemoteClear{
		Cleared:   cleared,
		Remaining: remaining,
	}, nil
}

func (c *Client) checkHigherScopeOverride(ctx context.Context, remote string) error {
	_, states, err := c.readEffectivePreferredRemotes(ctx)
	if err != nil {
		return err
	}
	localRank := gitConfigScopeRank("local")
	if state, ok := states[remote]; ok && state.scopeRank > localRank && !state.active {
		return fmt.Errorf("cannot persist preferred Git remote %q in local .git/config: %s config overrides it with an empty value", remote, state.scope)
	}
	for name, state := range states {
		if state.active && state.scopeRank > localRank && name != remote {
			return fmt.Errorf("cannot persist preferred Git remote %q in local .git/config: %s config selects %q with higher precedence", remote, state.scope, name)
		}
	}
	return nil
}

// remoteURLs returns the configured fetch URLs for a Git remote, falling back
// to push URLs when no fetch URL is configured. URL-less remotes (such as
// fetch-refspec-only entries) return nil without failing.
func (c *Client) remoteURLs(ctx context.Context, name string) ([]string, error) {
	return c.remoteURLsForRepo(ctx, nil, name)
}

func (c *Client) remoteURLsForRepo(ctx context.Context, repo *LocalRepo, name string) ([]string, error) {
	hasFetchURL, err := c.hasRemoteConfigKeyForRepo(ctx, repo, name, "url")
	if err != nil {
		return nil, err
	}
	if hasFetchURL {
		urls, urlErr := c.gitLinesForRepo(ctx, repo, "remote", "get-url", "--all", "--", name)
		if urlErr == nil {
			return urls, nil
		}
	}
	hasPushURL, err := c.hasRemoteConfigKeyForRepo(ctx, repo, name, "pushurl")
	if err != nil {
		return nil, err
	}
	if hasPushURL {
		urls, urlErr := c.gitLinesForRepo(ctx, repo, "remote", "get-url", "--push", "--all", "--", name)
		if urlErr == nil {
			return urls, nil
		}
	}
	return nil, nil
}

func (c *Client) hasRemoteConfigKeyForRepo(ctx context.Context, repo *LocalRepo, remote, key string) (bool, error) {
	values, err := c.gitOptionalLinesForRepo(ctx, repo, "config", "--get-all", "--", "remote."+remote+"."+key)
	if err != nil {
		return false, fmt.Errorf("read git config remote.%s.%s: %w", remote, key, err)
	}
	return len(values) > 0, nil
}

func preferredRemoteConfigKey(remote string) string {
	return resolvedRemoteConfigPrefix + remote + resolvedRemoteConfigSuffix
}

// SanitizeRemoteURL strips embedded credentials (usernames, passwords, tokens),
// query parameters, and fragments from a Git remote URL before display or
// structured output. For SSH remotes, a literal "git" username with no password
// is preserved; all other userinfo is removed across all schemes.
func SanitizeRemoteURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, "://") {
		return sanitizeSchemedRemoteURL(trimmed)
	}
	return sanitizeSCPRemoteURL(trimmed)
}

func sanitizeSchemedRemoteURL(trimmed string) string {
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	if u.User != nil {
		_, hasPassword := u.User.Password()
		if strings.EqualFold(u.Scheme, "ssh") && !hasPassword && u.User.Username() == "git" {
			u.User = url.User("git")
		} else {
			u.User = nil
		}
	}
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	return u.String()
}

func sanitizeSCPRemoteURL(trimmed string) string {
	clean := trimmed
	if idx := strings.IndexAny(clean, "?#"); idx >= 0 {
		clean = clean[:idx]
	}
	colon := strings.Index(clean, ":")
	slash := strings.Index(clean, "/")
	if colon <= 0 || (slash >= 0 && colon > slash) {
		if strings.Contains(clean, "@") {
			return ""
		}
		return clean
	}
	at := strings.Index(clean, "@")
	if at < 0 {
		return clean
	}
	// If '@' appears after the host:path colon (e.g. tangled.org:@handle/repo),
	// there is no userinfo prefix to strip.
	if at > colon {
		afterAt := clean[at+1:]
		afterColon := strings.Index(afterAt, ":")
		afterSlash := strings.Index(afterAt, "/")
		if afterColon <= 0 || (afterSlash >= 0 && afterColon > afterSlash) {
			return clean
		}
		// Credential-bearing SCP syntax such as user:pass@host:path.
		return sanitizeSCPUserAndHost(clean[:at], afterAt)
	}
	return sanitizeSCPUserAndHost(clean[:at], clean[at+1:])
}

func sanitizeSCPUserAndHost(user, rest string) string {
	colon := strings.Index(rest, ":")
	if colon > 0 {
		if lastAt := strings.LastIndex(rest[:colon], "@"); lastAt >= 0 {
			return rest[lastAt+1:]
		}
	}
	if user == "git" {
		return "git@" + rest
	}
	return rest
}

func parseResolvedRemoteKey(key string) (string, bool) {
	if len(key) <= len(resolvedRemoteConfigPrefix)+len(resolvedRemoteConfigSuffix) {
		return "", false
	}
	if !strings.EqualFold(key[:len(resolvedRemoteConfigPrefix)], resolvedRemoteConfigPrefix) {
		return "", false
	}
	if !strings.EqualFold(key[len(key)-len(resolvedRemoteConfigSuffix):], resolvedRemoteConfigSuffix) {
		return "", false
	}
	remote := key[len(resolvedRemoteConfigPrefix) : len(key)-len(resolvedRemoteConfigSuffix)]
	if remote == "" {
		return "", false
	}
	return remote, true
}

func gitConfigScopeRank(scope string) int {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "system":
		return 1
	case "global":
		return 2
	case "local":
		return 3
	case "worktree":
		return 4
	case "command":
		return 5
	default:
		return 0
	}
}

func parseScopedResolvedRemoteEntries(raw []byte) ([]string, map[string]resolvedRemoteState) {
	parts := bytes.Split(raw, []byte{0})
	states := make(map[string]resolvedRemoteState)
	var remoteOrder []string
	for i := 0; i+1 < len(parts); i += 2 {
		scope := string(parts[i])
		entry := string(parts[i+1])
		if entry == "" {
			continue
		}
		key, value, hasValue := strings.Cut(entry, "\n")
		remote, ok := parseResolvedRemoteKey(key)
		if !ok {
			continue
		}
		if _, seen := states[remote]; !seen {
			remoteOrder = append(remoteOrder, remote)
		}
		states[remote] = resolvedRemoteState{
			active:    !hasValue || strings.TrimSpace(value) != "",
			scopeRank: gitConfigScopeRank(scope),
			scope:     scope,
		}
	}
	highestRank := -1
	for _, remote := range remoteOrder {
		state := states[remote]
		if state.active && state.scopeRank > highestRank {
			highestRank = state.scopeRank
		}
	}
	if highestRank < 0 {
		return nil, states
	}
	var activeRemotes []string
	for _, remote := range remoteOrder {
		state := states[remote]
		if state.active && state.scopeRank == highestRank {
			activeRemotes = append(activeRemotes, remote)
		}
	}
	return activeRemotes, states
}

func parseLocalResolvedRemoteKeys(raw []byte) []string {
	var matchedKeys []string
	for entry := range bytes.SplitSeq(raw, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		key, _, _ := strings.Cut(string(entry), "\n")
		if _, ok := parseResolvedRemoteKey(key); !ok {
			continue
		}
		if !slices.Contains(matchedKeys, key) {
			matchedKeys = append(matchedKeys, key)
		}
	}
	return matchedKeys
}

func (c *Client) readEffectivePreferredRemotes(ctx context.Context) ([]string, map[string]resolvedRemoteState, error) {
	return c.readEffectivePreferredRemotesForRepo(ctx, nil)
}

func (c *Client) readEffectivePreferredRemotesForRepo(ctx context.Context, repo *LocalRepo) ([]string, map[string]resolvedRemoteState, error) {
	raw, err := c.gitOptionalRawForRepo(ctx, repo, "config", "--show-scope", "--null", "--get-regexp", resolvedRemoteConfigPattern)
	if err != nil {
		return nil, nil, fmt.Errorf("read preferred git remote config: %w", err)
	}
	active, states := parseScopedResolvedRemoteEntries(raw)
	return active, states, nil
}

func (c *Client) readLocalPreferredRemoteKeys(ctx context.Context) ([]string, error) {
	raw, err := c.gitOptionalRaw(ctx, "config", "--local", "--null", "--get-regexp", resolvedRemoteConfigPattern)
	if err != nil {
		return nil, fmt.Errorf("read local preferred git remote config: %w", err)
	}
	return parseLocalResolvedRemoteKeys(raw), nil
}

func (c *Client) gitOptionalRaw(ctx context.Context, args ...string) ([]byte, error) {
	return c.gitOptionalRawForRepo(ctx, nil, args...)
}

func (c *Client) gitOptionalRawForRepo(ctx context.Context, repo *LocalRepo, args ...string) ([]byte, error) {
	fullArgs := gitArgsForRepo(repo, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...) //nolint:gosec // executes git subprocess with controlled arguments
	if repo != nil && repo.Root != "" {
		cmd.Dir = repo.Root
	} else {
		cmd.Dir = c.Dir
	}
	var captured bytes.Buffer
	cmd.Stdout = &captured
	_, stderr := c.writers()
	cmd.Stderr = stderr
	err := cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return nil, nil
		}
		return nil, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return captured.Bytes(), nil
}

func (c *Client) newSSHAliasResolver(ctx context.Context) (func(*url.URL) string, error) {
	return c.newSSHAliasResolverIn(ctx, "")
}

func (c *Client) newSSHAliasResolverIn(ctx context.Context, dir string) (func(*url.URL) string, error) {
	enabled, err := c.useSSHAliasResolutionIn(ctx, dir)
	if err != nil {
		return nil, err
	}
	if !enabled {
		return func(u *url.URL) string { return u.Hostname() }, nil
	}
	aliases := make(sshAliases)
	return func(u *url.URL) string { return aliases.hostname(ctx, u) }, nil
}

func (c *Client) useSSHAliasResolutionIn(ctx context.Context, dir string) (bool, error) {
	if os.Getenv("GIT_SSH_COMMAND") != "" || os.Getenv("GIT_SSH") != "" {
		return false, nil
	}
	// A custom transport can use a different configuration. Never run it
	// just to identify the repository.
	command, err := c.gitOptionalLinesIn(ctx, dir, "config", "--get", "core.sshCommand")
	if err != nil {
		return false, err
	}
	return len(command) == 0, nil
}

// orderRemotes places preferred remotes first (in originFirst order), followed
// by the remaining remotes (in originFirst order).
func orderRemotes(remotes, preferred []string) []string {
	if len(preferred) == 0 {
		return originFirst(remotes)
	}
	ordered := make([]string, 0, len(remotes))
	var rest []string
	for _, name := range originFirst(remotes) {
		if slices.Contains(preferred, name) {
			ordered = append(ordered, name)
		} else {
			rest = append(rest, name)
		}
	}
	return append(ordered, rest...)
}

// orderPreferredNames returns existing preferred remotes first (in originFirst
// order), followed by any configured preferred remotes that do not exist.
func orderPreferredNames(preferred, remotes []string) []string {
	if len(preferred) == 0 {
		return nil
	}
	ordered := make([]string, 0, len(preferred))
	for _, name := range originFirst(remotes) {
		if slices.Contains(preferred, name) {
			ordered = append(ordered, name)
		}
	}
	for _, name := range preferred {
		if !slices.Contains(ordered, name) {
			ordered = append(ordered, name)
		}
	}
	return ordered
}
