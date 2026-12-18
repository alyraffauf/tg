// Package atproto handles ATProto identity resolution, session storage, and PDS record operations.
package atproto

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/auth"
	"github.com/bluesky-social/indigo/atproto/auth/oauth"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/zalando/go-keyring"

	"github.com/alyraffauf/tg/internal/logutil"
)

var (
	ErrNotAuthenticated        = errors.New("not authenticated")
	ErrOAuthScopeMismatch      = errors.New("OAuth permissions changed")
	ErrAuthFactorTokenRequired = errors.New("two-factor authentication code required")
	ErrNotActingAsOrg          = errors.New("not currently acting as an organization")
)

// PinnedAccountNotLoggedInError is returned when the checkout's local Git
// config (tangled.user) pins an account that is not logged in.
type PinnedAccountNotLoggedInError struct {
	Account string
	Known   []string
}

func (e *PinnedAccountNotLoggedInError) Error() string {
	if len(e.Known) > 0 {
		return fmt.Sprintf("pinned account %q (git config tangled.user) is not logged in (logged in as %s); run \"tg auth login %s\" or unset tangled.user", e.Account, strings.Join(e.Known, ", "), e.Account)
	}
	return fmt.Sprintf("pinned account %q (git config tangled.user) is not logged in; run \"tg auth login %s\" or unset tangled.user", e.Account, e.Account)
}

const (
	SessionStatusActive  = "active"
	SessionStatusExpired = "expired"
	SessionStatusUnknown = "unknown"
)

// DefaultScopes are requested for a CLI session. The rpc scopes are needed for
// the PDS to mint service-auth JWTs for knot procedures. The blob scope is
// required for uploading strings and attachments.
var DefaultScopes = []string{
	"atproto", "blob:text/plain", "blob:image/*", "blob:video/*",
	"repo:org.tangled.repo.declaration", "repo:org.tangled.graph.attestation", "repo:org.tangled.key.sshKey", "repo:org.tangled.snippet.string",
	"rpc:com.atproto.repo.createRecord?aud=*", "rpc:com.atproto.repo.getRecord?aud=*", "rpc:com.atproto.repo.listRecords?aud=*", "rpc:com.atproto.repo.putRecord?aud=*", "rpc:com.atproto.repo.deleteRecord?aud=*", "rpc:com.atproto.repo.uploadBlob?aud=*",
	"rpc:com.atproto.sync.getBlocks?aud=*",
	"rpc:com.bad-example.pocket.getRecord?aud=did:web:tangled.org%23tangled_pocket", "rpc:com.bad-example.pocket.putRecord?aud=did:web:tangled.org%23tangled_pocket", "rpc:com.bad-example.pocket.deleteRecord?aud=did:web:tangled.org%23tangled_pocket",
	"rpc:org.tangled.temp.viewer.createToken?aud=*",
	"rpc:org.tangled.repo.createRepo?aud=*", "rpc:org.tangled.repo.deleteRepo?aud=*", "rpc:org.tangled.repo.getImportStatus?aud=*", "rpc:org.tangled.repo.listRecordVersions?aud=*", "rpc:org.tangled.repo.mintLink?aud=*", "rpc:org.tangled.repo.mintToken?aud=*",
	"rpc:org.tangled.space.refreshLease?aud=*",
	"rpc:org.tangled.review.submitPatch?aud=*", "rpc:org.tangled.git.receivePack?aud=*", "rpc:org.tangled.git.uploadPack?aud=*", "rpc:org.tangled.git.setDefaultBranch?aud=*", "rpc:org.tangled.git.listTags?aud=*",
	"rpc:org.tangled.event.notifyEvent?aud=*", "rpc:org.tangled.ci.cancelPipeline?aud=*",
	"rpc:org.tangled.ci.approvePipeline?aud=*", "rpc:org.tangled.ci.retryPipeline?aud=*", "rpc:org.tangled.ci.declareRepo?aud=*",
}

// OptionalScopes are requested on new OAuth logins without invalidating
// existing sessions that predate them. Modern knots use knot-repo-token-mint
// (covered by DefaultScopes); legacy knots check these scopes lazily on fallback.
var OptionalScopes = []string{
	"rpc:org.tangled.secret.listSecrets?aud=*",
	"rpc:org.tangled.secret.addSecret?aud=*",
	"rpc:org.tangled.secret.removeSecret?aud=*",
}

func loginScopes() []string {
	scopes := make([]string, 0, len(DefaultScopes)+len(OptionalScopes))
	scopes = append(scopes, DefaultScopes...)
	scopes = append(scopes, OptionalScopes...)
	return scopes
}

// LoginOptions configures how a login session is stored and activated.
type LoginOptions struct {
	UseInsecureFileStore bool
	NoSwitch             bool
}

type AuthManager struct {
	boundSelection    func() (accountSelection, error)
	app               *oauth.ClientApp
	store             *KeyringStore
	insecureStore     *insecureFileStore
	client            *http.Client
	logger            *slog.Logger
	selector          string
	pinnedSelector    string
	actAsSelector     string
	pendingIdentifier string
	pendingNoSwitch   bool
}

func (m *AuthManager) logDebug(ctx context.Context, msg string, args ...any) {
	if m != nil && m.logger != nil {
		m.logger.DebugContext(ctx, msg, args...)
	}
}

func (m *AuthManager) logTrace(ctx context.Context, msg string, args ...any) {
	if m != nil && m.logger != nil {
		m.logger.Log(ctx, logutil.LevelTrace, msg, args...)
	}
}

