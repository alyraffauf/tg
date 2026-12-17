package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gorilla/websocket"

	"github.com/alyraffauf/tg/internal/app"
)

type failingStreamWriter struct{}

func (failingStreamWriter) Write([]byte) (int, error) {
	return 0, errors.New("disk full")
}

func TestRenderStreamEventHumanAndMarkdown(t *testing.T) {
	active := true
	events := []app.StreamEvent{
		{
			Cursor:     100,
			Time:       "bad-ts\x1b[31m",
			DID:        "did:plc:repo",
			Kind:       "commit",
			Operation:  "create",
			Collection: "org.tangled.feed.comment",
			RKey:       "3m7k",
			URI:        "at://did:plc:repo/org.tangled.feed.comment/3m7k",
			CID:        "bafycid",
		},
		{
			Cursor: 101,
			Time:   "2026-10-01T00:00:00Z",
			DID:    "did:plc:alice",
			Kind:   "identity",
			Handle: "alice.test",
		},
		{
			Cursor: 102,
			Time:   "2026-10-01T00:00:01Z",
			DID:    "did:plc:alice",
			Kind:   "account",
			Active: &active,
			Status: "active",
		},
	}

	var term bytes.Buffer
	var md bytes.Buffer
	for _, ev := range events {
		if err := renderStreamEvent(&term, ev); err != nil {
			t.Fatal(err)
		}
		if err := renderStreamEventMarkdown(&md, ev); err != nil {
			t.Fatal(err)
		}
	}
	if err := renderStreamEvent(failingStreamWriter{}, events[0]); err == nil {
		t.Fatal("renderStreamEvent ignored write error")
	}
	if strings.Contains(term.String(), "\x1b") {
		t.Fatalf("terminal stream output retained escape sequence: %q", term.String())
	}
	if !strings.Contains(term.String(), "commit/create") || !strings.Contains(term.String(), "alice.test") || !strings.Contains(term.String(), "active=true") {
		t.Fatalf("terminal output = %s", term.String())
	}
	if !strings.Contains(md.String(), "`commit/create`") || !strings.Contains(md.String(), "handle=alice.test") {
		t.Fatalf("markdown output = %s", md.String())
	}
}

func TestExitCode(t *testing.T) {
	if got := ExitCode(nil); got != 0 {
		t.Fatalf("ExitCode(nil) = %d, want 0", got)
	}
	if got := ExitCode(errors.New("boom")); got != 1 {
		t.Fatalf("ExitCode(generic) = %d, want 1", got)
	}
	if got := ExitCode(fmt.Errorf("%w after 5s", app.ErrStreamTimeout)); got != 8 {
		t.Fatalf("ExitCode(ErrStreamTimeout) = %d, want 8", got)
	}
}

func TestStreamCommandPrettyJSONAndShorthands(t *testing.T) {
	const frame = `{"did":"did:plc:ewvi7nxzyoun6zhxrhs64oiz","time_us":1760000000000000,"kind":"commit","commit":{"operation":"create","collection":"org.tangled.feed.comment","rkey":"3k2a","cid":"bafyreihdwdcefgh4dqkjv67uzcmw7ojee6xedzdetojuzjevtenxquvyku","record":{"body":{"text":"hi"}}}}`
	upgrader := websocket.Upgrader{}
	var mu sync.Mutex
	var gotCollections []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotCollections = append([]string(nil), r.URL.Query()["wantedCollections"]...)
		mu.Unlock()
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.WriteMessage(websocket.TextMessage, []byte(frame))
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")

	// --pretty implies indented JSON even without --json and expands comma-separated + repeated shorthands.
	var stdout, stderr bytes.Buffer
	err := ExecuteWith([]string{
		"--jetstream", wsURL,
		"stream",
		"--collection", "refs,comment",
		"--collection", "artifact",
		"--limit", "1",
		"--pretty",
	}, nil, &stdout, &stderr)
	if err != nil {
		t.Fatalf("ExecuteWith(--pretty) error = %v stderr = %q", err, stderr.String())
	}
	mu.Lock()
	wantCollections := []string{"org.tangled.git.refs", "org.tangled.feed.comment", "org.tangled.repo.artifact"}
	if !slices.Equal(gotCollections, wantCollections) {
		mu.Unlock()
		t.Fatalf("wantedCollections = %v, want %v", gotCollections, wantCollections)
	}
	mu.Unlock()
	if !strings.Contains(stdout.String(), "\n  \"cursor\":") {
		t.Fatalf("expected pretty-printed JSON, got:\n%s", stdout.String())
	}
	var decoded app.StreamEvent
	if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
		t.Fatalf("pretty output is not valid JSON: %v\n%s", err, stdout.String())
	}
	if decoded.Collection != "org.tangled.feed.comment" || decoded.RKey != "3k2a" {
		t.Fatalf("decoded = %+v", decoded)
	}

	// --json without --pretty stays compact NDJSON (single line).
	stdout.Reset()
	stderr.Reset()
	if err := ExecuteWith([]string{
		"--jetstream", wsURL,
		"--json",
		"stream",
		"--collection", "comment",
		"--limit", "1",
	}, nil, &stdout, &stderr); err != nil {
		t.Fatalf("ExecuteWith(--json) error = %v stderr = %q", err, stderr.String())
	}
	lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("compact --json emitted %d lines, want 1:\n%s", len(lines), stdout.String())
	}
}

