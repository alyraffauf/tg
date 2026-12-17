package atproto

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/auth/oauth"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/zalando/go-keyring"
)

func samplePasswordSession(did syntax.DID, host string) atclient.PasswordSessionData {
	return atclient.PasswordSessionData{
		AccountDID:   did,
		AccessToken:  "access",
		RefreshToken: "refresh",
		Host:         host,
	}
}

func TestPasswordSessionRoundTrip(t *testing.T) {
	store := testKeyringStore(newFakeKeyring())
	ctx := context.Background()
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")

	want := samplePasswordSession(did, "https://pds.example")
	if err := store.SavePasswordSession(ctx, want); err != nil {
		t.Fatalf("SavePasswordSession: %v", err)
	}

	got, err := store.GetPasswordSession(ctx, did)
	if err != nil {
		t.Fatalf("GetPasswordSession: %v", err)
	}
	if got.AccountDID != want.AccountDID {
		t.Errorf("AccountDID = %q, want %q", got.AccountDID, want.AccountDID)
	}
	if got.AccessToken != want.AccessToken {
		t.Errorf("AccessToken = %q, want %q", got.AccessToken, want.AccessToken)
	}
	if got.RefreshToken != want.RefreshToken {
		t.Errorf("RefreshToken = %q, want %q", got.RefreshToken, want.RefreshToken)
	}
	if got.Host != want.Host {
		t.Errorf("Host = %q, want %q", got.Host, want.Host)
	}
}

func TestPasswordSessionNotFound(t *testing.T) {
	store := testKeyringStore(newFakeKeyring())
	_, err := store.GetPasswordSession(context.Background(), "")
	if !errors.Is(err, keyring.ErrNotFound) {
		t.Errorf("GetPasswordSession = %v, want keyring.ErrNotFound", err)
	}
}

func TestCurrentDIDFallsBackToPassword(t *testing.T) {
	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	ctx := context.Background()
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")

	if err := store.SavePasswordSession(ctx, samplePasswordSession(did, "https://pds.example")); err != nil {
		t.Fatalf("SavePasswordSession: %v", err)
	}

	got, err := manager.CurrentDID(ctx)
	if err != nil {
		t.Fatalf("CurrentDID: %v", err)
	}
	if got != did {
		t.Errorf("CurrentDID = %q, want %q", got, did)
	}
}

func TestCurrentDIDNotAuthenticated(t *testing.T) {
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", testKeyringStore(newFakeKeyring()))
	_, err := manager.CurrentDID(context.Background())
	if !errors.Is(err, ErrNotAuthenticated) {
		t.Errorf("CurrentDID = %v, want ErrNotAuthenticated", err)
	}
}

func TestCurrentDIDRejectsStalePasswordIndex(t *testing.T) {
	backend := newFakeKeyring()
	store := testKeyringStore(backend)
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	if err := store.SavePasswordSession(context.Background(), samplePasswordSession(did, "https://pds.example")); err != nil {
		t.Fatal(err)
	}
	delete(backend.secrets, backendKey(keyringService, passwordKey(did.String())))
	if _, err := manager.CurrentDID(context.Background()); !errors.Is(err, ErrNotAuthenticated) {
		t.Fatalf("CurrentDID = %v, want ErrNotAuthenticated", err)
	}
}

func TestCurrentDIDRejectsStaleOAuthIndex(t *testing.T) {
	backend := newFakeKeyring()
	store := testKeyringStore(backend)
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	if err := store.SaveSession(context.Background(), sampleSession(did)); err != nil {
		t.Fatal(err)
	}
	delete(backend.secrets, backendKey(keyringService, sessionKey(did.String())))
	if _, err := manager.CurrentDID(context.Background()); !errors.Is(err, ErrNotAuthenticated) {
		t.Fatalf("CurrentDID = %v, want ErrNotAuthenticated", err)
	}
}

