package spindle

import (
	"bytes"
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func cborString(s string) []byte {
	l := len(s)
	switch {
	case l < 24:
		return append([]byte{0x60 | byte(l)}, s...)
	case l <= math.MaxUint8:
		return append([]byte{0x78, byte(l)}, s...)
	case l <= math.MaxUint16:
		u := uint16(l)
		return append([]byte{0x79, byte(u >> 8), byte(u & 0xff)}, s...)
	default:
		panic("cborString test helper length exceeds uint16")
	}
}

func cborInt(n int) []byte {
	if n >= 0 {
		if n < 24 {
			return []byte{byte(n)}
		}
		if n <= math.MaxUint8 {
			return []byte{0x18, byte(n)}
		}
		panic("cborInt test helper value exceeds uint8")
	}
	v := -n - 1
	if v < 24 {
		return []byte{0x20 | byte(v)}
	}
	if v <= math.MaxUint8 {
		return []byte{0x38, byte(v)}
	}
	panic("cborInt test helper negative magnitude exceeds uint8")
}

func cborMap(pairs ...[2][]byte) []byte {
	n := len(pairs)
	if n > 23 {
		panic("cborMap test helper supports at most 23 pairs")
	}
	var buf bytes.Buffer
	buf.WriteByte(0xa0 | byte(n))
	for _, p := range pairs {
		buf.Write(p[0])
		buf.Write(p[1])
	}
	return buf.Bytes()
}

func TestDecodeLogEventControl(t *testing.T) {
	header := cborMap(
		[2][]byte{cborString("t"), cborString("#control")},
		[2][]byte{cborString("op"), cborInt(1)},
	)
	body := cborMap(
		[2][]byte{cborString("kind"), cborString("system")},
		[2][]byte{cborString("step"), cborInt(-1)},
		[2][]byte{cborString("time"), cborString("2026-07-31T06:34:08+03:00")},
		[2][]byte{cborString("status"), cborString("end")},
		[2][]byte{cborString("outcome"), cborString("failed")},
		[2][]byte{cborString("content"), cborString("Pull image")},
		[2][]byte{cborString("workflow"), cborString("build.yml")},
	)
	event, ok, err := decodeLogEvent(append(header, body...))
	if err != nil {
		t.Fatalf("decodeLogEvent() error = %v", err)
	}
	if !ok || event.Type != "control" || event.Control == nil {
		t.Fatalf("decodeLogEvent() = %+v (ok=%v), want control event", event, ok)
	}
	if event.Control.Workflow != "build.yml" || event.Control.Step != -1 || event.Control.Outcome != "failed" {
		t.Fatalf("control = %+v", event.Control)
	}
	if event.Data != nil {
		t.Fatalf("unexpected data event")
	}
}

func TestDecodeLogEventData(t *testing.T) {
	header := cborMap(
		[2][]byte{cborString("t"), cborString("#data")},
		[2][]byte{cborString("op"), cborInt(1)},
	)
	body := cborMap(
		[2][]byte{cborString("step"), cborInt(0)},
		[2][]byte{cborString("time"), cborString("2026-07-31T06:34:10+03:00")},
		[2][]byte{cborString("stream"), cborString("stderr")},
		[2][]byte{cborString("content"), cborString("hint: Using 'master'")},
		[2][]byte{cborString("workflow"), cborString("build.yml")},
	)
	event, ok, err := decodeLogEvent(append(header, body...))
	if err != nil {
		t.Fatalf("decodeLogEvent() error = %v", err)
	}
	if !ok || event.Type != "data" || event.Data == nil {
		t.Fatalf("decodeLogEvent() = %+v (ok=%v), want data event", event, ok)
	}
	if event.Data.Stream != "stderr" || event.Data.Workflow != "build.yml" {
		t.Fatalf("data = %+v", event.Data)
	}
	if event.Control != nil {
		t.Fatalf("unexpected control event")
	}
}

func TestDecodeLogEventPreservesPositiveStep(t *testing.T) {
	header := cborMap([2][]byte{cborString("t"), cborString("#data")})
	body := cborMap([2][]byte{cborString("step"), cborInt(42)})
	event, ok, err := decodeLogEvent(append(header, body...))
	if err != nil {
		t.Fatalf("decodeLogEvent() error = %v", err)
	}
	if !ok || event.Data == nil || event.Data.Step != 42 {
		t.Fatalf("decodeLogEvent() = %+v (ok=%v)", event, ok)
	}
}

func TestDecodeLogEventRejectsIntegerOverflow(t *testing.T) {
	header := cborMap([2][]byte{cborString("t"), cborString("#data")})
	overflow := []byte{0x1b, 0x80, 0, 0, 0, 0, 0, 0, 0}
	body := cborMap([2][]byte{cborString("step"), overflow})
	if _, _, err := decodeLogEvent(append(header, body...)); err == nil {
		t.Fatal("decodeLogEvent() accepted an overflowing integer")
	}
}

func TestDecodeCBORLimits(t *testing.T) {
	if _, err := decodeCBORMap(bytes.NewReader([]byte{0xb9, 0x01, 0x01})); err == nil {
		t.Fatal("decodeCBORMap() accepted 257 entries")
	}
	tooLongString := []byte{0x7a, 0x00, 0x10, 0x00, 0x01}
	if _, err := decodeCBORValue(bytes.NewReader(tooLongString)); err == nil {
		t.Fatal("decodeCBORValue() accepted a string over 1 MiB")
	}
}

func TestDecodeLogEventUnknownType(t *testing.T) {
	header := cborMap(
		[2][]byte{cborString("t"), cborString("#unknown")},
		[2][]byte{cborString("op"), cborInt(1)},
	)
	event, ok, err := decodeLogEvent(append(header, cborMap()...))
	if err != nil {
		t.Fatalf("decodeLogEvent() error = %v", err)
	}
	if ok {
		t.Fatalf("decodeLogEvent() = %+v, want skipped unknown type", event)
	}
}

func TestSubscribePipelineLogsStreamsEventsAndCloses(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/xrpc/"+nsidSubscribeLogs.String() {
			t.Fatalf("path = %q", request.URL.Path)
		}
		if request.URL.Query().Get("pipeline") != "3mrvk5dbnep22" {
			t.Fatalf("pipeline query = %q", request.URL.Query().Get("pipeline"))
		}
		if workflows := request.URL.Query()["workflows"]; len(workflows) != 2 || workflows[0] != "build.yml" || workflows[1] != "test.yml" {
			t.Fatalf("workflows query = %v", request.URL.Query()["workflows"])
		}
		conn, err := upgrader.Upgrade(writer, request, nil)
		if err != nil {
			t.Fatalf("upgrade: %v", err)
		}
		defer func() { _ = conn.Close() }()
		header := cborMap(
			[2][]byte{cborString("t"), cborString("#data")},
			[2][]byte{cborString("op"), cborInt(1)},
		)
		body := cborMap(
			[2][]byte{cborString("step"), cborInt(0)},
			[2][]byte{cborString("time"), cborString("2026-07-31T06:34:10+03:00")},
			[2][]byte{cborString("stream"), cborString("stdout")},
			[2][]byte{cborString("content"), cborString("building")},
			[2][]byte{cborString("workflow"), cborString("build.yml")},
		)
		if err := conn.WriteMessage(websocket.BinaryMessage, append(header, body...)); err != nil {
			t.Fatalf("write data frame: %v", err)
		}
		if err := conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second)); err != nil {
			t.Fatalf("write close frame: %v", err)
		}
	}))
	defer server.Close()

	client, err := New(server.URL, server.Client())
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	var events []PipelineLogEvent
	if err := client.SubscribePipelineLogs(context.Background(), "3mrvk5dbnep22", []string{"build.yml", "test.yml"}, func(event PipelineLogEvent) error {
		events = append(events, event)
		return nil
	}); err != nil {
		t.Fatalf("SubscribePipelineLogs() error = %v", err)
	}
	if len(events) != 1 || events[0].Data == nil || events[0].Data.Content != "building" {
		t.Fatalf("events = %+v", events)
	}
}