// sessionSource identifies which credential store backs the active session.
type sessionSource int

const (
	sessionSourceKeyring sessionSource = iota
	sessionSourceInsecureFile
)

func sourceName(source sessionSource) string {
	if source == sessionSourceInsecureFile {
		return "insecure-file"
	}
	return "keyring"
}

func (m *AuthManager) SetAccount(selector string) {
	m.selector = normalizeAccountSelector(selector)
}

// SetPinnedAccount configures the per-checkout pinned account read from git
// config (tangled.user). Explicit SetAccount calls take precedence over it.
func (m *AuthManager) SetPinnedAccount(selector string) {
	m.pinnedSelector = normalizeAccountSelector(selector)
}

// IsPinnedAccount reports whether the active account selection comes from the
// checkout's pinned tangled.user setting rather than an explicit override or
// the global default.
func (m *AuthManager) IsPinnedAccount() bool {
	return m.selector == "" && m.actAsSelector == "" && m.pinnedSelector != ""
}

// PinnedAccountSelector returns the normalized checkout-pinned account selector.
func (m *AuthManager) PinnedAccountSelector() string {
	return m.pinnedSelector
}

func normalizeAccountSelector(selector string) string {
	return strings.TrimPrefix(strings.TrimSpace(selector), "@")
}

// SetActAs temporarily delegates operations in this process to orgSelector
// while preserving the active account as controller.
func (m *AuthManager) SetActAs(orgSelector string) {
	m.actAsSelector = normalizeAccountSelector(orgSelector)
}

// ActAs switches the persisted active session to orgSelector while remembering
// the controller account so ExitOrg can restore it.
func (m *AuthManager) ActAs(orgSelector string) (Account, Account, error) {
	controllerSelector, err := m.controllerForActAs()
	if err != nil {
		return Account{}, Account{}, err
	}
	org, controller, err := m.store.ActAs(normalizeAccountSelector(orgSelector), controllerSelector)
	if err != nil {
		return Account{}, Account{}, err
	}
	if m.insecureStore != nil {
		if activeErr := m.insecureStore.setActive(false); activeErr != nil {
			return Account{}, Account{}, activeErr
		}
	}
	m.selector = org.DID
	m.pinnedSelector = ""
	m.actAsSelector = ""
	return org, controller, nil
}

func (m *AuthManager) controllerForActAs() (string, error) {
	if m.selector != "" || m.pinnedSelector != "" {
		account, err := m.baseActiveAccount()
		if err != nil {
			return "", err
		}
		if account.source == sessionSourceInsecureFile {
			return "", errors.New("organization delegation requires a keyring-backed controller account")
		}
		return account.DID, nil
	}
	if m.insecureStore != nil && m.insecureStore.activeDID() != "" {
		return "", errors.New("organization delegation requires a keyring-backed controller account")
	}
	return "", nil
}

func (m *AuthManager) effectiveAccountIsFileBacked() bool {
	account, err := m.baseActiveAccount()
	return err == nil && account.source == sessionSourceInsecureFile
}

// ExitOrg leaves organization delegation and restores the controller account.
func (m *AuthManager) ExitOrg() (Account, string, error) {
	if m.effectiveAccountIsFileBacked() {
		return Account{}, "", ErrNotActingAsOrg
	}
	controller, exitedOrgDID, err := m.store.ExitOrg()
	if err != nil {
		return Account{}, "", err
	}
	m.selector = controller.DID
	m.pinnedSelector = ""
	m.actAsSelector = ""
	return controller, exitedOrgDID, nil
}

// ControllerDID returns the controller account DID when acting on behalf of an
// organization (either persisted via ActAs or scoped via SetActAs).
func (m *AuthManager) ControllerDID() (string, error) {
	selection, err := m.activeSelection()
	if errors.Is(err, ErrNotAuthenticated) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return selection.controller, selection.controllerErr
}

// Accounts lists stored accounts from both credential stores. A file account
// lets this succeed when the keyring is unavailable; otherwise keyring errors
// are returned.
func (m *AuthManager) Accounts() ([]Account, string, error) {
	accounts, activeDID, keyringErr := m.store.Accounts()
	fileAccount, hasFileAccount, err := m.findInsecureFileAccount()
	if err != nil {
		return nil, "", err
	}
	if hasFileAccount {
		accounts = append(accounts, fileAccount)
		fileActiveDID := m.insecureStore.activeDID()
		if activeDID == "" || fileActiveDID != "" {
			activeDID = fileAccount.DID
		}
	}
	if keyringErr != nil && !errors.Is(keyringErr, keyring.ErrNotFound) && !hasFileAccount {
		return nil, "", keyringErr
	}
	return accounts, activeDID, nil
}

func (m *AuthManager) SelectAccount(selector string) (Account, error) {
	selector = normalizeAccountSelector(selector)
	account, err := m.store.SelectAccount(selector)
	if err == nil {
		if m.insecureStore != nil {
			if activeErr := m.insecureStore.setActive(false); activeErr != nil {
				return Account{}, activeErr
			}
		}
		m.selector = account.DID
		m.pinnedSelector = ""
		return account, nil
	}
	fileAccount, hasFileAccount, fileErr := m.findInsecureFileAccount()
	if fileErr != nil {
		return Account{}, fileErr
	}
	if hasFileAccount && selectorMatches(selector, fileAccount) {
		if activeErr := m.insecureStore.setActive(true); activeErr != nil {
			return Account{}, activeErr
		}
		m.selector = fileAccount.DID
		m.pinnedSelector = ""
		return fileAccount, nil
	}
	return Account{}, err
}