func TestAPIClientReturnsPasswordClient(t *testing.T) {
	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	ctx := context.Background()
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")

	if err := store.SavePasswordSession(ctx, samplePasswordSession(did, "https://pds.example")); err != nil {
		t.Fatalf("SavePasswordSession: %v", err)
	}

	client, gotDID, err := manager.APIClient(ctx)
	if err != nil {
		t.Fatalf("APIClient: %v", err)
	}
	if gotDID != did {
		t.Errorf("DID = %q, want %q", gotDID, did)
	}
	if _, ok := client.Auth.(*atclient.PasswordAuth); !ok {
		t.Errorf("Auth = %T, want *atclient.PasswordAuth", client.Auth)
	}
}

func TestRequestContextUsesClientTimeout(t *testing.T) {
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", testKeyringStore(newFakeKeyring()))
	manager.client = &http.Client{Timeout: 30 * time.Second}

	ctx, cancel := manager.requestContext(context.Background())
	defer cancel()

	deadline, ok := ctx.Deadline()
	if !ok {
		t.Fatal("request context has no deadline")
	}
	if remaining := time.Until(deadline); remaining <= 0 || remaining > 30*time.Second {
		t.Errorf("request context deadline is %v away, want within 30 seconds", remaining)
	}
}

func TestNewAuthManagerUsesConfiguredClientForOAuthDiscovery(t *testing.T) {
	httpClient := &http.Client{Timeout: 45 * time.Second}
	manager := NewAuthManagerWithClient(httpClient)

	if manager.app.Resolver.Client != httpClient {
		t.Error("OAuth resolver does not use the configured HTTP client")
	}
	cdir, ok := manager.app.Dir.(*identity.CacheDirectory)
	if !ok {
		t.Fatalf("manager.app.Dir = %T, want *identity.CacheDirectory", manager.app.Dir)
	}
	bdir, ok := cdir.Inner.(*identity.BaseDirectory)
	if !ok {
		t.Fatalf("CacheDirectory.Inner = %T, want *identity.BaseDirectory", cdir.Inner)
	}
	if bdir.HTTPClient.Timeout != 45*time.Second {
		t.Errorf("directory HTTP timeout = %v, want 45s", bdir.HTTPClient.Timeout)
	}
	if bdir.UserAgent != "tg" {
		t.Errorf("directory UserAgent = %q, want %q", bdir.UserAgent, "tg")
	}
}

func TestAPIClientNotAuthenticated(t *testing.T) {
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", testKeyringStore(newFakeKeyring()))
	_, _, err := manager.APIClient(context.Background())
	if !errors.Is(err, ErrNotAuthenticated) {
		t.Errorf("APIClient = %v, want ErrNotAuthenticated", err)
	}
}

// TestPasswordLogoutRevokesAndRemovesSession verifies that logging out of a
// password session revokes it at the PDS (using the refresh token) and then
// deletes it from the keyring.
func TestPasswordLogoutRevokesAndRemovesSession(t *testing.T) {
	var authorization string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xrpc/com.atproto.server.deleteSession" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if r.Method != http.MethodPost {
			t.Errorf("unexpected method %q", r.Method)
		}
		authorization = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	ctx := context.Background()
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")

	if err := store.SavePasswordSession(ctx, samplePasswordSession(did, server.URL)); err != nil {
		t.Fatalf("SavePasswordSession: %v", err)
	}

	if err := manager.Logout(ctx); err != nil {
		t.Fatalf("Logout: %v", err)
	}

	if authorization != "Bearer refresh" {
		t.Errorf("Authorization = %q, want %q", authorization, "Bearer refresh")
	}
	if _, err := store.GetPasswordSession(ctx, did); !errors.Is(err, keyring.ErrNotFound) {
		t.Errorf("password session should have been removed, got: %v", err)
	}
}

