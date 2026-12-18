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
	// PinnedAccountConfigKey is the local Git config key that pins a Tangled
	// account DID (or handle) to a checkout. Shared with the official tangled CLI.
	PinnedAccountConfigKey = "tangled.user"

	// GitCredentialHelperCommand is the Git credential helper command configured
	// by `tg auth setup-git`.
	GitCredentialHelperCommand = "!tg auth git-credential" //nolint:gosec // Git credential helper command name, not a secret
)

// ErrNotGitRepository is returned when a local Git config operation is run
// outside a Git repository.
var ErrNotGitRepository = errors.New("current directory is not a Git repository")

// ConfigureGitAuthParams groups local Git auth configuration inputs.
type ConfigureGitAuthParams struct {
	CredentialHosts []string
	Helper          string
	PinnedAccount   string
}

// SSHPushRemote describes a Tangled remote whose effective push URL uses SSH.
type SSHPushRemote struct {
	Name                 string
	HasExplicitPushURL   bool
	RewrittenByInsteadOf bool
}

// PushRemoteStatus summarizes effective push protocols for the checkout's
// Tangled remotes (honoring remote.<name>.pushurl and Git URL rewrites).
type PushRemoteStatus struct {
	HasKnotHTTPSPush   bool
	HasHostedHTTPSPush bool
	SSHRemotes         []SSHPushRemote
}

// CredentialHelperConfigKey returns the Git config key for an HTTPS host's
// credential helper.
func CredentialHelperConfigKey(host string) string {
	return "credential.https://" + host + ".helper"
}

// CredentialUseHTTPPathConfigKey returns the Git config key enabling HTTP path
// attributes on credential requests for an HTTPS host.
func CredentialUseHTTPPathConfigKey(host string) string {
	return "credential.https://" + host + ".useHttpPath"
}

// EnsureGitRepository verifies that the current working directory is inside a
// Git repository.
func (c *Client) EnsureGitRepository(ctx context.Context) error {
	_, stderr, err := c.gitLocalCapture(ctx, "rev-parse", "--git-dir")
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*exec.ExitError](err); ok && isNotGitRepoStderr(stderr) {
		return ErrNotGitRepository
	}
	return fmt.Errorf("check Git repository: %w", err)
}

type localConfigOp struct {
	mode  string
	key   string
	value string
}

// ConfigureGitAuth configures the checkout's local Git credential helper and
// credential.useHttpPath for every host in params.CredentialHosts, and
// optionally pins tangled.user. If any write fails, all modified keys across
// all hosts and tangled.user are restored to their prior local values.
func (c *Client) ConfigureGitAuth(ctx context.Context, params ConfigureGitAuthParams) error {
	return c.configureGitAuth(ctx, params, c.setLocalConfig)
}

func (c *Client) configureGitAuth(
	ctx context.Context,
	params ConfigureGitAuthParams,
	apply func(context.Context, string, string, string) error,
) error {
	hosts, helper, pinnedAccount, err := validateConfigureGitAuthParams(params)
	if err != nil {
		return err
	}
	if err = c.EnsureGitRepository(ctx); err != nil {
		return err
	}

	keys := make([]string, 0, len(hosts)*2+1)
	ops := make([]localConfigOp, 0, len(hosts)*3+1)
	for _, host := range hosts {
		helperKey := CredentialHelperConfigKey(host)
		usePathKey := CredentialUseHTTPPathConfigKey(host)
		keys = append(keys, helperKey, usePathKey)
		ops = append(ops,
			localConfigOp{mode: "--replace-all", key: helperKey, value: ""},
			localConfigOp{mode: "--add", key: helperKey, value: helper},
			localConfigOp{mode: "--replace-all", key: usePathKey, value: "true"},
		)
	}
	if pinnedAccount != "" {
		keys = append(keys, PinnedAccountConfigKey)
		ops = append(ops, localConfigOp{mode: "--replace-all", key: PinnedAccountConfigKey, value: pinnedAccount})
	}

	snapshots := make(map[string][]string, len(keys))
	for _, key := range keys {
		values, readErr := c.getAllLocalConfig(ctx, key)
		if readErr != nil {
			return readErr
		}
		snapshots[key] = values
	}

	for _, op := range ops {
		if writeErr := apply(ctx, op.mode, op.key, op.value); writeErr != nil {
			rollbackCtx := context.WithoutCancel(ctx)
			if rollbackErr := c.restoreLocalConfig(rollbackCtx, keys, snapshots); rollbackErr != nil {
				return fmt.Errorf("%w; restore previous Git config: %w", writeErr, rollbackErr)
			}
			return writeErr
		}
	}
	return nil
}

