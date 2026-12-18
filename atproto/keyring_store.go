package atproto

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/auth/oauth"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/zalando/go-keyring"
)

const compressedSecretPrefix = "gzip:"

// Reverse-DNS of the repo so it won't collide with other clients.
const keyringService = "io.github.alyraffauf.tg"

// Interface over go-keyring so tests can inject a fake.
type secretBackend interface {
	lock() (unlock func(), err error)
	Get(service, user string) (string, error)
	Set(service, user, password string) error
	Delete(service, user string) error
}

type goKeyringBackend struct{}

// The keyring is shared even when processes use different XDG data roots.
func (goKeyringBackend) lock() (func(), error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("locate keyring lock directory: %w", err)
	}
	return lockStore(filepath.Join(home, ".local", "state", "tg"), "keyring.lock")
}

func (goKeyringBackend) Get(service, user string) (string, error) {
	return keyring.Get(service, user)
}

func (goKeyringBackend) Set(service, user, password string) error {
	return keyring.Set(service, user, password)
}

func (goKeyringBackend) Delete(service, user string) error {
	return keyring.Delete(service, user)
}

// KeyringStore implements oauth.ClientAuthStore on top of the OS keyring.
// The mutex protects this instance. The backend lock serializes changes to
// sessions and the account index across all instances and processes.
type KeyringStore struct {
	backend secretBackend
	service string

	mu sync.Mutex
	// Most recent auth-request state, tracked so an abandoned login can clean up.
	pendingState string
}

func NewKeyringStore() *KeyringStore {
	return &KeyringStore{backend: goKeyringBackend{}, service: keyringService}
}

const currentSessionKey = "session:current"

const currentPasswordKey = "password:current"

const accountIndexKey = "accounts:index"

const (
	AuthMethodOAuth    = "oauth"
	AuthMethodPassword = "password"
)

type Account struct {
	DID    string `json:"did"`
	Handle string `json:"handle,omitempty"`
	Method string `json:"method"`
	// Loopback OAuth client identity from the login that minted this session.
	// Refresh must reuse these values: ATProto localhost client_id embeds the
	// redirect URI (and scopes), and a later process that rebuilds
	// NewLocalhostConfig("") will 400 as invalid_client_metadata.
	CallbackURL string `json:"callbackUrl,omitempty"`
	ClientID    string `json:"clientId,omitempty"`
}

type accountIndex struct {
	ActiveDID     string    `json:"activeDid,omitempty"`
	ControllerDID string    `json:"controllerDid,omitempty"`
	Accounts      []Account `json:"accounts"`
}

func sessionKey(did string) string { return "oauth:" + did }

func passwordKey(did string) string { return "password:" + did }

func requestKey(state string) string {
	return "request:" + state
}

func (s *KeyringStore) getSecret(key string, target any) error {
	data, err := s.backend.Get(s.service, key)
	if err != nil {
		return err
	}
	decoded := []byte(data)
	if after, ok := strings.CutPrefix(data, compressedSecretPrefix); ok {
		compressed, err := base64.StdEncoding.DecodeString(after)
		if err != nil {
			return fmt.Errorf("decode compressed secret %q: %w", key, err)
		}
		reader, err := gzip.NewReader(bytes.NewReader(compressed))
		if err != nil {
			return fmt.Errorf("open compressed secret %q: %w", key, err)
		}
		decoded, err = io.ReadAll(reader)
		closeErr := reader.Close()
		if err != nil {
			return fmt.Errorf("read compressed secret %q: %w", key, err)
		}
		if closeErr != nil {
			return fmt.Errorf("close compressed secret %q: %w", key, closeErr)
		}
	}
	if err := json.Unmarshal(decoded, target); err != nil {
		return fmt.Errorf("decode secret %q: %w", key, err)
	}
	return nil
}

