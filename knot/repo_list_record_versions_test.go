package knot

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/atdata"
	"github.com/ipfs/go-cid"
)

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
