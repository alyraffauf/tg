package logutil

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLoggingTransportGraduatedLevelsAndRedaction(t *testing.T) {
	const (
		reqFixture  = "req-fixture-value-999"
		respFixture = "resp-fixture-value-888"
		bearerTok   = "bearer-fixture-777"
		viewerTok   = "viewer-fixture-666"
		cookieVal   = "sid=cookie-fixture-555"
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("server read request body: %v", err)
		}
		if !strings.Contains(string(body), reqFixture) {
			t.Errorf("server did not receive intact request body: %q", string(body))
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Set-Cookie", cookieVal)
		w.Header().Set("DPoP-Nonce", "nonce-ok")
		_, _ = w.Write([]byte(`{"status":"ok","accessJwt":"` + respFixture + `"}`))
	}))
	defer server.Close()

	runAt := func(t *testing.T, cfg Config) string {
		t.Helper()
		var buf bytes.Buffer
		loggers, err := New(&buf, cfg)
		if err != nil {
			t.Fatalf("New() error = %v", err)
		}
		client := &http.Client{
			Transport: &LoggingTransport{
				Base:   server.Client().Transport,
				Logger: loggers.HTTP,
			},
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/xrpc/com.atproto.server.createSession?code=oauth-fixture-code&state=open", strings.NewReader(`{"identifier":"alice","password":"`+reqFixture+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+bearerTok)
		req.Header.Set("X-Tangled-Viewer", viewerTok)

		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("client.Do() error = %v", err)
		}
		gotBody, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("read response body: %v", err)
		}
		if !strings.Contains(string(gotBody), respFixture) {
			t.Fatalf("caller did not receive intact response body: %q", string(gotBody))
		}
		logs := buf.String()
		for _, secret := range []string{reqFixture, respFixture, bearerTok, viewerTok, cookieVal, "oauth-fixture-code"} {
			if strings.Contains(logs, secret) {
				t.Fatalf("logs leaked secret %q:\n%s", secret, logs)
			}
		}
		return logs
	}

	t.Run("level 0 logs nothing", func(t *testing.T) {
		if logs := runAt(t, Config{}); logs != "" {
			t.Fatalf("expected empty logs at level 0, got %q", logs)
		}
	})

	t.Run("level 1 logs summary without headers or bodies", func(t *testing.T) {
		logs := runAt(t, Config{Verbosity: 1})
		if !strings.Contains(logs, "method=POST") || !strings.Contains(logs, "status=200") {
			t.Fatalf("missing HTTP summary in logs:\n%s", logs)
		}
		if !strings.Contains(logs, "state=open") {
			t.Fatalf("expected non-secret query param state=open in logs:\n%s", logs)
		}
		if strings.Contains(logs, "req_headers=") || strings.Contains(logs, "req_body=") || strings.Contains(logs, "resp_body=") {
			t.Fatalf("level 1 should not log headers or bodies:\n%s", logs)
		}
	})

	t.Run("level 2 logs redacted headers without bodies", func(t *testing.T) {
		logs := runAt(t, Config{Verbosity: 2})
		if !strings.Contains(logs, "req_headers=") || !strings.Contains(logs, "resp_headers=") {
			t.Fatalf("expected headers at level 2:\n%s", logs)
		}
		if !strings.Contains(logs, "nonce-ok") {
			t.Fatalf("expected non-secret DPoP-Nonce header preserved:\n%s", logs)
		}
		if strings.Contains(logs, "req_body=") || strings.Contains(logs, "resp_body=") {
			t.Fatalf("level 2 should not log bodies:\n%s", logs)
		}
	})

	t.Run("level 3 logs redacted request and response bodies", func(t *testing.T) {
		logs := runAt(t, Config{Verbosity: 3})
		if !strings.Contains(logs, "level=TRACE") {
			t.Fatalf("expected TRACE level at verbosity 3:\n%s", logs)
		}
		if !strings.Contains(logs, "req_body=") || !strings.Contains(logs, "resp_body=") {
			t.Fatalf("expected request and response bodies at level 3:\n%s", logs)
		}
		if !strings.Contains(logs, "alice") || !strings.Contains(logs, Redacted) {
			t.Fatalf("expected benign fields and redaction markers in body preview:\n%s", logs)
		}
	})
}

func TestLoggingTransportSkipsBinaryAndPreservesLargeResponses(t *testing.T) {
	largeJSON := `{"padding":"` + strings.Repeat("x", traceBodyPreviewLimit+512) + `","tail":"end-marker"}`
	binaryPayload := []byte{0x1f, 0x8b, 0x08, 0x00, 0xde, 0xad, 0xbe, 0xef}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/binary":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(binaryPayload)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(largeJSON))
		}
	}))
	defer server.Close()

	var buf bytes.Buffer
	loggers, err := New(&buf, Config{Verbosity: 3})
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{
		Transport: &LoggingTransport{
			Base:   server.Client().Transport,
			Logger: loggers.HTTP,
		},
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/large", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != largeJSON {
		t.Fatalf("large response body corrupted: len=%d, want %d", len(body), len(largeJSON))
	}
	if !strings.Contains(buf.String(), "resp_body_truncated=true") {
		t.Fatalf("expected resp_body_truncated=true in logs:\n%s", buf.String())
	}

	buf.Reset()
	req, err = http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/binary", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	gotBin, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotBin, binaryPayload) {
		t.Fatalf("binary response body corrupted")
	}
	if strings.Contains(buf.String(), "resp_body=") {
		t.Fatalf("binary response should not log resp_body:\n%s", buf.String())
	}
}

func TestLoggingTransportDoesNotStallFlushedStreamingResponse(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("ResponseWriter does not implement http.Flusher")
			return
		}
		_, _ = io.WriteString(w, "chunk-1\n")
		flusher.Flush()
		<-release
		_, _ = io.WriteString(w, "chunk-2\n")
	}))
	defer server.Close()

	var buf bytes.Buffer
	loggers, err := New(&buf, Config{Verbosity: 3})
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{
		Transport: &LoggingTransport{
			Base:   server.Client().Transport,
			Logger: loggers.HTTP,
		},
	}

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/stream", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := client.Do(req)
	if err != nil {
		close(release)
		t.Fatalf("client.Do() stalled or failed on streaming response: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	chunk := make([]byte, len("chunk-1\n"))
	if _, err = io.ReadFull(resp.Body, chunk); err != nil {
		close(release)
		t.Fatalf("read first flushed chunk: %v", err)
	}
	if string(chunk) != "chunk-1\n" {
		close(release)
		t.Fatalf("first chunk = %q, want chunk-1\\n", string(chunk))
	}

	close(release)
	rest, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read rest of stream: %v", err)
	}
	if string(rest) != "chunk-2\n" {
		t.Fatalf("rest = %q, want chunk-2\\n", string(rest))
	}
	if !strings.Contains(buf.String(), "chunk-1") || !strings.Contains(buf.String(), "chunk-2") {
		t.Fatalf("expected streamed body logged on completion, got:\n%s", buf.String())
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type partialErrorReader struct {
	data     []byte
	readErr  error
	closeErr error
	readOnce bool
}

func (r *partialErrorReader) Read(p []byte) (int, error) {
	if r.readOnce {
		return 0, r.readErr
	}
	r.readOnce = true
	n := copy(p, r.data)
	return n, r.readErr
}

func (r *partialErrorReader) Close() error {
	return r.closeErr
}

func TestLoggingTransportPreservesReadAndCloseErrorsAndSkipsNonReplayableRequestBody(t *testing.T) {
	errReadBoom := errors.New("stream reset mid-body")
	errCloseBoom := errors.New("close failed")
	partialSecret := "partial-secret-val"

	var serverSawReqBody string
	base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		serverSawReqBody = string(raw)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: &partialErrorReader{
				data:     []byte(`{"password":"` + partialSecret),
				readErr:  errReadBoom,
				closeErr: errCloseBoom,
			},
			Request: req,
		}, nil
	})

	var buf bytes.Buffer
	loggers, err := New(&buf, Config{Verbosity: 3})
	if err != nil {
		t.Fatal(err)
	}
	transport := &LoggingTransport{Base: base, Logger: loggers.HTTP}

	// Non-replayable reader (io.NopCloser around a custom io.Reader has GetBody == nil).
	pr, pw := io.Pipe()
	go func() {
		_, _ = io.WriteString(pw, `{"ok":true}`)
		_ = pw.Close()
	}()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://api.example/xrpc/test", pr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip() error = %v", err)
	}
	if serverSawReqBody != `{"ok":true}` {
		t.Fatalf("non-replayable request body was altered or consumed: %q", serverSawReqBody)
	}

	got := make([]byte, 64)
	n, readErr := resp.Body.Read(got)
	if !errors.Is(readErr, errReadBoom) {
		t.Fatalf("Read() err = %v, want %v", readErr, errReadBoom)
	}
	if string(got[:n]) != `{"password":"`+partialSecret {
		t.Fatalf("Read() bytes = %q, want partial payload", string(got[:n]))
	}
	if closeErr := resp.Body.Close(); !errors.Is(closeErr, errCloseBoom) {
		t.Fatalf("Close() err = %v, want %v", closeErr, errCloseBoom)
	}

	logs := buf.String()
	if strings.Contains(logs, partialSecret) {
		t.Fatalf("logs leaked partial secret from failing response body:\n%s", logs)
	}
	if !strings.Contains(logs, "non-replayable") {
		t.Fatalf("expected non-replayable omission note in request log:\n%s", logs)
	}
}

