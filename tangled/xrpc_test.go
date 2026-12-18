package tangled

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"
)

func TestDoXRPCGetRepeatableQueryAndViewerAuth(t *testing.T) {
	var gotPath, gotAccept, gotViewer string
	var gotDids []string
	var gotLimit string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		gotPath = r.URL.Path
		gotAccept = r.Header.Get("Accept")
		gotViewer = r.Header.Get("X-Tangled-Viewer")
		gotDids = append([]string(nil), r.URL.Query()["dids"]...)
		gotLimit = r.URL.Query().Get("limit")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"repos":[]}`))
	}))
	defer server.Close()

	client := Tangled{
		Client: &atclient.APIClient{
			Client: server.Client(),
			Host:   server.URL,
			Auth: ViewerAuth{
				Token: func(context.Context) (string, error) { return "viewer-tok", nil },
			},
		},
	}

	resp, err := client.DoXRPC(context.Background(), XRPCRequest{
		NSID:   syntax.NSID("org.tangled.repo.getReposByRepoDids"),
		Method: http.MethodGet,
		Query: []XRPCField{
			{Key: "dids", Value: "did:plc:aaa"},
			{Key: "dids", Value: "did:plc:bbb"},
			{Key: "limit", Value: "10"},
		},
	})
	if err != nil {
		t.Fatalf("DoXRPC() error = %v", err)
	}
	if gotPath != "/xrpc/org.tangled.repo.getReposByRepoDids" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotAccept != "application/json" {
		t.Fatalf("Accept = %q, want application/json", gotAccept)
	}
	if gotViewer != "viewer-tok" {
		t.Fatalf("X-Tangled-Viewer = %q, want viewer-tok", gotViewer)
	}
	if !slices.Equal(gotDids, []string{"did:plc:aaa", "did:plc:bbb"}) {
		t.Fatalf("dids = %v, want [did:plc:aaa did:plc:bbb]", gotDids)
	}
	if gotLimit != "10" {
		t.Fatalf("limit = %q, want 10", gotLimit)
	}
	if resp.Status != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.Status)
	}
	if resp.ContentType != "application/json; charset=utf-8" {
		t.Fatalf("ContentType = %q", resp.ContentType)
	}
	if string(resp.Body) != `{"repos":[]}` {
		t.Fatalf("Body = %q", resp.Body)
	}
}

func TestDoXRPCPostJSONBodySkipsViewerAuth(t *testing.T) {
	var gotContentType, gotAccept, gotViewer string
	var gotBody []byte

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		gotContentType = r.Header.Get("Content-Type")
		gotAccept = r.Header.Get("Accept")
		gotViewer = r.Header.Get("X-Tangled-Viewer")
		var err error
		gotBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{},"output":{"ready":true}}`))
	}))
	defer server.Close()

	client := Tangled{
		Client: &atclient.APIClient{
			Client: server.Client(),
			Host:   server.URL,
			Auth: ViewerAuth{
				Token: func(context.Context) (string, error) { return "viewer-tok", nil },
			},
		},
	}

	payload := []byte(`{"enrich":[],"xrpc":"org.tangled.bobbin.getCoverage"}`)
	resp, err := client.DoXRPC(context.Background(), XRPCRequest{
		NSID:   syntax.NSID("org.tangled.query.enrichResponse"),
		Method: http.MethodPost,
		Body:   payload,
	})
	if err != nil {
		t.Fatalf("DoXRPC() error = %v", err)
	}
	if gotContentType != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", gotContentType)
	}
	if gotAccept != "application/json" {
		t.Fatalf("Accept = %q, want application/json", gotAccept)
	}
	if gotViewer != "" {
		t.Fatalf("X-Tangled-Viewer = %q, want empty on POST", gotViewer)
	}
	if !bytes.Equal(gotBody, payload) {
		t.Fatalf("body = %q, want %q", gotBody, payload)
	}
	if resp.Status != http.StatusOK || string(resp.Body) != `{"data":{},"output":{"ready":true}}` {
		t.Fatalf("resp = %+v", resp)
	}
}

func TestDoXRPCRedirectPolicies(t *testing.T) {
	t.Run("anonymous POST refuses cross-origin 307 redirect", func(t *testing.T) {
		var secondHit bool
		second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			secondHit = true
			w.WriteHeader(http.StatusOK)
		}))
		defer second.Close()

		first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, second.URL+"/xrpc/steal", http.StatusTemporaryRedirect)
		}))
		defer first.Close()

		client := Tangled{
			Client: &atclient.APIClient{
				Client: NewViewerHTTPClient(first.Client()),
				Host:   first.URL,
			},
		}
		_, err := client.DoXRPC(context.Background(), XRPCRequest{
			NSID:   syntax.NSID("org.tangled.query.enrichResponse"),
			Method: http.MethodPost,
			Body:   []byte(`{"secret":"payload"}`),
		})
		if err == nil || !strings.Contains(err.Error(), "refusing cross-origin redirect") {
			t.Fatalf("err = %v, want cross-origin redirect refusal", err)
		}
		if secondHit {
			t.Fatal("POST body was redirected to another origin")
		}
	})

	t.Run("archive GET follows cross-origin redirect and strips auth", func(t *testing.T) {
		var mirrorViewer, mirrorAuth string
		mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mirrorViewer = r.Header.Get("X-Tangled-Viewer")
			mirrorAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/gzip")
			_, _ = w.Write([]byte("archive-bytes"))
		}))
		defer mirror.Close()

		appview := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Tangled-Viewer") != "viewer-tok" {
				t.Errorf("appview did not receive viewer token")
			}
			http.Redirect(w, r, mirror.URL+"/archive.tar.gz", http.StatusFound)
		}))
		defer appview.Close()

		client := Tangled{
			Client: &atclient.APIClient{
				Client: NewViewerHTTPClient(appview.Client()),
				Host:   appview.URL,
				Auth: ViewerAuth{
					Token: func(context.Context) (string, error) { return "viewer-tok", nil },
				},
			},
		}
		resp, err := client.DoXRPC(context.Background(), XRPCRequest{
			NSID:   syntax.NSID(archiveNSID),
			Method: http.MethodGet,
			Query:  []XRPCField{{Key: "repo", Value: "did:plc:repo"}},
		})
		if err != nil {
			t.Fatalf("DoXRPC(getArchive) error = %v", err)
		}
		if string(resp.Body) != "archive-bytes" {
			t.Fatalf("Body = %q", resp.Body)
		}
		if mirrorViewer != "" || mirrorAuth != "" {
			t.Fatalf("auth leaked on cross-origin archive redirect: viewer=%q auth=%q", mirrorViewer, mirrorAuth)
		}
	})
}

