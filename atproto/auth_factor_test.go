package atproto

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"
)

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