func validateConfigureGitAuthParams(params ConfigureGitAuthParams) (hosts []string, helper, pinnedAccount string, err error) {
	if len(params.CredentialHosts) == 0 {
		return nil, "", "", errors.New("at least one credential host is required")
	}
	hosts = make([]string, 0, len(params.CredentialHosts))
	for _, rawHost := range params.CredentialHosts {
		host := strings.ToLower(strings.TrimSpace(rawHost))
		if host == "" || strings.ContainsAny(host, " \t\r\n\x00") {
			return nil, "", "", fmt.Errorf("invalid Knot host %q", rawHost)
		}
		if !slices.Contains(hosts, host) {
			hosts = append(hosts, host)
		}
	}
	helper = strings.TrimSpace(params.Helper)
	if helper == "" || strings.ContainsAny(helper, "\r\n\x00") {
		return nil, "", "", fmt.Errorf("invalid credential helper %q", params.Helper)
	}
	pinnedAccount = strings.TrimSpace(params.PinnedAccount)
	if pinnedAccount != "" && strings.ContainsAny(pinnedAccount, " \t\r\n\x00") {
		return nil, "", "", fmt.Errorf("invalid pinned account %q", params.PinnedAccount)
	}
	return hosts, helper, pinnedAccount, nil
}

func (c *Client) restoreLocalConfig(ctx context.Context, keys []string, snapshots map[string][]string) error {
	var errs []error
	for _, key := range keys {
		original := snapshots[key]
		if len(original) == 0 {
			if err := c.unsetAllLocalConfig(ctx, key); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if err := c.setLocalConfig(ctx, "--replace-all", key, original[0]); err != nil {
			errs = append(errs, err)
			continue
		}
		for _, value := range original[1:] {
			if err := c.setLocalConfig(ctx, "--add", key, value); err != nil {
				errs = append(errs, err)
				break
			}
		}
	}
	return errors.Join(errs...)
}

// CheckHTTPSPushRemotes inspects the effective push URLs of configured remotes
// (honoring remote.<name>.pushurl and Git URL rewrites) and reports whether any
// push URL targets https://<knotHost> or the hosted Tangled HTTPS proxy, along
// with any Tangled remotes whose push URLs use SSH.
func (c *Client) CheckHTTPSPushRemotes(ctx context.Context, knotHost string) (PushRemoteStatus, error) {
	stdout, stderr, runErr := c.gitLocalCapture(ctx, "remote")
	if runErr != nil {
		if _, ok := errors.AsType[*exec.ExitError](runErr); ok && isNotGitRepoStderr(stderr) {
			return PushRemoteStatus{}, ErrNotGitRepository
		}
		return PushRemoteStatus{}, fmt.Errorf("list git remotes: %w", runErr)
	}
	var remotes []string
	for line := range strings.SplitSeq(stdout, "\n") {
		if name := strings.TrimSpace(line); name != "" {
			remotes = append(remotes, name)
		}
	}
	knotHost = strings.ToLower(strings.TrimSpace(knotHost))
	knotHostname := knotHost
	if h, _, hasPort := strings.Cut(knotHost, ":"); hasPort {
		knotHostname = h
	}
	var status PushRemoteStatus
	for _, name := range originFirst(remotes) {
		pushOut, _, urlErr := c.gitLocalCapture(ctx, "remote", "get-url", "--push", "--all", name)
		if urlErr != nil {
			continue
		}
		hasKnotHTTPS, hasHostedHTTPS, hasTangledSSH := classifyRemotePushURLs(pushOut, knotHost, knotHostname)
		if hasKnotHTTPS {
			status.HasKnotHTTPSPush = true
		}
		if hasHostedHTTPS {
			status.HasHostedHTTPSPush = true
		}
		if hasTangledSSH && !hasKnotHTTPS && !hasHostedHTTPS && !slices.ContainsFunc(status.SSHRemotes, func(r SSHPushRemote) bool { return r.Name == name }) {
			status.SSHRemotes = append(status.SSHRemotes, c.describeSSHPushRemote(ctx, name, knotHost))
		}
	}
	return status, nil
}

func (c *Client) describeSSHPushRemote(ctx context.Context, name, knotHost string) SSHPushRemote {
	info := SSHPushRemote{Name: name}
	pushURLs, err := c.getAllConfig(ctx, "remote."+name+".pushurl")
	if err == nil && len(pushURLs) > 0 {
		info.HasExplicitPushURL = true
		return info
	}
	rawURLs, err := c.getAllConfig(ctx, "remote."+name+".url")
	if err == nil {
		for _, raw := range rawURLs {
			u, parseErr := parseGitURL(strings.TrimSpace(raw))
			if parseErr == nil && (isHTTPSHostMatch(u, knotHost) || isHTTPSHostMatch(u, HostedGitHost)) {
				info.RewrittenByInsteadOf = true
				break
			}
		}
	}
	return info
}

func classifyRemotePushURLs(pushOut, knotHost, knotHostname string) (hasKnotHTTPS, hasHostedHTTPS, hasTangledSSH bool) {
	for line := range strings.SplitSeq(pushOut, "\n") {
		raw := strings.TrimSpace(line)
		if raw == "" {
			continue
		}
		u, parseErr := parseGitURL(raw)
		if parseErr != nil {
			continue
		}
		switch {
		case isHTTPSHostMatch(u, knotHost):
			hasKnotHTTPS = true
		case isHTTPSHostMatch(u, HostedGitHost):
			hasHostedHTTPS = true
		case isMatchingTangledSSHPushURL(raw, u, knotHostname):
			hasTangledSSH = true
		}
	}
	return hasKnotHTTPS, hasHostedHTTPS, hasTangledSSH
}

func isHTTPSHostMatch(u *url.URL, targetAuthority string) bool {
	if targetAuthority == "" || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" {
		return false
	}
	authority := strings.ToLower(u.Hostname())
	if port := u.Port(); port != "" && port != "443" {
		authority += ":" + port
	}
	return authority == targetAuthority
}