func (s *KeyringStore) saveSecret(key string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("marshal value: %w", err)
	}
	if len(data) > 1024 {
		var compressed bytes.Buffer
		writer := gzip.NewWriter(&compressed)
		if _, err := writer.Write(data); err != nil {
			return fmt.Errorf("compress value: %w", err)
		}
		if err := writer.Close(); err != nil {
			return fmt.Errorf("finish compressed value: %w", err)
		}
		data = []byte(compressedSecretPrefix + base64.StdEncoding.EncodeToString(compressed.Bytes()))
	}
	return s.backend.Set(s.service, key, string(data))
}

// Ignore not-found errors; the entry is already gone.
func (s *KeyringStore) deleteSecret(key string) error {
	err := s.backend.Delete(s.service, key)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return err
	}
	return nil
}

func (s *KeyringStore) loadIndexLocked() (accountIndex, error) {
	var index accountIndex
	err := s.getSecret(accountIndexKey, &index)
	if !errors.Is(err, keyring.ErrNotFound) {
		return index, err
	}
	// Ordinary reads, including an empty keyring, need no writable directory.
	for _, key := range []string{currentSessionKey, currentPasswordKey} {
		if _, err := s.backend.Get(s.service, key); errors.Is(err, keyring.ErrNotFound) {
			continue
		} else if err != nil {
			return accountIndex{}, err
		}
		index, unlock, err := s.indexForUpdate()
		if err != nil {
			return accountIndex{}, err
		}
		unlock()
		return index, nil
	}
	return accountIndex{Accounts: []Account{}}, nil
}

// Read the index after acquiring the writer lock, including when another
// process might have just migrated the legacy entries.
func (s *KeyringStore) indexForUpdate() (accountIndex, func(), error) {
	unlock, err := s.backend.lock()
	if err != nil {
		return accountIndex{}, nil, err
	}
	var index accountIndex
	err = s.getSecret(accountIndexKey, &index)
	if errors.Is(err, keyring.ErrNotFound) {
		index, err = s.migrateLegacyLocked()
	}
	if err != nil {
		unlock()
		return accountIndex{}, nil, err
	}
	return index, unlock, nil
}

func (s *KeyringStore) migrateLegacyLocked() (accountIndex, error) {
	index := accountIndex{Accounts: []Account{}}
	var oauthSession oauth.ClientSessionData
	if err := s.getSecret(currentSessionKey, &oauthSession); err == nil {
		did := oauthSession.AccountDID.String()
		if saveErr := s.saveSecret(sessionKey(did), oauthSession); saveErr != nil {
			return accountIndex{}, saveErr
		}
		index.Accounts = append(index.Accounts, Account{DID: did, Method: AuthMethodOAuth})
		index.ActiveDID = did
	} else if !errors.Is(err, keyring.ErrNotFound) {
		return accountIndex{}, err
	}

	var passwordSession atclient.PasswordSessionData
	if err := s.getSecret(currentPasswordKey, &passwordSession); err == nil {
		did := passwordSession.AccountDID.String()
		if saveErr := s.saveSecret(passwordKey(did), passwordSession); saveErr != nil {
			return accountIndex{}, saveErr
		}
		if !slices.ContainsFunc(index.Accounts, func(a Account) bool { return a.DID == did }) {
			index.Accounts = append(index.Accounts, Account{DID: did, Method: AuthMethodPassword})
			if index.ActiveDID == "" {
				index.ActiveDID = did
			}
		}
	} else if !errors.Is(err, keyring.ErrNotFound) {
		return accountIndex{}, err
	}

	if len(index.Accounts) == 0 {
		return index, nil
	}
	if err := s.saveSecret(accountIndexKey, index); err != nil {
		return accountIndex{}, err
	}
	if err := s.deleteSecret(currentSessionKey); err != nil {
		return accountIndex{}, err
	}
	if err := s.deleteSecret(currentPasswordKey); err != nil {
		return accountIndex{}, err
	}
	return index, nil
}

func (s *KeyringStore) saveIndexLocked(index accountIndex) error {
	return s.saveSecret(accountIndexKey, index)
}