type accountSelection struct {
	Account

	source        sessionSource
	controller    string
	controllerErr error
}

func (m *AuthManager) activeAccount() (Account, sessionSource, error) {
	selected, err := m.activeSelection()
	return selected.Account, selected.source, err
}

func (m *AuthManager) activeSelection() (accountSelection, error) {
	if m.boundSelection != nil {
		return m.boundSelection()
	}
	return m.resolveActiveAccount()
}

func (m *AuthManager) resolveActiveAccount() (accountSelection, error) {
	if m.actAsSelector == "" {
		return m.baseActiveAccount()
	}
	org, err := m.lookupAccount(m.actAsSelector)
	if err != nil {
		return accountSelection{}, err
	}
	base, err := m.baseActiveAccount()
	org.controller = ""
	if err != nil && !errors.Is(err, ErrNotAuthenticated) {
		org.controllerErr = err
	} else if base.DID != org.DID {
		org.controller = base.DID
	}
	return org, nil
}

// BindAccountForOperation keeps one operation on the same account across
// credential refreshes and external account switches. Resolve on first use
// so anonymous reads need no keyring access. The manager must be configured
// before binding and discarded when the operation ends.
func (m *AuthManager) BindAccountForOperation() {
	m.boundSelection = sync.OnceValues(m.resolveActiveAccount)
}

func (m *AuthManager) baseActiveAccount() (accountSelection, error) {
	if m.selector != "" {
		return m.lookupAccount(m.selector)
	}
	if m.pinnedSelector != "" {
		account, err := m.lookupAccount(m.pinnedSelector)
		if errors.Is(err, ErrNotAuthenticated) {
			return accountSelection{}, m.pinnedAccountNotLoggedInError()
		}
		return account, err
	}
	selector := ""
	if m.insecureStore != nil {
		selector = m.insecureStore.activeDID()
	}
	return m.lookupAccount(selector)
}

func (m *AuthManager) pinnedAccountNotLoggedInError() error {
	accounts, _, err := m.Accounts()
	if err != nil {
		return &PinnedAccountNotLoggedInError{Account: m.pinnedSelector}
	}
	known := make([]string, 0, len(accounts))
	for _, account := range accounts {
		if account.Handle != "" {
			known = append(known, account.Handle)
		} else if account.DID != "" {
			known = append(known, account.DID)
		}
	}
	return &PinnedAccountNotLoggedInError{Account: m.pinnedSelector, Known: known}
}

func (m *AuthManager) lookupAccount(selector string) (accountSelection, error) {
	// Prefer the keyring when the selected account exists in both stores.
	account, controller, err := m.store.accountWithController(selector)
	if err == nil {
		return accountSelection{Account: account, source: sessionSourceKeyring, controller: controller}, nil
	}
	fileAccount, hasFileAccount, fileErr := m.findInsecureFileAccount()
	if fileErr != nil {
		return accountSelection{}, fileErr
	}
	if hasFileAccount && selectorMatches(selector, fileAccount) {
		return accountSelection{Account: fileAccount, source: sessionSourceInsecureFile}, nil
	}
	if !errors.Is(err, keyring.ErrNotFound) {
		return accountSelection{}, err
	}
	return accountSelection{}, ErrNotAuthenticated
}

// findInsecureFileAccount returns the sole account stored in the insecure credential file.
func (m *AuthManager) findInsecureFileAccount() (Account, bool, error) {
	if m.insecureStore == nil {
		return Account{}, false, nil
	}
	return m.insecureStore.FindAccount()
}

func NewAuthManager() *AuthManager {
	return NewAuthManagerWithClient(http.DefaultClient)
}

// NewAuthManagerWithClient creates an AuthManager using httpClient for OAuth
// and authenticated API requests. The OAuth loopback redirect URI is not known
// until a callback server is bound, so it is configured per login via
// SetCallbackURL before StartLogin.
func NewAuthManagerWithClient(httpClient *http.Client) *AuthManager {
	return NewAuthManagerWithLogger(httpClient, nil, nil)
}

// NewAuthManagerWithLogger creates an AuthManager with optional structured
// loggers for auth flow diagnostics and outbound HTTP requests.
func NewAuthManagerWithLogger(httpClient *http.Client, authLogger, httpLogger *slog.Logger) *AuthManager {
	config := oauth.NewLocalhostConfig("", loginScopes())
	config.UserAgent = "tg"
	store := NewKeyringStore()
	app := oauth.NewClientApp(&config, store)
	app.Client = httpClient
	app.Resolver.Client = httpClient
	if httpClient != nil && httpClient.Timeout > 0 {
		dir := NewDirectoryWithLogger(httpClient.Timeout, httpLogger)
		if cdir, ok := dir.(*identity.CacheDirectory); ok {
			if bdir, ok := cdir.Inner.(*identity.BaseDirectory); ok {
				bdir.UserAgent = config.UserAgent
			}
		}
		app.Dir = dir
	}
	// Best-effort: --insecure login reports unavailable file storage.
	// Use lazy open so read-only commands never create or chmod $XDG_DATA_HOME/tg.
	insecureStore, _ := openInsecureFileStore()
	return &AuthManager{
		app:           app,
		store:         store,
		insecureStore: insecureStore,
		client:        httpClient,
		logger:        authLogger,
	}
}

