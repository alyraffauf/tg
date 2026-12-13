package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

func TestRenderKnotIdentityAndRecordMarkdown(t *testing.T) {
	var knotMD bytes.Buffer
	if err := renderKnotInfoMarkdown(&knotMD, &app.KnotInfoResult{
		Host: "knot1.example", DID: "did:web:knot1.example", Version: "1.0.0", Capabilities: []string{"knot-social-writes"}, Healthy: true, HealthStatus: 200, HealthLatencyMs: 9,
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(knotMD.String(), "knot1.example") || !strings.Contains(knotMD.String(), "ok (HTTP 200, 9ms)") {
		t.Fatalf("knot markdown = %s", knotMD.String())
	}

	var identMD bytes.Buffer
	if err := renderIdentityMarkdown(&identMD, &app.IdentityResult{
		DID: "did:plc:repo", Kind: "repo", Knot: "knot1.example",
		Services: []app.IdentityService{{ID: "#tangled_knot", Type: "TangledKnot", Endpoint: "https://knot1.example"}},
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(identMD.String(), "repo") || !strings.Contains(identMD.String(), "#tangled_knot") {
		t.Fatalf("identity markdown = %s", identMD.String())
	}

	var recMD bytes.Buffer
	if err := renderRecordResultMarkdown(&recMD, &app.RecordResult{
		URI: "at://did:plc:repo/org.tangled.track.ticket/1", CID: "bafy1", HostKind: "knot", Host: "https://knot1.example", Value: json.RawMessage(`{"title":"hi"}`),
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(recMD.String(), "```json") || !strings.Contains(recMD.String(), `"title":"hi"`) {
		t.Fatalf("record markdown = %s", recMD.String())
	}

	var histMD bytes.Buffer
	if err := renderRecordHistoryMarkdown(&histMD, &app.RecordHistoryResult{
		URI: "at://did:plc:repo/org.tangled.track.ticket/1", Host: "https://knot1.example",
		Versions: []app.RecordHistoryEntry{{ChangeID: "c1", Editor: "did:plc:alice", CreatedAt: "2026-10-01T00:00:00Z", CID: "bafy1", Attested: true}},
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(histMD.String(), "`c1`") || !strings.Contains(histMD.String(), "attested") {
		t.Fatalf("history markdown = %s", histMD.String())
	}
}
