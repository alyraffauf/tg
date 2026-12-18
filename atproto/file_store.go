package atproto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/auth/oauth"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/zalando/go-keyring"

	"github.com/alyraffauf/tg/internal/fsutil"
)

var errCredentialsCorrupt = errors.New("corrupt credentials")

const (
	credentialsDirectoryMode = 0o700
	credentialsFileMode      = 0o600
	CredentialsFileName      = "credentials.json"
)

// insecureFileStore persists a single OAuth or app-password session to a plaintext file for
// environments without a Secret Service provider (e.g. headless servers). It is
// opt-in via `tg auth login --insecure` and stores exactly one account;
// re-login overwrites the previous entry.
type insecureFileStore struct {
	path             string
	mu               sync.Mutex
	pending          *oauth.AuthRequestData
	protectedAccount *Account
}

// credentialRecord is the on-disk JSON shape: the account handle alongside the
// session, so the active account can be reported without resolving the DID.
type credentialRecord struct {
	OAuth       *oauth.ClientSessionData      `json:"oauth,omitempty"`
	CallbackURL string                        `json:"callbackUrl,omitempty"`
	ClientID    string                        `json:"clientId,omitempty"`
	Active      bool                          `json:"active,omitempty"`
	Handle      string                        `json:"handle"`
	Session     *atclient.PasswordSessionData `json:"session,omitempty"`
}

// newInsecureFileStore creates a store rooted at $XDG_DATA_HOME/tg/credentials.json
// (default ~/.local/share/tg/credentials.json), creating the directory with
// 0700 permissions. Returns an error if the home directory cannot be located or
// the directory cannot be created.
func newInsecureFileStore() (*insecureFileStore, error) {
	store, err := openInsecureFileStore()
	if err != nil {
		return nil, err
	}
	if err := ensureCredentialsDir(filepath.Dir(store.path)); err != nil {
		return nil, err
	}
	return store, nil
}

// openInsecureFileStore returns a handle to $XDG_DATA_HOME/tg/credentials.json
// without creating or modifying the directory on disk until a write occurs.
func openInsecureFileStore() (*insecureFileStore, error) {
	dir, err := insecureCredentialsDir()
	if err != nil {
		return nil, err
	}
	return &insecureFileStore{path: filepath.Join(dir, CredentialsFileName)}, nil
}

func ensureCredentialsDir(dir string) error {
	if err := os.MkdirAll(dir, credentialsDirectoryMode); err != nil {
		return fmt.Errorf("create credentials directory: %w", err)
	}
	if err := os.Chmod(dir, credentialsDirectoryMode); err != nil {
		return fmt.Errorf("secure credentials directory: %w", err)
	}
	return nil
}

// CredentialsDir returns the directory where file-backed credentials
// (--insecure) are stored: $XDG_DATA_HOME/tg or ~/.local/share/tg.
func CredentialsDir() (string, error) {
	return insecureCredentialsDir()
}

func insecureCredentialsDir() (string, error) {
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		return filepath.Join(xdg, "tg"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate home directory: %w", err)
	}
	return filepath.Join(home, ".local", "share", "tg"), nil
}

// Lock a separate, stable file. Replacing or removing credentials.json must
// never change which lock a second CLI or MCP request acquires.
func lockStore(dir, name string) (func(), error) {
	if err := os.MkdirAll(dir, credentialsDirectoryMode); err != nil {
		return nil, fmt.Errorf("create lock directory: %w", err)
	}
	file, err := fsutil.Lock(filepath.Join(dir, name))
	if err != nil {
		return nil, fmt.Errorf("lock credential store: %w", err)
	}
	return func() { _ = file.Close() }, nil
}

func (s *insecureFileStore) lockForUpdate() (func(), error) {
	unlock, err := lockStore(filepath.Dir(s.path), "credentials.lock")
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	return func() {
		s.mu.Unlock()
		unlock()
	}, nil
}

// load reads and decodes the credential file. A missing file is reported as
// keyring.ErrNotFound so callers can share the same not-found handling as the
// keyring path.
func (s *insecureFileStore) load() (*credentialRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

func (s *insecureFileStore) loadLocked() (*credentialRecord, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, keyring.ErrNotFound
		}
		return nil, fmt.Errorf("read credentials file %q: %w", s.path, err)
	}
	var record credentialRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, fmt.Errorf("parse credentials file %q: %w: %w", s.path, errCredentialsCorrupt, err)
	}
	if record.OAuth == nil && record.Session == nil {
		return nil, fmt.Errorf("credentials file %q has no session: %w", s.path, errCredentialsCorrupt)
	}
	return &record, nil
}