// SetCallbackURL configures the loopback redirect URI (including a dynamically
// allocated port) for the next OAuth login. Per RFC 8252, tg binds an
// ephemeral port per login, so this must be called with the bound listener's
// address before StartLogin.
func (m *AuthManager) SetCallbackURL(callbackURL string) {
	updated := oauth.NewLocalhostConfig(callbackURL, loginScopes())
	updated.UserAgent = m.app.Config.UserAgent
	*m.app.Config = updated
}

// LoginWithPassword authenticates with an atproto app password and stores the
// resulting session. When useInsecureFileStore is true the session is written to
// plaintext instead of the keyring; this is intended
// for headless systems without a Secret Service provider. Keyring-backed logins
// replace any existing OAuth session for the account.
func (m *AuthManager) LoginWithPassword(ctx context.Context, identifier, password string, useInsecureFileStore bool) error {
	return m.LoginWithPasswordWithFactor(ctx, identifier, password, "", useInsecureFileStore)
}

// LoginWithPasswordWithFactor authenticates with an atproto password and an
// optional two-factor authentication code (authFactorToken).
func (m *AuthManager) LoginWithPasswordWithFactor(ctx context.Context, identifier, password, authFactorToken string, useInsecureFileStore bool) error {
	_, err := m.LoginWithPasswordWithOptions(ctx, identifier, password, authFactorToken, LoginOptions{
		UseInsecureFileStore: useInsecureFileStore,
	})
	return err
}

// LoginWithPasswordWithOptions authenticates with an atproto password and
// optional two-factor code, storing and optionally activating the session
// according to opts. It returns the authenticated account DID.
func (m *AuthManager) LoginWithPasswordWithOptions(ctx context.Context, identifier, password, authFactorToken string, opts LoginOptions) (syntax.DID, error) {
	if opts.UseInsecureFileStore && m.insecureStore == nil {
		return "", errors.New("insecure credential storage is unavailable")
	}
	parsedIdentifier, err := syntax.ParseAtIdentifier(identifier)
	if err != nil {
		return "", err
	}
	ctx, cancel := m.requestContext(ctx)
	defer cancel()
	dir := m.identityDir()
	if err = m.checkInsecureNoSwitchPassword(ctx, dir, parsedIdentifier, opts); err != nil {
		return "", err
	}
	persist := func(saveCtx context.Context, data atclient.PasswordSessionData) {
		_ = m.savePasswordSession(saveCtx, identifier, data, opts)
	}
	m.logDebug(ctx, "starting password login", "identifier", identifier, "insecure_store", opts.UseInsecureFileStore, "no_switch", opts.NoSwitch, "has_auth_factor", strings.TrimSpace(authFactorToken) != "")
	client, err := atclient.LoginWithPassword(ctx, dir, parsedIdentifier, password, strings.TrimSpace(authFactorToken), persist)
	if err != nil {
		if apiErr, ok := errors.AsType[*atclient.APIError](err); ok && strings.EqualFold(apiErr.Name, "AuthFactorTokenRequired") {
			return "", fmt.Errorf("%w: %w", ErrAuthFactorTokenRequired, err)
		}
		return "", err
	}
	passwordAuth, ok := client.Auth.(*atclient.PasswordAuth)
	if !ok {
		return "", errors.New("password login returned an unexpected auth type")
	}
	client.Client = m.client
	if err = m.persistPasswordLogin(ctx, identifier, passwordAuth.Session, opts); err != nil {
		return "", err
	}
	return passwordAuth.Session.AccountDID, nil
}

func (m *AuthManager) identityDir() identity.Directory {
	if m.app != nil && m.app.Dir != nil {
		return m.app.Dir
	}
	return identity.DefaultDirectory()
}

func (m *AuthManager) checkInsecureNoSwitchPassword(ctx context.Context, dir identity.Directory, parsed syntax.AtIdentifier, opts LoginOptions) error {
	if !opts.UseInsecureFileStore || !opts.NoSwitch {
		return nil
	}
	activeFile, ok := m.activeFileAccount()
	if !ok {
		return nil
	}
	ident, err := dir.Lookup(ctx, parsed)
	if err != nil {
		return err
	}
	if ident.DID.String() != activeFile.DID {
		return errInsecureNoSwitchConflict(activeFile)
	}
	return nil
}

func (m *AuthManager) savePasswordSession(ctx context.Context, identifier string, data atclient.PasswordSessionData, opts LoginOptions) error {
	if opts.UseInsecureFileStore {
		if opts.NoSwitch {
			if activeFile, ok := m.activeFileAccount(); ok && data.AccountDID.String() != activeFile.DID {
				return errInsecureNoSwitchConflict(activeFile)
			}
		}
		return m.insecureStore.SavePasswordSession(identifier, data)
	}
	if opts.NoSwitch {
		if err := m.preserveLegacyFileDefault(); err != nil {
			return err
		}
	}
	return m.store.SavePasswordSession(ctx, data)
}

