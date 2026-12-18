package atproto

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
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
	synctest.Test(t, func(t *testing.T) {
		manager := &AuthManager{client: &http.Client{Timeout: 30 * time.Second}}

		ctx, cancel := manager.requestContext(context.Background())
		defer cancel()

		deadline, ok := ctx.Deadline()
		if !ok {
			t.Fatal("request context has no deadline")
		}
		if remaining := time.Until(deadline); remaining != manager.client.Timeout {
			t.Errorf("request context deadline is %v away, want 30 seconds", remaining)
		}
	})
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

func TestOAuthScopeMismatchSignsOutOnlyTheSelectedAccount(t *testing.T) {
	operations := map[string]func(*AuthManager) error{
		"current DID":     func(m *AuthManager) error { _, err := m.CurrentDID(context.Background()); return err },
		"current session": func(m *AuthManager) error { _, err := m.CurrentSession(context.Background()); return err },
		"API client":      func(m *AuthManager) error { _, _, err := m.APIClient(context.Background()); return err },
		"scope query": func(m *AuthManager) error {
			_, _, err := m.OAuthSessionHasScope(context.Background(), DefaultScopes[0])
			return err
		},
		"status": func(m *AuthManager) error { _, _, err := m.SessionStatus(context.Background()); return err },
	}
	for name, operation := range operations {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			store := testKeyringStore(newFakeKeyring())
			manager := newAuthManagerForTest("", store)
			manager.app.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				t.Error("mismatched session made a network request")
				return nil, errors.New("unexpected request")
			})}
			did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
			session := fullyPopulatedSession(t, did)
			session.Scopes = []string{"atproto", "repo:sh.tangled.repo"}
			if err := store.SaveSession(ctx, session); err != nil {
				t.Fatal(err)
			}
			if err := store.SetAccountHandle(did.String(), "alice.example"); err != nil {
				t.Fatal(err)
			}
			other := fullyPopulatedSession(t, mustDID(t, "did:plc:bbbbccccddddeeeeffffaaaa"))
			if err := store.SaveSession(ctx, other); err != nil {
				t.Fatal(err)
			}
			manager.SetAccount("alice.example")

			err := operation(manager)
			if !errors.Is(err, ErrOAuthScopeMismatch) || !strings.Contains(err.Error(), "signed out alice.example") || !strings.Contains(err.Error(), "tg auth login alice.example") {
				t.Fatalf("error = %v", err)
			}
			// A missing-session error can make callers fall back to another account.
			if errors.Is(err, ErrNotAuthenticated) {
				t.Fatal("scope mismatch permits authentication fallback")
			}
			if _, getErr := store.GetSession(ctx, did, ""); !errors.Is(getErr, keyring.ErrNotFound) {
				t.Fatalf("stale session remains: %v", getErr)
			}
			if _, acctErr := store.Account(did.String()); !errors.Is(acctErr, keyring.ErrNotFound) {
				t.Fatalf("stale account remains: %v", acctErr)
			}
			remaining, err := store.GetSession(ctx, other.AccountDID, "")
			if err != nil || !reflect.DeepEqual(*remaining, other) {
				t.Fatalf("other account changed: %v", err)
			}
		})
	}
}