// A token refresh only changes the session secret. Rewriting an unchanged
// index could undo a concurrent tg auth switch in another process.
func (s *KeyringStore) saveAccountLocked(index accountIndex, did, method string) error {
	for i := range index.Accounts {
		if index.Accounts[i].DID != did {
			continue
		}
		if index.Accounts[i].Method == method {
			return nil
		}
		index.Accounts[i].Method = method
		return s.saveIndexLocked(index)
	}
	index.Accounts = append(index.Accounts, Account{DID: did, Method: method})
	if index.ActiveDID == "" {
		index.ActiveDID = did
	}
	return s.saveIndexLocked(index)
}

func (s *KeyringStore) removeAccountLocked(index *accountIndex, did, method string) {
	index.Accounts = slices.DeleteFunc(index.Accounts, func(a Account) bool {
		return a.DID == did && a.Method == method
	})
	if index.ControllerDID == did {
		index.ControllerDID = ""
	}
	if index.ActiveDID == did {
		switch {
		case index.ControllerDID != "":
			index.ActiveDID = index.ControllerDID
			index.ControllerDID = ""
		case len(index.Accounts) > 0:
			index.ActiveDID = index.Accounts[0].DID
		default:
			index.ActiveDID = ""
		}
	} else if len(index.Accounts) == 0 {
		index.ActiveDID = ""
		index.ControllerDID = ""
	}
}

func findAccount(index accountIndex, selector string) (Account, error) {
	if selector == "" {
		selector = index.ActiveDID
	}
	for _, account := range index.Accounts {
		if account.DID == selector || strings.EqualFold(account.Handle, selector) {
			return account, nil
		}
	}
	return Account{}, keyring.ErrNotFound
}

func (s *KeyringStore) Accounts() ([]Account, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.loadIndexLocked()
	if err != nil {
		return nil, "", err
	}
	return slices.Clone(index.Accounts), index.ActiveDID, nil
}

func (s *KeyringStore) Account(selector string) (Account, error) {
	account, _, err := s.accountWithController(selector)
	return account, err
}

// Read the selected identity and its controller from the same index snapshot.
func (s *KeyringStore) accountWithController(selector string) (Account, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.loadIndexLocked()
	if err != nil {
		return Account{}, "", err
	}
	account, err := findAccount(index, selector)
	if err != nil || account.DID != index.ActiveDID {
		return account, "", err
	}
	return account, index.ControllerDID, nil
}

func (s *KeyringStore) verifyAccountSessionLocked(account Account) error {
	switch account.Method {
	case AuthMethodOAuth:
		var session oauth.ClientSessionData
		return s.getSecret(sessionKey(account.DID), &session)
	case AuthMethodPassword:
		var session atclient.PasswordSessionData
		return s.getSecret(passwordKey(account.DID), &session)
	default:
		return fmt.Errorf("unsupported auth method %q", account.Method)
	}
}

func (s *KeyringStore) SelectAccount(selector string) (Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, unlock, err := s.indexForUpdate()
	if err != nil {
		return Account{}, err
	}
	defer unlock()
	account, err := findAccount(index, selector)
	if err != nil {
		return Account{}, err
	}
	if err := s.verifyAccountSessionLocked(account); err != nil {
		return Account{}, err
	}
	index.ActiveDID = account.DID
	index.ControllerDID = ""
	return account, s.saveIndexLocked(index)
}

// ActAs activates orgSelector as the active account while recording the
// controller account so ExitOrg can return to it. When controllerSelector is
// empty, the persisted controller (if already delegated) or active DID is used.
func (s *KeyringStore) ActAs(orgSelector, controllerSelector string) (org, controller Account, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, unlock, err := s.indexForUpdate()
	if err != nil {
		return Account{}, Account{}, err
	}
	defer unlock()
	if controllerSelector == "" {
		controllerSelector = index.ControllerDID
		if controllerSelector == "" {
			controllerSelector = index.ActiveDID
		}
	}
	controller, err = findAccount(index, controllerSelector)
	if err != nil {
		if errors.Is(err, keyring.ErrNotFound) {
			return Account{}, Account{}, ErrNotAuthenticated
		}
		return Account{}, Account{}, err
	}
	org, err = findAccount(index, orgSelector)
	if err != nil {
		return Account{}, Account{}, err
	}
	if org.DID == controller.DID {
		return Account{}, Account{}, errors.New("already using that account as controller")
	}
	if err := s.verifyAccountSessionLocked(org); err != nil {
		return Account{}, Account{}, err
	}
	index.ActiveDID = org.DID
	index.ControllerDID = controller.DID
	if err := s.saveIndexLocked(index); err != nil {
		return Account{}, Account{}, err
	}
	return org, controller, nil
}