func (m *AuthManager) persistPasswordLogin(ctx context.Context, identifier string, session atclient.PasswordSessionData, opts LoginOptions) error {
	if err := m.savePasswordSession(ctx, identifier, session, opts); err != nil {
		return err
	}
	did := session.AccountDID.String()
	if opts.UseInsecureFileStore {
		if !opts.NoSwitch {
			_, err := m.SelectAccount(did)
			return err
		}
		if !m.hasKeyringActiveAccount() {
			return m.insecureStore.setActive(true)
		}
		return nil
	}
	if err := m.store.SetAccountHandle(did, identifier); err != nil {
		return err
	}
	if !opts.NoSwitch {
		_, err := m.SelectAccount(did)
		return err
	}
	return nil
}

func (m *AuthManager) hasKeyringActiveAccount() bool {
	_, activeDID, err := m.store.Accounts()
	return err == nil && activeDID != ""
}

// activeFileAccount reports the insecure-file account when it is currently the
// persisted default account (either explicitly marked active or serving as the
// sole default because the keyring has no active account).
func (m *AuthManager) activeFileAccount() (Account, bool) {
	if m.insecureStore == nil {
		return Account{}, false
	}
	fileAccount, hasFileAccount, err := m.findInsecureFileAccount()
	if err != nil || !hasFileAccount {
		return Account{}, false
	}
	if m.insecureStore.activeDID() != "" || !m.hasKeyringActiveAccount() {
		return fileAccount, true
	}
	return Account{}, false
}

// preserveLegacyFileDefault marks a legacy file-backed default (written before
// the active field existed) as explicitly active before the first keyring
// write under --no-switch so the new keyring entry cannot displace it.
func (m *AuthManager) preserveLegacyFileDefault() error {
	if _, ok := m.activeFileAccount(); !ok || m.insecureStore.activeDID() != "" {
		return nil
	}
	return m.insecureStore.setActive(true)
}

func errInsecureNoSwitchConflict(active Account) error {
	label := active.Handle
	if label == "" {
		label = active.DID
	}
	return fmt.Errorf("cannot use --no-switch with --insecure while %s is the active file-backed account (--insecure stores only one account)", label)
}

func (m *AuthManager) StartLogin(ctx context.Context, identifier string, useInsecureFileStore bool) (string, error) {
	return m.StartLoginWithOptions(ctx, identifier, LoginOptions{UseInsecureFileStore: useInsecureFileStore})
}

func (m *AuthManager) StartLoginWithOptions(ctx context.Context, identifier string, opts LoginOptions) (string, error) {
	if opts.UseInsecureFileStore {
		if err := m.prepareInsecureOAuthLogin(ctx, identifier, opts.NoSwitch); err != nil {
			return "", err
		}
		m.app.Store = m.insecureStore
	} else {
		if _, _, err := m.store.Accounts(); err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return "", fmt.Errorf("OAuth login requires an OS keyring: %w; enable a Secret Service provider or run \"tg auth login %s --insecure\" to store credentials in plaintext", err, identifier)
		}
		m.app.Store = m.store
	}
	m.logDebug(ctx, "starting OAuth login", "identifier", identifier, "insecure_store", opts.UseInsecureFileStore, "no_switch", opts.NoSwitch)
	loginURL, err := m.app.StartAuthFlow(ctx, identifier)
	if err != nil {
		if opts.UseInsecureFileStore {
			m.insecureStore.protectAccountForLogin(nil)
		}
		return "", err
	}
	if !opts.UseInsecureFileStore {
		if err := m.store.verifyPendingAuthRequest(); err != nil {
			return "", fmt.Errorf("could not store OAuth login request in the OS keyring: %w; run \"tg auth login %s --insecure\" to store credentials in plaintext", err, identifier)
		}
	}
	m.pendingIdentifier = identifier
	m.pendingNoSwitch = opts.NoSwitch
	return loginURL, nil
}

func (m *AuthManager) prepareInsecureOAuthLogin(ctx context.Context, identifier string, noSwitch bool) error {
	if m.insecureStore == nil {
		return errors.New("insecure credential storage is unavailable")
	}
	if !noSwitch {
		m.insecureStore.protectAccountForLogin(nil)
		return nil
	}
	activeFile, ok := m.activeFileAccount()
	if !ok {
		m.insecureStore.protectAccountForLogin(nil)
		return nil
	}
	if parsed, parseErr := syntax.ParseAtIdentifier(identifier); parseErr == nil {
		if ident, lookupErr := m.identityDir().Lookup(ctx, parsed); lookupErr == nil && ident.DID.String() != activeFile.DID {
			return errInsecureNoSwitchConflict(activeFile)
		}
	}
	m.insecureStore.protectAccountForLogin(&activeFile)
	return nil
}

func (m *AuthManager) FinishLogin(ctx context.Context, query url.Values) error {
	_, err := m.FinishLoginWithDID(ctx, query)
	return err
}

func (m *AuthManager) FinishLoginWithDID(ctx context.Context, query url.Values) (syntax.DID, error) {
	if m.app.Store == m.store && m.pendingNoSwitch {
		if err := m.preserveLegacyFileDefault(); err != nil {
			return "", err
		}
	}
	session, err := m.app.ProcessCallback(ctx, query)
	if err != nil {
		return "", err
	}
	handle := m.pendingIdentifier
	noSwitch := m.pendingNoSwitch
	if handle == "" {
		handle = session.AccountDID.String()
	}
	m.pendingIdentifier = ""
	m.pendingNoSwitch = false
	did := session.AccountDID.String()
	if err = validateOAuthScopes(ctx, Account{DID: did, Handle: handle}, session.Scopes, m.app.Store); err != nil {
		return "", err
	}
	if m.app.Store == m.insecureStore {
		makeActive := !noSwitch || !m.hasKeyringActiveAccount()
		if err = m.insecureStore.finishOAuthLogin(handle, m.app.Config.CallbackURL, m.app.Config.ClientID, makeActive); err != nil {
			return "", err
		}
		if !noSwitch {
			m.selector = did
			m.pinnedSelector = ""
		}
		return session.AccountDID, nil
	}
	if err = m.store.SetAccountHandle(did, handle); err != nil {
		return "", err
	}
	if err = m.store.SetAccountOAuthClient(did, m.app.Config.CallbackURL, m.app.Config.ClientID); err != nil {
		return "", err
	}
	if !noSwitch {
		if _, err = m.SelectAccount(did); err != nil {
			return "", err
		}
	}
	return session.AccountDID, nil
}