func TestOAuthScopeValidationAcceptsCompatibleGrants(t *testing.T) {
	for _, name := range []string{"exact", "reordered and extra", "equivalent encoding"} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			store := testKeyringStore(newFakeKeyring())
			manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
			session := fullyPopulatedSession(t, mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff"))
			switch name {
			case "reordered and extra":
				slices.Reverse(session.Scopes)
				session.Scopes = append(session.Scopes, "repo:sh.tangled.repo", "atproto")
			case "equivalent encoding":
				for index, scope := range session.Scopes {
					scope = strings.Replace(scope, "?aud=*", "?aud=%2A", 1)
					scope = strings.Replace(scope, "repo:", "repo?collection=", 1)
					session.Scopes[index] = scope
				}
			}
			if err := store.SaveSession(ctx, session); err != nil {
				t.Fatal(err)
			}
			if _, _, err := manager.APIClient(ctx); err != nil {
				t.Fatal(err)
			}
			hasScope, isOAuth, err := manager.OAuthSessionHasScope(ctx, "rpc:org.tangled.git.receivePack?aud=*")
			if err != nil || !hasScope || !isOAuth {
				t.Fatalf("scope query = %v, %v, %v", hasScope, isOAuth, err)
			}
			if _, err := store.GetSession(ctx, session.AccountDID, ""); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestOAuthScopeValidationRejectsMissingRequiredGrants(t *testing.T) {
	for index, missing := range DefaultScopes {
		t.Run(missing, func(t *testing.T) {
			store := testKeyringStore(newFakeKeyring())
			manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
			session := fullyPopulatedSession(t, mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff"))
			session.Scopes = append(session.Scopes[:index], session.Scopes[index+1:]...)
			if err := store.SaveSession(context.Background(), session); err != nil {
				t.Fatal(err)
			}
			_, err := manager.CurrentSession(context.Background())
			if !errors.Is(err, ErrOAuthScopeMismatch) {
				t.Fatalf("missing scope accepted: %v", err)
			}
			if !strings.Contains(err.Error(), "tg auth login "+session.AccountDID.String()) {
				t.Fatalf("missing login hint: %v", err)
			}
		})
	}
}

func TestOAuthScopeMismatchReportsCredentialRemovalFailure(t *testing.T) {
	ctx := context.Background()
	backend := newFakeKeyring()
	store := testKeyringStore(backend)
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	session := fullyPopulatedSession(t, mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff"))
	session.Scopes = nil
	if err := store.SaveSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("keyring locked")
	backend.deleteErr = failure
	_, _, err := manager.APIClient(ctx)
	if !errors.Is(err, ErrOAuthScopeMismatch) || !errors.Is(err, failure) || strings.Contains(err.Error(), "signed out") {
		t.Fatalf("error = %v", err)
	}
	if _, err := store.GetSession(ctx, session.AccountDID, ""); err != nil {
		t.Fatalf("session changed after failed removal: %v", err)
	}
}

func TestOAuthScopeValidationPreservesSessionOnNetworkFailure(t *testing.T) {
	ctx := context.Background()
	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	manager.app.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("network offline") })}
	session := fullyPopulatedSession(t, mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff"))
	if err := store.SaveSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	status, _, err := manager.SessionStatus(ctx)
	if err != nil || status != SessionStatusUnknown {
		t.Fatalf("status = %s, %v", status, err)
	}
	if _, err := store.GetSession(ctx, session.AccountDID, ""); err != nil {
		t.Fatalf("session removed after network failure: %v", err)
	}
}

func TestOAuthScopeValidationLeavesAppPasswordSessions(t *testing.T) {
	ctx := context.Background()
	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	session := samplePasswordSession(mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff"), "https://pds.example")
	if err := store.SavePasswordSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	hasScope, isOAuth, err := manager.OAuthSessionHasScope(ctx, DefaultScopes[0])
	if err != nil || hasScope || isOAuth {
		t.Fatalf("scope query = %v, %v, %v", hasScope, isOAuth, err)
	}
	if _, _, err := manager.APIClient(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetPasswordSession(ctx, session.AccountDID); err != nil {
		t.Fatal(err)
	}
}

func TestPeekViewerAuthReadyDoesNotDeleteOutdatedOAuthSession(t *testing.T) {
	ctx := context.Background()
	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	session := fullyPopulatedSession(t, did)
	session.Scopes = []string{"atproto", "repo:org.tangled.repo.declaration"}
	if err := store.SaveSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	readyDID, err := manager.PeekViewerAuthReady(ctx)
	if err != nil || readyDID != "" {
		t.Fatalf("PeekViewerAuthReady() = (%q, %v), want (\"\", nil)", readyDID, err)
	}
	if _, err := store.GetSession(ctx, did, ""); err != nil {
		t.Fatalf("outdated OAuth session was deleted by non-mutating peek: %v", err)
	}
}

func TestDefaultScopesIncludeFeedComment(t *testing.T) {
	for _, want := range []string{
		"rpc:com.atproto.repo.createRecord?aud=*",
		"rpc:com.atproto.repo.listRecords?aud=*",
	} {
		if !slices.Contains(DefaultScopes, want) {
			t.Fatalf("DefaultScopes does not include %s", want)
		}
	}
}

func TestDefaultScopesExcludeDeprecatedCommentCollections(t *testing.T) {
	deprecatedScopes := map[string]bool{
		"repo:sh.tangled.repo.issue.comment": true,
		"repo:sh.tangled.repo.pull.comment":  true,
	}
	for _, scope := range DefaultScopes {
		if deprecatedScopes[scope] {
			t.Fatalf("DefaultScopes includes deprecated scope %q", scope)
		}
	}
}

func TestAuthManagerOAuthSessionHasScope(t *testing.T) {
	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	did := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	session := fullyPopulatedSession(t, did)
	session.Scopes = append(append([]string(nil), DefaultScopes...), "rpc:sh.tangled.repo.push?aud=*")
	if err := store.SaveSession(context.Background(), session); err != nil {
		t.Fatalf("SaveSession() error = %v", err)
	}

	hasScope, isOAuth, err := manager.OAuthSessionHasScope(context.Background(), "rpc:sh.tangled.repo.push?aud=*")
	if err != nil {
		t.Fatalf("OAuthSessionHasScope() error = %v", err)
	}
	if !isOAuth || !hasScope {
		t.Fatalf("OAuthSessionHasScope() = (%t, %t), want (true, true)", hasScope, isOAuth)
	}
}

func TestDefaultScopesCoverCurrentCIMutations(t *testing.T) {
	for _, method := range []string{
		"org.tangled.event.notifyEvent",
		"org.tangled.ci.approvePipeline",
		"org.tangled.ci.retryPipeline",
		"org.tangled.ci.cancelPipeline",
	} {
		found := false
		for _, scope := range DefaultScopes {
			found = found || scope == "rpc:"+method+"?aud=*"
		}
		if !found {
			t.Errorf("missing scope for %s", method)
		}
	}
	for _, scope := range DefaultScopes {
		if scope == "rpc:org.tangled.ci.triggerPipeline?aud=*" {
			t.Fatal("requested obsolete trigger scope")
		}
	}
}

func TestSecretScopesAreOptionalOnUpgradeAndRequestedOnLogin(t *testing.T) {
	requested := loginScopes()
	for _, method := range []string{
		"org.tangled.secret.listSecrets",
		"org.tangled.secret.addSecret",
		"org.tangled.secret.removeSecret",
	} {
		scope := "rpc:" + method + "?aud=*"
		if slices.Contains(DefaultScopes, scope) {
			t.Errorf("DefaultScopes must not require %s (would sign out existing OAuth sessions)", scope)
		}
		if !slices.Contains(requested, scope) {
			t.Errorf("loginScopes() missing %s", scope)
		}
	}
}

func TestDefaultScopesCoverDirectKnotArtifactReads(t *testing.T) {
	for _, method := range []string{"com.atproto.repo.listRecords", "org.tangled.git.listTags"} {
		want := "rpc:" + method + "?aud=*"
		if !slices.Contains(DefaultScopes, want) {
			t.Errorf("DefaultScopes missing %s", want)
		}
	}
}

type staticDirectory struct {
	ident *identity.Identity
}

func (d staticDirectory) LookupHandle(context.Context, syntax.Handle) (*identity.Identity, error) {
	return d.ident, nil
}

func (d staticDirectory) LookupDID(context.Context, syntax.DID) (*identity.Identity, error) {
	return d.ident, nil
}

func (d staticDirectory) Lookup(context.Context, syntax.AtIdentifier) (*identity.Identity, error) {
	return d.ident, nil
}

func (d staticDirectory) Purge(context.Context, syntax.AtIdentifier) error { return nil }

func TestLoginWithPasswordWithFactorHandles2FA(t *testing.T) {
	const userDID = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"
	const expectedCode = "123456"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xrpc/com.atproto.server.createSession" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Identifier      string `json:"identifier"`
			Password        string `json:"password"`
			AuthFactorToken string `json:"authFactorToken"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if body.AuthFactorToken == "" {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"error":   "AuthFactorTokenRequired",
				"message": "A sign in code has been sent to your email address",
			})
			return
		}
		if body.AuthFactorToken != expectedCode {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"error":   "InvalidToken",
				"message": "Invalid code",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"did":        userDID,
			"handle":     "alice.test",
			"accessJwt":  "access-jwt",
			"refreshJwt": "refresh-jwt",
		})
	}))
	defer server.Close()

	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	manager.client = server.Client()
	manager.app.Dir = staticDirectory{
		ident: &identity.Identity{
			DID:    syntax.DID(userDID),
			Handle: syntax.Handle("alice.test"),
			Services: map[string]identity.ServiceEndpoint{
				"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: server.URL},
			},
		},
	}

	err := manager.LoginWithPassword(context.Background(), "alice.test", "secret-pass", false)
	if !errors.Is(err, ErrAuthFactorTokenRequired) {
		t.Fatalf("LoginWithPassword without 2FA = %v, want ErrAuthFactorTokenRequired", err)
	}

	if err = manager.LoginWithPasswordWithFactor(context.Background(), "alice.test", "secret-pass", expectedCode, false); err != nil {
		t.Fatalf("LoginWithPasswordWithFactor(valid) error = %v", err)
	}
	gotDID, err := manager.CurrentDID(context.Background())
	if err != nil || gotDID.String() != userDID {
		t.Fatalf("CurrentDID() = (%q, %v), want %q", gotDID, err, userDID)
	}
}

func TestAuthManagerSetActAsAndControllerDID(t *testing.T) {
	store := testKeyringStore(newFakeKeyring())
	manager := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	ctx := context.Background()
	userDID := mustDID(t, "did:plc:useruseruseruseruseruser")
	orgDID := mustDID(t, "did:plc:orgoneorgoneorgoneorgone")

	if err := store.SavePasswordSession(ctx, samplePasswordSession(userDID, "https://pds.example")); err != nil {
		t.Fatal(err)
	}
	if err := store.SetAccountHandle(userDID.String(), "alice.test"); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePasswordSession(ctx, samplePasswordSession(orgDID, "https://pds.example")); err != nil {
		t.Fatal(err)
	}
	if err := store.SetAccountHandle(orgDID.String(), "acme.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.SelectAccount("alice.test"); err != nil {
		t.Fatal(err)
	}

	manager.SetActAs("@acme.test")
	gotDID, err := manager.CurrentDID(ctx)
	if err != nil || gotDID != orgDID {
		t.Fatalf("CurrentDID with SetActAs(@acme.test) = (%q, %v), want %q", gotDID, err, orgDID)
	}
	ctrl, err := manager.ControllerDID()
	if err != nil || ctrl != userDID.String() {
		t.Fatalf("ControllerDID with SetActAs(@acme.test) = (%q, %v), want %q", ctrl, err, userDID)
	}

	// Persistent ActAs with explicit --account override records that selected account as controller.
	bobDID := mustDID(t, "did:plc:bobbobbobbobbobbobbobbob")
	if err = store.SavePasswordSession(ctx, samplePasswordSession(bobDID, "https://pds.example")); err != nil {
		t.Fatal(err)
	}
	if err = store.SetAccountHandle(bobDID.String(), "bob.test"); err != nil {
		t.Fatal(err)
	}
	manager.SetActAs("")
	manager.SetAccount("bob.test")
	orgAcc, ctrlAcc, err := manager.ActAs("@acme.test")
	if err != nil {
		t.Fatalf("ActAs(acme.test) with --account bob.test error = %v", err)
	}
	if orgAcc.DID != orgDID.String() || ctrlAcc.DID != bobDID.String() {
		t.Fatalf("ActAs = (%+v, %+v), want org=%s ctrl=%s", orgAcc, ctrlAcc, orgDID, bobDID)
	}
	restored, _, err := manager.ExitOrg()
	if err != nil || restored.DID != bobDID.String() {
		t.Fatalf("ExitOrg() = (%+v, %v), want %s", restored, err, bobDID)
	}

	// LogoutAll clears every saved account even when --act-as is set.
	manager.SetActAs("acme.test")
	if err = manager.LogoutAll(ctx); err != nil {
		t.Fatalf("LogoutAll with SetActAs error = %v", err)
	}
	remaining, _, err := store.Accounts()
	if err != nil || len(remaining) != 0 {
		t.Fatalf("remaining accounts after LogoutAll = (%+v, %v), want empty", remaining, err)
	}
}

func TestAccountSwitchBetweenOperations(t *testing.T) {
	store := testKeyringStore(newFakeKeyring())
	first := mustDID(t, "did:plc:aaaabbbbccccddddeeeeffff")
	second := mustDID(t, "did:plc:111122223333444455556666")
	for _, did := range []syntax.DID{first, second} {
		if err := store.SavePasswordSession(t.Context(), samplePasswordSession(did, "https://pds.example")); err != nil {
			t.Fatal(err)
		}
	}
	operation := func(pinned, explicit string) *AuthManager {
		m := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
		m.SetPinnedAccount(pinned)
		m.SetAccount(explicit)
		m.BindAccountForOperation()
		return m
	}
	if _, err := store.SelectAccount(first.String()); err != nil {
		t.Fatal(err)
	}
	inFlight := operation("", "")
	if got, err := inFlight.CurrentDID(t.Context()); err != nil || got != first {
		t.Fatalf("initial actor %q, %v", got, err)
	}
	if _, err := store.SelectAccount(second.String()); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name    string
		manager *AuthManager
		want    syntax.DID
	}{
		{"in flight", inFlight, first},
		{"next operation", operation("", ""), second},
		{"checkout", operation(first.String(), ""), first},
		{"override", operation(first.String(), second.String()), second},
	} {
		_, got, err := test.manager.APIClient(t.Context())
		if err != nil || got != test.want {
			t.Errorf("%s used %q, want %q, %v", test.name, got, test.want, err)
		}
	}
	if err := store.DeletePasswordSession(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	if _, _, err := inFlight.APIClient(t.Context()); err == nil {
		t.Fatal("a logged-out operation fell back to another account")
	}
}

func TestBoundOperationKeepsController(t *testing.T) {
	store := testKeyringStore(newFakeKeyring())
	user := mustDID(t, "did:example:alice")
	org := mustDID(t, "did:example:org")
	for _, did := range []syntax.DID{user, org} {
		if err := store.SavePasswordSession(t.Context(), samplePasswordSession(did, "https://pds.example")); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := store.ActAs(org.String(), user.String()); err != nil {
		t.Fatal(err)
	}
	op := newAuthManagerForTest("http://127.0.0.1:8095/callback", store)
	op.BindAccountForOperation()
	if got, err := op.CurrentDID(t.Context()); err != nil || got != org {
		t.Fatalf("actor = %q, %v", got, err)
	}
	if _, _, err := store.ExitOrg(); err != nil {
		t.Fatal(err)
	}
	if got, err := op.ControllerDID(); err != nil || got != user.String() {
		t.Fatalf("controller = %q, %v, want %q", got, err, user)
	}
}