func isMatchingTangledSSHPushURL(raw string, u *url.URL, knotHostname string) bool {
	if !strings.EqualFold(u.Scheme, "ssh") {
		return false
	}
	candidate, ok := parseRepoCandidate(raw, nil)
	if !ok {
		return false
	}
	return candidate.KnotHost == "" || strings.EqualFold(candidate.KnotHost, knotHostname)
}

// PinnedAccount returns the checkout's local tangled.user Git config value.
// Returns "", nil when unset, when CWD is not inside a Git repository, or when
// git is not available in PATH.
func (c *Client) PinnedAccount(ctx context.Context) (string, error) {
	stdout, stderr, err := c.gitLocalCapture(ctx, "config", "--local", "--get", "--", PinnedAccountConfigKey)
	if err == nil {
		return strings.TrimSpace(stdout), nil
	}
	if errors.Is(err, exec.ErrNotFound) {
		return "", nil
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		if exitErr.ExitCode() == 1 && strings.TrimSpace(stderr) == "" {
			return "", nil
		}
		if isNotGitRepoStderr(stderr) {
			return "", nil
		}
	}
	return "", fmt.Errorf("read git config %s: %w", PinnedAccountConfigKey, err)
}

func (c *Client) getAllLocalConfig(ctx context.Context, key string) ([]string, error) {
	return c.getAllConfigArgs(ctx, key, "config", "--local", "--null", "--get-all", "--", key)
}

func (c *Client) getAllConfig(ctx context.Context, key string) ([]string, error) {
	return c.getAllConfigArgs(ctx, key, "config", "--null", "--get-all", "--", key)
}

func (c *Client) getAllConfigArgs(ctx context.Context, key string, args ...string) ([]string, error) {
	stdout, stderr, err := c.gitLocalCapture(ctx, args...)
	if err == nil {
		if stdout == "" {
			return nil, nil
		}
		trimmed := strings.TrimSuffix(stdout, "\x00")
		return strings.Split(trimmed, "\x00"), nil
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		if exitErr.ExitCode() == 1 && strings.TrimSpace(stderr) == "" {
			return nil, nil
		}
		if isNotGitRepoStderr(stderr) {
			return nil, ErrNotGitRepository
		}
	}
	return nil, fmt.Errorf("read git config %s: %w", key, err)
}

func (c *Client) unsetAllLocalConfig(ctx context.Context, key string) error {
	_, stderr, err := c.gitLocalCapture(ctx, "config", "--local", "--unset-all", "--", key)
	if err == nil {
		return nil
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok && exitErr.ExitCode() == 5 && strings.TrimSpace(stderr) == "" {
		// Exit code 5 means the key does not exist.
		return nil
	}
	return fmt.Errorf("unset git config %s: %w", key, err)
}

func (c *Client) setLocalConfig(ctx context.Context, mode, key, value string) error {
	_, stderr, err := c.gitLocalCapture(ctx, "config", "--local", mode, "--", key, value)
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*exec.ExitError](err); ok && isNotGitRepoStderr(stderr) {
		return ErrNotGitRepository
	}
	msg := strings.TrimSpace(stderr)
	if msg != "" {
		return fmt.Errorf("set git config %s: %s: %w", key, msg, err)
	}
	return fmt.Errorf("set git config %s: %w", key, err)
}

func (c *Client) gitLocalCapture(ctx context.Context, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // executes git subprocess with controlled arguments
	cmd.Dir = c.Dir
	// Force C locale so Git's diagnostic messages are consistent across locales.
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func isNotGitRepoStderr(stderr string) bool {
	lower := strings.ToLower(stderr)
	return strings.Contains(lower, "can only be used inside a git repository") ||
		strings.Contains(lower, "not a git repository")
}