// CancelLogin cleans up any pending auth request written by StartLogin when the
// login flow is abandoned (e.g. the user closes the browser before the
// callback). It is safe to call after a completed login.
func (m *AuthManager) CancelLogin() {
	m.pendingIdentifier = ""
	m.pendingNoSwitch = false
	if m.insecureStore != nil {
		m.insecureStore.cancelLogin()
	}
	_ = m.store.DeletePendingAuthRequest()
}

func (m *AuthManager) CurrentDID(ctx context.Context) (syntax.DID, error) {
	account, source, err := m.activeAccount()
	if err != nil {
		return "", err
	}
	return m.verifyAccountDID(ctx, account, source)
}

// VerifyLogin confirms that the newly stored session for did can be loaded from
// the target store without changing the active account.
func (m *AuthManager) VerifyLogin(ctx context.Context, did string, useInsecureFileStore bool) (syntax.DID, error) {
	if useInsecureFileStore {
		account, found, err := m.findInsecureFileAccount()
		if err != nil {
			return "", err
		}
		if !found || account.DID != did {
			return "", ErrNotAuthenticated
		}
		return m.verifyAccountDID(ctx, account, sessionSourceInsecureFile)
	}
	account, err := m.store.Account(did)
	if err != nil {
		if errors.Is(err, keyring.ErrNotFound) {
			return "", ErrNotAuthenticated
		}
		return "", err
	}
	return m.verifyAccountDID(ctx, account, sessionSourceKeyring)
}

func (m *AuthManager) verifyAccountDID(ctx context.Context, account Account, source sessionSource) (syntax.DID, error) {
	did, err := syntax.ParseDID(account.DID)
	if err != nil {
		return "", err
	}
	m.logDebug(ctx, "resuming authenticated API client", "did", account.DID, "method", account.Method, "store", sourceName(source))
	if source == sessionSourceInsecureFile && account.Method == AuthMethodPassword {
		return did, nil
	}
	if account.Method == AuthMethodOAuth {
		session, resumeErr := m.resumeOAuthSession(ctx, account, source)
		if resumeErr != nil {
			return "", resumeErr
		}
		return session.Data.AccountDID, nil
	}
	passwordSession, err := m.store.GetPasswordSession(ctx, did)
	if err != nil {
		if errors.Is(err, keyring.ErrNotFound) {
			return "", ErrNotAuthenticated
		}
		return "", err
	}
	return passwordSession.AccountDID, nil
}

func (m *AuthManager) CurrentSession(ctx context.Context) (*oauth.ClientSession, error) {
	account, source, err := m.activeAccount()
	if err != nil {
		return nil, err
	}
	// App-password sessions use APIClient directly.
	if account.Method != AuthMethodOAuth {
		return nil, ErrNotAuthenticated
	}
	return m.resumeOAuthSession(ctx, account, source)
}

// OAuthSessionHasScope reports whether the active OAuth session grants scope.
// isOAuth is false for app-password and missing sessions.
func (m *AuthManager) OAuthSessionHasScope(ctx context.Context, scope string) (hasScope, isOAuth bool, err error) {
	session, err := m.CurrentSession(ctx)
	if errors.Is(err, ErrNotAuthenticated) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return hasOAuthScopes(session.Data.Scopes, []string{scope}), true, nil
}