func TestPasswordLogoutUsesConfiguredClient(t *testing.T) {
	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	called := false
	manager.client = &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		called = true
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       http.NoBody,
			Header:     make(http.Header),
		}, nil
	})}
	ctx := context.Background()
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")

	if err := store.SavePasswordSession(ctx, samplePasswordSession(did, "https://pds.example")); err != nil {
		t.Fatalf("SavePasswordSession: %v", err)
	}
	if err := manager.Logout(ctx); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if !called {
		t.Error("configured HTTP client was not used")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestPasswordLogoutPreservesOtherAccount(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	ctx := context.Background()
	first := mustDID(t, "did:plc:firstfirstfirstfirstfirst")
	second := mustDID(t, "did:plc:secondsecondsecondsecond")
	if err := store.SavePasswordSession(ctx, samplePasswordSession(first, server.URL)); err != nil {
		t.Fatal(err)
	}
	if err := store.SetAccountHandle(first.String(), "first.example"); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePasswordSession(ctx, samplePasswordSession(second, server.URL)); err != nil {
		t.Fatal(err)
	}
	if err := store.SetAccountHandle(second.String(), "second.example"); err != nil {
		t.Fatal(err)
	}
	manager.SetAccount("second.example")
	if err := manager.Logout(ctx); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if _, err := store.GetPasswordSession(ctx, second); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("logged-out account remains: %v", err)
	}
	if _, err := store.GetPasswordSession(ctx, first); err != nil {
		t.Fatalf("other account was removed: %v", err)
	}
}