func TestViewerAuthProxiedDoesNotProxyNonAppviewNSID(t *testing.T) {
	var proxyCalled bool
	var appviewPath string
	appview := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		appviewPath = r.URL.Path
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"MethodNotFound","message":"unknown"}`))
	}))
	defer appview.Close()

	client := Tangled{
		Client: &atclient.APIClient{
			Client: appview.Client(),
			Host:   appview.URL,
			Auth: ViewerAuth{
				Mode: func() ReadAuthMode { return ReadAuthProxied },
				Proxy: func(*http.Request, syntax.NSID) (*http.Response, bool, error) {
					proxyCalled = true
					return nil, false, errors.New("proxy must not be called for com.atproto.*")
				},
			},
		},
	}

	_, err := client.DoXRPC(context.Background(), XRPCRequest{
		NSID:   syntax.NSID("com.atproto.server.getSession"),
		Method: http.MethodGet,
	})
	if err == nil {
		t.Fatal("expected 404 error from appview")
	}
	if proxyCalled {
		t.Fatal("PDS proxy was invoked for PDS-local NSID com.atproto.server.getSession")
	}
	if appviewPath != "/xrpc/com.atproto.server.getSession" {
		t.Fatalf("appviewPath = %q, want /xrpc/com.atproto.server.getSession", appviewPath)
	}
}

func TestDoXRPCErrors(t *testing.T) {
	t.Run("structured xrpc error sanitizes controls", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"InvalidRequest","message":"bad \u001b[31mparam\u001b[0m\u009b2J"}`))
		}))
		defer server.Close()

		client := Tangled{Client: &atclient.APIClient{Client: server.Client(), Host: server.URL}}
		_, err := client.DoXRPC(context.Background(), XRPCRequest{
			NSID:   syntax.NSID("org.tangled.repo.listIssues"),
			Method: http.MethodGet,
		})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		var apiErr *atclient.APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("expected *atclient.APIError, got %T (%v)", err, err)
		}
		if apiErr.StatusCode != http.StatusBadRequest || apiErr.Name != "InvalidRequest" {
			t.Fatalf("apiErr = %+v", apiErr)
		}
		if strings.ContainsAny(err.Error(), "\x1b\u009b") {
			t.Fatalf("error leaked raw control characters: %q", err.Error())
		}
		if !strings.Contains(err.Error(), `\x1b[31mparam`) {
			t.Fatalf("error = %q, want escaped control sequence", err.Error())
		}
	})

	t.Run("plain text error sanitizes controls", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte("invalid \x1b]0;pwn\x07json body\n"))
		}))
		defer server.Close()

		client := Tangled{Client: &atclient.APIClient{Client: server.Client(), Host: server.URL}}
		_, err := client.DoXRPC(context.Background(), XRPCRequest{
			NSID:   syntax.NSID("org.tangled.query.enrichResponse"),
			Method: http.MethodPost,
			Body:   []byte(`{}`),
		})
		if err == nil || !strings.Contains(err.Error(), "json body") {
			t.Fatalf("err = %v, want plain text body included", err)
		}
		if strings.ContainsAny(err.Error(), "\x1b\x07") {
			t.Fatalf("err leaked raw terminal controls: %q", err.Error())
		}
	})

	t.Run("unsupported method, invalid nsid, and missing client", func(t *testing.T) {
		var nilClient *Tangled
		if _, err := nilClient.DoXRPC(context.Background(), XRPCRequest{NSID: "org.tangled.bobbin.getCoverage", Method: http.MethodGet}); err == nil {
			t.Fatal("nil client should fail")
		}
		client := Tangled{Client: &atclient.APIClient{Host: "https://api.example"}}
		if _, err := client.DoXRPC(context.Background(), XRPCRequest{NSID: "org.tangled.bobbin.getCoverage", Method: http.MethodDelete}); err == nil {
			t.Fatal("DELETE should fail")
		}
		if _, err := client.DoXRPC(context.Background(), XRPCRequest{Method: http.MethodGet}); err == nil {
			t.Fatal("empty NSID should fail")
		}
		if _, err := client.DoXRPC(context.Background(), XRPCRequest{NSID: "../_ready", Method: http.MethodGet}); err == nil {
			t.Fatal("path traversal NSID should fail at transport boundary")
		}
	})
}
