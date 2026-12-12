package spindle

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
)

func TestDeclareRepoSendsAuthAndBody(t *testing.T) {
	var gotAuth string
	var gotBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xrpc/org.tangled.ci.declareRepo" || r.Method != http.MethodPost {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client, err := NewWithToken(server.URL, "svc-token", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	if err := client.DeclareRepo(context.Background(), "did:plc:priv"); err != nil {
		t.Fatalf("DeclareRepo() error = %v", err)
	}
	if gotAuth != "Bearer svc-token" {
		t.Fatalf("Authorization = %q, want Bearer svc-token", gotAuth)
	}
	if gotBody["repo"] != "did:plc:priv" {
		t.Fatalf("body = %#v", gotBody)
	}
}

func TestSubscribePipelineLogsSendsBearerAuth(t *testing.T) {
	upgrader := websocket.Upgrader{}
	var gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		header := cborMap([2][]byte{cborString("t"), cborString("#data")})
		body := cborMap(
			[2][]byte{cborString("step"), cborInt(0)},
			[2][]byte{cborString("content"), cborString("private log")},
		)
		_ = conn.WriteMessage(websocket.BinaryMessage, append(header, body...))
		_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
	}))
	defer server.Close()

	client, err := NewWithToken(server.URL, "repo-token", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	err = client.SubscribePipelineLogs(context.Background(), "pipe-1", nil, func(event PipelineLogEvent) error {
		if event.Data != nil {
			lines = append(lines, event.Data.Content)
		}
		return nil
	}, "did:plc:priv")
	if err != nil {
		t.Fatalf("SubscribePipelineLogs() error = %v", err)
	}
	if gotAuth != "Bearer repo-token" {
		t.Fatalf("websocket Authorization = %q, want Bearer repo-token", gotAuth)
	}
	if strings.Join(lines, ",") != "private log" {
		t.Fatalf("lines = %q", lines)
	}
}