func TestAccountOverrideSelectsWithoutChangingDefault(t *testing.T) {
	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	ctx := context.Background()
	first := mustDID(t, "did:plc:firstfirstfirstfirstfirst")
	second := mustDID(t, "did:plc:secondsecondsecondsecond")
	if err := store.SavePasswordSession(ctx, samplePasswordSession(first, "https://one.example")); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePasswordSession(ctx, samplePasswordSession(second, "https://two.example")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SelectAccount(first.String()); err != nil {
		t.Fatal(err)
	}
	manager.SetAccount(second.String())
	_, did, err := manager.APIClient(ctx)
	if err != nil || did != second {
		t.Fatalf("override DID = %q, err = %v", did, err)
	}
	_, active, err := store.Accounts()
	if err != nil || active != first.String() {
		t.Fatalf("persistent active = %q, want %q (err %v)", active, first, err)
	}
}

func TestLogoutAllRevokesEveryAccount(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	ctx := context.Background()
	first := mustDID(t, "did:plc:firstfirstfirstfirstfirst")
	second := mustDID(t, "did:plc:secondsecondsecondsecond")
	if err := store.SavePasswordSession(ctx, samplePasswordSession(first, server.URL)); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePasswordSession(ctx, samplePasswordSession(second, server.URL)); err != nil {
		t.Fatal(err)
	}
	if err := manager.LogoutAll(ctx); err != nil {
		t.Fatalf("LogoutAll: %v", err)
	}
	if requests != 2 {
		t.Fatalf("deleteSession requests = %d, want 2", requests)
	}
	accounts, active, err := store.Accounts()
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 0 || active != "" {
		t.Fatalf("accounts after logout = %#v active %q", accounts, active)
	}
}

func TestPasswordLogoutClearsLocalOn401(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"AuthenticationFailed","message":"Authentication failed"}`))
	}))
	defer server.Close()

	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	ctx := context.Background()
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")

	if err := store.SavePasswordSession(ctx, samplePasswordSession(did, server.URL)); err != nil {
		t.Fatalf("SavePasswordSession: %v", err)
	}

	if err := manager.Logout(ctx); err != nil {
		t.Fatalf("Logout should clear local state despite 401, got: %v", err)
	}
	if _, err := store.GetPasswordSession(ctx, did); !errors.Is(err, keyring.ErrNotFound) {
		t.Errorf("password session should have been cleared, got: %v", err)
	}
}

func TestPasswordLogoutClearsLocalOn500(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	ctx := context.Background()
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")

	if err := store.SavePasswordSession(ctx, samplePasswordSession(did, server.URL)); err != nil {
		t.Fatalf("SavePasswordSession: %v", err)
	}

	if err := manager.Logout(ctx); err != nil {
		t.Fatalf("Logout should clear local state despite 500, got: %v", err)
	}
	if _, err := store.GetPasswordSession(ctx, did); !errors.Is(err, keyring.ErrNotFound) {
		t.Errorf("password session should have been cleared, got: %v", err)
	}
}

func TestPasswordLogoutFailsWhenLocalClearErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	backend := newFakeKeyring()
	store := testKeyringStore(backend)
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	ctx := context.Background()
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")

	if err := store.SavePasswordSession(ctx, samplePasswordSession(did, server.URL)); err != nil {
		t.Fatalf("SavePasswordSession: %v", err)
	}

	backend.deleteErr = errors.New("keyring daemon unavailable")
	err := manager.Logout(ctx)
	if err == nil {
		t.Fatal("expected error when local clear fails, got nil")
	}
	if !strings.Contains(err.Error(), "clear local session") {
		t.Errorf("error = %q, want substring %q", err, "clear local session")
	}
	if !strings.Contains(err.Error(), "keyring daemon unavailable") {
		t.Errorf("error = %q, want substring %q", err, "keyring daemon unavailable")
	}
}

func TestLogoutAllClearsAllDespiteServerFailures(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if requests == 2 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"AuthenticationFailed","message":"Authentication failed"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	ctx := context.Background()
	first := mustDID(t, "did:plc:firstfirstfirstfirstfirst")
	second := mustDID(t, "did:plc:secondsecondsecondsecond")
	if err := store.SavePasswordSession(ctx, samplePasswordSession(first, server.URL)); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePasswordSession(ctx, samplePasswordSession(second, server.URL)); err != nil {
		t.Fatal(err)
	}

	if err := manager.LogoutAll(ctx); err != nil {
		t.Fatalf("LogoutAll should clear all locals despite server failures, got: %v", err)
	}
	if _, err := store.GetPasswordSession(ctx, first); !errors.Is(err, keyring.ErrNotFound) {
		t.Errorf("first session should have been cleared, got: %v", err)
	}
	if _, err := store.GetPasswordSession(ctx, second); !errors.Is(err, keyring.ErrNotFound) {
		t.Errorf("second session should have been cleared, got: %v", err)
	}
}

func TestOAuthLogoutClearsLocalOnServerError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	ctx := context.Background()
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")

	session := sampleSession(did)
	session.DPoPPrivateKeyMultibase = mustGenerateDpopKey(t)
	session.HostURL = server.URL
	if err := store.SaveSession(ctx, session); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}

	if err := manager.Logout(ctx); err != nil {
		t.Fatalf("Logout should clear local state despite server error, got: %v", err)
	}
	if _, err := store.GetSession(ctx, did, ""); !errors.Is(err, keyring.ErrNotFound) {
		t.Errorf("OAuth session should have been cleared, got: %v", err)
	}
}

// TestPasswordLogoutClearsAccountWithMissingSession verifies that Logout
// removes the account from the index even when the session secret is already
// gone, so the user is never locked out by a stale index entry.
func TestPasswordLogoutClearsAccountWithMissingSession(t *testing.T) {
	backend := newFakeKeyring()
	store := testKeyringStore(backend)
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	ctx := context.Background()
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")

	if err := store.SavePasswordSession(ctx, samplePasswordSession(did, "https://pds.example")); err != nil {
		t.Fatalf("SavePasswordSession: %v", err)
	}
	delete(backend.secrets, backendKey(keyringService, passwordKey(did.String())))

	if err := manager.Logout(ctx); err != nil {
		t.Fatalf("Logout should clear account despite missing session, got: %v", err)
	}
	accounts, _, err := store.Accounts()
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 0 {
		t.Errorf("account should have been removed from index, got: %v", accounts)
	}
}

func TestSessionStatusNotAuthenticated(t *testing.T) {
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", testKeyringStore(newFakeKeyring()))
	_, _, err := manager.SessionStatus(context.Background())
	if !errors.Is(err, ErrNotAuthenticated) {
		t.Errorf("SessionStatus = %v, want ErrNotAuthenticated", err)
	}
}

func TestSessionStatusActivePassword(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xrpc/com.atproto.server.getSession" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	ctx := context.Background()
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")

	if err := store.SavePasswordSession(ctx, samplePasswordSession(did, server.URL)); err != nil {
		t.Fatalf("SavePasswordSession: %v", err)
	}

	status, gotDID, err := manager.SessionStatus(ctx)
	if err != nil {
		t.Fatalf("SessionStatus: %v", err)
	}
	if status != SessionStatusActive {
		t.Errorf("status = %q, want %q", status, SessionStatusActive)
	}
	if gotDID != did {
		t.Errorf("DID = %q, want %q", gotDID, did)
	}
}

func TestSessionStatusExpiredPassword(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"AuthenticationFailed","message":"Authentication failed"}`))
	}))
	defer server.Close()

	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	ctx := context.Background()
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")

	if err := store.SavePasswordSession(ctx, samplePasswordSession(did, server.URL)); err != nil {
		t.Fatalf("SavePasswordSession: %v", err)
	}

	status, _, err := manager.SessionStatus(ctx)
	if err != nil {
		t.Fatalf("SessionStatus: %v", err)
	}
	if status != SessionStatusExpired {
		t.Errorf("status = %q, want %q", status, SessionStatusExpired)
	}
}

