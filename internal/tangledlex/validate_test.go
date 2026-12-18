package tangledlex

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestValidatePinnedRecords(t *testing.T) {
	tests := []struct {
		name, collection, record string
		valid                    bool
	}{
		{"declaration", "org.tangled.repo.declaration", `{"$type":"org.tangled.repo.declaration","repo":"did:plc:repository","createdAt":"2026-10-01T00:00:00Z"}`, true},
		{"artifact", "org.tangled.repo.artifact", `{"$type":"org.tangled.repo.artifact","subject":{"$type":"org.tangled.git.oid","oid":"7e33ce7236f3f68ac20374d8d3be9416cff8dc1f"},"name":"tg-v0.12.0.tar.gz","artifact":{"$type":"blob","ref":{"$link":"bafkreiatcc4ist442yjshe5thhuuyjtirmk5c45otkpjqafzlbitlwks4q"},"mimeType":"application/gzip","size":1024},"createdAt":"2026-12-17T00:00:00Z"}`, true},
		{"artifact missing blob", "org.tangled.repo.artifact", `{"$type":"org.tangled.repo.artifact","subject":{"$type":"org.tangled.git.oid","oid":"7e33ce7236f3f68ac20374d8d3be9416cff8dc1f"},"name":"tg-v0.12.0.tar.gz","createdAt":"2026-12-17T00:00:00Z"}`, false},
		{"artifact oversize blob", "org.tangled.repo.artifact", `{"$type":"org.tangled.repo.artifact","subject":{"$type":"org.tangled.git.oid","oid":"7e33ce7236f3f68ac20374d8d3be9416cff8dc1f"},"name":"huge.bin","artifact":{"$type":"blob","ref":{"$link":"bafkreiatcc4ist442yjshe5thhuuyjtirmk5c45otkpjqafzlbitlwks4q"},"mimeType":"application/octet-stream","size":52428801},"createdAt":"2026-12-17T00:00:00Z"}`, false},
		{"missing repo", "org.tangled.repo.declaration", `{"$type":"org.tangled.repo.declaration","createdAt":"2026-10-01T00:00:00Z"}`, false},
		{"ticket", "org.tangled.track.ticket", `{"$type":"org.tangled.track.ticket","title":{"$type":"org.tangled.markup.markdown#inline","text":"Hello"},"state":"open","createdAt":"2026-10-01T00:00:00Z"}`, true},
		{"plain title", "org.tangled.track.ticket", `{"$type":"org.tangled.track.ticket","title":"Hello","state":"open","createdAt":"2026-10-01T00:00:00Z"}`, false},
		{"bad time", "org.tangled.repo.declaration", `{"$type":"org.tangled.repo.declaration","repo":"did:plc:repository","createdAt":"yesterday"}`, false},
		{"space strongRef attestation", "org.tangled.graph.attestation", `{"$type":"org.tangled.graph.attestation","subject":{"uri":"at:space/did:plc:repository/org.tangled.track.ticket/3m2zq4c6pmk2a","cid":"bafyreihdwdcefgh4dqkjv67uzcmw7ojee6xedzdetojuzjevtenxquvyku"},"createdAt":"2026-12-09T00:00:00Z"}`, true},
		{"bad at-uri attestation", "org.tangled.graph.attestation", `{"$type":"org.tangled.graph.attestation","subject":{"uri":"https://example.com/not-at-uri","cid":"bafyreihdwdcefgh4dqkjv67uzcmw7ojee6xedzdetojuzjevtenxquvyku"},"createdAt":"2026-12-09T00:00:00Z"}`, false},
		{"label definition", "org.tangled.label.definition", `{"$type":"org.tangled.label.definition","name":"bug","color":"#D73A4A","createdAt":"2026-10-01T00:00:00Z"}`, true},
		{"label definition without color", "org.tangled.label.definition", `{"$type":"org.tangled.label.definition","name":"docs","createdAt":"2026-10-01T00:00:00Z"}`, true},
		{"label definition missing name", "org.tangled.label.definition", `{"$type":"org.tangled.label.definition","createdAt":"2026-10-01T00:00:00Z"}`, false},
		{"reaction", "org.tangled.feed.reaction", `{"$type":"org.tangled.feed.reaction","subject":{"$type":"com.atproto.repo.strongRef","uri":"at://did:plc:repository/org.tangled.track.ticket/42","cid":"bafyreihdwdcefgh4dqkjv67uzcmw7ojee6xedzdetojuzjevtenxquvyku"},"reaction":"🚀","createdAt":"2026-12-17T00:00:00Z"}`, true},
		{"reaction unsupported emoji", "org.tangled.feed.reaction", `{"$type":"org.tangled.feed.reaction","subject":{"$type":"com.atproto.repo.strongRef","uri":"at://did:plc:repository/org.tangled.track.ticket/42","cid":"bafyreihdwdcefgh4dqkjv67uzcmw7ojee6xedzdetojuzjevtenxquvyku"},"reaction":"🔥","createdAt":"2026-12-17T00:00:00Z"}`, false},
		{"reaction missing subject", "org.tangled.feed.reaction", `{"$type":"org.tangled.feed.reaction","reaction":"👍","createdAt":"2026-12-17T00:00:00Z"}`, false},
		{"reaction bad subject cid", "org.tangled.feed.reaction", `{"$type":"org.tangled.feed.reaction","subject":{"$type":"com.atproto.repo.strongRef","uri":"at://did:plc:repository/org.tangled.track.ticket/42","cid":"not-a-cid"},"reaction":"👍","createdAt":"2026-12-17T00:00:00Z"}`, false},
		{"legacy", "sh.tangled.repo", `{"$type":"sh.tangled.repo"}`, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var record any
			if err := json.Unmarshal([]byte(test.record), &record); err != nil {
				t.Fatal(err)
			}
			err := ValidateRecord(test.collection, record)
			if (err == nil) != test.valid {
				t.Fatalf("validation=%v valid=%v", err, test.valid)
			}
		})
	}
}

func TestGeneratedRecordRoundTrip(t *testing.T) {
	original := RepoDeclaration{LexiconTypeID: "org.tangled.repo.declaration", Repo: "did:plc:repository", CreatedAt: "2026-10-01T00:00:00Z"}
	var data bytes.Buffer
	if err := original.MarshalCBOR(&data); err != nil {
		t.Fatal(err)
	}
	var decoded RepoDeclaration
	if err := decoded.UnmarshalCBOR(&data); err != nil {
		t.Fatal(err)
	}
	if decoded.Repo != original.Repo || decoded.CreatedAt != original.CreatedAt {
		t.Fatalf("record=%+v", decoded)
	}
}