func TestSubscribePipelineLogsHonorsCancellation(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	upgraded := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		conn, err := upgrader.Upgrade(writer, request, nil)
		if err != nil {
			t.Fatalf("upgrade: %v", err)
		}
		defer func() { _ = conn.Close() }()
		close(upgraded)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer server.Close()

	client, err := New(server.URL, server.Client())
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- client.SubscribePipelineLogs(ctx, "3mrvk5dbnep22", nil, func(PipelineLogEvent) error { return nil })
	}()
	<-upgraded
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("SubscribePipelineLogs() error = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SubscribePipelineLogs() did not return after cancellation")
	}
}

func TestSubscribePipelineLogsRejectsUnconfirmedCompletion(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		// Upstream currently closes this way even after delivering the archived logs.
		// A truncated stream has the same close code and must remain an error.
		defer func() { _ = conn.Close() }()
		frame := append(cborMap([2][]byte{cborString("t"), cborString("#data")}), cborMap([2][]byte{cborString("content"), cborString("partial")})...)
		if err := conn.WriteMessage(websocket.BinaryMessage, frame); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	client, err := New(server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	var received int
	err = client.SubscribePipelineLogs(context.Background(), "pipeline", nil, func(PipelineLogEvent) error { received++; return nil })
	if err == nil || received != 1 {
		t.Fatalf("received=%d err=%v", received, err)
	}
}

func TestSubscribePipelineLogsLiveReconnectsAndDeduplicatesPerWorkflow(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	dataFrame := func(workflow, content string) []byte {
		return append(
			cborMap([2][]byte{cborString("t"), cborString("#data")}),
			cborMap(
				[2][]byte{cborString("workflow"), cborString(workflow)},
				[2][]byte{cborString("content"), cborString(content)},
			)...,
		)
	}
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempt := attempts.Add(1)
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.Close() }()
		if attempt == 1 {
			_ = conn.WriteMessage(websocket.BinaryMessage, dataFrame("build.yml", "line 1"))
			_ = conn.WriteMessage(websocket.BinaryMessage, dataFrame("test.yml", "t1"))
			// Drop abruptly without a normal close frame.
			return
		}
		// Replay in a different interleave order, plus new lines, then close cleanly.
		_ = conn.WriteMessage(websocket.BinaryMessage, dataFrame("test.yml", "t1"))
		_ = conn.WriteMessage(websocket.BinaryMessage, dataFrame("build.yml", "line 1"))
		_ = conn.WriteMessage(websocket.BinaryMessage, dataFrame("build.yml", "line 2"))
		_ = conn.WriteMessage(websocket.BinaryMessage, dataFrame("test.yml", "t2"))
		_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "done"))
	}))
	defer server.Close()

	client, err := New(server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	err = client.SubscribePipelineLogsWithOptions(context.Background(), "pipeline", SubscribeLogsOptions{
		Repo:        "did:plc:repo",
		Live:        true,
		RetryDelays: []time.Duration{time.Millisecond, time.Millisecond},
	}, func(event PipelineLogEvent) error {
		if event.Data != nil {
			got = append(got, event.Data.Workflow+":"+event.Data.Content)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("SubscribePipelineLogsWithOptions() error = %v", err)
	}
	want := []string{"build.yml:line 1", "test.yml:t1", "build.yml:line 2", "test.yml:t2"}
	if attempts.Load() != 2 || len(got) != len(want) {
		t.Fatalf("attempts=%d got=%v want=%v", attempts.Load(), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got[%d]=%q, want %q (all=%v)", i, got[i], want[i], got)
		}
	}
}

func TestSubscribePipelineLogsLiveReconnectsOnGoingAwayAndRefreshesToken(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	dataFrame := func(content string) []byte {
		return append(
			cborMap([2][]byte{cborString("t"), cborString("#data")}),
			cborMap(
				[2][]byte{cborString("workflow"), cborString("build.yml")},
				[2][]byte{cborString("content"), cborString(content)},
			)...,
		)
	}
	var attempts atomic.Int32
	var mu sync.Mutex
	var authHeaders []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempt := attempts.Add(1)
		mu.Lock()
		authHeaders = append(authHeaders, r.Header.Get("Authorization"))
		mu.Unlock()
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.Close() }()
		if attempt == 1 {
			_ = conn.WriteMessage(websocket.BinaryMessage, dataFrame("line 1"))
			_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseGoingAway, "restarting"))
			return
		}
		_ = conn.WriteMessage(websocket.BinaryMessage, dataFrame("line 1"))
		_ = conn.WriteMessage(websocket.BinaryMessage, dataFrame("line 2"))
		_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "done"))
	}))
	defer server.Close()

	client, err := New(server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	var tokenSeq atomic.Int32
	var got []string
	err = client.SubscribePipelineLogsWithOptions(context.Background(), "pipeline", SubscribeLogsOptions{
		Repo:        "did:plc:repo",
		Live:        true,
		RetryDelays: []time.Duration{time.Millisecond, time.Millisecond},
		TokenForAttempt: func(context.Context) (string, error) {
			if tokenSeq.Add(1) == 1 {
				return "tok-1", nil
			}
			return "tok-2", nil
		},
	}, func(event PipelineLogEvent) error {
		if event.Data != nil {
			got = append(got, event.Data.Content)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("SubscribePipelineLogsWithOptions() error = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if attempts.Load() != 2 || len(authHeaders) != 2 || authHeaders[0] != "Bearer tok-1" || authHeaders[1] != "Bearer tok-2" {
		t.Fatalf("attempts=%d authHeaders=%v", attempts.Load(), authHeaders)
	}
	if len(got) != 2 || got[0] != "line 1" || got[1] != "line 2" {
		t.Fatalf("got=%v", got)
	}
}

func TestSubscribePipelineLogsDoesNotRetryHTTP404(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	client, err := New(server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	err = client.SubscribePipelineLogsWithOptions(context.Background(), "missing", SubscribeLogsOptions{
		Repo:        "did:plc:repo",
		Live:        true,
		RetryDelays: []time.Duration{time.Millisecond, time.Millisecond},
	}, func(PipelineLogEvent) error { return nil })
	if err == nil || attempts.Load() != 1 {
		t.Fatalf("attempts=%d err=%v, want 1 attempt with error", attempts.Load(), err)
	}
}