func TestSessionStatusExpiredPasswordRefreshDead(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/xrpc/com.atproto.server.getSession" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"ExpiredToken","message":"access token expired"}`))
			return
		}
		if r.URL.Path == "/xrpc/com.atproto.server.refreshSession" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"AuthenticationFailed","message":"Authentication failed"}`))
			return
		}
		t.Errorf("unexpected path %q", r.URL.Path)
	}))
	defer server.Close()

	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	ctx := context.Background()
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")

	if err := store.SavePasswordSession(ctx, samplePasswordSession(did, server.URL)); err != nil {
		t.Fatalf("SavePasswordSession: %v", err)
	}

	status, _, err := manager.SessionStatus(ctx)
	if err != nil {
		t.Fatalf("SessionStatus: %v", err)
	}
	if status != SessionStatusExpired {
		t.Errorf("status = %q, want %q", status, SessionStatusExpired)
	}
}

func TestSessionStatusUnknownPassword(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	server.Close()

	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	ctx := context.Background()
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")

	if err := store.SavePasswordSession(ctx, samplePasswordSession(did, server.URL)); err != nil {
		t.Fatalf("SavePasswordSession: %v", err)
	}

	status, _, err := manager.SessionStatus(ctx)
	if err != nil {
		t.Fatalf("SessionStatus: %v", err)
	}
	if status != SessionStatusUnknown {
		t.Errorf("status = %q, want %q", status, SessionStatusUnknown)
	}
}

func TestSessionStatusActiveOAuth(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xrpc/com.atproto.server.getSession" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	ctx := context.Background()
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")

	session := sampleSession(did)
	session.DPoPPrivateKeyMultibase = mustGenerateDpopKey(t)
	session.HostURL = server.URL
	if err := store.SaveSession(ctx, session); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}

	status, gotDID, err := manager.SessionStatus(ctx)
	if err != nil {
		t.Fatalf("SessionStatus: %v", err)
	}
	if status != SessionStatusActive {
		t.Errorf("status = %q, want %q", status, SessionStatusActive)
	}
	if gotDID != did {
		t.Errorf("DID = %q, want %q", gotDID, did)
	}
}

func TestSessionStatusExpiredOAuth(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"AuthenticationFailed","message":"Authentication failed"}`))
	}))
	defer server.Close()

	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	ctx := context.Background()
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")

	session := sampleSession(did)
	session.DPoPPrivateKeyMultibase = mustGenerateDpopKey(t)
	session.HostURL = server.URL
	if err := store.SaveSession(ctx, session); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}

	status, _, err := manager.SessionStatus(ctx)
	if err != nil {
		t.Fatalf("SessionStatus: %v", err)
	}
	if status != SessionStatusExpired {
		t.Errorf("status = %q, want %q", status, SessionStatusExpired)
	}
}

