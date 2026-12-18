package tangled

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestValidateAndBuildJetstreamURL(t *testing.T) {
	got, err := BuildJetstreamURL("wss://index.tangled.network", JetstreamOptions{
		Collections: []string{IssueCollection, IssueCollection, "org.tangled.*"},
		DIDs:        []string{"did:plc:ewvi7nxzyoun6zhxrhs64oiz", "did:plc:ewvi7nxzyoun6zhxrhs64oiz"},
		Cursor:      1700000000123456,
	})
	if err != nil {
		t.Fatalf("BuildJetstreamURL() error = %v", err)
	}
	parsed, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme != "wss" || parsed.Host != "index.tangled.network" || parsed.Path != "/subscribe" {
		t.Fatalf("parsed URL = %s", got)
	}
	query := parsed.Query()
	if len(query["wantedCollections"]) != 2 || query.Get("cursor") != "1700000000123456" || len(query["wantedDids"]) != 1 {
		t.Fatalf("query = %v", query)
	}

	for _, bad := range []string{
		"https://index.tangled.network",
		"wss://index.tangled.network/other",
		"wss://user:pass@index.tangled.network",
		"wss://index.tangled.network/subscribe?cursor=1",
		"wss://index.tangled.network#frag",
		"wss://",
	} {
		if _, err := ValidateJetstreamURL(bad); err == nil {
			t.Errorf("ValidateJetstreamURL(%q) succeeded, want error", bad)
		}
	}
	if _, err := BuildJetstreamURL(DefaultJetstream, JetstreamOptions{Collections: []string{"bad collection"}}); err == nil {
		t.Fatal("accepted invalid collection")
	}
	if _, err := BuildJetstreamURL(DefaultJetstream, JetstreamOptions{DIDs: []string{"not-a-did"}}); err == nil {
		t.Fatal("accepted invalid DID")
	}
	if _, err := BuildJetstreamURL(DefaultJetstream, JetstreamOptions{Cursor: -1}); err == nil {
		t.Fatal("accepted negative cursor")
	}
}

func TestJetstreamSubscribeStreamsAndReconnectsWithCursor(t *testing.T) {
	upgrader := websocket.Upgrader{}
	var attempts atomic.Int32
	var mu sync.Mutex
	var seenCursors []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenCursors = append(seenCursors, r.URL.Query().Get("cursor"))
		mu.Unlock()
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()

		attempt := attempts.Add(1)
		if attempt == 1 {
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`not-json`))
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"did":"did:plc:ewvi7nxzyoun6zhxrhs64oiz","time_us":1000,"kind":"commit","commit":{"operation":"create","collection":"org.tangled.feed.comment","rkey":"3k2a","cid":"bafyreihdwdcefgh4dqkjv67uzcmw7ojee6xedzdetojuzjevtenxquvyku","record":{"body":{"text":"first"}}}}`))
			_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseGoingAway, "restarting"))
			return
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"did":"did:plc:ewvi7nxzyoun6zhxrhs64oiz","time_us":2000,"kind":"commit","commit":{"operation":"delete","collection":"org.tangled.feed.comment","rkey":"3k2a"}}`))
		// The client closes the connection when the callback requests a stop.
		_, _, _ = conn.ReadMessage()
	}))
	defer server.Close()

	client, err := NewJetstreamClient("ws" + strings.TrimPrefix(server.URL, "http"))
	if err != nil {
		t.Fatal(err)
	}
	client.Backoffs = []time.Duration{time.Millisecond}

	var connected atomic.Int32
	var events []JetstreamEvent
	err = client.Subscribe(context.Background(), JetstreamOptions{
		Collections: TicketStreamCollections,
		Cursor:      500,
		OnConnect:   func() { connected.Add(1) },
	}, func(event JetstreamEvent) error {
		events = append(events, event)
		if len(events) == 2 {
			return ErrJetstreamStop
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	if len(events) != 2 || events[0].Commit.Operation != "create" || events[1].Commit.Operation != "delete" {
		t.Fatalf("events = %+v", events)
	}
	if events[0].URI() != "at://did:plc:ewvi7nxzyoun6zhxrhs64oiz/org.tangled.feed.comment/3k2a" {
		t.Fatalf("URI = %q", events[0].URI())
	}
	if connected.Load() != 2 {
		t.Fatalf("connected = %d, want 2", connected.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seenCursors) != 2 || seenCursors[0] != "500" || seenCursors[1] != "1000" {
		t.Fatalf("seenCursors = %v", seenCursors)
	}
}

func TestJetstreamPermanentCloseAndHandshakeFailureDoNotRetry(t *testing.T) {
	t.Run("permanent close", func(t *testing.T) {
		upgrader := websocket.Upgrader{}
		var attempts atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts.Add(1)
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "denied"))
		}))
		defer server.Close()

		client, err := NewJetstreamClient("ws" + strings.TrimPrefix(server.URL, "http"))
		if err != nil {
			t.Fatal(err)
		}
		client.Backoffs = []time.Duration{time.Millisecond}
		if err := client.Subscribe(context.Background(), JetstreamOptions{}, func(JetstreamEvent) error { return nil }); err == nil {
			t.Fatal("expected error on policy violation close")
		}
		if attempts.Load() != 1 {
			t.Fatalf("attempts = %d, want 1", attempts.Load())
		}
	})

	t.Run("initial handshake failure", func(t *testing.T) {
		var attempts atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			attempts.Add(1)
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		}))
		defer server.Close()

		client, err := NewJetstreamClient("ws" + strings.TrimPrefix(server.URL, "http"))
		if err != nil {
			t.Fatal(err)
		}
		client.Backoffs = []time.Duration{time.Millisecond}
		if err := client.Subscribe(context.Background(), JetstreamOptions{}, func(JetstreamEvent) error { return nil }); err == nil {
			t.Fatal("expected error on 503 handshake")
		}
		if attempts.Load() != 1 {
			t.Fatalf("attempts = %d, want 1", attempts.Load())
		}
	})
}

