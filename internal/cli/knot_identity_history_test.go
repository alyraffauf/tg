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
	history := &app.RecordHistoryResult{
		URI: "at://did:plc:repo/org.tangled.track.ticket/1", Host: "https://knot1.example",
		Versions: []app.RecordHistoryEntry{{
			ChangeID:  "c1",
			Editor:    "did:plc:alice",
			CreatedAt: "bad-date\x1b[31m",
			CID:       "bafy1",
			Attested:  true,
			Value:     json.RawMessage(`{"title":"hello"}`),
		}},
		UnreadEditors: []app.RecordHistoryUnread{{Editor: "did:plc:bob", Error: "pds offline"}},
	}
	if err := renderRecordHistoryMarkdown(&histMD, history); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(histMD.String(), "`c1`") || !strings.Contains(histMD.String(), "attested") ||
		!strings.Contains(histMD.String(), `"title":"hello"`) || !strings.Contains(histMD.String(), "did:plc:bob") {
		t.Fatalf("history markdown = %s", histMD.String())
	}

	var histTerm bytes.Buffer
	renderRecordHistory(&histTerm, history)
	if strings.Contains(histTerm.String(), "\x1b") {
		t.Fatalf("terminal history retained control char: %q", histTerm.String())
	}
	if !strings.Contains(histTerm.String(), `"title": "hello"`) || !strings.Contains(histTerm.String(), "did:plc:bob") {
		t.Fatalf("terminal history missing values or warning: %s", histTerm.String())
	}

	var membersTerm bytes.Buffer
	renderKnotMembers(&membersTerm, &app.KnotMemberListResult{
		Host: "knot1.example", KnotDID: "did:web:knot1.example",
		Items: []app.KnotMember{{DID: "did:plc:alice", Handle: "alice.test", CreatedAt: "invalid\x1b[31mts"}},
	})
	if strings.Contains(membersTerm.String(), "\x1b") {
		t.Fatalf("terminal knot members retained control char: %q", membersTerm.String())
	}
}