// saveLocked writes the record atomically with restrictive permissions.
func (s *insecureFileStore) saveLocked(record credentialRecord) error {
	data, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("marshal credentials: %w", err)
	}
	directory := filepath.Dir(s.path)
	if err = ensureCredentialsDir(directory); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(directory, ".credentials-*")
	if err != nil {
		return fmt.Errorf("create temporary credentials file: %w", err)
	}
	temporaryPath := temporary.Name()
	committed := false
	defer func() {
		_ = temporary.Close()
		if !committed {
			_ = os.Remove(temporaryPath)
		}
	}()
	if err := temporary.Chmod(credentialsFileMode); err != nil {
		return fmt.Errorf("secure temporary credentials file: %w", err)
	}
	if _, err := temporary.Write(data); err != nil {
		return fmt.Errorf("write temporary credentials file: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		return fmt.Errorf("sync temporary credentials file: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close temporary credentials file: %w", err)
	}
	if err := os.Rename(temporaryPath, s.path); err != nil {
		return fmt.Errorf("replace credentials file: %w", err)
	}
	committed = true
	if err := fsutil.SyncDir(directory); err != nil {
		return fmt.Errorf("sync credentials directory: %w", err)
	}
	return nil
}

// GetPasswordSession returns the stored session and the handle it was saved
// under.
func (s *insecureFileStore) GetPasswordSession() (*atclient.PasswordSessionData, string, error) {
	record, err := s.load()
	if err != nil {
		return nil, "", err
	}
	if record.OAuth != nil || record.Session == nil {
		return nil, "", keyring.ErrNotFound
	}
	session := *record.Session
	return &session, record.Handle, nil
}

// FindAccount returns the account described by the stored session.
func (s *insecureFileStore) FindAccount() (Account, bool, error) {
	record, err := s.load()
	if errors.Is(err, keyring.ErrNotFound) {
		return Account{}, false, nil
	}
	if err != nil {
		return Account{}, false, err
	}
	return record.account(), true, nil
}

func (r *credentialRecord) account() Account {
	if r.OAuth != nil {
		return Account{DID: r.OAuth.AccountDID.String(), Handle: r.Handle, Method: AuthMethodOAuth, CallbackURL: r.CallbackURL, ClientID: r.ClientID}
	}
	return Account{DID: r.Session.AccountDID.String(), Handle: r.Handle, Method: AuthMethodPassword}
}

// SavePasswordSession writes the session for the given handle, overwriting any
// existing entry.
func (s *insecureFileStore) SavePasswordSession(handle string, session atclient.PasswordSessionData) error {
	unlock, err := s.lockForUpdate()
	if err != nil {
		return err
	}
	defer unlock()
	record, err := s.loadLocked()
	if err != nil && !errors.Is(err, keyring.ErrNotFound) && !errors.Is(err, errCredentialsCorrupt) {
		return err
	}
	active := record != nil && record.Active && record.account().DID == session.AccountDID.String()
	return s.saveLocked(credentialRecord{Handle: handle, Session: &session, Active: active})
}

// DeletePasswordSession removes the credential file. A missing file is not an
// error.
func (s *insecureFileStore) DeletePasswordSession() error {
	unlock, err := s.lockForUpdate()
	if err != nil {
		return err
	}
	defer unlock()
	return s.deleteLocked()
}

func (s *insecureFileStore) deleteLocked() error {
	err := os.Remove(s.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("delete credentials file: %w", err)
	}
	return nil
}

// setActive makes the file account take precedence over the keyring active
// account; selecting a keyring account clears this marker.
func (s *insecureFileStore) setActive(active bool) error {
	if !active {
		if _, err := os.Stat(s.path); err != nil {
			return nil
		}
	}
	unlock, err := s.lockForUpdate()
	if err != nil {
		return err
	}
	defer unlock()
	record, err := s.loadLocked()
	// An unreadable file has no usable session or active marker. Clearing
	// its selection must not prevent selecting a healthy keyring account.
	if err != nil && !active {
		return nil
	}
	if err != nil {
		return err
	}
	record.Active = active
	return s.saveLocked(*record)
}

