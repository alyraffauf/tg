package tangled

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"
)

func TestViewerAuthAttachesHeaderOnlyToUnauthedGET(t *testing.T) {
	cases := []struct {
		name           string
		method         string
		existingAuth   string
		token          string
		tokenErr       error
		wantHeader     string
		wantTokenCalls int
	}{
		{name: "get without auth", method: http.MethodGet, token: "viewer-jwt", wantHeader: "viewer-jwt", wantTokenCalls: 1},
		{name: "get with existing auth", method: http.MethodGet, existingAuth: "Bearer svc", token: "viewer-jwt", wantHeader: "", wantTokenCalls: 0},
		{name: "post skipped", method: http.MethodPost, token: "viewer-jwt", wantHeader: "", wantTokenCalls: 0},
		{name: "empty token ignored", method: http.MethodGet, token: "", wantHeader: "", wantTokenCalls: 1},
		{name: "token error ignored", method: http.MethodGet, tokenErr: errors.New("logged out"), wantHeader: "", wantTokenCalls: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotHeader string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotHeader = r.Header.Get("X-Tangled-Viewer")
				w.WriteHeader(http.StatusOK)
			}))
			defer server.Close()

			calls := 0
			auth := ViewerAuth{Token: func(context.Context) (string, error) {
				calls++
				return tc.token, tc.tokenErr
			}}
			req, err := http.NewRequestWithContext(context.Background(), tc.method, server.URL, http.NoBody)
			if err != nil {
				t.Fatal(err)
			}
			if tc.existingAuth != "" {
				req.Header.Set("Authorization", tc.existingAuth)
			}
			resp, err := auth.DoWithAuth(server.Client(), req, syntax.NSID("org.tangled.repo.getRepoByRepoDid"))
			if err != nil {
				t.Fatalf("DoWithAuth() error = %v", err)
			}
			_ = resp.Body.Close()
			if gotHeader != tc.wantHeader {
				t.Fatalf("x-tangled-viewer = %q, want %q", gotHeader, tc.wantHeader)
			}
			if calls != tc.wantTokenCalls {
				t.Fatalf("token calls = %d, want %d", calls, tc.wantTokenCalls)
			}
		})
	}
}

func TestCreateViewerTokenAndPocketCRUD(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer svc-token" {
			t.Errorf("Authorization = %q, want Bearer svc-token", got)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/xrpc/org.tangled.temp.viewer.createToken":
			if r.Method != http.MethodPost {
				t.Errorf("method = %s, want POST", r.Method)
			}
			_, _ = w.Write([]byte(`{"token":"vt-123","issuedAt":"2026-12-03T19:00:00Z","expiresAt":"2026-12-03T20:00:00Z"}`))
		case "/xrpc/com.bad-example.pocket.getRecord":
			if r.URL.Query().Get("collection") != DeclarationCollection || r.URL.Query().Get("rkey") != "secret" {
				t.Errorf("query = %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"value":{"$type":"org.tangled.repo.declaration","repo":"did:plc:priv"}}`))
		case "/xrpc/com.bad-example.pocket.putRecord":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body["collection"] != DeclarationCollection || body["rkey"] != "secret" {
				t.Errorf("put body = %+v", body)
			}
			_, _ = w.Write([]byte(`{}`))
		case "/xrpc/com.bad-example.pocket.deleteRecord":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body["collection"] != DeclarationCollection || body["rkey"] != "secret" {
				t.Errorf("delete body = %+v", body)
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := Tangled{Client: &atclient.APIClient{Client: server.Client(), Host: server.URL}}
	vt, err := client.CreateViewerToken(context.Background(), "svc-token")
	if err != nil || vt.Token != "vt-123" || vt.IssuedAt != "2026-12-03T19:00:00Z" || vt.ExpiresAt != "2026-12-03T20:00:00Z" {
		t.Fatalf("CreateViewerToken() = %+v, %v", vt, err)
	}
	rec, err := client.GetPocketRecord(context.Background(), "svc-token", DeclarationCollection, "secret")
	if err != nil {
		t.Fatalf("GetPocketRecord() error = %v", err)
	}
	var decl map[string]any
	if err := json.Unmarshal(rec.Value, &decl); err != nil || decl["repo"] != "did:plc:priv" {
		t.Fatalf("GetPocketRecord() = %s, %v", rec.Value, err)
	}
	if err := client.PutPocketRecord(context.Background(), "svc-token", DeclarationCollection, "secret", map[string]any{"repo": "did:plc:priv"}); err != nil {
		t.Fatalf("PutPocketRecord() error = %v", err)
	}
	if err := client.DeletePocketRecord(context.Background(), "svc-token", DeclarationCollection, "secret"); err != nil {
		t.Fatalf("DeletePocketRecord() error = %v", err)
	}
}

func TestRepoUnmarshalPreservesPrivateVisibility(t *testing.T) {
	raw := `{"uri":"at://did:plc:repository/org.tangled.repo.manifest/self","knot":"knot.priv.example","value":{"$type":"org.tangled.repo.manifest","declaration":{"owner":"did:plc:owner","name":"Secret"},"visibility":"private","createdAt":"2026-12-03T00:00:00Z"}}`
	var repo Repo
	if err := json.Unmarshal([]byte(raw), &repo); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if !repo.IsPrivate() || repo.Manifest.Visibility != "private" {
		t.Fatalf("repo visibility not preserved: manifest=%q isPrivate=%v", repo.Manifest.Visibility, repo.IsPrivate())
	}
}

func TestNewViewerHTTPClientBlocksCrossOriginRedirectWithViewerHeader(t *testing.T) {
	var secondSawToken string
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondSawToken = r.Header.Get("X-Tangled-Viewer")
		w.WriteHeader(http.StatusOK)
	}))
	defer second.Close()

	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, second.URL+"/leak", http.StatusFound)
	}))
	defer first.Close()

	client := NewViewerHTTPClient(first.Client())
	auth := ViewerAuth{Token: func(context.Context) (string, error) { return "secret-viewer-jwt", nil }}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, first.URL+"/xrpc/org.tangled.repo.getRepoByRepoDid", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := auth.DoWithAuth(client, req, syntax.NSID("org.tangled.repo.getRepoByRepoDid"))
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err == nil {
		t.Fatalf("expected cross-origin redirect error, got nil")
	}
	if secondSawToken != "" {
		t.Fatalf("second server received leaked viewer token %q", secondSawToken)
	}
}
