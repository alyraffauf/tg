package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/internal/gitutil"
	"github.com/alyraffauf/tg/tangled"
)

// SetupGitInput configures `tg auth setup-git`.
type SetupGitInput struct {
	Target     Target
	PinAccount string
}

// SetupGit configures the current Git checkout's local .git/config to use tg
// as the HTTPS credential helper for the repository's verified Knot, and
// optionally pins an account in tangled.user.
func (s *Service) SetupGit(ctx context.Context, in SetupGitInput) (*AuthSetupGitResult, error) {
	var pinned *atproto.Account
	if selector := strings.TrimSpace(in.PinAccount); selector != "" {
		account, err := s.resolveStoredAccount(ctx, selector)
		if err != nil {
			return nil, err
		}
		pinned = &account
	}

	if err := s.git.EnsureGitRepository(ctx); err != nil {
		return nil, err
	}

	target, repo, err := s.resolveSetupGitRepo(ctx, in.Target)
	if err != nil {
		return nil, err
	}
	host, err := knotAuthorityFromHost(repo.Value.Knot)
	if err != nil {
		return nil, err
	}

	pushStatus, pushCheckErr := s.git.CheckHTTPSPushRemotes(ctx, host)
	credentialHosts := setupGitCredentialHosts(host, repo, pushCheckErr == nil && pushStatus.HasHostedHTTPSPush)

	pinnedDID := ""
	if pinned != nil {
		pinnedDID = pinned.DID
	}
	if err = s.git.ConfigureGitAuth(ctx, gitutil.ConfigureGitAuthParams{
		CredentialHosts: credentialHosts,
		Helper:          gitutil.GitCredentialHelperCommand,
		PinnedAccount:   pinnedDID,
	}); err != nil {
		return nil, err
	}

	return s.buildSetupGitResult(ctx, target, repo, host, credentialHosts, pinned, pushStatus, pushCheckErr == nil), nil
}

func (s *Service) buildSetupGitResult(
	ctx context.Context,
	target Target,
	repo *tangled.Repo,
	host string,
	credentialHosts []string,
	pinned *atproto.Account,
	pushStatus gitutil.PushRemoteStatus,
	pushChecked bool,
) *AuthSetupGitResult {
	credentialConfigs := make([]string, 0, len(credentialHosts))
	useHTTPPathConfigs := make([]string, 0, len(credentialHosts))
	for _, h := range credentialHosts {
		credentialConfigs = append(credentialConfigs, gitutil.CredentialHelperConfigKey(h))
		useHTTPPathConfigs = append(useHTTPPathConfigs, gitutil.CredentialUseHTTPPathConfigKey(h))
	}

	repoLabel := s.setupGitRepoLabel(ctx, target, repo)
	result := &AuthSetupGitResult{
		Repo:               repoLabel,
		Knot:               host,
		CredentialConfig:   credentialConfigs[0],
		UseHTTPPathConfig:  useHTTPPathConfigs[0],
		CredentialConfigs:  credentialConfigs,
		UseHTTPPathConfigs: useHTTPPathConfigs,
		Helper:             gitutil.GitCredentialHelperCommand,
	}
	if pinned != nil {
		handle := pinned.Handle
		resolved := s.resolveAuthor(ctx, pinned.DID)
		if resolved.Handle != "" && resolved.Handle != pinned.DID {
			handle = resolved.Handle
		}
		result.PinnedDID = pinned.DID
		result.PinnedHandle = handle
	}
	hasHTTPSPush := pushStatus.HasKnotHTTPSPush || (!repo.IsPrivate() && pushStatus.HasHostedHTTPSPush)
	if pushChecked && !hasHTTPSPush && len(pushStatus.SSHRemotes) > 0 {
		exampleURL := setupGitHTTPSExampleURL(host, repo, repoLabel)
		result.Warnings = append(result.Warnings, formatSSHPushWarning(pushStatus.SSHRemotes[0], exampleURL))
	}
	return result
}

func formatSSHPushWarning(remote gitutil.SSHPushRemote, exampleURL string) string {
	switch {
	case remote.HasExplicitPushURL:
		return fmt.Sprintf(
			"remote %q has an SSH pushurl; switch it to HTTPS to use the credential helper (for example: git remote set-url --push %s %s)",
			remote.Name, remote.Name, exampleURL,
		)
	case remote.RewrittenByInsteadOf:
		return fmt.Sprintf(
			"remote %q pushes over SSH because of a Git URL rewrite (url.*.pushInsteadOf or insteadOf); update or remove that rewrite rule to push over HTTPS",
			remote.Name,
		)
	default:
		return fmt.Sprintf(
			"remote %q pushes over SSH; switch it to HTTPS to use the credential helper (for example: git remote set-url %s %s)",
			remote.Name, remote.Name, exampleURL,
		)
	}
}

