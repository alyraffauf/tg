package atproto

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/auth/oauth"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/zalando/go-keyring"
)

func newTestInsecureFileStore(t *testing.T) *insecureFileStore {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	store, err := newInsecureFileStore()
	if err != nil {
		t.Fatalf("newInsecureFileStore: %v", err)
	}
	return store
}

func TestFileStore_RoundTrip(t *testing.T) {
	store := newTestInsecureFileStore(t)
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	session := samplePasswordSession(did, "https://pds.example.com")

	if err := store.SavePasswordSession("alice.example.com", session); err != nil {
		t.Fatalf("SavePasswordSession: %v", err)
	}

	got, handle, err := store.GetPasswordSession()
	if err != nil {
		t.Fatalf("GetPasswordSession: %v", err)
	}
	if handle != "alice.example.com" {
		t.Errorf("handle = %q, want %q", handle, "alice.example.com")
	}
	if got.AccountDID != did {
		t.Errorf("AccountDID = %v, want %v", got.AccountDID, did)
	}
	if got.AccessToken != "access" {
		t.Errorf("AccessToken = %q, want %q", got.AccessToken, "access")
	}
}

func TestFileStore_NotFoundWhenAbsent(t *testing.T) {
	store := newTestInsecureFileStore(t)
	_, _, err := store.GetPasswordSession()
	if !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("expected keyring.ErrNotFound, got %v", err)
	}
}

func TestFileStore_DeleteIsIdempotent(t *testing.T) {
	store := newTestInsecureFileStore(t)
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	if err := store.SavePasswordSession("alice.example.com", samplePasswordSession(did, "https://pds.example.com")); err != nil {
		t.Fatalf("SavePasswordSession: %v", err)
	}
	if err := store.DeletePasswordSession(); err != nil {
		t.Fatalf("first DeletePasswordSession: %v", err)
	}
	if err := store.DeletePasswordSession(); err != nil {
		t.Fatalf("second DeletePasswordSession: %v", err)
	}
}

func TestFileStore_FilePermissions(t *testing.T) {
	store := newTestInsecureFileStore(t)
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	if err := store.SavePasswordSession("alice.example.com", samplePasswordSession(did, "https://pds.example.com")); err != nil {
		t.Fatalf("SavePasswordSession: %v", err)
	}

	info, err := os.Stat(store.path)
	if err != nil {
		t.Fatalf("stat credentials file: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("file mode = %o, want 0600", perm)
	}

	dir := filepath.Dir(store.path)
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat credentials dir: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Errorf("dir mode = %o, want 0700", perm)
	}
}

func TestFileStore_TightensExistingDirectoryPermissions(t *testing.T) {
	dataHome := t.TempDir()
	directory := filepath.Join(dataHome, "tg")
	if err := os.Mkdir(directory, 0o755); err != nil { //nolint:gosec // intentionally broad permissions to verify tightening to 0700
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", dataHome)
	store, err := newInsecureFileStore()
	if err != nil {
		t.Fatalf("newInsecureFileStore() error = %v", err)
	}
	info, err := os.Stat(filepath.Dir(store.path))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("credentials directory mode = %o", info.Mode().Perm())
	}
}

func TestFileStore_OverwritesPreviousEntry(t *testing.T) {
	store := newTestInsecureFileStore(t)
	first := mustDID(t, "did:plc:111111111111111111111111")
	second := mustDID(t, "did:plc:222222222222222222222222")

	if err := store.SavePasswordSession("alice.example.com", samplePasswordSession(first, "https://pds.example.com")); err != nil {
		t.Fatalf("save first: %v", err)
	}
	if err := store.SavePasswordSession("bob.example.com", samplePasswordSession(second, "https://pds.example.com")); err != nil {
		t.Fatalf("save second: %v", err)
	}

	got, handle, err := store.GetPasswordSession()
	if err != nil {
		t.Fatalf("GetPasswordSession: %v", err)
	}
	if got.AccountDID != second {
		t.Errorf("AccountDID = %v, want %v (latest entry)", got.AccountDID, second)
	}
	if handle != "bob.example.com" {
		t.Errorf("handle = %q, want %q", handle, "bob.example.com")
	}
}

