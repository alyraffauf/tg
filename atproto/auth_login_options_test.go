package atproto

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"
)

func newMockPasswordPDS(t *testing.T, users map[string]syntax.DID) (*httptest.Server, *identity.MockDirectory) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xrpc/com.atproto.server.createSession" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Identifier string `json:"identifier"`
			Password   string `json:"password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var matchedHandle string
		var matchedDID syntax.DID
		for handle, did := range users {
			if body.Identifier == handle || body.Identifier == did.String() {
				matchedHandle = handle
				matchedDID = did
				break
			}
		}
		if matchedDID == "" {
			http.Error(w, "unknown user", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"did":        matchedDID.String(),
			"handle":     matchedHandle,
			"accessJwt":  "access-" + matchedHandle,
			"refreshJwt": "refresh-" + matchedHandle,
		})
	}))
	t.Cleanup(server.Close)

	dir := identity.NewMockDirectory()
	for handle, did := range users {
		dir.Insert(identity.Identity{
			DID:    did,
			Handle: syntax.Handle(handle),
			Services: map[string]identity.ServiceEndpoint{
				"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: server.URL},
			},
		})
	}
	return server, dir
}

func newMockOAuthTransport(t *testing.T, subject syntax.DID, stateOut *string) *http.Client {
	t.Helper()
	return &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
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
			*stateOut = request.Form.Get("state")
			status = http.StatusCreated
			body = `{"request_uri":"urn:ietf:params:oauth:request_uri:test","expires_in":300}`
		case "/token":
			access, refresh := "oauth-access", "oauth-refresh"
			data, err := json.Marshal(map[string]string{
				"access_token":  access,
				"refresh_token": refresh,
				"token_type":    "DPoP",
				"sub":           subject.String(),
				"scope":         strings.Join(DefaultScopes, " "),
			})
			if err != nil {
				t.Fatal(err)
			}
			body = string(data)
		default:
			t.Fatalf("unexpected request: %s", request.URL)
		}
		return &http.Response{
			StatusCode: status,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}
}

func TestPasswordLoginNoSwitchPreservesActiveAccount(t *testing.T) {
	ctx := context.Background()
	aliceDID := mustDID(t, "did:plc:alicealicealicealicealic")
	bobDID := mustDID(t, "did:plc:bobbobbobbobbobbobbobbob")
	orgDID := mustDID(t, "did:plc:orgorgorgorgorgorgorgorg")

	server, dir := newMockPasswordPDS(t, map[string]syntax.DID{
		"alice.test": aliceDID,
		"bob.test":   bobDID,
		"org.test":   orgDID,
	})

	manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:8095/callback")
	manager.client = server.Client()
	manager.app.Dir = dir

	// First account logged in with NoSwitch still becomes active.
	did, err := manager.LoginWithPasswordWithOptions(ctx, "alice.test", "pass", "", LoginOptions{NoSwitch: true})
	if err != nil || did != aliceDID {
		t.Fatalf("first login = (%q, %v), want %q", did, err, aliceDID)
	}
	cur, err := manager.CurrentDID(ctx)
	if err != nil || cur != aliceDID {
		t.Fatalf("CurrentDID after first login = (%q, %v), want %q", cur, err, aliceDID)
	}

	// Second account with NoSwitch is stored and verified without changing active.
	did, err = manager.LoginWithPasswordWithOptions(ctx, "bob.test", "pass", "", LoginOptions{NoSwitch: true})
	if err != nil || did != bobDID {
		t.Fatalf("second login = (%q, %v), want %q", did, err, bobDID)
	}
	verified, err := manager.VerifyLogin(ctx, did.String(), false)
	if err != nil || verified != bobDID {
		t.Fatalf("VerifyLogin(bob) = (%q, %v), want %q", verified, err, bobDID)
	}
	cur, err = manager.CurrentDID(ctx)
	if err != nil || cur != aliceDID {
		t.Fatalf("CurrentDID after --no-switch = (%q, %v), want %q", cur, err, aliceDID)
	}
	accounts, activeDID, err := manager.Accounts()
	if err != nil || len(accounts) != 2 || activeDID != aliceDID.String() {
		t.Fatalf("Accounts() = (%+v, active=%q, err=%v), want 2 accounts with active=%q", accounts, activeDID, err, aliceDID)
	}

	// Logging in with --no-switch while acting as an org preserves delegation.
	if _, err = manager.LoginWithPasswordWithOptions(ctx, "org.test", "pass", "", LoginOptions{NoSwitch: true}); err != nil {
		t.Fatalf("org login: %v", err)
	}
	if _, _, err = manager.ActAs("org.test"); err != nil {
		t.Fatalf("ActAs(org.test): %v", err)
	}
	if _, err = manager.LoginWithPasswordWithOptions(ctx, "bob.test", "pass", "", LoginOptions{NoSwitch: true}); err != nil {
		t.Fatalf("re-login bob with --no-switch: %v", err)
	}
	cur, err = manager.CurrentDID(ctx)
	if err != nil || cur != orgDID {
		t.Fatalf("CurrentDID while acting as org = (%q, %v), want %q", cur, err, orgDID)
	}
	ctrl, err := manager.ControllerDID()
	if err != nil || ctrl != aliceDID.String() {
		t.Fatalf("ControllerDID = (%q, %v), want %q", ctrl, err, aliceDID)
	}

	// Logging in with --no-switch preserves a checkout-pinned account selector
	// and still verifies the newly stored account directly.
	manager.SetAccount("")
	manager.SetPinnedAccount("alice.test")
	if _, err = manager.LoginWithPasswordWithOptions(ctx, "bob.test", "pass", "", LoginOptions{NoSwitch: true}); err != nil {
		t.Fatalf("password --no-switch with pinned account: %v", err)
	}
	if !manager.IsPinnedAccount() || manager.PinnedAccountSelector() != "alice.test" {
		t.Fatalf("pinned account disturbed: isPinned=%v selector=%q", manager.IsPinnedAccount(), manager.PinnedAccountSelector())
	}
	cur, err = manager.CurrentDID(ctx)
	if err != nil || cur != aliceDID {
		t.Fatalf("CurrentDID with pinned account = (%q, %v), want %q", cur, err, aliceDID)
	}
	verified, err = manager.VerifyLogin(ctx, bobDID.String(), false)
	if err != nil || verified != bobDID {
		t.Fatalf("VerifyLogin(bob) with pinned account = (%q, %v), want %q", verified, err, bobDID)
	}
}

func TestPasswordLoginInsecureNoSwitchInteractions(t *testing.T) {
	ctx := context.Background()
	aliceDID := mustDID(t, "did:plc:alicealicealicealicealic")
	bobDID := mustDID(t, "did:plc:bobbobbobbobbobbobbobbob")

	server, dir := newMockPasswordPDS(t, map[string]syntax.DID{
		"alice.test": aliceDID,
		"bob.test":   bobDID,
	})

	t.Run("preserves keyring active account when adding insecure file account", func(t *testing.T) {
		manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:8095/callback")
		manager.client = server.Client()
		manager.app.Dir = dir

		if _, err := manager.LoginWithPasswordWithOptions(ctx, "alice.test", "pass", "", LoginOptions{}); err != nil {
			t.Fatalf("alice login: %v", err)
		}
		did, err := manager.LoginWithPasswordWithOptions(ctx, "bob.test", "pass", "", LoginOptions{
			UseInsecureFileStore: true,
			NoSwitch:             true,
		})
		if err != nil || did != bobDID {
			t.Fatalf("bob insecure --no-switch = (%q, %v), want %q", did, err, bobDID)
		}
		verified, err := manager.VerifyLogin(ctx, bobDID.String(), true)
		if err != nil || verified != bobDID {
			t.Fatalf("VerifyLogin(bob, insecure) = (%q, %v), want %q", verified, err, bobDID)
		}
		cur, err := manager.CurrentDID(ctx)
		if err != nil || cur != aliceDID {
			t.Fatalf("CurrentDID = (%q, %v), want %q", cur, err, aliceDID)
		}
		_, activeDID, err := manager.Accounts()
		if err != nil || activeDID != aliceDID.String() {
			t.Fatalf("activeDID = %q (err=%v), want %q", activeDID, err, aliceDID)
		}
	})

	t.Run("first insecure account becomes active and stays active on keyring --no-switch", func(t *testing.T) {
		manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:8095/callback")
		manager.client = server.Client()
		manager.app.Dir = dir

		if _, err := manager.LoginWithPasswordWithOptions(ctx, "bob.test", "pass", "", LoginOptions{
			UseInsecureFileStore: true,
			NoSwitch:             true,
		}); err != nil {
			t.Fatalf("bob first insecure login: %v", err)
		}
		if cur, err := manager.CurrentDID(ctx); err != nil || cur != bobDID {
			t.Fatalf("CurrentDID = (%q, %v), want %q", cur, err, bobDID)
		}
		if _, err := manager.LoginWithPasswordWithOptions(ctx, "alice.test", "pass", "", LoginOptions{NoSwitch: true}); err != nil {
			t.Fatalf("alice keyring --no-switch: %v", err)
		}
		if cur, err := manager.CurrentDID(ctx); err != nil || cur != bobDID {
			t.Fatalf("CurrentDID after keyring --no-switch = (%q, %v), want %q", cur, err, bobDID)
		}
		_, activeDID, err := manager.Accounts()
		if err != nil || activeDID != bobDID.String() {
			t.Fatalf("activeDID = %q (err=%v), want %q", activeDID, err, bobDID)
		}
	})

	t.Run("rejects overwriting active file-backed account for different DID", func(t *testing.T) {
		for _, withKeyringUnderneath := range []bool{false, true} {
			name := "sole_file_store"
			if withKeyringUnderneath {
				name = "keyring_underneath_active_file"
			}
			t.Run(name, func(t *testing.T) {
				manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:8095/callback")
				manager.client = server.Client()
				manager.app.Dir = dir

				if withKeyringUnderneath {
					if err := manager.store.SavePasswordSession(ctx, samplePasswordSession(bobDID, "https://pds.example")); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := manager.LoginWithPasswordWithOptions(ctx, "alice.test", "pass", "", LoginOptions{
					UseInsecureFileStore: true,
				}); err != nil {
					t.Fatalf("alice insecure login: %v", err)
				}

				_, err := manager.LoginWithPasswordWithOptions(ctx, "bob.test", "pass", "", LoginOptions{
					UseInsecureFileStore: true,
					NoSwitch:             true,
				})
				if err == nil || !strings.Contains(err.Error(), "cannot use --no-switch with --insecure") {
					t.Fatalf("expected conflict error, got %v", err)
				}
				if cur, curErr := manager.CurrentDID(ctx); curErr != nil || cur != aliceDID {
					t.Fatalf("active file account displaced: (%q, %v), want %q", cur, curErr, aliceDID)
				}
				saved, handle, getErr := manager.insecureStore.GetPasswordSession()
				if getErr != nil || saved.AccountDID != aliceDID || handle != "alice.test" {
					t.Fatalf("file credentials modified: (%+v, %q, %v)", saved, handle, getErr)
				}
			})
		}
	})

	t.Run("preserves legacy file-backed default without active field on first keyring --no-switch", func(t *testing.T) {
		manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:8095/callback")
		manager.client = server.Client()
		manager.app.Dir = dir

		legacyJSON, err := json.Marshal(map[string]any{
			"handle":  "alice.test",
			"session": samplePasswordSession(aliceDID, server.URL),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(manager.insecureStore.path, legacyJSON, 0o600); err != nil {
			t.Fatal(err)
		}

		did, err := manager.LoginWithPasswordWithOptions(ctx, "bob.test", "pass", "", LoginOptions{NoSwitch: true})
		if err != nil || did != bobDID {
			t.Fatalf("bob keyring --no-switch = (%q, %v), want %q", did, err, bobDID)
		}
		cur, err := manager.CurrentDID(ctx)
		if err != nil || cur != aliceDID {
			t.Fatalf("CurrentDID = (%q, %v), want legacy default %q", cur, err, aliceDID)
		}
		_, activeDID, err := manager.Accounts()
		if err != nil || activeDID != aliceDID.String() {
			t.Fatalf("activeDID = %q (err=%v), want %q", activeDID, err, aliceDID)
		}
	})
}

func TestOAuthLoginNoSwitchPreservesActiveAccount(t *testing.T) {
	ctx := context.Background()
	aliceDID := mustDID(t, "did:plc:alicealicealicealicealic")
	bobDID := mustDID(t, "did:plc:bobbobbobbobbobbobbobbob")

	dir := identity.NewMockDirectory()
	dir.Insert(identity.Identity{
		DID:    bobDID,
		Handle: syntax.Handle("bob.example"),
		Services: map[string]identity.ServiceEndpoint{
			"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: "https://pds.example"},
		},
	})

	t.Run("keyring OAuth --no-switch", func(t *testing.T) {
		manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:45678/callback")
		manager.app.Dir = dir
		var state string
		client := newMockOAuthTransport(t, bobDID, &state)
		manager.app.Client = client
		manager.app.Resolver.Client = client

		if err := manager.store.SavePasswordSession(ctx, samplePasswordSession(aliceDID, "https://pds.example")); err != nil {
			t.Fatal(err)
		}
		if _, err := manager.SelectAccount(aliceDID.String()); err != nil {
			t.Fatal(err)
		}

		if _, err := manager.StartLoginWithOptions(ctx, "bob.example", LoginOptions{NoSwitch: true}); err != nil {
			t.Fatalf("StartLoginWithOptions: %v", err)
		}
		did, err := manager.FinishLoginWithDID(ctx, url.Values{"state": {state}, "iss": {"https://auth.example"}, "code": {"approved"}})
		if err != nil || did != bobDID {
			t.Fatalf("FinishLoginWithDID = (%q, %v), want %q", did, err, bobDID)
		}
		verified, err := manager.VerifyLogin(ctx, bobDID.String(), false)
		if err != nil || verified != bobDID {
			t.Fatalf("VerifyLogin(bob) = (%q, %v), want %q", verified, err, bobDID)
		}
		cur, err := manager.CurrentDID(ctx)
		if err != nil || cur != aliceDID {
			t.Fatalf("CurrentDID = (%q, %v), want %q", cur, err, aliceDID)
		}
		accounts, activeDID, err := manager.Accounts()
		if err != nil || len(accounts) != 2 || activeDID != aliceDID.String() {
			t.Fatalf("Accounts() = (%+v, active=%q, err=%v)", accounts, activeDID, err)
		}
	})

	t.Run("insecure file OAuth --no-switch preserves keyring active", func(t *testing.T) {
		manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:45678/callback")
		manager.app.Dir = dir
		var state string
		client := newMockOAuthTransport(t, bobDID, &state)
		manager.app.Client = client
		manager.app.Resolver.Client = client

		if err := manager.store.SavePasswordSession(ctx, samplePasswordSession(aliceDID, "https://pds.example")); err != nil {
			t.Fatal(err)
		}
		if _, err := manager.SelectAccount(aliceDID.String()); err != nil {
			t.Fatal(err)
		}

		if _, err := manager.StartLoginWithOptions(ctx, "bob.example", LoginOptions{
			UseInsecureFileStore: true,
			NoSwitch:             true,
		}); err != nil {
			t.Fatalf("StartLoginWithOptions: %v", err)
		}
		did, err := manager.FinishLoginWithDID(ctx, url.Values{"state": {state}, "iss": {"https://auth.example"}, "code": {"approved"}})
		if err != nil || did != bobDID {
			t.Fatalf("FinishLoginWithDID = (%q, %v), want %q", did, err, bobDID)
		}
		verified, err := manager.VerifyLogin(ctx, bobDID.String(), true)
		if err != nil || verified != bobDID {
			t.Fatalf("VerifyLogin(bob, insecure) = (%q, %v), want %q", verified, err, bobDID)
		}
		cur, err := manager.CurrentDID(ctx)
		if err != nil || cur != aliceDID {
			t.Fatalf("CurrentDID = (%q, %v), want %q", cur, err, aliceDID)
		}
		record, err := manager.insecureStore.load()
		if err != nil || record.Active {
			t.Fatalf("insecure record = (%+v, %v), want Active=false", record, err)
		}

		// Insecure OAuth --no-switch also preserves checkout-pinned account selection,
		// whereas normal insecure OAuth login clears it.
		manager.SetAccount("")
		manager.SetPinnedAccount("alice.example")
		if _, err = manager.StartLoginWithOptions(ctx, "bob.example", LoginOptions{
			UseInsecureFileStore: true,
			NoSwitch:             true,
		}); err != nil {
			t.Fatalf("StartLoginWithOptions(pinned, --no-switch): %v", err)
		}
		if _, err = manager.FinishLoginWithDID(ctx, url.Values{"state": {state}, "iss": {"https://auth.example"}, "code": {"approved"}}); err != nil {
			t.Fatalf("FinishLoginWithDID(pinned, --no-switch): %v", err)
		}
		if !manager.IsPinnedAccount() || manager.PinnedAccountSelector() != "alice.example" {
			t.Fatalf("insecure OAuth --no-switch disturbed pinned account: isPinned=%v selector=%q", manager.IsPinnedAccount(), manager.PinnedAccountSelector())
		}
		if _, err = manager.StartLoginWithOptions(ctx, "bob.example", LoginOptions{
			UseInsecureFileStore: true,
		}); err != nil {
			t.Fatalf("StartLoginWithOptions(pinned, switch): %v", err)
		}
		if _, err = manager.FinishLoginWithDID(ctx, url.Values{"state": {state}, "iss": {"https://auth.example"}, "code": {"approved"}}); err != nil {
			t.Fatalf("FinishLoginWithDID(pinned, switch): %v", err)
		}
		if manager.IsPinnedAccount() || manager.PinnedAccountSelector() != "" {
			t.Fatalf("normal insecure OAuth did not clear pinned account: isPinned=%v selector=%q", manager.IsPinnedAccount(), manager.PinnedAccountSelector())
		}
	})

	t.Run("insecure file OAuth --no-switch preserves active when re-logging active file account", func(t *testing.T) {
		manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:45678/callback")
		manager.app.Dir = dir
		var state string
		client := newMockOAuthTransport(t, bobDID, &state)
		manager.app.Client = client
		manager.app.Resolver.Client = client

		if err := manager.store.SavePasswordSession(ctx, samplePasswordSession(aliceDID, "https://pds.example")); err != nil {
			t.Fatal(err)
		}
		if err := manager.insecureStore.SavePasswordSession("bob.example", samplePasswordSession(bobDID, "https://pds.example")); err != nil {
			t.Fatal(err)
		}
		if _, err := manager.SelectAccount(bobDID.String()); err != nil {
			t.Fatal(err)
		}

		if _, err := manager.StartLoginWithOptions(ctx, "bob.example", LoginOptions{
			UseInsecureFileStore: true,
			NoSwitch:             true,
		}); err != nil {
			t.Fatalf("StartLoginWithOptions: %v", err)
		}
		if _, err := manager.FinishLoginWithDID(ctx, url.Values{"state": {state}, "iss": {"https://auth.example"}, "code": {"approved"}}); err != nil {
			t.Fatalf("FinishLoginWithDID: %v", err)
		}
		if cur, err := manager.CurrentDID(ctx); err != nil || cur != bobDID {
			t.Fatalf("CurrentDID = (%q, %v), want %q", cur, err, bobDID)
		}
	})

	t.Run("rejects insecure OAuth --no-switch overwriting active file account", func(t *testing.T) {
		manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:45678/callback")
		fullDir := identity.NewMockDirectory()
		fullDir.Insert(identity.Identity{
			DID:    aliceDID,
			Handle: syntax.Handle("alice.example"),
			Services: map[string]identity.ServiceEndpoint{
				"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: "https://pds.example"},
			},
		})
		fullDir.Insert(identity.Identity{
			DID:    bobDID,
			Handle: syntax.Handle("bob.example"),
			Services: map[string]identity.ServiceEndpoint{
				"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: "https://pds.example"},
			},
		})
		manager.app.Dir = fullDir
		var state string
		client := newMockOAuthTransport(t, bobDID, &state)
		manager.app.Client = client
		manager.app.Resolver.Client = client

		if err := manager.insecureStore.SavePasswordSession("alice.example", samplePasswordSession(aliceDID, "https://pds.example")); err != nil {
			t.Fatal(err)
		}
		if _, err := manager.SelectAccount(aliceDID.String()); err != nil {
			t.Fatal(err)
		}

		// Pre-flight rejection when target handle resolves to a different DID.
		_, err := manager.StartLoginWithOptions(ctx, "bob.example", LoginOptions{
			UseInsecureFileStore: true,
			NoSwitch:             true,
		})
		if err == nil || !strings.Contains(err.Error(), "cannot use --no-switch with --insecure") {
			t.Fatalf("expected StartLogin conflict error, got %v", err)
		}

		// Callback-time rejection when started via an auth server URL (unknown DID up front)
		// and the authorization server issues tokens for a different account.
		if _, err = manager.StartLoginWithOptions(ctx, "https://auth.example", LoginOptions{
			UseInsecureFileStore: true,
			NoSwitch:             true,
		}); err != nil {
			t.Fatalf("StartLoginWithOptions(auth server URL): %v", err)
		}
		_, err = manager.FinishLoginWithDID(ctx, url.Values{"state": {state}, "iss": {"https://auth.example"}, "code": {"approved"}})
		if err == nil || !strings.Contains(err.Error(), "cannot use --no-switch with --insecure") {
			t.Fatalf("expected FinishLogin conflict error, got %v", err)
		}
		if cur, curErr := manager.CurrentDID(ctx); curErr != nil || cur != aliceDID {
			t.Fatalf("active file account displaced: (%q, %v), want %q", cur, curErr, aliceDID)
		}
		saved, handle, getErr := manager.insecureStore.GetPasswordSession()
		if getErr != nil || saved.AccountDID != aliceDID || handle != "alice.example" {
			t.Fatalf("file credentials modified: (%+v, %q, %v)", saved, handle, getErr)
		}
	})

	t.Run("preserves legacy file-backed default without active field on first keyring OAuth --no-switch", func(t *testing.T) {
		manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:45678/callback")
		manager.app.Dir = dir
		var state string
		client := newMockOAuthTransport(t, bobDID, &state)
		manager.app.Client = client
		manager.app.Resolver.Client = client

		legacyJSON, err := json.Marshal(map[string]any{
			"handle":  "alice.example",
			"session": samplePasswordSession(aliceDID, "https://pds.example"),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(manager.insecureStore.path, legacyJSON, 0o600); err != nil {
			t.Fatal(err)
		}

		if _, err = manager.StartLoginWithOptions(ctx, "bob.example", LoginOptions{NoSwitch: true}); err != nil {
			t.Fatalf("StartLoginWithOptions: %v", err)
		}
		did, err := manager.FinishLoginWithDID(ctx, url.Values{"state": {state}, "iss": {"https://auth.example"}, "code": {"approved"}})
		if err != nil || did != bobDID {
			t.Fatalf("FinishLoginWithDID = (%q, %v), want %q", did, err, bobDID)
		}
		cur, err := manager.CurrentDID(ctx)
		if err != nil || cur != aliceDID {
			t.Fatalf("CurrentDID = (%q, %v), want legacy default %q", cur, err, aliceDID)
		}
		_, activeDID, err := manager.Accounts()
		if err != nil || activeDID != aliceDID.String() {
			t.Fatalf("activeDID = %q (err=%v), want %q", activeDID, err, aliceDID)
		}
	})

	t.Run("CancelLogin clears pending NoSwitch", func(t *testing.T) {
		manager := newAuthManagerWithFileStore(t, "http://127.0.0.1:45678/callback")
		manager.app.Dir = dir
		var state string
		client := newMockOAuthTransport(t, bobDID, &state)
		manager.app.Client = client
		manager.app.Resolver.Client = client

		if err := manager.store.SavePasswordSession(ctx, samplePasswordSession(aliceDID, "https://pds.example")); err != nil {
			t.Fatal(err)
		}
		if _, err := manager.SelectAccount(aliceDID.String()); err != nil {
			t.Fatal(err)
		}

		if _, err := manager.StartLoginWithOptions(ctx, "bob.example", LoginOptions{NoSwitch: true}); err != nil {
			t.Fatalf("StartLoginWithOptions: %v", err)
		}
		manager.CancelLogin()

		if _, err := manager.StartLogin(ctx, "bob.example", false); err != nil {
			t.Fatalf("StartLogin: %v", err)
		}
		if err := manager.FinishLogin(ctx, url.Values{"state": {state}, "iss": {"https://auth.example"}, "code": {"approved"}}); err != nil {
			t.Fatalf("FinishLogin: %v", err)
		}
		if cur, err := manager.CurrentDID(ctx); err != nil || cur != bobDID {
			t.Fatalf("CurrentDID after normal login = (%q, %v), want %q", cur, err, bobDID)
		}
	})
}