// PeekViewerAuthReady reports the active account DID when it can safely mint
// an optional viewer token without triggering a destructive OAuth scope reset.
// It returns an empty DID when unauthenticated or when an older OAuth session
// lacks DefaultScopes, leaving the saved session intact.
func (m *AuthManager) PeekViewerAuthReady(ctx context.Context) (string, error) {
	account, source, err := m.activeAccount()
	if errors.Is(err, ErrNotAuthenticated) {
		return "", nil
	}
	if _, pinnedMissing := errors.AsType[*PinnedAccountNotLoggedInError](err); pinnedMissing {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if account.Method != AuthMethodOAuth {
		return account.DID, nil
	}
	did, err := syntax.ParseDID(account.DID)
	if err != nil {
		return "", err
	}
	data, err := m.sessionStore(source).GetSession(ctx, did, "")
	if errors.Is(err, keyring.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !hasOAuthScopes(data.Scopes, DefaultScopes) {
		return "", nil
	}
	return account.DID, nil
}

// APIClient returns an API client and the account DID for the active session,
// whether OAuth or app-password and whether backed by the keyring or the
// insecure file store. Token refreshes are persisted back to whichever store
// backs the session.
func (m *AuthManager) APIClient(ctx context.Context) (*atclient.APIClient, syntax.DID, error) {
	account, source, err := m.activeAccount()
	if err != nil {
		return nil, "", err
	}
	m.logDebug(ctx, "resuming authenticated API client", "did", account.DID, "method", account.Method, "store", sourceName(source))
	if source == sessionSourceInsecureFile && account.Method == AuthMethodPassword {
		session, _, sessErr := m.insecureStore.GetPasswordSession()
		if sessErr != nil {
			if errors.Is(sessErr, keyring.ErrNotFound) {
				return nil, "", ErrNotAuthenticated
			}
			return nil, "", sessErr
		}
		if session.AccountDID.String() != account.DID {
			return nil, "", ErrNotAuthenticated
		}
		return m.resumePasswordClient(*session, m.insecureStore), session.AccountDID, nil
	}
	did, err := syntax.ParseDID(account.DID)
	if err != nil {
		return nil, "", err
	}
	if account.Method == AuthMethodOAuth {
		session, resumeErr := m.resumeOAuthSession(ctx, account, source)
		if resumeErr != nil {
			return nil, "", resumeErr
		}
		return session.APIClient(), session.Data.AccountDID, nil
	}
	passwordSession, err := m.store.GetPasswordSession(ctx, did)
	if err != nil {
		if errors.Is(err, keyring.ErrNotFound) {
			return nil, "", ErrNotAuthenticated
		}
		return nil, "", err
	}
	return m.resumePasswordClient(*passwordSession, m.store), passwordSession.AccountDID, nil
}

// A refresh may finish after logout or a replacement login. Only update the
// session we resumed. Login remains free to create or replace a session.
type sessionStore interface {
	oauth.ClientAuthStore
	refreshPassword(previous, next atclient.PasswordSessionData) error
	refreshOAuth(next oauth.ClientSessionData) error
}

func (m *AuthManager) resumePasswordClient(session atclient.PasswordSessionData, store sessionStore) *atclient.APIClient {
	client := atclient.ResumePasswordSession(session, func(ctx context.Context, next atclient.PasswordSessionData) {
		if err := store.refreshPassword(session, next); err != nil {
			m.logDebug(ctx, "could not persist password session refresh", "error", err)
			return
		}
		session = next
	})
	client.Client = m.client
	return client
}

func (m *AuthManager) restoreOAuthClient(account Account) error {
	if account.ClientID != "" {
		m.app.Config.ClientID = account.ClientID
		if account.CallbackURL != "" {
			m.app.Config.CallbackURL = account.CallbackURL
		}
		return nil
	}
	if account.CallbackURL != "" {
		m.SetCallbackURL(account.CallbackURL)
		return nil
	}
	if m.app.Config.CallbackURL != "" && m.app.Config.ClientID != "" {
		return nil
	}
	return errors.New("OAuth session is missing the login client identity; run \"tg auth login\" once to persist it")
}

func (m *AuthManager) resumeOAuthSession(ctx context.Context, account Account, source sessionSource) (*oauth.ClientSession, error) {
	did, err := syntax.ParseDID(account.DID)
	if err != nil {
		return nil, err
	}
	app := *m.app
	store := m.sessionStore(source)
	app.Store = store
	m.logTrace(ctx, "resuming OAuth session", "did", account.DID, "store", sourceName(source))
	session, err := app.ResumeSession(ctx, did, "")
	if err != nil {
		if errors.Is(err, keyring.ErrNotFound) {
			return nil, ErrNotAuthenticated
		}
		return nil, err
	}
	if err := validateOAuthScopes(ctx, account, session.Data.Scopes, app.Store); err != nil {
		return nil, err
	}
	if err := m.restoreOAuthClient(account); err != nil {
		return nil, err
	}
	session.PersistSessionCallback = func(ctx context.Context, data *oauth.ClientSessionData) {
		if err := store.refreshOAuth(*data); err != nil {
			m.logDebug(ctx, "could not persist OAuth session refresh", "error", err)
		}
	}
	return session, nil
}

func (m *AuthManager) sessionStore(source sessionSource) sessionStore {
	if source == sessionSourceInsecureFile {
		return m.insecureStore
	}
	return m.store
}

func (m *AuthManager) requestContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if m.client == nil || m.client.Timeout <= 0 {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, m.client.Timeout)
}

// SessionStatus probes the server to verify the active session. The probe
// refreshes the access token if needed. Returns ErrNotAuthenticated when
// there is no active account.
func (m *AuthManager) SessionStatus(ctx context.Context) (string, syntax.DID, error) {
	client, did, err := m.APIClient(ctx)
	if err != nil {
		return "", "", err
	}
	err = client.Get(ctx, syntax.NSID("com.atproto.server.getSession"), nil, nil)
	if err == nil {
		return SessionStatusActive, did, nil
	}
	var apiError *atclient.APIError
	if errors.As(err, &apiError) && apiError.StatusCode == http.StatusUnauthorized {
		return SessionStatusExpired, did, nil
	}
	// Indigo does not expose typed refresh failures. Only a credential
	// rejection establishes expiry; transport, server and decode failures do not.
	if strings.Contains(err.Error(), "failed to refresh OAuth tokens") {
		if strings.Contains(err.Error(), "invalid_client_metadata") {
			return "", did, fmt.Errorf("OAuth client identity does not match the stored session; run \"tg auth login\" once to persist it: %w", err)
		}
		if strings.Contains(err.Error(), "token refresh failed (HTTP 401):") || strings.Contains(err.Error(), "invalid_grant") {
			return SessionStatusExpired, did, nil
		}
	}
	return SessionStatusUnknown, did, nil
}

// Logout removes the active account's credentials from whichever store backs
// it (keyring or insecure file). Server-side revocation is best-effort; the
// local entry is removed even if the PDS rejects the revoke request. Returns
// ErrNotAuthenticated when there is no active account.
func (m *AuthManager) Logout(ctx context.Context) error {
	account, source, err := m.activeAccount()
	if err != nil {
		return err
	}
	if source == sessionSourceInsecureFile {
		return m.logoutFile(ctx)
	}
	did, err := syntax.ParseDID(account.DID)
	if err != nil {
		return err
	}
	switch account.Method {
	case AuthMethodOAuth:
		_ = m.restoreOAuthClient(account)
		_ = m.app.Logout(ctx, did, "")
		if err := m.store.DeleteSession(ctx, did, ""); err != nil {
			return fmt.Errorf("clear local session: %w", err)
		}
	case AuthMethodPassword:
		passwordSession, err := m.store.GetPasswordSession(ctx, did)
		if err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return err
		}
		if passwordSession != nil {
			client := atclient.ResumePasswordSession(*passwordSession, nil)
			client.Client = m.client
			if passwordAuth, ok := client.Auth.(*atclient.PasswordAuth); ok {
				_ = passwordAuth.Logout(ctx, client.Client)
			}
		}
		if err := m.store.DeletePasswordSession(ctx, did); err != nil {
			return fmt.Errorf("clear local session: %w", err)
		}
	default:
		return fmt.Errorf("unsupported auth method %q", account.Method)
	}
	return nil
}

