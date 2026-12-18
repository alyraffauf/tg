package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"golang.org/x/crypto/ssh"

	"github.com/alyraffauf/tg"
	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/gitutil"
	"github.com/alyraffauf/tg/internal/fsutil"
	currentlex "github.com/alyraffauf/tg/internal/tangledlex"
	"github.com/alyraffauf/tg/tangled"
)

// AuthDir returns the directory where file-backed credentials (--insecure) are
// stored, along with whether that directory currently exists on disk.
func (s *Client) AuthDir() (*AuthDirResult, error) {
	dir, err := atproto.CredentialsDir()
	if err != nil {
		return nil, err
	}
	info, statErr := os.Stat(dir)
	exists := statErr == nil && info.IsDir()
	return &AuthDirResult{
		Path:            dir,
		Exists:          exists,
		CredentialsFile: filepath.Join(dir, atproto.CredentialsFileName),
		DefaultStorage:  "keyring",
	}, nil
}

// GitPushToken returns credentials for the hosted Git proxy or the current
// repository's recorded Knot.
func (s *Client) GitPushToken(ctx context.Context, requestedHost string) (*GitCredentialResult, error) {
	return s.GitCredential(ctx, requestedHost, "")
}

// GitCredential returns HTTPS Git credentials for requestedHost. When CWD is
// not inside a Tangled repository and requestedPath identifies a repository
// (from Git's credential.useHttpPath), it resolves the repository by path.
func (s *Client) GitCredential(ctx context.Context, requestedHost, requestedPath string) (*GitCredentialResult, error) {
	requestedHost = strings.TrimSpace(requestedHost)
	requestedAuthority, ok := parseOptionalKnotAuthority(requestedHost)
	if !ok {
		return &GitCredentialResult{}, nil
	}
	repo, err := s.resolveCredentialRepo(ctx, requestedAuthority, strings.TrimSpace(requestedPath))
	if err != nil {
		return nil, err
	}
	if err = s.VerifyRepositoryClaim(ctx, repo); err != nil {
		return nil, err
	}
	host, err := KnotAuthorityFromHost(repo.Value.Knot)
	if err != nil {
		return nil, err
	}
	if requestedAuthority != gitutil.HostedGitHost && requestedAuthority != host {
		return &GitCredentialResult{}, nil
	}
	hasPushScope, isOAuth, err := s.Sessions.OAuthSessionHasScope(ctx, "rpc:org.tangled.git.receivePack?aud=*")
	if err != nil {
		return nil, fmt.Errorf("check OAuth push permission: %w", err)
	}
	if isOAuth && !hasPushScope {
		return nil, errors.New("your OAuth session does not authorize HTTPS pushes; run \"tg auth login\" again")
	}
	atClient, did, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	token, err := atClient.GetServiceAuth(ctx, ServiceDID(host), "org.tangled.git.receivePack")
	if err != nil {
		return nil, fmt.Errorf("mint push token for %q: %w", host, err)
	}
	return &GitCredentialResult{
		Token:                token,
		Handle:               s.ResolveAuthor(ctx, did).Handle,
		MatchesRequestedHost: true,
	}, nil
}

func parseOptionalKnotAuthority(host string) (string, bool) {
	authority, err := KnotAuthorityFromHost(host)
	if err != nil {
		return "", false
	}
	return authority, true
}

func (s *Client) resolveCredentialRepo(ctx context.Context, requestedAuthority, requestedPath string) (*tangled.Repo, error) {
	trimmed := strings.Trim(strings.TrimPrefix(requestedPath, "/"), "/")
	if trimmed != "" {
		if !strings.Contains(trimmed, "/") {
			candidate := strings.TrimSuffix(trimmed, ".git")
			if _, err := syntax.ParseDID(candidate); err == nil {
				remoteHost := ""
				if requestedAuthority != gitutil.HostedGitHost {
					remoteHost = requestedAuthority
				}
				_, resolved, err := s.ResolveRepoDID(ctx, candidate, remoteHost)
				if err != nil {
					return nil, err
				}
				return resolved, nil
			}
		} else {
			parts := strings.SplitN(trimmed, "/", 2)
			if len(parts) == 2 && parts[0] != "" && parts[1] != "" && !strings.Contains(parts[1], "/") {
				target := Target{Handle: parts[0], Repo: strings.TrimSuffix(parts[1], ".git")}
				return s.ResolveRepo(ctx, target)
			}
		}
	}
	_, repo, err := s.RepoFromCWD(ctx)
	if err != nil {
		return nil, err
	}
	return repo, nil
}

