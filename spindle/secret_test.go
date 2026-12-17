package spindle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
)

func TestListSecretsAuthenticatesAndDecodes(t *testing.T) {
	t.Parallel()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/xrpc/org.tangled.secret.listSecrets" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer secret-jwt" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		if r.URL.Query().Get("repo") != "did:plc:repo" {
			t.Errorf("repo query = %q", r.URL.Query().Get("repo"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"secrets":[{"key":"DEPLOY_TOKEN","createdAt":"2026-12-01T00:00:00Z","createdBy":"did:plc:alice"}]}`)
	}))
	defer server.Close()

	client, err := NewWithToken(server.URL, "secret-jwt", server.Client())
	if err != nil {
		t.Fatalf("NewWithToken() error = %v", err)
	}
	out, err := client.ListSecrets(context.Background(), "did:plc:repo")
	if err != nil {
		t.Fatalf("ListSecrets() error = %v", err)
	}
	if len(out.Secrets) != 1 || out.Secrets[0].Key != "DEPLOY_TOKEN" || out.Secrets[0].CreatedBy != "did:plc:alice" {
		t.Fatalf("ListSecrets() = %+v", out)
	}
}

func TestAddAndRemoveSecretContracts(t *testing.T) {
	t.Parallel()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer secret-jwt" {
			t.Errorf("request = %s %s auth=%q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
			return
		}
		switch r.URL.Path {
		case "/xrpc/org.tangled.secret.addSecret":
			if len(body) != 3 || body["repo"] != "did:plc:repo" || body["key"] != "DEPLOY_TOKEN" || body["value"] != "super-secret" {
				t.Errorf("addSecret body = %+v", body)
			}
			w.WriteHeader(http.StatusOK)
		case "/xrpc/org.tangled.secret.removeSecret":
			if len(body) != 2 || body["repo"] != "did:plc:repo" || body["key"] != "DEPLOY_TOKEN" {
				t.Errorf("removeSecret body = %+v", body)
			}
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	client, err := NewWithToken(server.URL, "secret-jwt", server.Client())
	if err != nil {
		t.Fatalf("NewWithToken() error = %v", err)
	}
	if err := client.AddSecret(context.Background(), AddSecretInput{
		Repo:  "did:plc:repo",
		Key:   "DEPLOY_TOKEN",
		Value: "super-secret",
	}); err != nil {
		t.Fatalf("AddSecret() error = %v", err)
	}
	if err := client.RemoveSecret(context.Background(), RemoveSecretInput{
		Repo: "did:plc:repo",
		Key:  "DEPLOY_TOKEN",
	}); err != nil {
		t.Fatalf("RemoveSecret() error = %v", err)
	}
}

func TestSecretRequestsRequireHTTPS(t *testing.T) {
	t.Parallel()
	reached := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client, err := NewWithToken(server.URL, "token", server.Client())
	if err != nil {
		t.Fatalf("NewWithToken() error = %v", err)
	}
	if _, err := client.ListSecrets(context.Background(), "did:plc:repo"); err == nil || !strings.Contains(err.Error(), "non-HTTPS") {
		t.Fatalf("ListSecrets(http) error = %v", err)
	}
	if err := client.AddSecret(context.Background(), AddSecretInput{Repo: "did:plc:repo", Key: "API_KEY", Value: "secret"}); err == nil || !strings.Contains(err.Error(), "non-HTTPS") {
		t.Fatalf("AddSecret(http) error = %v", err)
	}
	if err := client.RemoveSecret(context.Background(), RemoveSecretInput{Repo: "did:plc:repo", Key: "API_KEY"}); err == nil || !strings.Contains(err.Error(), "non-HTTPS") {
		t.Fatalf("RemoveSecret(http) error = %v", err)
	}
	if reached {
		t.Fatal("plain HTTP server received a secret request")
	}
}

func TestSecretRequestsBlockRedirects(t *testing.T) {
	t.Parallel()
	for _, code := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			t.Parallel()
			targetReached := false
			target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				targetReached = true
				w.WriteHeader(http.StatusOK)
			}))
			defer target.Close()

			redirector := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target.URL+"/redirected?echo=redirect-secret", code)
			}))
			defer redirector.Close()

			client, err := NewWithToken(redirector.URL, "token", redirector.Client())
			if err != nil {
				t.Fatalf("NewWithToken() error = %v", err)
			}
			if err := client.AddSecret(context.Background(), AddSecretInput{
				Repo:  "did:plc:repo",
				Key:   "API_KEY",
				Value: "redirect-secret",
			}); err == nil || !strings.Contains(err.Error(), "redirects are not allowed") || strings.Contains(err.Error(), "redirect-secret") {
				t.Fatalf("AddSecret(redirect) error = %v", err)
			}
			if _, err := client.ListSecrets(context.Background(), "did:plc:repo"); err == nil || !strings.Contains(err.Error(), "redirects are not allowed") {
				t.Fatalf("ListSecrets(redirect) error = %v", err)
			}
			if err := client.RemoveSecret(context.Background(), RemoveSecretInput{Repo: "did:plc:repo", Key: "API_KEY"}); err == nil || !strings.Contains(err.Error(), "redirects are not allowed") {
				t.Fatalf("RemoveSecret(redirect) error = %v", err)
			}
			if targetReached {
				t.Fatal("redirect target received a secret request")
			}
		})
	}
}

func TestSecretErrorsSanitizeServerEchoedValue(t *testing.T) {
	t.Parallel()
	const secretValue = "do-not-leak-this-value"
	for _, tc := range []struct {
		name        string
		status      int
		contentType string
		body        string
		wantAPIName string
		forbidText  string
	}{
		{
			name:        "conflict preserves allowlisted API error name and drops echoed message",
			status:      http.StatusConflict,
			contentType: "application/json",
			body:        fmt.Sprintf(`{"error":"SecretAlreadyExists","message":"duplicate value %s"}`, secretValue),
			wantAPIName: "SecretAlreadyExists",
		},
		{
			name:        "bad request drops echoed JSON message",
			status:      http.StatusBadRequest,
			contentType: "application/json",
			body:        fmt.Sprintf(`{"error":"InvalidRequest","message":"rejected secret %s"}`, secretValue),
			wantAPIName: "InvalidRequest",
		},
		{
			name:        "echoed value in JSON error field is dropped",
			status:      http.StatusBadRequest,
			contentType: "application/json",
			body:        fmt.Sprintf(`{"error":%q}`, secretValue),
			wantAPIName: "",
		},
		{
			name:        "untrusted non-allowlisted JSON error name is dropped",
			status:      http.StatusBadRequest,
			contentType: "application/json",
			body:        `{"error":"UntrustedCustomServerCode","message":"details"}`,
			wantAPIName: "",
			forbidText:  "UntrustedCustomServerCode",
		},
		{
			name:        "plain text 500 drops echoed body",
			status:      http.StatusInternalServerError,
			contentType: "text/plain",
			body:        "server crashed processing " + secretValue,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer server.Close()

			client, err := NewWithToken(server.URL, "token", server.Client())
			if err != nil {
				t.Fatalf("NewWithToken() error = %v", err)
			}
			err = client.AddSecret(context.Background(), AddSecretInput{Repo: "did:plc:repo", Key: "API_KEY", Value: secretValue})
			if err == nil {
				t.Fatal("AddSecret() = nil, want error")
			}
			if strings.Contains(err.Error(), secretValue) {
				t.Fatalf("AddSecret() leaked echoed secret value: %v", err)
			}
			if tc.forbidText != "" && strings.Contains(err.Error(), tc.forbidText) {
				t.Fatalf("AddSecret() leaked untrusted server text %q: %v", tc.forbidText, err)
			}
			apiErr, ok := errors.AsType[*atclient.APIError](err)
			if !ok {
				t.Fatalf("error does not wrap *atclient.APIError: %v", err)
			}
			if apiErr.Name != tc.wantAPIName || apiErr.Message != "" {
				t.Fatalf("APIError = %#v, want Name=%q Message=\"\"", apiErr, tc.wantAPIName)
			}
		})
	}
}