func TestLoggingTransportSuppressesAddSecretBodiesAndErrorEchoes(t *testing.T) {
	const syntheticMarker = "synth-addsecret-marker-9f8e7d"

	cases := []struct {
		name         string
		status       int
		contentType  string
		responseBody string
	}{
		{
			name:         "success response",
			status:       http.StatusOK,
			contentType:  "application/json",
			responseBody: `{"ok":true}`,
		},
		{
			name:         "json error echoing secret value",
			status:       http.StatusBadRequest,
			contentType:  "application/json",
			responseBody: `{"error":"InvalidRequest","message":"rejected value ` + syntheticMarker + `"}`,
		},
		{
			name:         "plain text error echoing secret value",
			status:       http.StatusInternalServerError,
			contentType:  "text/plain",
			responseBody: "spindle failed for value=" + syntheticMarker,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var receivedBody string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read request body: %v", err)
				}
				receivedBody = string(raw)
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.responseBody)
			}))
			defer server.Close()

			var logBuf bytes.Buffer
			loggers, err := New(&logBuf, Config{Verbosity: 3})
			if err != nil {
				t.Fatalf("New() error = %v", err)
			}
			client := &http.Client{
				Transport: &LoggingTransport{Base: server.Client().Transport, Logger: loggers.HTTP},
			}

			payload := `{"repo":"did:plc:repo1","key":"DEPLOY_TOKEN","value":"` + syntheticMarker + `"}`
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/xrpc/org.tangled.secret.addSecret", strings.NewReader(payload))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")

			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("Do() error = %v", err)
			}
			gotResp, readErr := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if readErr != nil {
				t.Fatalf("ReadAll() error = %v", readErr)
			}
			if receivedBody != payload {
				t.Fatalf("server received %q, want %q", receivedBody, payload)
			}
			if string(gotResp) != tc.responseBody {
				t.Fatalf("caller received %q, want %q", string(gotResp), tc.responseBody)
			}

			logs := logBuf.String()
			if strings.Contains(logs, syntheticMarker) {
				t.Fatalf("trace logs leaked addSecret value:\n%s", logs)
			}
			if !strings.Contains(logs, "[omitted: sensitive endpoint]") {
				t.Fatalf("expected sensitive endpoint omission marker in trace logs:\n%s", logs)
			}
		})
	}
}

func TestLoggingTransportUnwrap(t *testing.T) {
	inner := &http.Transport{}
	rt := &LoggingTransport{Base: inner}
	if rt.Unwrap() != inner {
		t.Fatal("Unwrap() did not return inner transport")
	}
}
