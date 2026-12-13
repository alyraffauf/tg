package knot

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
)

func TestKnotHealthAndMembers(t *testing.T) {
	var healthPaths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/xrpc/_health":
			healthPaths = append(healthPaths, r.URL.Path)
			_, _ = fmt.Fprint(w, `{"status":"ok"}`)
		case "/xrpc/com.atproto.repo.listRecords":
			if r.URL.Query().Get("collection") != MemberCollection {
				t.Errorf("collection = %q", r.URL.Query().Get("collection"))
			}
			if r.URL.Query().Get("cursor") == "" {
				_, _ = fmt.Fprint(w, `{"records":[{"uri":"at://did:web:knot.example/org.tangled.knot.member/did:plc:ewvi7nxzyoun6zhxrhs64oiz","value":{"createdAt":"2026-10-01T00:00:00Z"}}],"cursor":"p2"}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"records":[{"uri":"at://did:web:knot.example/org.tangled.knot.member/did:plc:g5uweck3xar3m745g43giuhr","value":{"createdAt":"2026-10-02T00:00:00Z"}}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := &Client{APIClient: &atclient.APIClient{Client: server.Client(), Host: server.URL}}
	health, err := client.Health(context.Background())
	if err != nil {
		t.Fatalf("Health() error = %v", err)
	}
	if health.Status != http.StatusOK || !slices.Equal(healthPaths, []string{"/xrpc/_health"}) {
		t.Fatalf("health=%+v paths=%v", health, healthPaths)
	}

	page1, err := client.ListMembers(context.Background(), "did:web:knot.example", 50, "")
	if err != nil {
		t.Fatalf("ListMembers(page1) error = %v", err)
	}
	if len(page1.Members) != 1 || page1.Members[0].DID != "did:plc:ewvi7nxzyoun6zhxrhs64oiz" || page1.Cursor != "p2" {
		t.Fatalf("page1 = %+v", page1)
	}
	page2, err := client.ListMembers(context.Background(), "did:web:knot.example", 50, page1.Cursor)
	if err != nil {
		t.Fatalf("ListMembers(page2) error = %v", err)
	}
	if len(page2.Members) != 1 || page2.Members[0].DID != "did:plc:g5uweck3xar3m745g43giuhr" || page2.Cursor != "" {
		t.Fatalf("page2 = %+v", page2)
	}
}

func TestKnotHealthDoesNotMask503(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/xrpc/_health" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := &Client{APIClient: &atclient.APIClient{Client: server.Client(), Host: server.URL}}
	if _, err := client.Health(context.Background()); err == nil {
		t.Fatal("Health() succeeded, want 503 error")
	}
	if !slices.Equal(paths, []string{"/xrpc/_health"}) {
		t.Fatalf("paths = %v, want only /xrpc/_health", paths)
	}
}
