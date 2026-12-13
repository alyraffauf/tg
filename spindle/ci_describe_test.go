package spindle

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestQueryPipelinesWithOptionsSendsCommitsTriggersAndLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xrpc/org.tangled.ci.queryPipelines" {
			t.Errorf("path = %q", r.URL.Path)
		}
		q := r.URL.Query()
		if q.Get("repo") != "did:plc:repo" || q.Get("limit") != "10" || q.Get("cursor") != "cur1" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		if !slices.Equal(q["commits"], []string{"aaa", "bbb"}) {
			t.Errorf("commits = %v", q["commits"])
		}
		if !slices.Equal(q["triggers"], []string{"org.tangled.event.push"}) {
			t.Errorf("triggers = %v", q["triggers"])
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"pipelines":[{"id":"p1","commit":"aaa","workflows":[]}],"total":1}`)
	}))
	defer server.Close()

	client, err := New(server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	out, err := client.QueryPipelinesWithOptions(context.Background(), QueryPipelinesInput{
		Repo:     "did:plc:repo",
		Cursor:   "cur1",
		Limit:    10,
		Commits:  []string{"aaa", "bbb"},
		Triggers: []string{"org.tangled.event.push"},
	})
	if err != nil {
		t.Fatalf("QueryPipelinesWithOptions() error = %v", err)
	}
	if len(out.Pipelines) != 1 || out.Pipelines[0].ID != "p1" {
		t.Fatalf("output = %+v", out)
	}
}

func TestDescribeSpindleParsesMetadataAndValidatesDID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xrpc/org.tangled.spindle.describeSpindle" {
			t.Errorf("path = %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"did":"did:web:spindle.example","version":"1.2.3","capabilities":["tangled1.0"],"contact":{"email":"ops@example.com"},"links":{"privacyPolicy":"https://example.com/privacy","termsOfService":"https://example.com/tos"}}`)
	}))
	defer server.Close()

	client, err := New(server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	desc, err := client.DescribeSpindle(context.Background())
	if err != nil {
		t.Fatalf("DescribeSpindle() error = %v", err)
	}
	if desc.DID != "did:web:spindle.example" || desc.Version != "1.2.3" || !slices.Equal(desc.Capabilities, []string{"tangled1.0"}) {
		t.Fatalf("desc = %+v", desc)
	}
	if desc.Contact == nil || desc.Contact.Email != "ops@example.com" {
		t.Fatalf("contact = %+v", desc.Contact)
	}
	if desc.Links == nil || desc.Links.PrivacyPolicy != "https://example.com/privacy" || desc.Links.TermsOfService != "https://example.com/tos" {
		t.Fatalf("links = %+v", desc.Links)
	}
}

func TestSpindleHealthFallsBackFromXRPCHealthToRootHealth(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/xrpc/_health" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"status":"ok"}`)
	}))
	defer server.Close()

	client, err := New(server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	health, err := client.Health(context.Background())
	if err != nil {
		t.Fatalf("Health() error = %v", err)
	}
	if !slices.Equal(paths, []string{"/xrpc/_health", "/_health"}) {
		t.Fatalf("paths = %v", paths)
	}
	if health.Status != http.StatusOK || string(health.Body) != `{"status":"ok"}` {
		t.Fatalf("health = %+v", health)
	}
}

func TestSpindleHealthDoesNotMask503BehindLegacyRoute(t *testing.T) {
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

	client, err := New(server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Health(context.Background()); err == nil {
		t.Fatal("Health() succeeded, want 503 error")
	}
	if !slices.Equal(paths, []string{"/xrpc/_health"}) {
		t.Fatalf("paths = %v, want only /xrpc/_health", paths)
	}
}