func setupGitCredentialHosts(knotHost string, repo *tangled.Repo, hasHostedHTTPSPush bool) []string {
	hosts := []string{knotHost}
	if repo == nil || repo.IsPrivate() || knotHost == gitutil.HostedGitHost {
		return hosts
	}
	if knotHost == DefaultKnot || hasHostedHTTPSPush {
		hosts = append(hosts, gitutil.HostedGitHost)
	}
	return hosts
}

func setupGitHTTPSExampleURL(knotHost string, repo *tangled.Repo, repoLabel string) string {
	path := repoLabel
	if repo != nil && stringValue(repo.Value.RepoDid) != "" {
		path = stringValue(repo.Value.RepoDid)
	}
	httpsHost := knotHost
	if repo != nil && !repo.IsPrivate() && knotHost == DefaultKnot {
		httpsHost = gitutil.HostedGitHost
	}
	return "https://" + httpsHost + "/" + path
}

func (s *Service) resolveSetupGitRepo(ctx context.Context, target Target) (Target, *tangled.Repo, error) {
	if target == (Target{}) {
		detected, repo, err := s.repoFromCWD(ctx)
		if err != nil {
			return Target{}, nil, err
		}
		if err := s.verifyRepositoryClaim(ctx, repo); err != nil {
			return Target{}, nil, err
		}
		return detected, repo, nil
	}
	repo, err := s.resolveVerifiedRepo(ctx, target)
	if err != nil {
		return Target{}, nil, err
	}
	return target, repo, nil
}

func (s *Service) setupGitRepoLabel(ctx context.Context, target Target, repo *tangled.Repo) string {
	if target.Handle != "" && target.Repo != "" {
		return target.String()
	}
	if repo != nil && repo.OwnerDID != "" && stringValue(repo.Value.Name) != "" {
		return s.ownerHandle(ctx, repo.OwnerDID) + "/" + stringValue(repo.Value.Name)
	}
	return target.String()
}

func (s *Service) resolveStoredAccount(ctx context.Context, selector string) (atproto.Account, error) {
	if s.auth == nil {
		return atproto.Account{}, errors.New("not logged in; run \"tg auth login\" first")
	}
	accounts, _, err := s.auth.Accounts()
	if err != nil {
		return atproto.Account{}, fmt.Errorf("list accounts: %w", err)
	}
	clean := strings.TrimPrefix(strings.TrimSpace(selector), "@")
	if clean == "" {
		return atproto.Account{}, errors.New("account cannot be empty")
	}
	if account, ok := matchStoredAccount(accounts, clean); ok {
		return account, nil
	}
	if _, didErr := syntax.ParseDID(clean); didErr != nil && s.resolver != nil {
		if ident, resolveErr := s.resolver.ResolveHandle(ctx, clean); resolveErr == nil {
			if account, ok := matchStoredAccount(accounts, ident.DID.String()); ok {
				return account, nil
			}
		}
	}
	if len(accounts) == 0 {
		return atproto.Account{}, fmt.Errorf("account %q is not logged in; run \"tg auth login %s\" first", clean, clean)
	}
	known := make([]string, 0, len(accounts))
	for _, account := range accounts {
		if account.Handle != "" {
			known = append(known, account.Handle)
		} else {
			known = append(known, account.DID)
		}
	}
	return atproto.Account{}, fmt.Errorf("account %q is not logged in (logged in as %s); run \"tg auth login %s\" first", clean, strings.Join(known, ", "), clean)
}

func matchStoredAccount(accounts []atproto.Account, selector string) (atproto.Account, bool) {
	for _, account := range accounts {
		if account.DID == selector || strings.EqualFold(account.Handle, selector) {
			return account, true
		}
	}
	return atproto.Account{}, false
}

func (s *Service) checkoutPinnedAccount(ctx context.Context) string {
	if s.git != nil {
		if pinned, err := s.git.PinnedAccount(ctx); err == nil && pinned != "" {
			return pinned
		}
	}
	if s.auth != nil {
		return s.auth.PinnedAccountSelector()
	}
	return ""
}

func matchesPinnedAccount(pinned string, candidates ...string) bool {
	cleanPinned := strings.TrimPrefix(strings.TrimSpace(pinned), "@")
	if cleanPinned == "" {
		return false
	}
	for _, candidate := range candidates {
		cleanCandidate := strings.TrimPrefix(strings.TrimSpace(candidate), "@")
		if cleanCandidate == "" {
			continue
		}
		if cleanCandidate == cleanPinned || strings.EqualFold(cleanCandidate, cleanPinned) {
			return true
		}
	}
	return false
}