// AuthAccounts lists all stored accounts, marking the active one and any
// account pinned in the current checkout's Git config.
func (s *Client) AuthAccounts(ctx context.Context) ([]AuthAccountResult, error) {
	return s.authAccounts(ctx, true)
}

// SavedAuthAccounts returns the local selectors used to choose credentials.
// A renamed account's current public handle may select a different login.
func (s *Client) SavedAuthAccounts(ctx context.Context) ([]AuthAccountResult, error) {
	return s.authAccounts(ctx, false)
}

func (s *Client) authAccounts(ctx context.Context, resolveHandles bool) ([]AuthAccountResult, error) {
	accounts, activeDID, err := s.Auth.Accounts()
	if err != nil {
		return nil, fmt.Errorf("list accounts: %w", err)
	}
	pinned := s.checkoutPinnedAccount(ctx)
	results := make([]AuthAccountResult, 0, len(accounts))
	for _, account := range accounts {
		handle := account.Handle
		if resolveHandles {
			if resolved := s.ResolveAuthor(ctx, account.DID); resolved.Handle != account.DID {
				handle = resolved.Handle
			}
		}
		results = append(results, AuthAccountResult{
			Active: account.DID == activeDID,
			Pinned: matchesPinnedAccount(pinned, account.DID, account.Handle, handle),
			DID:    account.DID, Handle: handle, Method: account.Method,
		})
	}
	return results, nil
}

// ErrAuthFactorTokenRequired is returned when password login requires a
// two-factor authentication code.
var ErrAuthFactorTokenRequired = atproto.ErrAuthFactorTokenRequired

// LoginOptions configures how a login session is stored and activated.
type LoginOptions struct {
	UseInsecureFileStore bool
	NoSwitch             bool
}

func (o LoginOptions) atproto() atproto.LoginOptions {
	return atproto.LoginOptions{
		UseInsecureFileStore: o.UseInsecureFileStore,
		NoSwitch:             o.NoSwitch,
	}
}

// LoginWithPasswordWithFactor authenticates an account with a password and an
// optional two-factor authentication code, returning the logged-in DID.
func (s *Client) LoginWithPasswordWithFactor(ctx context.Context, identifier, password, authFactorToken string, opts LoginOptions) (string, error) {
	s.ClearViewerTokenCache()
	did, err := s.Auth.LoginWithPasswordWithOptions(ctx, identifier, password, authFactorToken, opts.atproto())
	s.ClearViewerTokenCache()
	if err != nil {
		return "", err
	}
	return did.String(), nil
}

// StartLogin starts an OAuth login flow.
func (s *Client) StartLogin(ctx context.Context, identifier string, opts LoginOptions) (string, error) {
	return s.Auth.StartLoginWithOptions(ctx, identifier, opts.atproto())
}

// FinishLogin completes an OAuth login flow from callback query parameters and
// returns the logged-in DID.
func (s *Client) FinishLogin(ctx context.Context, query url.Values) (string, error) {
	s.ClearViewerTokenCache()
	did, err := s.Auth.FinishLoginWithDID(ctx, query)
	s.ClearViewerTokenCache()
	if err != nil {
		return "", err
	}
	return did.String(), nil
}