func TestSessionStatusDistinguishesRefreshFailures(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"credential rejection", http.StatusUnauthorized, "", SessionStatusExpired},
		{"invalid grant", http.StatusBadRequest, `{"error":"invalid_grant"}`, SessionStatusExpired},
		{"server unavailable", http.StatusInternalServerError, "", SessionStatusUnknown},
		{"malformed success", http.StatusOK, "not json", SessionStatusUnknown},
		{"transport failure", 0, "", SessionStatusUnknown},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/xrpc/com.atproto.server.getSession":
					w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
					w.WriteHeader(http.StatusUnauthorized)
				case "/token":
					if test.status == 0 {
						connection, _, err := w.(http.Hijacker).Hijack()
						if err != nil {
							t.Error(err)
							return
						}
						_ = connection.Close()
						return
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(test.status)
					_, _ = w.Write([]byte(test.body))
				default:
					t.Errorf("unexpected path %q", r.URL.Path)
				}
			}))
			defer server.Close()

			store := testKeyringStore(newFakeKeyring())
			manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
			ctx := context.Background()
			did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")

			session := sampleSession(did)
			session.DPoPPrivateKeyMultibase = mustGenerateDpopKey(t)
			session.HostURL = server.URL
			session.AuthServerTokenEndpoint = server.URL + "/token"
			if err := store.SaveSession(ctx, session); err != nil {
				t.Fatalf("SaveSession: %v", err)
			}

			status, _, err := manager.SessionStatus(ctx)
			if err != nil {
				t.Fatalf("SessionStatus: %v", err)
			}
			if status != test.want {
				t.Errorf("status = %q, want %q", status, test.want)
			}
		})
	}
}

func TestResumeOAuthSessionRestoresStoredClientID(t *testing.T) {
	store := testKeyringStore(newFakeKeyring())
	ctx := context.Background()
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	callbackURL := "http://127.0.0.1:54321/callback"
	loginConfig := oauth.NewLocalhostConfig(callbackURL, DefaultScopes)

	session := fullyPopulatedSession(t, did)
	if err := store.SaveSession(ctx, session); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	if err := store.SetAccountOAuthClient(did.String(), callbackURL, loginConfig.ClientID); err != nil {
		t.Fatalf("SetAccountOAuthClient: %v", err)
	}

	manager := newAuthManagerForTest("", store)
	if manager.app.Config.ClientID == loginConfig.ClientID {
		t.Fatal("empty-callback manager unexpectedly reused the login client_id")
	}

	resumed, err := manager.CurrentSession(ctx)
	if err != nil {
		t.Fatalf("CurrentSession: %v", err)
	}
	if resumed.Config.ClientID != loginConfig.ClientID {
		t.Errorf("resumed ClientID = %q, want %q", resumed.Config.ClientID, loginConfig.ClientID)
	}
	if resumed.Config.CallbackURL != callbackURL {
		t.Errorf("resumed CallbackURL = %q, want %q", resumed.Config.CallbackURL, callbackURL)
	}
}

func TestResumeOAuthSessionRequiresStoredClientIdentity(t *testing.T) {
	store := testKeyringStore(newFakeKeyring())
	ctx := context.Background()
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	if err := store.SaveSession(ctx, fullyPopulatedSession(t, did)); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}

	manager := newAuthManagerForTest("", store)
	_, err := manager.CurrentSession(ctx)
	if err == nil {
		t.Fatal("CurrentSession = nil, want missing client identity error")
	}
	if !strings.Contains(err.Error(), "tg auth login") {
		t.Errorf("CurrentSession error = %v, want login hint", err)
	}
}