// newAuthManagerWithFileStore builds an AuthManager backed by a file store
// rooted in a temp directory and a fake keyring (so keyring lookups always miss
// unless a test seeds them).
func newAuthManagerWithFileStore(t *testing.T, callbackURL string) *AuthManager {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	insecureStore, err := newInsecureFileStore()
	if err != nil {
		t.Fatalf("newInsecureFileStore: %v", err)
	}
	manager := newAuthManagerForTest(callbackURL, testKeyringStore(newFakeKeyring()))
	manager.insecureStore = insecureStore
	return manager
}

func saveFileSession(t *testing.T, manager *AuthManager, did syntax.DID) {
	t.Helper()
	if err := manager.insecureStore.SavePasswordSession("alice.example.com", samplePasswordSession(did, "https://pds.example.com")); err != nil {
		t.Fatalf("SavePasswordSession: %v", err)
	}
}

func makeKeyringUnavailable(t *testing.T, manager *AuthManager) {
	t.Helper()
	backend, ok := manager.store.backend.(*fakeKeyring)
	if !ok {
		t.Fatal("test manager does not use a fake keyring")
	}
	backend.getErr = errors.New("Secret Service is unavailable")
}

func TestAuthManager_CurrentDIDFromFile(t *testing.T) {
	manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:8095/callback")
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	saveFileSession(t, manager, did)

	got, err := manager.CurrentDID(context.Background())
	if err != nil {
		t.Fatalf("CurrentDID: %v", err)
	}
	if got != did {
		t.Errorf("CurrentDID = %v, want %v", got, did)
	}
}

func TestAuthManager_CurrentDIDFromFileWhenKeyringUnavailable(t *testing.T) {
	manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:8095/callback")
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	saveFileSession(t, manager, did)
	makeKeyringUnavailable(t, manager)

	got, err := manager.CurrentDID(context.Background())
	if err != nil {
		t.Fatalf("CurrentDID: %v", err)
	}
	if got != did {
		t.Errorf("CurrentDID = %v, want %v", got, did)
	}
}

func TestAuthManager_PrefersKeyringAccountOverFileAccount(t *testing.T) {
	manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:8095/callback")
	keyringDID := mustDID(t, "did:plc:111111111111111111111111")
	fileDID := mustDID(t, "did:plc:222222222222222222222222")
	if err := manager.store.SavePasswordSession(context.Background(), samplePasswordSession(keyringDID, "https://pds.example.com")); err != nil {
		t.Fatalf("SavePasswordSession: %v", err)
	}
	saveFileSession(t, manager, fileDID)

	account, source, err := manager.activeAccount()
	if err != nil {
		t.Fatalf("activeAccount: %v", err)
	}
	if source != sessionSourceKeyring {
		t.Errorf("source = %v, want keyring", source)
	}
	if account.DID != keyringDID.String() {
		t.Errorf("account DID = %q, want %q", account.DID, keyringDID)
	}
}

func TestAuthManager_CurrentSessionFileIsNotOAuth(t *testing.T) {
	// App-password sessions use APIClient instead of CurrentSession.
	manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:8095/callback")
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	saveFileSession(t, manager, did)
	_, err := manager.CurrentSession(context.Background())
	if !errors.Is(err, ErrNotAuthenticated) {
		t.Fatalf("expected ErrNotAuthenticated for file-backed session, got %v", err)
	}
}

func TestAuthManager_APIClientReadsFromFile(t *testing.T) {
	manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:8095/callback")
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	saveFileSession(t, manager, did)

	client, gotDID, err := manager.APIClient(context.Background())
	if err != nil {
		t.Fatalf("APIClient: %v", err)
	}
	if gotDID != did {
		t.Errorf("APIClient DID = %v, want %v", gotDID, did)
	}
	if client == nil {
		t.Fatal("APIClient returned nil client")
	}
}

