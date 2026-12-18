package logutil

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

const sampleJWT = "eyJhbGciOiJFUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiJkaWQ6cGxjOmV4YW1wbGUiLCJleHAiOjE5MDAwMDAwMDB9.signatureValue1234567890"

func TestRedactString(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		forbidden []string
		wantSub   []string
	}{
		{
			name:      "bearer token",
			input:     "Authorization: Bearer super-secret-token-123",
			forbidden: []string{"super-secret-token-123"},
			wantSub:   []string{"Authorization: " + Redacted},
		},
		{
			name:      "dpop token in text",
			input:     "failed header DPoP my-dpop-access-token-xyz",
			forbidden: []string{"my-dpop-access-token-xyz"},
			wantSub:   []string{"DPoP " + Redacted},
		},
		{
			name:      "basic auth in text",
			input:     "Basic dXNlcjpwYXNz",
			forbidden: []string{"dXNlcjpwYXNz"},
			wantSub:   []string{"Basic " + Redacted},
		},
		{
			name:      "raw JWT",
			input:     "token was " + sampleJWT + " done",
			forbidden: []string{sampleJWT, "signatureValue1234567890"},
			wantSub:   []string{Redacted},
		},
		{
			name:      "URL with embedded user and password",
			input:     fmt.Sprintf("clone https://%s:%s@knot.example/repo.git", "tokuser", "s3cr3t-pass"),
			forbidden: []string{"tokuser", "s3cr3t-pass"},
			wantSub:   []string{"https://" + Redacted + "@knot.example/repo.git"},
		},
		{
			name:      "URL with token as username",
			input:     fmt.Sprintf("clone https://%s@knot.example/repo.git", "ghp-token-as-user"),
			forbidden: []string{"ghp-token-as-user"},
			wantSub:   []string{"https://" + Redacted + "@knot.example/repo.git"},
		},
		{
			name:      "PEM private key",
			input:     "key:\n-----BEGIN EC PRIVATE KEY-----\nMHcCAQEEIPsecretkeymaterial\n-----END EC PRIVATE KEY-----\nend",
			forbidden: []string{"MHcCAQEEIPsecretkeymaterial"},
			wantSub:   []string{Redacted},
		},
		{
			name:      "truncated PEM private key",
			input:     "key:\n-----BEGIN EC PRIVATE KEY-----\nMHcCAQEEIPpartialsecret",
			forbidden: []string{"MHcCAQEEIPpartialsecret"},
			wantSub:   []string{Redacted},
		},
		{
			name:      "truncated JSON secrets",
			input:     `{"identifier":"alice.example","password":"app-pass-1234","accessJwt":"raw-jwt-unclosed`,
			forbidden: []string{"app-pass-1234", "raw-jwt-unclosed"},
			wantSub:   []string{`"identifier":"alice.example"`, `"password":"` + Redacted + `"`, `"accessJwt":"` + Redacted + `"`},
		},
		{
			name:      "query params in string",
			input:     "callback http://127.0.0.1:41234/callback?code=oauth-code-99&iss=https://pds.example",
			forbidden: []string{"oauth-code-99"},
			wantSub:   []string{"code=" + Redacted, "iss=https://pds.example"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RedactString(tt.input)
			for _, bad := range tt.forbidden {
				if strings.Contains(got, bad) {
					t.Errorf("RedactString() leaked %q in %q", bad, got)
				}
			}
			for _, want := range tt.wantSub {
				if !strings.Contains(got, want) {
					t.Errorf("RedactString() = %q, want substring %q", got, want)
				}
			}
		})
	}
}

func TestRedactURL(t *testing.T) {
	t.Run("redacts full userinfo and sensitive query params while preserving benign params", func(t *testing.T) {
		raw := fmt.Sprintf("https://%s:%s@api.tangled.org/xrpc/org.tangled.repo.listIssues?repo=did:plc:abc&state=open&code=secretcode&token=tok123&sig=mysig", "tokuser", "topsecret")
		got := RedactURL(raw)
		for _, secret := range []string{"tokuser", "topsecret", "secretcode", "tok123", "mysig"} {
			if strings.Contains(got, secret) {
				t.Fatalf("RedactURL() leaked %q in %q", secret, got)
			}
		}
		for _, keep := range []string{"state=open", "repo=did%3Aplc%3Aabc", "api.tangled.org"} {
			if !strings.Contains(got, keep) {
				t.Fatalf("RedactURL() = %q, expected benign segment %q to remain", got, keep)
			}
		}
	})

	t.Run("redacts token-as-username", func(t *testing.T) {
		raw := fmt.Sprintf("https://%s@knot.example/repo.git", "tok-only-user")
		got := RedactURL(raw)
		if strings.Contains(got, "tok-only-user") {
			t.Fatalf("RedactURL() leaked username token in %q", got)
		}
	})

	t.Run("omits malformed query so encoded secrets cannot slip through", func(t *testing.T) {
		raw := "https://api.tangled.org/xrpc/foo?bad=%zz&%74oken=encoded-secret-val"
		got := RedactURL(raw)
		if strings.Contains(got, "encoded-secret-val") {
			t.Fatalf("RedactURL() leaked secret from malformed query in %q", got)
		}
		if !strings.Contains(got, "api.tangled.org/xrpc/foo") {
			t.Fatalf("RedactURL() = %q, want path preserved", got)
		}
	})
}