// ExitOrg clears active organization delegation and restores the controller account.
func (s *KeyringStore) ExitOrg() (controller Account, exitedOrgDID string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, unlock, err := s.indexForUpdate()
	if err != nil {
		return Account{}, "", err
	}
	defer unlock()
	if index.ControllerDID == "" {
		return Account{}, "", ErrNotActingAsOrg
	}
	exitedOrgDID = index.ActiveDID
	controller, err = findAccount(index, index.ControllerDID)
	if err != nil {
		return Account{}, "", err
	}
	if err := s.verifyAccountSessionLocked(controller); err != nil {
		return Account{}, "", err
	}
	index.ActiveDID = controller.DID
	index.ControllerDID = ""
	if err := s.saveIndexLocked(index); err != nil {
		return Account{}, "", err
	}
	return controller, exitedOrgDID, nil
}

// ControllerDID returns the controller account DID when acting on behalf of an
// organization, or an empty string otherwise.
func (s *KeyringStore) ControllerDID() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.loadIndexLocked()
	if err != nil {
		if errors.Is(err, keyring.ErrNotFound) {
			return "", nil
		}
		return "", err
	}
	return index.ControllerDID, nil
}

func (s *KeyringStore) SetAccountHandle(did, handle string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, unlock, err := s.indexForUpdate()
	if err != nil {
		return err
	}
	defer unlock()
	for i := range index.Accounts {
		if index.Accounts[i].DID == did {
			index.Accounts[i].Handle = handle
			return s.saveIndexLocked(index)
		}
	}
	return keyring.ErrNotFound
}

// SetAccountOAuthClient stores the loopback client identity used to mint the
// current OAuth session so later processes can refresh with the same client_id.
func (s *KeyringStore) SetAccountOAuthClient(did, callbackURL, clientID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, unlock, err := s.indexForUpdate()
	if err != nil {
		return err
	}
	defer unlock()
	for i := range index.Accounts {
		if index.Accounts[i].DID == did {
			index.Accounts[i].CallbackURL = callbackURL
			index.Accounts[i].ClientID = clientID
			return s.saveIndexLocked(index)
		}
	}
	return keyring.ErrNotFound
}

func (s *KeyringStore) GetSession(_ context.Context, did syntax.DID, _ string) (*oauth.ClientSessionData, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.loadIndexLocked()
	if err != nil {
		return nil, err
	}
	account, err := findAccount(index, did.String())
	if err != nil || account.Method != AuthMethodOAuth {
		return nil, keyring.ErrNotFound
	}
	var session oauth.ClientSessionData
	if err := s.getSecret(sessionKey(account.DID), &session); err != nil {
		return nil, err
	}
	return &session, nil
}

func (s *KeyringStore) SaveSession(_ context.Context, session oauth.ClientSessionData) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, unlock, err := s.indexForUpdate()
	if err != nil {
		return err
	}
	defer unlock()
	did := session.AccountDID.String()
	if err := s.saveSecret(sessionKey(did), session); err != nil {
		return err
	}
	if err := s.saveAccountLocked(index, did, AuthMethodOAuth); err != nil {
		return err
	}
	return s.deleteSecret(passwordKey(did))
}

func (s *KeyringStore) DeleteSession(_ context.Context, did syntax.DID, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, unlock, err := s.indexForUpdate()
	if err != nil {
		return err
	}
	defer unlock()
	account, err := findAccount(index, did.String())
	if err != nil || account.Method != AuthMethodOAuth {
		return nil
	}
	if err := s.deleteSecret(sessionKey(account.DID)); err != nil {
		return err
	}
	s.removeAccountLocked(&index, account.DID, AuthMethodOAuth)
	return s.saveIndexLocked(index)
}