func TestAuthManager_LogoutDeletesFile(t *testing.T) {
	manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:8095/callback")
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	saveFileSession(t, manager, did)

	if err := manager.Logout(context.Background()); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if _, _, err := manager.insecureStore.GetPasswordSession(); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("expected credentials file deleted, got %v", err)
	}
}

func TestAuthManager_LogoutWithoutAnySession(t *testing.T) {
	// Neither keyring nor file store has a session.
	manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:8095/callback")
	err := manager.Logout(context.Background())
	if !errors.Is(err, ErrNotAuthenticated) {
		t.Fatalf("expected ErrNotAuthenticated, got %v", err)
	}
}

func TestAuthManager_AccountsIncludesFileAccount(t *testing.T) {
	manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:8095/callback")
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	saveFileSession(t, manager, did)

	accounts, activeDID, err := manager.Accounts()
	if err != nil {
		t.Fatalf("Accounts: %v", err)
	}
	if len(accounts) != 1 {
		t.Fatalf("expected 1 account, got %d", len(accounts))
	}
	if accounts[0].DID != did.String() {
		t.Errorf("account DID = %q, want %q", accounts[0].DID, did.String())
	}
	if accounts[0].Method != AuthMethodPassword {
		t.Errorf("account method = %q, want %q", accounts[0].Method, AuthMethodPassword)
	}
	if activeDID != did.String() {
		t.Errorf("activeDID = %q, want %q", activeDID, did.String())
	}
}

func TestAuthManager_SelectAccountFindsFileAccount(t *testing.T) {
	manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:8095/callback")
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	saveFileSession(t, manager, did)

	account, err := manager.SelectAccount(did.String())
	if err != nil {
		t.Fatalf("SelectAccount by DID: %v", err)
	}
	if account.DID != did.String() {
		t.Errorf("account DID = %q, want %q", account.DID, did.String())
	}

	account, err = manager.SelectAccount("alice.example.com")
	if err != nil {
		t.Fatalf("SelectAccount by handle: %v", err)
	}
	if account.DID != did.String() {
		t.Errorf("account DID = %q, want %q", account.DID, did.String())
	}
}

func TestAuthManager_SelectAccountFindsFileAccountWhenKeyringUnavailable(t *testing.T) {
	manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:8095/callback")
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	saveFileSession(t, manager, did)
	makeKeyringUnavailable(t, manager)

	account, err := manager.SelectAccount("alice.example.com")
	if err != nil {
		t.Fatalf("SelectAccount: %v", err)
	}
	if account.DID != did.String() {
		t.Errorf("account DID = %q, want %q", account.DID, did.String())
	}
}

func TestAuthManager_LogoutAllClearsFileAndKeyring(t *testing.T) {
	manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:8095/callback")
	fileDID := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	saveFileSession(t, manager, fileDID)

	if err := manager.LogoutAll(context.Background()); err != nil {
		t.Fatalf("LogoutAll: %v", err)
	}
	if _, _, err := manager.insecureStore.GetPasswordSession(); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("expected credentials file deleted after LogoutAll, got %v", err)
	}
}

func TestAuthManager_LogoutAllClearsFileWhenKeyringUnavailable(t *testing.T) {
	manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:8095/callback")
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	saveFileSession(t, manager, did)
	makeKeyringUnavailable(t, manager)

	if err := manager.LogoutAll(context.Background()); err != nil {
		t.Fatalf("LogoutAll: %v", err)
	}
	if _, _, err := manager.insecureStore.GetPasswordSession(); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("expected credentials file deleted after LogoutAll, got %v", err)
	}
}

func TestAuthManager_LogoutAllWithoutAnySession(t *testing.T) {
	manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:8095/callback")
	err := manager.LogoutAll(context.Background())
	if !errors.Is(err, ErrNotAuthenticated) {
		t.Fatalf("expected ErrNotAuthenticated, got %v", err)
	}
}