// VerifyLogin confirms that the stored session for did can be loaded from the
// target store without changing the active account.
func (s *Client) VerifyLogin(ctx context.Context, did string, useInsecureFileStore bool) (string, error) {
	verified, err := s.Auth.VerifyLogin(ctx, did, useInsecureFileStore)
	if err != nil {
		return "", err
	}
	return verified.String(), nil
}

// CancelLogin discards a pending OAuth login flow.
func (s *Client) CancelLogin() {
	s.Auth.CancelLogin()
}

// Logout removes the active account's credentials (or all accounts when all
// is true). A missing session is reported as WasLoggedIn=false, not an error.
func (s *Client) Logout(ctx context.Context, all bool) (*AuthLogoutResult, error) {
	s.ClearViewerTokenCache()
	var err error
	if all {
		err = s.Auth.LogoutAll(ctx)
	} else {
		err = s.Auth.Logout(ctx)
	}
	s.ClearViewerTokenCache()
	if err != nil {
		if errors.Is(err, atproto.ErrNotAuthenticated) {
			return &AuthLogoutResult{WasLoggedIn: false}, nil
		}
		return nil, err
	}
	return &AuthLogoutResult{WasLoggedIn: true}, nil
}

// ErrNotActingAsOrg is returned when ExitOrg is called while not delegated to an organization.
var ErrNotActingAsOrg = atproto.ErrNotActingAsOrg

// ActAs delegates subsequent operations to the stored organization account
// matching orgSelector while preserving the current account as controller.
func (s *Client) ActAs(ctx context.Context, orgSelector string) (*AuthDelegationResult, error) {
	s.ClearViewerTokenCache()
	org, controller, err := s.Auth.ActAs(orgSelector)
	s.ClearViewerTokenCache()
	if err != nil {
		return nil, fmt.Errorf("act as %q: %w", orgSelector, err)
	}
	resolvedOrg := s.ResolveAuthor(ctx, org.DID)
	resolvedController := s.ResolveAuthor(ctx, controller.DID)
	return &AuthDelegationResult{
		Active:           true,
		DID:              org.DID,
		Handle:           resolvedOrg.Handle,
		Method:           org.Method,
		ControllerDID:    controller.DID,
		ControllerHandle: resolvedController.Handle,
	}, nil
}

// ExitOrg exits organization delegation and restores the controller account.
func (s *Client) ExitOrg(ctx context.Context) (*AuthDelegationResult, error) {
	s.ClearViewerTokenCache()
	controller, exitedOrgDID, err := s.Auth.ExitOrg()
	s.ClearViewerTokenCache()
	if err != nil {
		return nil, err
	}
	resolvedController := s.ResolveAuthor(ctx, controller.DID)
	return &AuthDelegationResult{
		Active:       true,
		DID:          controller.DID,
		Handle:       resolvedController.Handle,
		Method:       controller.Method,
		ExitedOrgDID: exitedOrgDID,
	}, nil
}

// SetupGitInput configures `tg auth setup-git`.
type SetupGitInput struct {
	Target     Target
	PinAccount string
}

// SetupGit configures the current Git checkout's local .git/config to use tg
// as the HTTPS credential helper for the repository's verified Knot, and
// optionally pins an account in tangled.user.
func (s *Client) SetupGit(ctx context.Context, in SetupGitInput) (*AuthSetupGitResult, error) {
	var pinned *atproto.Account
	if selector := strings.TrimSpace(in.PinAccount); selector != "" {
		account, err := s.resolveStoredAccount(ctx, selector)
		if err != nil {
			return nil, err
		}
		pinned = &account
	}

	if err := s.Git.EnsureGitRepository(ctx); err != nil {
		return nil, err
	}

	target, repo, err := s.resolveSetupGitRepo(ctx, in.Target)
	if err != nil {
		return nil, err
	}
	host, err := KnotAuthorityFromHost(repo.Value.Knot)
	if err != nil {
		return nil, err
	}

	pushStatus, pushCheckErr := s.Git.CheckHTTPSPushRemotes(ctx, host)
	credentialHosts := setupGitCredentialHosts(host, repo, pushCheckErr == nil && pushStatus.HasHostedHTTPSPush)

	pinnedDID := ""
	if pinned != nil {
		pinnedDID = pinned.DID
	}
	if err = s.Git.ConfigureGitAuth(ctx, gitutil.ConfigureGitAuthParams{
		CredentialHosts: credentialHosts,
		Helper:          gitutil.GitCredentialHelperCommand,
		PinnedAccount:   pinnedDID,
	}); err != nil {
		return nil, err
	}

	return s.buildSetupGitResult(ctx, target, repo, host, credentialHosts, pinned, pushStatus, pushCheckErr == nil), nil
}