func (s *insecureFileStore) activeDID() string {
	record, err := s.load()
	// Marker lookup is best-effort; session reads still report file errors.
	if err != nil {
		return ""
	}
	if record.Active {
		return record.account().DID
	}
	return ""
}

var _ oauth.ClientAuthStore = (*insecureFileStore)(nil)

func (s *insecureFileStore) GetSession(_ context.Context, did syntax.DID, _ string) (*oauth.ClientSessionData, error) {
	record, err := s.load()
	if err != nil {
		return nil, err
	}
	if record.OAuth == nil || record.OAuth.AccountDID != did {
		return nil, keyring.ErrNotFound
	}
	return record.OAuth, nil
}

func (s *insecureFileStore) SaveSession(_ context.Context, session oauth.ClientSessionData) error {
	unlock, err := s.lockForUpdate()
	if err != nil {
		return err
	}
	defer unlock()
	if s.protectedAccount != nil && session.AccountDID.String() != s.protectedAccount.DID {
		return errInsecureNoSwitchConflict(*s.protectedAccount)
	}
	record, err := s.loadLocked()
	if err != nil && !errors.Is(err, keyring.ErrNotFound) && !errors.Is(err, errCredentialsCorrupt) {
		return err
	}
	if record == nil || record.account().DID != session.AccountDID.String() {
		record = &credentialRecord{}
	} else if record.OAuth == nil {
		// Replacing a password session for the same file-backed account:
		// preserve its active marker while switching to OAuth.
		record = &credentialRecord{Active: record.Active}
	}
	record.Session = nil
	record.OAuth = &session
	return s.saveLocked(*record)
}

func (s *insecureFileStore) DeleteSession(_ context.Context, did syntax.DID, _ string) error {
	unlock, err := s.lockForUpdate()
	if err != nil {
		return err
	}
	defer unlock()
	record, err := s.loadLocked()
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if record.OAuth == nil || record.OAuth.AccountDID != did {
		return nil
	}
	return s.deleteLocked()
}

// Pending OAuth requests live only for the lifetime of the login process.
func (s *insecureFileStore) GetAuthRequestInfo(_ context.Context, state string) (*oauth.AuthRequestData, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil || s.pending.State != state {
		return nil, keyring.ErrNotFound
	}
	info := *s.pending
	return &info, nil
}

func (s *insecureFileStore) SaveAuthRequestInfo(_ context.Context, info oauth.AuthRequestData) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending = &info
	return nil
}

func (s *insecureFileStore) DeleteAuthRequestInfo(_ context.Context, state string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending != nil && s.pending.State == state {
		s.pending = nil
	}
	return nil
}

func (s *insecureFileStore) protectAccountForLogin(account *Account) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if account == nil {
		s.protectedAccount = nil
		return
	}
	copied := *account
	s.protectedAccount = &copied
}

func (s *insecureFileStore) finishOAuthLogin(handle, callbackURL, clientID string, makeActive bool) error {
	unlock, err := s.lockForUpdate()
	if err != nil {
		return err
	}
	defer unlock()
	s.protectedAccount = nil
	record, err := s.loadLocked()
	if err != nil {
		return err
	}
	record.Handle = handle
	record.CallbackURL = callbackURL
	record.ClientID = clientID
	if makeActive {
		record.Active = true
	}
	return s.saveLocked(*record)
}

func (s *insecureFileStore) cancelLogin() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending = nil
	s.protectedAccount = nil
}

func (s *insecureFileStore) refreshPassword(previous, next atclient.PasswordSessionData) error {
	unlock, err := s.lockForUpdate()
	if err != nil {
		return err
	}
	defer unlock()
	record, err := s.loadLocked()
	if err != nil {
		return err
	}
	if record.Session == nil || *record.Session != previous {
		return nil
	}
	record.Session = &next
	return s.saveLocked(*record)
}

func (s *insecureFileStore) refreshOAuth(next oauth.ClientSessionData) error {
	unlock, err := s.lockForUpdate()
	if err != nil {
		return err
	}
	defer unlock()
	record, err := s.loadLocked()
	if err != nil {
		return err
	}
	if record.OAuth == nil || record.OAuth.AccountDID != next.AccountDID || record.OAuth.SessionID != next.SessionID {
		return nil
	}
	record.OAuth = &next
	return s.saveLocked(*record)
}