func TestAccountSelectionPersistsAcrossStoresAndRestart(t *testing.T) {
	manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:8095/callback")
	fileDID := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	keyringDID := mustDID(t, "did:plc:111111111111111111111111")
	saveFileSession(t, manager, fileDID)
	if err := manager.store.SavePasswordSession(context.Background(), samplePasswordSession(keyringDID, "https://pds.example")); err != nil {
		t.Fatal(err)
	}
	for _, did := range []syntax.DID{fileDID, keyringDID, fileDID} {
		if _, err := manager.SelectAccount(did.String()); err != nil {
			t.Fatal(err)
		}
		restored := newAuthManagerForTest("", manager.store)
		restored.insecureStore = &insecureFileStore{path: manager.insecureStore.path}
		got, err := restored.CurrentDID(context.Background())
		if err != nil || got != did {
			t.Fatalf("selected %s, restored %s: %v", did, got, err)
		}
		_, active, err := restored.Accounts()
		if err != nil || active != did.String() {
			t.Fatalf("active=%s err=%v", active, err)
		}
		// Session refresh must not reset the selected store.
		session, handle, err := restored.insecureStore.GetPasswordSession()
		if err != nil {
			t.Fatal(err)
		}
		if err = restored.insecureStore.SavePasswordSession(handle, *session); err != nil {
			t.Fatal(err)
		}
		got, err = restored.CurrentDID(context.Background())
		if err != nil || got != did {
			t.Fatalf("refresh changed selected account from %s to %s: %v", did, got, err)
		}
		manager = restored
	}
}

func TestCorruptOptionalCredentialsDoNotBlockKeyringRecovery(t *testing.T) {
	manager := newAuthManagerWithFileStore(t, "")
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	if err := manager.store.SavePasswordSession(context.Background(), samplePasswordSession(did, "https://pds.example")); err != nil {
		t.Fatal(err)
	}
	damaged := []byte("{")
	if err := os.WriteFile(manager.insecureStore.path, damaged, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := manager.CurrentDID(context.Background())
	if err != nil || got != did {
		t.Fatalf("implicit account=%s err=%v", got, err)
	}
	if _, err = manager.SelectAccount(did.String()); err != nil {
		t.Fatal(err)
	}
	restored := newAuthManagerForTest("", manager.store)
	restored.insecureStore = &insecureFileStore{path: manager.insecureStore.path}
	got, err = restored.CurrentDID(context.Background())
	if err != nil || got != did {
		t.Fatalf("restored account=%s err=%v", got, err)
	}
	if _, err = restored.SelectAccount("did:plc:111111111111111111111111"); err == nil || !strings.Contains(err.Error(), manager.insecureStore.path) {
		t.Fatalf("missing credential-file diagnostic: %v", err)
	}
	restored.client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Header: make(http.Header)}, nil
	})}
	if err = restored.Logout(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err = restored.CurrentDID(context.Background()); err == nil {
		t.Fatal("corrupt file was accepted as a session")
	}
	unchanged, err := os.ReadFile(manager.insecureStore.path)
	if err != nil || string(unchanged) != string(damaged) {
		t.Fatalf("optional credentials modified: %q err=%v", unchanged, err)
	}
}

func TestFreshCredentialsReplaceCorruptFileAndCanBeSelected(t *testing.T) {
	manager := newAuthManagerWithFileStore(t, "")
	keyringDID := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	fileDID := mustDID(t, "did:plc:111111111111111111111111")
	if err := manager.store.SavePasswordSession(context.Background(), samplePasswordSession(keyringDID, "https://pds.example")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manager.insecureStore.path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := manager.insecureStore.SavePasswordSession("file.example", samplePasswordSession(fileDID, "https://pds.example")); err != nil {
		t.Fatal(err)
	}
	session, _, err := manager.insecureStore.GetPasswordSession()
	if err != nil || session.AccountDID != fileDID {
		t.Fatalf("session=%+v err=%v", session, err)
	}
	got, err := manager.CurrentDID(context.Background())
	if err != nil || got != keyringDID {
		t.Fatalf("saving credentials changed selection: %s err=%v", got, err)
	}
	if _, err = manager.SelectAccount(fileDID.String()); err != nil {
		t.Fatal(err)
	}
	restored := newAuthManagerForTest("", manager.store)
	restored.insecureStore = &insecureFileStore{path: manager.insecureStore.path}
	got, err = restored.CurrentDID(context.Background())
	if err != nil || got != fileDID {
		t.Fatalf("selected replacement not restored: %s err=%v", got, err)
	}
}

func TestFreshCredentialsPreservePermissionErrors(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses file read permissions")
	}
	store := newTestInsecureFileStore(t)
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	if err := os.WriteFile(store.path, []byte("protected"), 0o000); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(store.path, 0o600) }()
	err := store.SavePasswordSession("file.example", samplePasswordSession(did, "https://pds.example"))
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("err=%v", err)
	}
	if err = os.Chmod(store.path, 0o600); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(store.path)
	if err != nil || string(contents) != "protected" {
		t.Fatalf("protected file replaced: %q err=%v", contents, err)
	}
}