func (s *KeyringStore) GetPasswordSession(_ context.Context, did syntax.DID) (*atclient.PasswordSessionData, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.loadIndexLocked()
	if err != nil {
		return nil, err
	}
	account, err := findAccount(index, did.String())
	if err != nil || account.Method != AuthMethodPassword {
		return nil, keyring.ErrNotFound
	}
	var session atclient.PasswordSessionData
	if err := s.getSecret(passwordKey(account.DID), &session); err != nil {
		return nil, err
	}
	return &session, nil
}

func (s *KeyringStore) SavePasswordSession(_ context.Context, session atclient.PasswordSessionData) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, unlock, err := s.indexForUpdate()
	if err != nil {
		return err
	}
	defer unlock()
	did := session.AccountDID.String()
	if err := s.saveSecret(passwordKey(did), session); err != nil {
		return err
	}
	if err := s.saveAccountLocked(index, did, AuthMethodPassword); err != nil {
		return err
	}
	return s.deleteSecret(sessionKey(did))
}

func (s *KeyringStore) DeletePasswordSession(_ context.Context, did syntax.DID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, unlock, err := s.indexForUpdate()
	if err != nil {
		return err
	}
	defer unlock()
	account, err := findAccount(index, did.String())
	if err != nil || account.Method != AuthMethodPassword {
		return nil
	}
	if err := s.deleteSecret(passwordKey(account.DID)); err != nil {
		return err
	}
	s.removeAccountLocked(&index, account.DID, AuthMethodPassword)
	return s.saveIndexLocked(index)
}

func (s *KeyringStore) GetAuthRequestInfo(_ context.Context, state string) (*oauth.AuthRequestData, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var info oauth.AuthRequestData
	if err := s.getSecret(requestKey(state), &info); err != nil {
		return nil, err
	}
	return &info, nil
}

func (s *KeyringStore) SaveAuthRequestInfo(_ context.Context, info oauth.AuthRequestData) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pendingState = info.State
	return s.saveSecret(requestKey(info.State), info)
}

// Indigo currently ignores SaveAuthRequestInfo errors. Verify persistence
// before asking the user to authorize a request that cannot be completed.
func (s *KeyringStore) verifyPendingAuthRequest() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var info oauth.AuthRequestData
	return s.getSecret(requestKey(s.pendingState), &info)
}

func (s *KeyringStore) DeleteAuthRequestInfo(_ context.Context, state string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pendingState == state {
		s.pendingState = ""
	}
	return s.deleteSecret(requestKey(state))
}

// DeletePendingAuthRequest removes the auth-request entry written by the most
// recent SaveAuthRequestInfo, if it hasn't already been consumed. Used to clean
// up when a login is abandoned before the callback completes. Missing entries
// are ignored.
func (s *KeyringStore) DeletePendingAuthRequest() error {
	s.mu.Lock()
	state := s.pendingState
	s.pendingState = ""
	s.mu.Unlock()
	if state == "" {
		return nil
	}
	return s.deleteSecret(requestKey(state))
}

func (s *KeyringStore) refreshPassword(previous, next atclient.PasswordSessionData) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.backend.lock()
	if err != nil {
		return err
	}
	defer unlock()
	key := passwordKey(previous.AccountDID.String())
	var stored atclient.PasswordSessionData
	if err := s.getSecret(key, &stored); err != nil {
		return err
	}
	if stored != previous {
		return nil
	}
	return s.saveSecret(key, next)
}

func (s *KeyringStore) refreshOAuth(next oauth.ClientSessionData) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.backend.lock()
	if err != nil {
		return err
	}
	defer unlock()
	key := sessionKey(next.AccountDID.String())
	var stored oauth.ClientSessionData
	if err := s.getSecret(key, &stored); err != nil {
		return err
	}
	if stored.SessionID != next.SessionID {
		return nil
	}
	return s.saveSecret(key, next)
}
