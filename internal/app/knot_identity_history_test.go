package app

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/tangled"
)

type stubIdentityResolver struct {
	byHandle map[string]*identity.Identity
	byDID    map[string]*identity.Identity
}

func (r stubIdentityResolver) ResolveHandle(_ context.Context, h string) (*identity.Identity, error) {
	if id, ok := r.byHandle[h]; ok {
		return id, nil
	}
	return nil, errors.New("handle not found")
}

func (r stubIdentityResolver) ResolveDID(_ context.Context, d string) (*identity.Identity, error) {
	if id, ok := r.byDID[d]; ok {
		return id, nil
	}
	return nil, errors.New("did not found")
}

func (r stubIdentityResolver) ResolvePDS(_ context.Context, d string) (string, error) {
	if id, ok := r.byDID[d]; ok {
		if svc, exists := id.Services["atproto_pds"]; exists {
			return svc.URL, nil
		}
	}
	return "", errors.New("pds not found")
}

func TestInspectIdentityClassifiesAllKinds(t *testing.T) {
	cases := []struct {
		name     string
		ident    *identity.Identity
		wantKind string
	}{
		{
			name: "account",
			ident: &identity.Identity{
				DID:    syntax.DID("did:plc:ewvi7nxzyoun6zhxrhs64oiz"),
				Handle: syntax.Handle("alice.test"),
				Services: map[string]identity.ServiceEndpoint{
					"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: "https://pds.example"},
				},
			},
			wantKind: "account",
		},
		{
			name: "repo",
			ident: &identity.Identity{
				DID: syntax.DID("did:plc:g5uweck3xar3m745g43giuhr"),
				Services: map[string]identity.ServiceEndpoint{
					"tangled_knot": {Type: "TangledKnot", URL: "https://knot1.example"},
				},
			},
			wantKind: "repo",
		},
		{
			name: "knot",
			ident: &identity.Identity{
				DID: syntax.DID("did:web:knot1.example"),
				Services: map[string]identity.ServiceEndpoint{
					"tangled_knot": {Type: "TangledKnot", URL: "https://knot1.example"},
				},
			},
			wantKind: "knot",
		},
		{
			name: "spindle",
			ident: &identity.Identity{
				DID: syntax.DID("did:web:spindle1.example"),
				Services: map[string]identity.ServiceEndpoint{
					"tangled_spindle": {Type: "TangledSpindle", URL: "https://spindle1.example"},
				},
			},
			wantKind: "spindle",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			service := testService(&testPDS{}, &testGit{}, &testKnot{})
			service.resolver = stubIdentityResolver{
				byDID: map[string]*identity.Identity{tc.ident.DID.String(): tc.ident},
			}
			got, err := service.InspectIdentity(context.Background(), tc.ident.DID.String())
			if err != nil {
				t.Fatalf("InspectIdentity() error = %v", err)
			}
			if got.Kind != tc.wantKind {
				t.Fatalf("kind = %q, want %q (%+v)", got.Kind, tc.wantKind, got)
			}
		})
	}
}

func TestKnotInfoAndMembers(t *testing.T) {
	k := &testKnot{
		capabilities: []string{knot.CapabilitySocialWrites},
		health:       &knot.Health{Status: 200, LatencyMs: 11},
		members:      []knot.Member{{DID: "did:plc:ewvi7nxzyoun6zhxrhs64oiz", CreatedAt: "2026-10-01T00:00:00Z"}},
	}
	service := testService(&testPDS{}, &testGit{}, k)

	info, err := service.KnotInfo(context.Background(), "knot1.example")
	if err != nil {
		t.Fatalf("KnotInfo() error = %v", err)
	}
	if !info.Healthy || info.HealthStatus != 200 || len(info.Capabilities) != 1 {
		t.Fatalf("info = %+v", info)
	}

	members, err := service.KnotMembers(context.Background(), "knot1.example")
	if err != nil {
		t.Fatalf("KnotMembers() error = %v", err)
	}
	if members.KnotDID != "did:web:knot1.example" || len(members.Items) != 1 || members.Items[0].DID != "did:plc:ewvi7nxzyoun6zhxrhs64oiz" {
		t.Fatalf("members = %+v", members)
	}
}

type onePagePDS struct {
	*testPDS
}

func (p onePagePDS) ListRecords(context.Context, string, string, atproto.ListRecordsOpts) (*atproto.ListRecordsOutput, error) {
	return &atproto.ListRecordsOutput{Records: p.records}, p.listErr
}