func TestCredentialsDir(t *testing.T) {
	xdg := t.TempDir()
	home := t.TempDir()

	t.Run("xdg data home", func(t *testing.T) {
		t.Setenv("XDG_DATA_HOME", xdg)
		t.Setenv("HOME", home)
		got, err := CredentialsDir()
		if err != nil {
			t.Fatalf("CredentialsDir() error = %v", err)
		}
		want := filepath.Join(xdg, "tg")
		if got != want {
			t.Fatalf("CredentialsDir() = %q, want %q", got, want)
		}
		if _, statErr := os.Stat(want); !os.IsNotExist(statErr) {
			t.Fatalf("CredentialsDir() created directory unexpectedly: stat err = %v", statErr)
		}
	})

	t.Run("home fallback", func(t *testing.T) {
		t.Setenv("XDG_DATA_HOME", "")
		t.Setenv("HOME", home)
		got, err := CredentialsDir()
		if err != nil {
			t.Fatalf("CredentialsDir() error = %v", err)
		}
		want := filepath.Join(home, ".local", "share", "tg")
		if got != want {
			t.Fatalf("CredentialsDir() = %q, want %q", got, want)
		}
	})

	t.Run("NewAuthManagerWithClient does not create credentials dir", func(t *testing.T) {
		fresh := t.TempDir()
		t.Setenv("XDG_DATA_HOME", fresh)
		manager := NewAuthManagerWithClient(http.DefaultClient)
		if manager.insecureStore == nil {
			t.Fatal("insecureStore is nil")
		}
		dir := filepath.Join(fresh, "tg")
		if _, statErr := os.Stat(dir); !os.IsNotExist(statErr) {
			t.Fatalf("NewAuthManagerWithClient created %q unexpectedly: %v", dir, statErr)
		}
		// Writing lazily creates the directory with 0700 permissions.
		did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
		if err := manager.insecureStore.SavePasswordSession("alice.example", samplePasswordSession(did, "https://pds.example")); err != nil {
			t.Fatalf("SavePasswordSession() error = %v", err)
		}
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("stat credentials dir after save: %v", err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("dir mode = %o, want 0700", info.Mode().Perm())
		}
	})
}