func (s *Client) buildSetupGitResult(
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
		resolved := s.ResolveAuthor(ctx, pinned.DID)
		if resolved.Handle != "" && resolved.Handle != pinned.DID {
			handle = resolved.Handle
		}
		result.PinnedDID = pinned.DID
		result.PinnedHandle = handle
	}
	hasHTTPSPush := pushStatus.HasKnotHTTPSPush || (!repo.IsPrivate() && pushStatus.HasHostedHTTPSPush)
	if pushChecked && !hasHTTPSPush && len(pushStatus.SSHRemotes) > 0 {
		exampleURL := setupGitHTTPSExampleURL(host, repo, repoLabel)
		result.Warnings = append(result.Warnings, FormatSSHPushWarning(pushStatus.SSHRemotes[0], exampleURL))
	}
	return result
}

func FormatSSHPushWarning(remote gitutil.SSHPushRemote, exampleURL string) string {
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
	if repo != nil && StringValue(repo.Value.RepoDid) != "" {
		path = StringValue(repo.Value.RepoDid)
	}
	httpsHost := knotHost
	if repo != nil && !repo.IsPrivate() && knotHost == DefaultKnot {
		httpsHost = gitutil.HostedGitHost
	}
	return "https://" + httpsHost + "/" + path
}

func (s *Client) resolveSetupGitRepo(ctx context.Context, target Target) (Target, *tangled.Repo, error) {
	if target == (Target{}) {
		detected, repo, err := s.RepoFromCWD(ctx)
		if err != nil {
			return Target{}, nil, err
		}
		if err := s.VerifyRepositoryClaim(ctx, repo); err != nil {
			return Target{}, nil, err
		}
		return detected, repo, nil
	}
	repo, err := s.ResolveVerifiedRepo(ctx, target)
	if err != nil {
		return Target{}, nil, err
	}
	return target, repo, nil
}

func (s *Client) setupGitRepoLabel(ctx context.Context, target Target, repo *tangled.Repo) string {
	if target.Handle != "" && target.Repo != "" {
		return target.String()
	}
	if repo != nil && repo.OwnerDID != "" && StringValue(repo.Value.Name) != "" {
		return s.OwnerHandle(ctx, repo.OwnerDID) + "/" + StringValue(repo.Value.Name)
	}
	return target.String()
}