func TestStreamCommandTimeoutNoReconnectAndValidation(t *testing.T) {
	t.Run("timeout exits with status 8", func(t *testing.T) {
		upgrader := websocket.Upgrader{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			for {
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
			}
		}))
		defer server.Close()
		wsURL := "ws" + strings.TrimPrefix(server.URL, "http")

		var stdout, stderr bytes.Buffer
		err := ExecuteWith([]string{"--jetstream", wsURL, "stream", "--timeout", "30ms"}, nil, &stdout, &stderr)
		if !errors.Is(err, app.ErrStreamTimeout) {
			t.Fatalf("error = %v, want ErrStreamTimeout (stderr=%q)", err, stderr.String())
		}
		if code := ExitCode(err); code != 8 {
			t.Fatalf("ExitCode = %d, want 8", code)
		}
		if !strings.Contains(stderr.String(), "stream timed out") {
			t.Fatalf("stderr = %q, want timeout diagnostic", stderr.String())
		}
	})

	t.Run("stalled handshake timeout exits with status 8", func(t *testing.T) {
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}))
		defer func() {
			close(release)
			server.Close()
		}()
		wsURL := "ws" + strings.TrimPrefix(server.URL, "http")

		var stdout, stderr bytes.Buffer
		err := ExecuteWith([]string{"--jetstream", wsURL, "stream", "--timeout", "40ms"}, nil, &stdout, &stderr)
		if !errors.Is(err, app.ErrStreamTimeout) {
			t.Fatalf("error = %v, want ErrStreamTimeout (stderr=%q)", err, stderr.String())
		}
		if code := ExitCode(err); code != 8 {
			t.Fatalf("ExitCode = %d, want 8", code)
		}
	})

	t.Run("no-reconnect stops after first server close", func(t *testing.T) {
		upgrader := websocket.Upgrader{}
		var attempts atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts.Add(1)
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"did":"did:plc:ewvi7nxzyoun6zhxrhs64oiz","time_us":1000,"kind":"identity","identity":{"handle":"alice.test"}}`))
			_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseGoingAway, "bye"))
		}))
		defer server.Close()
		wsURL := "ws" + strings.TrimPrefix(server.URL, "http")

		var stdout, stderr bytes.Buffer
		err := ExecuteWith([]string{"--jetstream", wsURL, "--json", "stream", "--no-reconnect"}, nil, &stdout, &stderr)
		if err == nil {
			t.Fatal("expected disconnect error with --no-reconnect")
		}
		if code := ExitCode(err); code != 1 {
			t.Fatalf("ExitCode = %d, want 1", code)
		}
		if attempts.Load() != 1 {
			t.Fatalf("attempts = %d, want 1", attempts.Load())
		}
		if !strings.Contains(stdout.String(), `"alice.test"`) {
			t.Fatalf("stdout = %q, want streamed event before close", stdout.String())
		}
	})

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "pretty conflicts with markdown", args: []string{"--markdown", "stream", "--pretty"}, want: "--pretty and --markdown"},
		{name: "zero timeout rejected", args: []string{"stream", "--timeout", "0s"}, want: "--timeout must be greater than zero"},
		{name: "negative timeout rejected", args: []string{"stream", "--timeout", "-1s"}, want: "--timeout must be greater than zero"},
		{name: "unknown collection shorthand rejected", args: []string{"stream", "--collection", "nope"}, want: "invalid collection filter"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			err := ExecuteWith(tc.args, nil, &stdout, &stderr)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want substring %q (stderr=%q)", err, tc.want, stderr.String())
			}
		})
	}
}

func TestCompleteStreamCollections(t *testing.T) {
	all := completeStreamCollections("")
	if len(all) != 6 {
		t.Fatalf("len(all) = %d (%v), want 6", len(all), all)
	}
	re := completeStreamCollections("re")
	wantRe := []string{"refs\torg.tangled.git.refs", "reaction\torg.tangled.feed.reaction"}
	if !slices.Equal(re, wantRe) {
		t.Fatalf("complete(re) = %v, want %v", re, wantRe)
	}
	comma := completeStreamCollections("refs,re")
	wantComma := []string{"refs,reaction\torg.tangled.feed.reaction"}
	if !slices.Equal(comma, wantComma) {
		t.Fatalf("complete(refs,re) = %v, want %v", comma, wantComma)
	}
}