func TestInsecureOAuthLoginResumeRefreshAndLogoutWithoutKeyring(t *testing.T) {
	ctx := context.Background()
	manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:45678/callback")
	makeKeyringUnavailable(t, manager)
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	directory := identity.NewMockDirectory()
	directory.Insert(identity.Identity{
		DID: did, Handle: syntax.Handle("alice.example"),
		Services: map[string]identity.ServiceEndpoint{"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: "https://pds.example"}},
	})
	manager.app.Dir = directory
	var state string
	var originalClientID string
	client := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		status := http.StatusOK
		var body string
		switch request.URL.Path {
		case "/.well-known/oauth-protected-resource":
			body = `{"resource":"https://pds.example","authorization_servers":["https://auth.example"]}`
		case "/.well-known/oauth-authorization-server":
			body = `{
				"issuer":"https://auth.example",
				"authorization_endpoint":"https://auth.example/authorize",
				"token_endpoint":"https://auth.example/token",
				"revocation_endpoint":"https://auth.example/revoke",
				"pushed_authorization_request_endpoint":"https://auth.example/par",
				"response_types_supported":["code"],
				"grant_types_supported":["authorization_code","refresh_token"],
				"code_challenge_methods_supported":["S256"],
				"token_endpoint_auth_methods_supported":["none","private_key_jwt"],
				"token_endpoint_auth_signing_alg_values_supported":["ES256"],
				"dpop_signing_alg_values_supported":["ES256"],
				"scopes_supported":["atproto"],
				"authorization_response_iss_parameter_supported":true,
				"require_pushed_authorization_requests":true,
				"client_id_metadata_document_supported":true
			}`
		case "/par":
			if err := request.ParseForm(); err != nil {
				t.Fatal(err)
			}
			state = request.Form.Get("state")
			originalClientID = request.Form.Get("client_id")
			status = http.StatusCreated
			body = `{"request_uri":"urn:ietf:params:oauth:request_uri:test","expires_in":300}`
		case "/token":
			if err := request.ParseForm(); err != nil {
				t.Fatal(err)
			}
			if request.Form.Get("client_id") != originalClientID {
				t.Fatal("token request lost original OAuth client identity")
			}
			access, refresh := "initial-access", "initial-refresh"
			if request.Form.Get("grant_type") == "refresh_token" {
				if request.Form.Get("refresh_token") != "initial-refresh" {
					t.Fatal("refresh token not restored")
				}
				access, refresh = "new-access", "new-refresh"
			}
			data, err := json.Marshal(map[string]string{
				"access_token": access, "refresh_token": refresh, "token_type": "DPoP",
				"sub": did.String(), "scope": strings.Join(DefaultScopes, " "),
			})
			if err != nil {
				t.Fatal(err)
			}
			body = string(data)
		case "/xrpc/com.atproto.server.getSession":
			if request.Header.Get("Authorization") != "DPoP new-access" {
				t.Fatal("API client did not use refreshed token")
			}
			body = "{}"
		case "/revoke":
			status = http.StatusInternalServerError
			body = "{}"
		default:
			t.Fatalf("unexpected request: %s", request.URL)
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	manager.app.Client = client
	manager.app.Resolver.Client = client
	loginURL, err := manager.StartLogin(ctx, "alice.example", true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(loginURL, "https://auth.example/authorize?") || state == "" {
		t.Fatal("missing authorization URL or state")
	}
	if err = manager.FinishLogin(ctx, url.Values{"state": {state}, "iss": {"https://auth.example"}, "code": {"approved"}}); err != nil {
		t.Fatal(err)
	}
	manager.CancelLogin()
	if _, err = manager.insecureStore.GetAuthRequestInfo(ctx, state); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("pending request was not removed: %v", err)
	}
	file, err := os.Stat(manager.insecureStore.path)
	if err != nil || file.Mode().Perm() != 0o600 {
		t.Fatalf("credential permissions: %v, %v", file, err)
	}

	restored := newAuthManagerForTest("", manager.store)
	restored.insecureStore = &insecureFileStore{path: manager.insecureStore.path}
	restored.app.Client = client
	accounts, active, err := restored.Accounts()
	if err != nil || len(accounts) != 1 || active != did.String() || accounts[0].Method != AuthMethodOAuth || accounts[0].Handle != "alice.example" {
		t.Fatalf("accounts=%v active=%s err=%v", accounts, active, err)
	}
	session, err := restored.CurrentSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = session.RefreshTokens(ctx); err != nil {
		t.Fatal(err)
	}
	saved, err := restored.insecureStore.GetSession(ctx, did, "")
	if err != nil || saved.AccessToken != "new-access" || saved.RefreshToken != "new-refresh" {
		t.Fatalf("refreshed credentials not persisted: %v", err)
	}
	record, err := restored.insecureStore.load()
	if err != nil || record.ClientID != originalClientID || !record.Active || record.Handle != "alice.example" {
		t.Fatalf("refresh lost account metadata: %v", err)
	}
	status, gotDID, err := restored.SessionStatus(ctx)
	if err != nil || status != SessionStatusActive || gotDID != did {
		t.Fatalf("status=%s did=%s err=%v", status, gotDID, err)
	}
	if err := restored.Logout(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(restored.insecureStore.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("credentials remain after logout: %v", err)
	}
	if len(manager.store.backend.(*fakeKeyring).secrets) != 0 {
		t.Fatal("insecure OAuth wrote to the keyring")
	}
}

func TestInsecureOAuthScopeMismatchRemovesFileSession(t *testing.T) {
	manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:45678/callback")
	makeKeyringUnavailable(t, manager)
	session := fullyPopulatedSession(t, mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff"))
	session.Scopes = []string{"atproto"}
	if err := manager.insecureStore.SaveSession(context.Background(), session); err != nil {
		t.Fatal(err)
	}
	_, err := manager.CurrentSession(context.Background())
	if !errors.Is(err, ErrOAuthScopeMismatch) {
		t.Fatalf("scope mismatch: %v", err)
	}
	if _, err := os.Stat(manager.insecureStore.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid session not removed: %v", err)
	}
}

func TestInsecureOAuthPendingRequestStateAndCancellation(t *testing.T) {
	manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:45678/callback")
	ctx := context.Background()
	request := oauth.AuthRequestData{State: "pending-state", PKCEVerifier: "verifier"}
	if err := manager.insecureStore.SaveAuthRequestInfo(ctx, request); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.insecureStore.GetAuthRequestInfo(ctx, "other-state"); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("wrong state accepted: %v", err)
	}
	if err := manager.insecureStore.DeleteAuthRequestInfo(ctx, "other-state"); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.insecureStore.GetAuthRequestInfo(ctx, request.State); err != nil {
		t.Fatalf("unrelated state removed pending request: %v", err)
	}
	manager.CancelLogin()
	if _, err := manager.insecureStore.GetAuthRequestInfo(ctx, request.State); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("canceled request remains: %v", err)
	}
	if _, err := os.Stat(manager.insecureStore.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pending request was written to disk: %v", err)
	}
}

func TestInsecureFileStoreExitOrgAndControllerDIDWithoutKeyring(t *testing.T) {
	manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:45678/callback")
	makeKeyringUnavailable(t, manager)
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	if err := manager.insecureStore.SaveSession(context.Background(), fullyPopulatedSession(t, did)); err != nil {
		t.Fatal(err)
	}
	ctrl, err := manager.ControllerDID()
	if err != nil || ctrl != "" {
		t.Fatalf("ControllerDID() = (%q, %v), want empty/nil", ctrl, err)
	}
	if _, _, err := manager.ExitOrg(); !errors.Is(err, ErrNotActingAsOrg) {
		t.Fatalf("ExitOrg() = %v, want ErrNotActingAsOrg", err)
	}
}

func TestKeyringExitOrgPreservesRestoreErrorEvenWhenFileAccountExists(t *testing.T) {
	manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:45678/callback")
	ctx := context.Background()
	userDID := mustDID(t, "did:plc:useruseruseruseruseruser")
	orgDID := mustDID(t, "did:plc:orgoneorgoneorgoneorgone")
	fileDID := mustDID(t, "did:plc:filefilefilefilefilefile")

	if err := manager.store.SavePasswordSession(ctx, samplePasswordSession(userDID, "https://pds.example")); err != nil {
		t.Fatal(err)
	}
	if err := manager.store.SavePasswordSession(ctx, samplePasswordSession(orgDID, "https://pds.example")); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.SelectAccount(userDID.String()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := manager.ActAs(orgDID.String()); err != nil {
		t.Fatal(err)
	}
	if err := manager.insecureStore.SaveSession(ctx, fullyPopulatedSession(t, fileDID)); err != nil {
		t.Fatal(err)
	}
	if err := manager.insecureStore.setActive(false); err != nil {
		t.Fatal(err)
	}
	// Remove the controller's stored session while the keyring index still points
	// to orgDID with controller=userDID, causing ExitOrg restore verification to fail.
	if err := manager.store.backend.Delete(keyringService, passwordKey(userDID.String())); err != nil {
		t.Fatal(err)
	}
	_, _, err := manager.ExitOrg()
	if err == nil || errors.Is(err, ErrNotActingAsOrg) {
		t.Fatalf("ExitOrg() = %v, want controller restore error (must not mask as ErrNotActingAsOrg)", err)
	}
}

func TestBoundOperationRejectsReplacedFileAccount(t *testing.T) {
	m := newAuthManagerWithFileStore(t, "http://127.0.0.1:8095/callback")
	first := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	second := mustDID(t, "did:plc:111122223333444455556666")
	saveFileSession(t, m, first)
	m.BindAccountForOperation()
	if did, err := m.CurrentDID(t.Context()); err != nil || did != first {
		t.Fatalf("initial account %q, %v", did, err)
	}
	saveFileSession(t, m, second)
	if _, _, err := m.APIClient(t.Context()); !errors.Is(err, ErrNotAuthenticated) {
		t.Fatalf("expected missing account, got %v", err)
	}
}

func TestLateRefreshPreservesReplacementFileLogin(t *testing.T) {
	m := newAuthManagerWithFileStore(t, "http://127.0.0.1:8095/callback")
	first := mustDID(t, "did:example:alice")
	second := mustDID(t, "did:example:bob")
	saveFileSession(t, m, first)
	client, _, err := m.APIClient(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err = m.insecureStore.SavePasswordSession("bob.test", samplePasswordSession(second, "https://pds.example")); err != nil {
		t.Fatal(err)
	}
	auth := client.Auth.(*atclient.PasswordAuth)
	rotated := auth.Session
	rotated.AccessToken = "rotated"
	auth.RefreshCallback(t.Context(), rotated)
	if got, err := m.CurrentDID(t.Context()); err != nil || got != second {
		t.Fatalf("active account = %q, %v, want %q", got, err, second)
	}
}

// Start the callback while a different writer holds the store lock. A refresh
// that reads before locking can still overwrite the writer after it commits.
func refreshDuringUpdate(t *testing.T, unlock func(), update, refresh func() error) {
	t.Helper()
	done := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		done <- refresh()
	}()
	<-started
	select {
	case err := <-done:
		unlock()
		t.Fatalf("refresh finished during a competing write: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	err := update()
	unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil && !errors.Is(err, keyring.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestRefreshDuringFileReplacement(t *testing.T) {
	cli := newTestInsecureFileStore(t)
	server := &insecureFileStore{path: cli.path}
	previous := samplePasswordSession(mustDID(t, "did:example:alice"), "https://pds.example")
	if err := cli.SavePasswordSession("alice.example", previous); err != nil {
		t.Fatal(err)
	}
	next := previous
	next.AccessToken = "rotated"
	replacement := samplePasswordSession(mustDID(t, "did:example:bob"), "https://pds.example")
	unlock, err := cli.lockForUpdate()
	if err != nil {
		t.Fatal(err)
	}
	refreshDuringUpdate(t, unlock, func() error {
		return cli.saveLocked(credentialRecord{Handle: "bob.example", Session: &replacement})
	}, func() error {
		return server.refreshPassword(previous, next)
	})
	got, _, err := cli.GetPasswordSession()
	if err != nil || *got != replacement {
		t.Fatalf("replacement login lost: %v", err)
	}
}

func TestLateOAuthRefreshDoesNotRestoreLoggedOutAccount(t *testing.T) {
	store := testKeyringStore(newFakeKeyring())
	m := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	did := mustDID(t, "did:example:alice")
	if err := store.SaveSession(t.Context(), fullyPopulatedSession(t, did)); err != nil {
		t.Fatal(err)
	}
	session, err := m.CurrentSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err = store.DeleteSession(t.Context(), did, ""); err != nil {
		t.Fatal(err)
	}
	session.Data.AccessToken = "rotated"
	session.PersistSessionCallback(t.Context(), session.Data)
	if _, err = store.Account(did.String()); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("account lookup after logout = %v", err)
	}
}