func (s *Client) resolveStoredAccount(ctx context.Context, selector string) (atproto.Account, error) {
	if s.Auth == nil {
		return atproto.Account{}, errors.New("not logged in; run \"tg auth login\" first")
	}
	accounts, _, err := s.Auth.Accounts()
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
	if _, didErr := syntax.ParseDID(clean); didErr != nil && s.Resolver != nil {
		if ident, resolveErr := s.Resolver.ResolveHandle(ctx, clean); resolveErr == nil {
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

func (s *Client) checkoutPinnedAccount(ctx context.Context) string {
	if s.Git != nil {
		if pinned, err := s.Git.PinnedAccount(ctx); err == nil && pinned != "" {
			return pinned
		}
	}
	if s.Auth != nil {
		return s.Auth.PinnedAccountSelector()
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

// AuthStatus probes the active session. A missing session is reported as a
// zero AuthStatusResult (Authenticated=false), not an error.
func (s *Client) AuthStatus(ctx context.Context) (*AuthStatusResult, error) {
	status, did, err := s.Auth.SessionStatus(ctx)
	if err != nil {
		if errors.Is(err, atproto.ErrNotAuthenticated) {
			return &AuthStatusResult{}, nil
		}
		if _, pinnedMissing := errors.AsType[*atproto.PinnedAccountNotLoggedInError](err); pinnedMissing {
			return nil, err
		}
		return nil, fmt.Errorf("check session: %w", err)
	}
	author := s.ResolveAuthor(ctx, did.String())
	result := &AuthStatusResult{
		Authenticated: true,
		Status:        status,
		DID:           author.DID,
		Handle:        author.Handle,
		Pinned:        s.Auth.IsPinnedAccount(),
	}
	if controllerDID, ctrlErr := s.Auth.ControllerDID(); ctrlErr == nil && controllerDID != "" && controllerDID != author.DID {
		controller := s.ResolveAuthor(ctx, controllerDID)
		result.ControllerDID = controller.DID
		result.ControllerHandle = controller.Handle
	}
	return result, nil
}

// SwitchAccount selects the active account by handle or DID.
func (s *Client) SwitchAccount(ctx context.Context, selector string) (*AuthAccountResult, error) {
	s.ClearViewerTokenCache()
	account, err := s.Auth.SelectAccount(selector)
	s.ClearViewerTokenCache()
	if err != nil {
		return nil, fmt.Errorf("select account %q: %w", selector, err)
	}
	resolved := s.ResolveAuthor(ctx, account.DID)
	result := &AuthAccountResult{
		Active: true, DID: account.DID, Handle: resolved.Handle, Method: account.Method,
	}
	if pinned := s.checkoutPinnedAccount(ctx); pinned != "" && !matchesPinnedAccount(pinned, account.DID, account.Handle, resolved.Handle) {
		result.Warnings = append(result.Warnings, fmt.Sprintf("this checkout pins %s in .git/config (%s); run \"tg auth setup-git --account %s\" to update it", pinned, gitutil.PinnedAccountConfigKey, resolved.Handle))
	}
	return result, nil
}

// AccessToken returns the current session's access token, whether OAuth or
// app-password.
func (s *Client) AccessToken(ctx context.Context) (string, error) {
	session, err := s.Auth.CurrentSession(ctx)
	if err == nil {
		token, _ := session.GetHostAccessData()
		if token == "" {
			return "", errors.New("current session has no access token")
		}
		return token, nil
	}
	if !errors.Is(err, atproto.ErrNotAuthenticated) {
		return "", fmt.Errorf("resume OAuth session: %w", err)
	}
	client, _, err := s.Auth.APIClient(ctx)
	if err != nil {
		if errors.Is(err, atproto.ErrNotAuthenticated) {
			return "", errors.New("not logged in; run \"tg auth login\" first")
		}
		return "", fmt.Errorf("resume auth session: %w", err)
	}
	passwordAuth, ok := client.Auth.(*atclient.PasswordAuth)
	if !ok {
		return "", errors.New("not logged in; run \"tg auth login\" first")
	}
	token, _ := passwordAuth.GetTokens()
	if token == "" {
		return "", errors.New("current session has no access token")
	}
	return token, nil
}

func readSSHKeyFile(path string) ([]byte, error) {
	const maxBytes = 1 << 20
	dir, name := os.DirFS(filepath.Dir(path)), filepath.Base(path)
	info, err := fs.Stat(dir, name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("expected a regular file")
	}
	file, err := dir.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, errors.New("key file changed before opening")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxBytes {
		return nil, errors.New("SSH key file too large (maximum 1 MiB)")
	}
	return data, nil
}

func (s *Client) AddSSHKeyFile(ctx context.Context, keyPath, title string) (*SSHKeyAddResult, error) {
	keyBytes, err := readSSHKeyFile(keyPath)
	if err != nil {
		return nil, fmt.Errorf("read key file %q: %w", keyPath, err)
	}
	key := strings.TrimSpace(string(keyBytes))
	if key == "" {
		return nil, fmt.Errorf("key file %q is empty", keyPath)
	}

	keyTitle := title
	if keyTitle == "" {
		keyTitle = filepath.Base(keyPath)
	}

	return s.AddSSHKey(ctx, keyTitle, key)
}

// AddSSHKey writes a new org.tangled.key.sshKey record.
func (s *Client) AddSSHKey(ctx context.Context, name, key string) (*SSHKeyAddResult, error) {
	// ParseAuthorizedKey skips invalid lines, so require a single line first.
	key = strings.TrimSpace(key)
	if strings.ContainsAny(key, "\r\n") {
		return nil, errors.New("expected one SSH public key")
	}
	public, _, options, _, err := ssh.ParseAuthorizedKey([]byte(key))
	if err != nil || len(options) != 0 {
		return nil, errors.New("expected one SSH public key without options")
	}
	atClient, did, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	uri, _, err := atClient.PutRecord(ctx, atproto.PutRecordInput{
		Repo:       did,
		Collection: sshKeyCollection,
		Rkey:       string(syntax.NewTIDNow(0)),
		Record: currentlex.KeySshKey{
			LexiconTypeID: sshKeyCollection,
			PublicKey:     strings.TrimSpace(string(ssh.MarshalAuthorizedKey(public))),
			Name:          name,
			CreatedAt:     time.Now().UTC().Format(time.RFC3339),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("add SSH key: %w", err)
	}
	return &SSHKeyAddResult{Name: name, URI: uri}, nil
}

// DeleteSSHKey removes a public key record from the authenticated user's account.
func (s *Client) DeleteSSHKey(ctx context.Context, rkey string) (*DeletedRecordResult, error) {
	atClient, did, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	if err := atClient.DeleteRecord(ctx, atproto.DeleteRecordInput{
		Repo:       did,
		Collection: sshKeyCollection,
		Rkey:       rkey,
	}); err != nil {
		return nil, fmt.Errorf("delete SSH key: %w", err)
	}
	return &DeletedRecordResult{Rkey: rkey}, nil
}

// ListSSHKeys lists every public key owned by handle.
func (s *Client) ListSSHKeys(ctx context.Context, handle string) (*SSHKeyListResult, error) {
	atClient, did, err := s.publicPDS(ctx, handle)
	if err != nil {
		return nil, err
	}
	records, err := atClient.ListAllRecords(ctx, did, sshKeyCollection, atproto.ListRecordsOpts{Limit: DefaultListLimit})
	if err != nil {
		return nil, fmt.Errorf("list SSH keys for %q: %w", handle, err)
	}
	items, warnings := buildSSHKeyItems(records)
	return &SSHKeyListResult{Items: items, Warnings: warnings}, nil
}

func buildSSHKeyItems(records []atproto.RecordItem) ([]SSHKeyItem, []RecordWarning) {
	items := make([]SSHKeyItem, 0, len(records))
	var warnings []RecordWarning
	for _, rec := range records {
		var key currentlex.KeySshKey
		data, err := json.Marshal(rec.Value)
		if err != nil {
			warnings = append(warnings, RecordWarning{URI: rec.URI, Error: fmt.Sprintf("encode SSH key record: %v", err)})
			continue
		}
		if err := json.Unmarshal(data, &key); err != nil {
			warnings = append(warnings, RecordWarning{URI: rec.URI, Error: fmt.Sprintf("decode SSH key record: %v", err)})
			continue
		}
		items = append(items, SSHKeyItem{
			Name:      key.Name,
			Key:       key.PublicKey,
			CreatedAt: key.CreatedAt,
			URI:       rec.URI,
		})
	}
	return items, warnings
}

const (
	issueCollection  = tangled.IssueCollection
	pullCollection   = tangled.PullCollection
	stringCollection = tangled.StringCollection
	sshKeyCollection = tangled.SSHKeyCollection
	repoCollection   = tangled.RepoCollection
)

func OptionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

type CreateStringInput struct {
	Filename    string
	Description string
	Contents    string
}

type stringRecord struct {
	Type        string `json:"$type"`
	Description string `json:"description,omitempty"`
	CreatedAt   string `json:"createdAt"`
	Snippet     struct {
		Type    string        `json:"$type"`
		Name    string        `json:"name"`
		Content *atproto.Blob `json:"content"`
	} `json:"snippet"`
}

func (s *Client) CreateString(ctx context.Context, in CreateStringInput) (*CreatedRecordResult, error) {
	if in.Filename == "" {
		return nil, errors.New("filename is required")
	}
	if len(in.Contents) > 1_000_000 {
		return nil, errors.New("string contents exceed 1,000,000 bytes")
	}
	pds, actor, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	blob, err := pds.UploadBlob(ctx, []byte(in.Contents), "text/plain")
	if err != nil {
		return nil, err
	}
	record := stringRecord{Type: tangled.StringCollection, Description: in.Description, CreatedAt: NowString()}
	record.Snippet.Type = tangled.StringCollection + "#textFile"
	record.Snippet.Name = in.Filename
	record.Snippet.Content = blob
	rkey := string(syntax.NewTIDNow(0))
	uri, cid, err := pds.CreateRecord(ctx, atproto.PutRecordInput{Repo: actor, Collection: tangled.StringCollection, Rkey: rkey, Record: record})
	if err != nil {
		return nil, err
	}
	var warnings []string
	if err := s.Appview.AwaitRecord(ctx, uri, cid); err != nil {
		warnings = append(warnings, fmt.Sprintf("saved string, but indexing is pending: %v", err))
	}
	return &CreatedRecordResult{URI: uri, CID: cid, Rkey: rkey, Warnings: warnings}, nil
}

// DeleteString removes a string record from the authenticated user's account.
func (s *Client) DeleteString(ctx context.Context, rkey string) (*DeletedRecordResult, error) {
	atClient, did, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	if err := atClient.DeleteRecord(ctx, atproto.DeleteRecordInput{
		Repo:       did,
		Collection: stringCollection,
		Rkey:       rkey,
	}); err != nil {
		return nil, fmt.Errorf("delete string: %w", err)
	}
	return &DeletedRecordResult{Rkey: rkey}, nil
}

// ListStrings lists every string owned by handle.
func (s *Client) ListStrings(ctx context.Context, handle string) (*StringListResult, error) {
	atClient, did, err := s.publicPDS(ctx, handle)
	if err != nil {
		return nil, err
	}
	records, err := atClient.ListAllRecords(ctx, did, stringCollection, atproto.ListRecordsOpts{Limit: DefaultListLimit})
	if err != nil {
		return nil, fmt.Errorf("list strings for %q: %w", handle, err)
	}
	items, warnings := buildStringItems(records)
	return &StringListResult{Items: items, Warnings: warnings}, nil
}

func buildStringItems(records []atproto.RecordItem) ([]StringItem, []RecordWarning) {
	items := make([]StringItem, 0, len(records))
	var warnings []RecordWarning
	for _, rec := range records {
		str, err := decodeStringRecord(rec.Value)
		if err != nil {
			warnings = append(warnings, RecordWarning{URI: rec.URI, Error: err.Error()})
			continue
		}
		items = append(items, StringItem{
			Rkey:        ExtractRKey(rec.URI),
			URI:         rec.URI,
			Filename:    str.Snippet.Name,
			Description: str.Description,
			CreatedAt:   str.CreatedAt,
		})
	}
	return items, warnings
}

func (s *Client) ViewString(ctx context.Context, handle, rkey string) (*StringViewResult, error) {
	pds, actor, err := s.publicPDS(ctx, handle)
	if err != nil {
		return nil, err
	}
	found, err := pds.GetRecord(ctx, actor, tangled.StringCollection, rkey)
	if err != nil {
		return nil, err
	}
	record, err := decodeStringRecord(found.Value)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(record.Snippet.Content.Ref)
	if err != nil {
		return nil, err
	}
	var ref struct {
		Link string `json:"$link"`
	}
	if err = json.Unmarshal(data, &ref); err != nil {
		return nil, err
	}
	if _, err = syntax.ParseCID(ref.Link); err != nil {
		return nil, fmt.Errorf("invalid string blob: %w", err)
	}
	host, err := s.Resolver.ResolvePDS(ctx, actor)
	if err != nil {
		return nil, err
	}
	contents, err := atproto.NewPublic(host, s.HTTPClient).GetBlob(ctx, actor, ref.Link)
	if err != nil {
		return nil, err
	}
	if len(contents) > 1_000_000 {
		return nil, errors.New("string blob exceeds 1,000,000 bytes")
	}
	return &StringViewResult{Rkey: rkey, URI: found.URI, Filename: record.Snippet.Name, Author: Author{DID: actor, Handle: handle}, Description: record.Description, Contents: string(contents), CreatedAt: record.CreatedAt}, nil
}

func decodeStringRecord(value any) (stringRecord, error) {
	var record stringRecord
	data, err := json.Marshal(value)
	if err != nil {
		return record, err
	}
	if err = json.Unmarshal(data, &record); err != nil {
		return record, err
	}
	if record.Type != tangled.StringCollection || record.Snippet.Type != tangled.StringCollection+"#textFile" || record.Snippet.Name == "" || record.Snippet.Content == nil {
		return record, errors.New("invalid text string record")
	}
	return record, nil
}

const (
	skillName     = "tg"
	skillFileName = "SKILL.md"
)

// SkillShow returns the bundled agent skill content for this version of tg.
func (s *Client) SkillShow(version string) *SkillShowResult {
	return &SkillShowResult{
		Name:    skillName,
		Version: version,
		Content: tg.SkillMarkdown,
	}
}

// SkillPath writes the bundled agent skill for this version of tg to disk and
// returns its path.
func (s *Client) SkillPath(version string) (*SkillPathResult, error) {
	dir, err := s.skillDir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, skillFileName)
	if err := writeSkillFileAtomic(dir, path, []byte(tg.SkillMarkdown)); err != nil {
		return nil, err
	}
	return &SkillPathResult{
		Name:    skillName,
		Version: version,
		Path:    path,
	}, nil
}

func (s *Client) skillDir() (string, error) {
	if s != nil && s.skillDirectory != "" {
		return filepath.Clean(s.skillDirectory), nil
	}
	root := os.Getenv("XDG_DATA_HOME")
	if root == "" || !filepath.IsAbs(root) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("locate home directory: %w", err)
		}
		if !filepath.IsAbs(home) {
			return "", fmt.Errorf("home directory %q is not an absolute path", home)
		}
		root = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(root, "tg", "skills", skillName), nil
}

func writeSkillFileAtomic(dir, path string, content []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create skill directory: %w", err)
	}
	file, err := os.CreateTemp(dir, ".SKILL.md-*")
	if err != nil {
		return fmt.Errorf("create temporary skill file: %w", err)
	}
	temporary := file.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(temporary)
		}
	}()
	if err = file.Chmod(0o600); err != nil {
		_ = file.Close()
		return fmt.Errorf("set skill file permissions: %w", err)
	}
	if _, err = file.Write(content); err != nil {
		_ = file.Close()
		return fmt.Errorf("write skill file: %w", err)
	}
	if err = file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("sync skill file: %w", err)
	}
	if err = file.Close(); err != nil {
		return fmt.Errorf("close skill file: %w", err)
	}
	if err = replaceSkillFile(temporary, path); err != nil {
		return fmt.Errorf("replace skill file: %w", err)
	}
	cleanup = false
	if err = fsutil.SyncDir(dir); err != nil {
		return fmt.Errorf("sync skill directory: %w", err)
	}
	return nil
}
