package knot

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/atdata"
	"github.com/ipfs/go-cid"
)

func TestDescribeKnotLegacyDetectionAndFailures(t *testing.T) {
	for _, test := range []struct {
		name       string
		status     int
		body       string
		wantLegacy bool
		wantError  bool
		wantCalls  int
	}{
		{"modern", 200, `{"did":"did:web:knot.example","capabilities":["knot-social-writes"]}`, false, false, 1},
		{"legacy", 404, `{"error":"XRPCNotSupported"}`, true, false, 2},
		{"unavailable", 503, `{"error":"Unavailable"}`, false, true, 1},
		{"unauthorized", 401, `{"error":"AuthRequired"}`, false, true, 1},
		{"malformed", 200, `{"did":"did:web:knot.example"}`, false, true, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Content-Type", "application/json")
				if calls == 2 {
					if r.URL.Path != "/xrpc/sh.tangled.knot.version" {
						t.Errorf("unexpected fallback %s", r.URL)
					}
					_, _ = fmt.Fprint(w, `{"capabilities":[]}`)
					return
				}
				w.WriteHeader(test.status)
				_, _ = fmt.Fprint(w, test.body)
			}))
			defer server.Close()
			client := &Client{APIClient: &atclient.APIClient{Host: server.URL, Client: server.Client()}}
			description, err := client.DescribeKnot(context.Background())
			if (err != nil) != test.wantError || calls != test.wantCalls {
				t.Fatalf("result=%+v err=%v calls=%d", description, err, calls)
			}
			if err == nil && description.Legacy != test.wantLegacy {
				t.Fatalf("description=%+v", description)
			}
		})
	}
}

func TestModernRepositoryCreateAndBranchContracts(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer token" {
			t.Errorf("missing service token")
		}
		var input map[string]any
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
		}
		switch r.URL.Path {
		case "/xrpc/org.tangled.repo.createRepo":
			if input["source"].(map[string]any)["did"] != "did:plc:source" {
				t.Errorf("input=%+v", input)
			}
			_, _ = fmt.Fprint(w, `{"did":"did:plc:repo"}`)
		case "/xrpc/org.tangled.git.setDefaultBranch":
			if input["branch"] != "main" || input["defaultBranch"] != nil {
				t.Errorf("input=%+v", input)
			}
			_, _ = fmt.Fprint(w, `{}`)
		default:
			t.Errorf("unexpected endpoint %s", r.URL)
			_, _ = fmt.Fprint(w, `{}`)
		}
	}))
	defer server.Close()
	client := NewWithClient("ignored", "token", server.Client())
	client.Host = server.URL
	did, err := client.CreateRepo(context.Background(), CreateRepoInput{Name: "Repo", Source: "did:plc:source"})
	if err != nil || did != "did:plc:repo" {
		t.Fatalf("did=%s err=%v", did, err)
	}
	if err := client.SetDefaultBranch(context.Background(), SetDefaultBranchInput{Repo: did, DefaultBranch: "main"}); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultBranchUsesRefsSnapshot(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("collection") != "org.tangled.git.refs" || r.URL.Query().Get("rkey") != "self" {
			t.Errorf("query=%s", r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"value": map[string]any{"defaultBranch": "main", "refs": map[string]string{"$bytes": base64.RawStdEncoding.EncodeToString([]byte(strings.Repeat("a", 40) + " refs/heads/other\n" + strings.Repeat("b", 64) + " refs/heads/main\n"))}}})
	}))
	defer server.Close()
	client := &Client{APIClient: &atclient.APIClient{Host: server.URL, Client: server.Client()}}
	branch, err := client.GetDefaultBranch(context.Background(), "did:plc:repo")
	if err != nil || branch.Name != "main" || branch.Hash != strings.Repeat("b", 64) {
		t.Fatalf("branch=%+v err=%v", branch, err)
	}
	refs, err := client.GetGitRefs(context.Background(), "did:plc:repo")
	if err != nil || refs.DefaultBranch != "main" {
		t.Fatalf("refs=%+v err=%v", refs, err)
	}
	otherHash, ok := refs.BranchHash("other")
	if !ok || otherHash != strings.Repeat("a", 40) {
		t.Fatalf("BranchHash(other) = (%q, %t)", otherHash, ok)
	}
	if _, ok := refs.BranchHash("missing"); ok {
		t.Fatal("BranchHash(missing) unexpectedly succeeded")
	}
}

func TestDefaultBranchRejectsMalformedSnapshots(t *testing.T) {
	for _, value := range []string{
		`{"defaultBranch":"main","refs":"plain-base64-is-not-lexicon-bytes"}`,
		`{"defaultBranch":"main"}`,
		`{"defaultBranch":"main","refs":{"$bytes":"!bad!"}}`,
		`{"refs":{"$bytes":""}}`,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"value":%s}`, value)
		}))
		client := &Client{APIClient: &atclient.APIClient{Host: server.URL, Client: server.Client()}}
		if _, err := client.GetDefaultBranch(context.Background(), "did:plc:repo"); err == nil {
			t.Errorf("accepted malformed snapshot=%s", value)
		}
		server.Close()
	}
}

func TestHistoricalRecordBlocksAndRemovalMetadata(t *testing.T) {
	// Historical titles may be plain strings rather than today's inline markup.
	block, err := atdata.MarshalCBOR(map[string]any{"$type": "org.tangled.track.ticket", "title": "old title", "assignees": []any{"did:plc:assignee"}})
	if err != nil {
		t.Fatal(err)
	}
	expected, err := (cid.Prefix{Version: 1, Codec: cid.DagCBOR, MhType: 0x12, MhLength: 32}).Sum(block)
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	writeSection := func(data []byte) {
		var length [10]byte
		count := binary.PutUvarint(length[:], uint64(len(data)))
		archive.Write(length[:count])
		archive.Write(data)
	}
	writeSection([]byte{0xa2, 0x65, 'r', 'o', 'o', 't', 's', 0x80, 0x67, 'v', 'e', 'r', 's', 'i', 'o', 'n', 0x01})
	writeSection(append(expected.Bytes(), block...))
	uri := "at://did:plc:repo/org.tangled.track.ticket/99"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/xrpc/org.tangled.repo.listRecordVersions":
			if r.URL.Query().Get("order") != "desc" || r.URL.Query().Get("uri") != uri {
				t.Errorf("query=%s", r.URL)
			}
			_, _ = fmt.Fprintf(w, `{"uri":%q,"versions":[{"changeId":"removed","editor":"did:plc:editor","createdAt":"now"}]}`, uri)
		case "/xrpc/com.atproto.sync.getBlocks":
			if r.URL.Query().Get("did") != "did:plc:repo" || r.URL.Query().Get("cids") != expected.String() {
				t.Errorf("block query=%s", r.URL)
			}
			_, _ = w.Write(archive.Bytes())
		default:
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	client := &Client{APIClient: &atclient.APIClient{Client: server.Client(), Host: server.URL}}
	page, err := client.ListRecordVersions(context.Background(), uri, "")
	if err != nil || page.Versions[0].CID != "" {
		t.Fatalf("page=%+v err=%v", page, err)
	}
	raw, err := client.GetRecordVersion(context.Background(), uri, expected.String())
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	if value["title"] != "old title" {
		t.Fatalf("historical value=%s", raw)
	}
	// A block carrying the expected CID but different bytes must be rejected.
	data := archive.Bytes()
	data[len(data)-1] ^= 1
	if _, err := client.GetRecordVersion(context.Background(), uri, expected.String()); err == nil {
		t.Fatal("accepted corrupt historical block")
	}
}