// logoutFile revokes the file-backed session server-side (best-effort) and
// deletes the credentials file.
func (m *AuthManager) logoutFile(ctx context.Context) error {
	account, found, err := m.insecureStore.FindAccount()
	if err != nil {
		return err
	}
	if found && account.Method == AuthMethodOAuth {
		_ = m.restoreOAuthClient(account)
		app := *m.app
		app.Store = m.insecureStore
		_ = app.Logout(ctx, syntax.DID(account.DID), "")
		return m.insecureStore.DeleteSession(ctx, syntax.DID(account.DID), "")
	}
	session, _, _ := m.insecureStore.GetPasswordSession()
	if session != nil {
		client := atclient.ResumePasswordSession(*session, nil)
		client.Client = m.client
		if passwordAuth, ok := client.Auth.(*atclient.PasswordAuth); ok {
			_ = passwordAuth.Logout(ctx, client.Client)
		}
	}
	if err := m.insecureStore.DeletePasswordSession(); err != nil {
		return fmt.Errorf("clear local session: %w", err)
	}
	return nil
}

func (m *AuthManager) LogoutAll(ctx context.Context) error {
	accounts, _, keyringErr := m.store.Accounts()
	_, hasFileAccount, err := m.findInsecureFileAccount()
	if err != nil {
		return err
	}
	if keyringErr != nil && !errors.Is(keyringErr, keyring.ErrNotFound) {
		if !hasFileAccount {
			return keyringErr
		}
		accounts = nil
	}
	if len(accounts) == 0 && !hasFileAccount {
		return ErrNotAuthenticated
	}
	originalSelector, originalPinned, originalActAs := m.selector, m.pinnedSelector, m.actAsSelector
	m.pinnedSelector = ""
	m.actAsSelector = ""
	defer func() {
		m.selector = originalSelector
		m.pinnedSelector = originalPinned
		m.actAsSelector = originalActAs
	}()
	var errs []error
	for _, account := range accounts {
		m.selector = account.DID
		if err := m.Logout(ctx); err != nil {
			errs = append(errs, fmt.Errorf("logout %s: %w", account.DID, err))
		}
	}
	if hasFileAccount {
		if err := m.logoutFile(ctx); err != nil {
			errs = append(errs, fmt.Errorf("logout file session: %w", err))
		}
	}
	return errors.Join(errs...)
}

// selectorMatches reports whether selector (empty, DID, or handle) identifies
// the given account, mirroring findAccount's matching for the single-account
// file store.
func selectorMatches(selector string, account Account) bool {
	if selector == "" {
		return true
	}
	return account.DID == selector || strings.EqualFold(account.Handle, selector)
}

func hasOAuthScopes(granted, required []string) bool {
	scopes := make(map[string]bool, len(granted))
	for _, scope := range granted {
		scopes[normalizeOAuthScope(scope)] = true
	}
	for _, scope := range required {
		if !scopes[normalizeOAuthScope(scope)] {
			return false
		}
	}
	return true
}

func normalizeOAuthScope(scope string) string {
	// Servers may encode query parameters or use their named equivalents.
	if permission, err := auth.ParsePermissionString(scope); err == nil {
		return permission.ScopeString()
	}
	return scope
}

func validateOAuthScopes(ctx context.Context, account Account, granted []string, store oauth.ClientAuthStore) error {
	if hasOAuthScopes(granted, DefaultScopes) {
		return nil
	}
	identifier := account.Handle
	if identifier == "" {
		identifier = account.DID
	}
	if err := store.DeleteSession(ctx, syntax.DID(account.DID), ""); err != nil {
		return fmt.Errorf("%w for %s; could not clear saved credentials: %w", ErrOAuthScopeMismatch, identifier, err)
	}
	return fmt.Errorf("%w; signed out %s; run \"tg auth login %s\" again", ErrOAuthScopeMismatch, identifier, identifier)
}