func TestRedactHeaders(t *testing.T) {
	headers := http.Header{
		"Authorization":    []string{"Bearer " + sampleJWT},
		"Dpop":             []string{sampleJWT},
		"Dpop-Nonce":       []string{"server-nonce-42"},
		"X-Tangled-Viewer": []string{"viewer-secret-token"},
		"Cookie":           []string{"session=xyz"},
		"Set-Cookie":       []string{"session=xyz; HttpOnly"},
		"Atproto-Proxy":    []string{"did:web:api.tangled.org#tangled_bobbin"},
		"Content-Type":     []string{"application/json"},
	}
	got := RedactHeaders(headers)
	for _, key := range []string{"Authorization", "Dpop", "X-Tangled-Viewer", "Cookie", "Set-Cookie"} {
		if got[key] != Redacted {
			t.Errorf("header %q = %q, want %q", key, got[key], Redacted)
		}
	}
	if got["Dpop-Nonce"] != "server-nonce-42" {
		t.Errorf("Dpop-Nonce = %q, want preserved", got["Dpop-Nonce"])
	}
	if got["Atproto-Proxy"] != "did:web:api.tangled.org#tangled_bobbin" {
		t.Errorf("Atproto-Proxy = %q, want preserved", got["Atproto-Proxy"])
	}
	if got["Content-Type"] != "application/json" {
		t.Errorf("Content-Type = %q, want preserved", got["Content-Type"])
	}
}

func TestRedactBodyJSONAndForm(t *testing.T) {
	jsonBody := []byte(`{"identifier":"alice","password":"my-app-password","authFactorToken":"123456","accessJwt":"jwt-a","refreshJwt":"jwt-r","jwk":{"kty":"EC","crv":"P-256","x":"pubx","y":"puby","d":"privd"},"nested":{"token":"tok-val"}}`)
	gotJSON, truncated := RedactBody("application/json; charset=utf-8", jsonBody, 4096)
	if truncated {
		t.Fatalf("unexpected truncation for small JSON body")
	}
	for _, secret := range []string{"my-app-password", "123456", "jwt-a", "jwt-r", "privd", "tok-val"} {
		if strings.Contains(gotJSON, secret) {
			t.Fatalf("RedactBody(JSON) leaked %q in %s", secret, gotJSON)
		}
	}
	if !strings.Contains(gotJSON, `"identifier":"alice"`) {
		t.Fatalf("RedactBody(JSON) stripped non-secret identifier: %s", gotJSON)
	}

	formBody := []byte(`grant_type=authorization_code&code=auth-code-77&code_verifier=verifier-88&%74oken=pct-secret-99&client_id=http://localhost`)
	gotForm, truncated := RedactBody("application/x-www-form-urlencoded", formBody, 4096)
	if truncated {
		t.Fatalf("unexpected truncation for small form body")
	}
	for _, secret := range []string{"auth-code-77", "verifier-88", "pct-secret-99"} {
		if strings.Contains(gotForm, secret) {
			t.Fatalf("RedactBody(form) leaked %q in %s", secret, gotForm)
		}
	}
	if !strings.Contains(gotForm, "grant_type=authorization_code") {
		t.Fatalf("RedactBody(form) stripped benign grant_type: %s", gotForm)
	}
}