func TestJetstreamRejectsImmediateDropLoop(t *testing.T) {
	upgrader := websocket.Upgrader{}
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		// Even delivering a valid frame on each short-lived connection must not
		// reset the retry budget and cause an unbounded reconnect loop.
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"did":"did:plc:ewvi7nxzyoun6zhxrhs64oiz","time_us":1000,"kind":"commit","commit":{"operation":"create","collection":"org.tangled.feed.comment","rkey":"3k2a","cid":"bafyreihdwdcefgh4dqkjv67uzcmw7ojee6xedzdetojuzjevtenxquvyku","record":{}}}`))
		_ = conn.Close()
	}))
	defer server.Close()

	client, err := NewJetstreamClient("ws" + strings.TrimPrefix(server.URL, "http"))
	if err != nil {
		t.Fatal(err)
	}
	client.Backoffs = []time.Duration{time.Millisecond}
	if err := client.Subscribe(context.Background(), JetstreamOptions{}, func(JetstreamEvent) error { return nil }); err == nil {
		t.Fatal("expected error after bounded retries")
	}
	if attempts.Load() != maxJetstreamRetries+1 {
		t.Fatalf("attempts = %d, want %d", attempts.Load(), maxJetstreamRetries+1)
	}
}

func TestJetstreamEventOccurredAt(t *testing.T) {
	ev := JetstreamEvent{TimeUS: 1_700_000_000_123_456}
	if got := ev.OccurredAt(); !strings.HasPrefix(got, "2023-11-14T22:13:20.123456Z") {
		t.Fatalf("OccurredAt = %q", got)
	}
	if got := (JetstreamEvent{}).OccurredAt(); got != "" {
		t.Fatalf("empty OccurredAt = %q", got)
	}
}

func TestJetstreamNoReconnectExitsOnClose(t *testing.T) {
	upgrader := websocket.Upgrader{}
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"did":"did:plc:ewvi7nxzyoun6zhxrhs64oiz","time_us":1000,"kind":"commit","commit":{"operation":"create","collection":"org.tangled.feed.comment","rkey":"3k2a","cid":"bafyreihdwdcefgh4dqkjv67uzcmw7ojee6xedzdetojuzjevtenxquvyku","record":{"body":{"text":"first"}}}}`))
		_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseGoingAway, "restarting"))
	}))
	defer server.Close()

	client, err := NewJetstreamClient("ws" + strings.TrimPrefix(server.URL, "http"))
	if err != nil {
		t.Fatal(err)
	}
	client.Backoffs = []time.Duration{time.Millisecond}

	var events []JetstreamEvent
	err = client.Subscribe(context.Background(), JetstreamOptions{NoReconnect: true}, func(event JetstreamEvent) error {
		events = append(events, event)
		return nil
	})
	if err == nil {
		t.Fatal("Subscribe(NoReconnect=true) succeeded on server close, want error")
	}
	if attempts.Load() != 1 {
		t.Fatalf("attempts = %d, want 1", attempts.Load())
	}
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
}

func TestJetstreamStalledHandshakeDistinguishesContextAndDialerTimeout(t *testing.T) {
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

	t.Run("context deadline returns context.DeadlineExceeded", func(t *testing.T) {
		client, err := NewJetstreamClient(wsURL)
		if err != nil {
			t.Fatal(err)
		}
		client.Dialer.HandshakeTimeout = 5 * time.Second

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		err = client.Subscribe(ctx, JetstreamOptions{}, func(JetstreamEvent) error { return nil })
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v, want context.DeadlineExceeded", err)
		}
	})

	t.Run("dialer handshake timeout does not wrap context.DeadlineExceeded", func(t *testing.T) {
		client, err := NewJetstreamClient(wsURL)
		if err != nil {
			t.Fatal(err)
		}
		client.Dialer.HandshakeTimeout = 30 * time.Millisecond

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err = client.Subscribe(ctx, JetstreamOptions{}, func(JetstreamEvent) error { return nil })
		if err == nil {
			t.Fatal("expected handshake timeout error")
		}
		if errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("dialer handshake timeout unexpectedly matched context.DeadlineExceeded: %v", err)
		}
	})
}

func TestJetstreamSubscribeStopsOnContextCancel(t *testing.T) {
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

	client, err := NewJetstreamClient("ws" + strings.TrimPrefix(server.URL, "http"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	err = client.Subscribe(ctx, JetstreamOptions{}, func(JetstreamEvent) error { return nil })
	if err == nil {
		t.Fatal("expected context deadline error")
	}
}