func TestRecordHistoryPairsVersionsWithEditorAttestations(t *testing.T) {
	const repoDID = "did:plc:g5uweck3xar3m745g43giuhr"
	const editorDID = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"
	uri := "at://" + repoDID + "/" + tangled.IssueCollection + "/1"

	pds := onePagePDS{testPDS: &testPDS{
		records: []atproto.RecordItem{{
			URI: "at://" + editorDID + "/" + tangled.AttestationCollection + "/att2",
			CID: testCID,
			Value: map[string]any{
				"$type":     tangled.AttestationCollection,
				"subject":   map[string]string{"uri": uri, "cid": "bafy-v2"},
				"change":    "chg-2",
				"createdAt": "2026-10-02T00:00:01Z",
			},
		}},
	}}
	history := &watchHistory{
		knotClient: &testKnot{},
		pages: map[string]*knot.RecordVersions{
			uri: {
				URI: uri,
				Versions: []knot.RecordVersion{
					{ChangeID: "chg-2", Editor: editorDID, CreatedAt: "2026-10-02T00:00:00Z", CID: "bafy-v2"},
					{ChangeID: "chg-1", Editor: editorDID, CreatedAt: "2026-10-01T00:00:00Z", CID: "bafy-v1"},
				},
			},
		},
		values: map[string]json.RawMessage{
			"bafy-v1": json.RawMessage(`{"title":{"text":"v1"}}`),
			"bafy-v2": json.RawMessage(`{"title":{"text":"v2"}}`),
		},
	}
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.sessions = testSessions{pds: pds}
	service.knot = &testKnotFactory{client: history}
	service.resolver = stubIdentityResolver{
		byDID: map[string]*identity.Identity{
			repoDID: {
				DID:      syntax.DID(repoDID),
				Services: map[string]identity.ServiceEndpoint{"tangled_knot": {Type: "TangledKnot", URL: "https://knot.example"}},
			},
			editorDID: {
				DID:      syntax.DID(editorDID),
				Services: map[string]identity.ServiceEndpoint{"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: "https://pds.example"}},
			},
		},
	}

	result, err := service.RecordHistory(context.Background(), uri, RecordHistoryOptions{IncludeValues: true})
	if err != nil {
		t.Fatalf("RecordHistory() error = %v", err)
	}
	if len(result.Versions) != 2 {
		t.Fatalf("versions = %+v", result.Versions)
	}
	// Oldest first: chg-1 (unattested) then chg-2 (attested).
	if result.Versions[0].ChangeID != "chg-1" || result.Versions[0].Attested || string(result.Versions[0].Value) != `{"title":{"text":"v1"}}` {
		t.Fatalf("v0 = %+v", result.Versions[0])
	}
	if result.Versions[1].ChangeID != "chg-2" || !result.Versions[1].Attested || result.Versions[1].AttestationURI == "" {
		t.Fatalf("v1 = %+v", result.Versions[1])
	}
}

func TestDirectKnotModeReadsRepoAndTicketsWithoutBobbin(t *testing.T) {
	const repoDID = "did:plc:g5uweck3xar3m745g43giuhr"
	const ownerDID = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"

	k := &testKnot{
		records: map[string]*atproto.GetRecordOutput{
			tangled.RepoCollection + "/self": {
				URI: "at://" + repoDID + "/" + tangled.RepoCollection + "/self",
				Value: map[string]any{
					"$type":       tangled.RepoCollection,
					"declaration": map[string]any{"owner": ownerDID, "name": "direct-repo"},
					"description": "From knot directly",
					"createdAt":   "2026-10-01T00:00:00Z",
				},
			},
			tangled.IssueCollection + "/1": {
				URI:   "at://" + repoDID + "/" + tangled.IssueCollection + "/1",
				Value: ticketRecord("Direct Issue", "Body", ""),
			},
		},
		listRecords: []atproto.RecordItem{{
			URI:   "at://" + repoDID + "/" + tangled.IssueCollection + "/1",
			CID:   testCID,
			Value: ticketRecord("Direct Issue", "Body", ""),
		}},
	}
	service := testService(&testPDS{}, &testGit{}, k)
	// Make Bobbin fail every call to prove direct knot mode bypasses Bobbin.
	service.appview = &offlineWatchRepo{appviewClient: testAppview{}}
	service.resolver = stubIdentityResolver{
		byDID: map[string]*identity.Identity{
			repoDID: {
				DID: syntax.DID(repoDID),
				Services: map[string]identity.ServiceEndpoint{
					"atproto_pds":  {Type: "AtprotoPersonalDataServer", URL: "https://knot.example"},
					"tangled_knot": {Type: "TangledKnot", URL: "https://knot.example"},
				},
			},
			ownerDID: {
				DID:    syntax.DID(ownerDID),
				Handle: syntax.Handle("alice.test"),
			},
		},
	}
	if err := service.SetReadVia("knot"); err != nil {
		t.Fatal(err)
	}

	target := Target{RepoDID: repoDID}
	repoItem, err := service.ViewRepo(context.Background(), target)
	if err != nil {
		t.Fatalf("ViewRepo(via=knot) error = %v", err)
	}
	if repoItem.Name != "direct-repo" || repoItem.Description != "From knot directly" {
		t.Fatalf("repoItem = %+v", repoItem)
	}

	issue, err := service.ViewIssue(context.Background(), target, "1")
	if err != nil {
		t.Fatalf("ViewIssue(via=knot) error = %v", err)
	}
	if issue.Title != "Direct Issue" {
		t.Fatalf("issue = %+v", issue)
	}

	listed, err := service.ListIssues(context.Background(), target, ListOptions{})
	if err != nil {
		t.Fatalf("ListIssues(via=knot) error = %v", err)
	}
	if len(listed.Items) != 1 || listed.Items[0].Title != "Direct Issue" {
		t.Fatalf("listed = %+v", listed)
	}
}