func TestStartLoginRejectsUnavailableKeyringBeforeAuthorization(t *testing.T) {
	backend := newFakeKeyring()
	backend.getErr = errors.New("The name is not activatable")
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", testKeyringStore(backend))
	manager.app.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("authorization must not start when the keyring is unavailable")
		return nil, errors.New("unexpected request")
	})}
	manager.app.Resolver.Client = manager.app.Client
	loginURL, err := manager.StartLogin(context.Background(), "https://pds.example", false)
	if !errors.Is(err, backend.getErr) {
		t.Fatalf("got %v, want keyring error", err)
	}
	if loginURL != "" || manager.pendingIdentifier != "" {
		t.Fatal("unavailable keyring must not leave an active login")
	}
	if !strings.Contains(err.Error(), "--insecure") {
		t.Fatalf("missing recovery guidance: %v", err)
	}
}

func TestNewAuthManagerUsesDefaultHTTPClient(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	manager := NewAuthManager()
	if manager == nil || manager.client != http.DefaultClient {
		t.Fatalf("NewAuthManager() = %+v", manager)
	}
}

func TestPinnedAccountPrecedenceAndErrors(t *testing.T) {
	store := testKeyringStore(newFakeKeyring())
	ctx := context.Background()
	first := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	second := mustDID(t, "did:plc:111122223333444455556666")
	if err := store.SavePasswordSession(ctx, atclient.PasswordSessionData{AccountDID: first, Host: "https://pds.example", AccessToken: "first-token"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetAccountHandle(first.String(), "first.example"); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePasswordSession(ctx, atclient.PasswordSessionData{AccountDID: second, Host: "https://pds.example", AccessToken: "second-token"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetAccountHandle(second.String(), "second.example"); err != nil {
		t.Fatal(err)
	}

	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	manager.SetPinnedAccount(second.String())
	if !manager.IsPinnedAccount() {
		t.Fatal("IsPinnedAccount() = false, want true")
	}
	got, err := manager.CurrentDID(ctx)
	if err != nil {
		t.Fatalf("CurrentDID(pinned) error = %v", err)
	}
	if got != second {
		t.Fatalf("CurrentDID(pinned) = %q, want %q", got, second)
	}

	// Explicit SetAccount overrides SetPinnedAccount.
	manager.SetAccount("@first.example")
	if manager.IsPinnedAccount() {
		t.Fatal("IsPinnedAccount() = true while explicit account is set")
	}
	got, err = manager.CurrentDID(ctx)
	if err != nil {
		t.Fatalf("CurrentDID(explicit) error = %v", err)
	}
	if got != first {
		t.Fatalf("CurrentDID(explicit) = %q, want %q", got, first)
	}

	// Missing pinned account surfaces PinnedAccountNotLoggedInError with known handles.
	manager.SetAccount("")
	manager.SetPinnedAccount("did:plc:missing000000000000000000")
	_, err = manager.CurrentDID(ctx)
	pinnedErr, ok := errors.AsType[*PinnedAccountNotLoggedInError](err)
	if !ok {
		t.Fatalf("CurrentDID(missing pin) error = %v, want *PinnedAccountNotLoggedInError", err)
	}
	if !strings.Contains(pinnedErr.Error(), "first.example") || !strings.Contains(pinnedErr.Error(), "tangled.user") {
		t.Fatalf("unexpected error message: %q", pinnedErr.Error())
	}

	// PeekViewerAuthReady falls back to anonymous rather than failing public reads.
	readyDID, err := manager.PeekViewerAuthReady(ctx)
	if err != nil || readyDID != "" {
		t.Fatalf("PeekViewerAuthReady(missing pin) = %q, %v; want empty, nil", readyDID, err)
	}

	// LogoutAll succeeds even when a missing account is pinned.
	if err = manager.LogoutAll(ctx); err != nil {
		t.Fatalf("LogoutAll(missing pin) error = %v", err)
	}
	if manager.PinnedAccountSelector() != "did:plc:missing000000000000000000" {
		t.Fatalf("LogoutAll did not restore pinnedSelector: %q", manager.PinnedAccountSelector())
	}
}