func TestRedactBodyCutoffInsideSecretsAndMalformedStructuredBodies(t *testing.T) {
	t.Run("complete JSON redacts before truncating even when cutoff lands inside password", func(t *testing.T) {
		body := []byte(`{"identifier":"alice","password":"super-long-secret-password-value","tail":"more"}`)
		got, truncated := RedactBody("application/json", body, 42)
		if !truncated {
			t.Fatal("expected truncated=true when rendered JSON exceeds limit")
		}
		if strings.Contains(got, "super") || strings.Contains(got, "secret") {
			t.Fatalf("RedactBody leaked password prefix at cutoff: %q", got)
		}
	})

	t.Run("complete JSON redacts JWK private field before truncating", func(t *testing.T) {
		body := []byte(`{"kty":"EC","d":"private-jwk-scalar-secret-1234567890"}`)
		got, truncated := RedactBody("application/json", body, 25)
		if !truncated {
			t.Fatal("expected truncated=true")
		}
		if strings.Contains(got, "private-jwk") {
			t.Fatalf("RedactBody leaked JWK private field: %q", got)
		}
	})

	t.Run("unparseable or truncated JSON body is omitted without leaking secret", func(t *testing.T) {
		body := []byte(`{"identifier":"alice","password":"unclosed-secret-value`)
		got, _ := RedactBody("application/json", body, 4096)
		if strings.Contains(got, "unclosed-secret-value") {
			t.Fatalf("RedactBody leaked secret from malformed JSON: %q", got)
		}
		if !strings.Contains(got, "omitted") {
			t.Fatalf("expected omitted placeholder for malformed JSON, got %q", got)
		}
	})

	t.Run("incomplete structured body is omitted even if prefix is valid JSON", func(t *testing.T) {
		body := []byte(`{"password":"secret-val"}`)
		got, truncated := redactBody("application/json", body, 4096, true)
		if !truncated {
			t.Fatal("expected truncated=true for incomplete structured body")
		}
		if strings.Contains(got, "secret-val") || !strings.Contains(got, "omitted") {
			t.Fatalf("got %q, want omitted placeholder", got)
		}
	})

	t.Run("malformed form body with percent-encoded key is omitted without leaking", func(t *testing.T) {
		body := []byte(`bad=%zz&%74oken=encoded-form-secret`)
		got, _ := RedactBody("application/x-www-form-urlencoded", body, 4096)
		if strings.Contains(got, "encoded-form-secret") {
			t.Fatalf("RedactBody leaked secret from malformed form: %q", got)
		}
		if !strings.Contains(got, "omitted") {
			t.Fatalf("expected omitted placeholder for malformed form, got %q", got)
		}
	})

	t.Run("plain text redacts PEM key before truncating at cutoff", func(t *testing.T) {
		body := []byte("prefix -----BEGIN EC PRIVATE KEY-----\nMHcCAQEEIPsecretkeymaterial\n-----END EC PRIVATE KEY----- trailing-long-text-beyond-limit")
		got, truncated := RedactBody("text/plain", body, 30)
		if !truncated {
			t.Fatal("expected truncated=true")
		}
		if strings.Contains(got, "MHcCAQEEIP") || strings.Contains(got, "secretkey") {
			t.Fatalf("RedactBody leaked PEM key in plain text preview: %q", got)
		}
	})
}

func TestRedactArgs(t *testing.T) {
	args := []string{
		"clone",
		fmt.Sprintf("https://%s:%s@knot.example/repo.git", "tokuser", "secretpass"),
		"-c",
		"http.https://knot.example/.extraHeader=Authorization: Bearer supersecret",
		"--password",
		"raw-pass",
	}
	got := RedactArgs(args)
	joined := strings.Join(got, " ")
	for _, secret := range []string{"tokuser", "secretpass", "supersecret", "raw-pass"} {
		if strings.Contains(joined, secret) {
			t.Fatalf("RedactArgs() leaked %q in %q", secret, joined)
		}
	}
}

func TestRedactingHandlerScrubsAllLogPaths(t *testing.T) {
	var buf bytes.Buffer
	base := slog.New(NewRedactingHandler(&buf, LevelTrace))

	base.With("token", "preattached-secret").
		WithGroup("auth").
		Info("failed with Bearer msg-secret-token and "+sampleJWT,
			"password", "inline-pass",
			"err", errors.New("upstream rejected X-Tangled-Viewer: viewer-err-secret"),
			slog.Any("payload", map[string]any{
				"password": "map-fixture-pass",
				"nested": map[string]any{
					"token": fmt.Sprintf("%s-%s", "nested", "map-fixture"),
					"safe":  "visible-value",
				},
			}),
			slog.Group("nested",
				slog.String("refresh_jwt", "refresh-secret"),
				slog.String("safe", "alice.example"),
			),
		)

	base.WithGroup("credentials").
		With("pre", "pre-group-secret").
		Info("group test", "value", "group-secret-val")

	out := buf.String()
	for _, secret := range []string{
		"preattached-secret",
		"msg-secret-token",
		sampleJWT,
		"inline-pass",
		"viewer-err-secret",
		"map-fixture-pass",
		"nested-map-fixture",
		"refresh-secret",
		"pre-group-secret",
		"group-secret-val",
	} {
		if strings.Contains(out, secret) {
			t.Fatalf("RedactingHandler leaked %q in:\n%s", secret, out)
		}
	}
	for _, benign := range []string{"alice.example", "visible-value"} {
		if !strings.Contains(out, benign) {
			t.Fatalf("RedactingHandler dropped benign value %q in:\n%s", benign, out)
		}
	}
}
