package scenarios

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/gitutil"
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
			service.Resolver = stubIdentityResolver{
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
		KnotClient: &testKnot{},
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
	service.Sessions = testSessions{pds: pds}
	service.Knot = &testKnotFactory{client: history}
	service.Resolver = stubIdentityResolver{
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

	result, err := service.RecordHistory(context.Background(), uri, backend.RecordHistoryOptions{IncludeValues: true})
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
				Value: app.TicketRecord("Direct Issue", "Body", ""),
			},
		},
		listRecords: []atproto.RecordItem{{
			URI:   "at://" + repoDID + "/" + tangled.IssueCollection + "/1",
			CID:   testCID,
			Value: app.TicketRecord("Direct Issue", "Body", ""),
		}},
	}
	service := testService(&testPDS{}, &testGit{}, k)
	// Make Bobbin fail every call to prove direct knot mode bypasses Bobbin.
	service.Appview = &offlineWatchRepo{AppviewClient: testAppview{}}
	service.Resolver = stubIdentityResolver{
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

	target := backend.Target{RepoDID: repoDID}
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

	listed, err := service.ListIssues(context.Background(), target, app.ListOptions{})
	if err != nil {
		t.Fatalf("ListIssues(via=knot) error = %v", err)
	}
	if len(listed.Items) != 1 || listed.Items[0].Title != "Direct Issue" {
		t.Fatalf("listed = %+v", listed)
	}
}

func TestRecordHistoryAttestationMatchingAndLegacyRepo(t *testing.T) {
	// Strict CID + optional change matching.
	v1 := knot.RecordVersion{ChangeID: "chg-1", Editor: "did:plc:alice", CID: "bafy-a"}
	v2 := knot.RecordVersion{ChangeID: "chg-2", Editor: "did:plc:alice", CID: "bafy-a"}
	del := knot.RecordVersion{ChangeID: "chg-del", Editor: "did:plc:alice", CID: ""}

	// Same change but wrong CID must NOT match.
	wrongCID := []backend.ParsedAttestation{{URI: "at://a/1", Editor: "did:plc:alice", SubjectCID: "bafy-other", Change: "chg-1"}}
	if got := backend.MatchVersionAttestation(v1, wrongCID); got != nil {
		t.Fatalf("matched wrong CID: %+v", got)
	}
	// Same CID but explicitly different change must NOT match.
	wrongChange := []backend.ParsedAttestation{{URI: "at://a/2", Editor: "did:plc:alice", SubjectCID: "bafy-a", Change: "chg-1"}}
	if got := backend.MatchVersionAttestation(v2, wrongChange); got != nil {
		t.Fatalf("matched wrong change ID: %+v", got)
	}
	// Absent change allows CID-only match.
	cidOnly := []backend.ParsedAttestation{{URI: "at://a/3", Editor: "did:plc:alice", SubjectCID: "bafy-a"}}
	if got := backend.MatchVersionAttestation(v2, cidOnly); got == nil || got.URI != "at://a/3" {
		t.Fatalf("expected CID-only match, got %+v", got)
	}
	// Deletion (empty CID) must never match a strongRef attestation.
	if got := backend.MatchVersionAttestation(del, cidOnly); got != nil {
		t.Fatalf("deletion matched attestation: %+v", got)
	}

	// Legacy repo DID (atproto_pds only, no tangled_knot) with manifest at self supports RecordHistory.
	const legacyRepoDID = "did:plc:g5uweck3xar3m745g43giuhr"
	const editorDID = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"
	uri := "at://" + legacyRepoDID + "/org.tangled.track.ticket/1"
	history := &watchHistory{
		KnotClient: &testKnot{
			records: map[string]*atproto.GetRecordOutput{
				tangled.RepoCollection + "/self": {
					URI:   "at://" + legacyRepoDID + "/" + tangled.RepoCollection + "/self",
					Value: map[string]any{"$type": tangled.RepoCollection},
				},
			},
		},
		pages: map[string]*knot.RecordVersions{
			uri: {
				URI: uri,
				Versions: []knot.RecordVersion{
					{ChangeID: "chg-1", Editor: editorDID, CreatedAt: "2026-10-01T00:00:00Z", CID: "bafy-v1"},
				},
			},
		},
	}
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.Knot = &testKnotFactory{client: history}
	service.Resolver = stubIdentityResolver{
		byDID: map[string]*identity.Identity{
			legacyRepoDID: {
				DID:      syntax.DID(legacyRepoDID),
				Services: map[string]identity.ServiceEndpoint{"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: "https://knot.example"}},
			},
			editorDID: {
				DID:      syntax.DID(editorDID),
				Services: map[string]identity.ServiceEndpoint{"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: "https://pds.example"}},
			},
		},
	}
	res, err := service.RecordHistory(context.Background(), uri)
	if err != nil {
		t.Fatalf("RecordHistory(legacy repo DID) error = %v", err)
	}
	if len(res.Versions) != 1 || res.Host != "https://knot.example" {
		t.Fatalf("legacy history = %+v", res)
	}
}

func TestDirectKnotModePullViewMergedFilterAndConsistentOrder(t *testing.T) {
	const repoDID = "did:plc:g5uweck3xar3m745g43giuhr"
	const ownerDID = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"
	pr1URI := "at://" + repoDID + "/" + tangled.IssueCollection + "/1"
	pr2URI := "at://" + repoDID + "/" + tangled.IssueCollection + "/2"

	completedPR := map[string]any{
		"$type":         tangled.IssueCollection,
		"title":         map[string]any{"text": "Merged PR"},
		"body":          map[string]any{"text": "Done"},
		"state":         "completed",
		"targetBranch":  "master",
		"createdAt":     "2026-10-01T00:00:00Z",
		"x-tngl-editor": ownerDID,
	}
	newerOpenPR := map[string]any{
		"$type":         tangled.IssueCollection,
		"title":         map[string]any{"text": "Open PR"},
		"body":          map[string]any{"text": "WIP"},
		"state":         "open",
		"targetBranch":  "master",
		"createdAt":     "2026-10-05T00:00:00Z",
		"x-tngl-editor": ownerDID,
	}
	patchRec := map[string]any{
		"$type":     tangled.PatchCollection,
		"ticket":    "1",
		"base":      map[string]any{"oid": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
		"head":      map[string]any{"oid": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
		"source":    map[string]any{"branch": "feat/direct"},
		"createdAt": "2026-10-01T01:00:00Z",
	}
	collabRec := map[string]any{
		"$type":         tangled.CollaboratorCollection,
		"subject":       "did:plc:collabcollabcollabcollabco",
		"addedBy":       ownerDID,
		"createdAt":     "2026-10-02T00:00:00Z",
		"x-tngl-editor": ownerDID,
	}

	k := &testKnot{
		records: map[string]*atproto.GetRecordOutput{
			tangled.RepoCollection + "/self": {
				URI: "at://" + repoDID + "/" + tangled.RepoCollection + "/self",
				Value: map[string]any{
					"$type":       tangled.RepoCollection,
					"declaration": map[string]any{"owner": ownerDID, "name": "direct-repo"},
					"createdAt":   "2026-10-01T00:00:00Z",
				},
			},
			tangled.IssueCollection + "/1": {
				URI:   pr1URI,
				Value: completedPR,
			},
		},
		listRecordsByCollection: map[string][]atproto.RecordItem{
			tangled.IssueCollection: {
				{URI: pr2URI, CID: testCID, Value: newerOpenPR},
				{URI: pr1URI, CID: testCID, Value: completedPR},
			},
			tangled.PatchCollection: {
				{URI: "at://" + repoDID + "/" + tangled.PatchCollection + "/p1", CID: testCID, Value: patchRec},
			},
			tangled.CollaboratorCollection: {
				{URI: "at://" + repoDID + "/" + tangled.CollaboratorCollection + "/did:plc:collabcollabcollabcollabco", CID: testCID, Value: collabRec},
			},
		},
	}

	service := testService(&testPDS{}, &testGit{}, k)
	service.Appview = &offlineWatchRepo{AppviewClient: testAppview{}}
	service.Resolver = stubIdentityResolver{
		byDID: map[string]*identity.Identity{
			repoDID: {
				DID: syntax.DID(repoDID),
				Services: map[string]identity.ServiceEndpoint{
					"atproto_pds":  {Type: "AtprotoPersonalDataServer", URL: "https://knot.example"},
					"tangled_knot": {Type: "TangledKnot", URL: "https://knot.example"},
				},
			},
			ownerDID: {DID: syntax.DID(ownerDID), Handle: syntax.Handle("alice.test")},
		},
	}
	if err := service.SetReadVia("knot"); err != nil {
		t.Fatal(err)
	}

	target := backend.Target{RepoDID: repoDID}
	repoItem, err := service.ViewRepo(context.Background(), target)
	if err != nil {
		t.Fatalf("ViewRepo(via=knot) error = %v", err)
	}
	if len(repoItem.Warnings) != 0 {
		t.Fatalf("ViewRepo(via=knot) unexpectedly hit Bobbin: warnings=%v", repoItem.Warnings)
	}
	if readme, readmeErr := service.RepoReadme(context.Background(), target); readmeErr != nil || readme != "" {
		t.Fatalf("RepoReadme(via=knot) = (%q, %v), want empty/nil", readme, readmeErr)
	}
	collabs, err := service.ListCollaborators(context.Background(), target)
	if err != nil {
		t.Fatalf("ListCollaborators(via=knot) error = %v", err)
	}
	if len(collabs.Items) != 1 || collabs.Items[0].Subject.DID != "did:plc:collabcollabcollabcollabco" {
		t.Fatalf("ListCollaborators(via=knot) = %+v", collabs)
	}

	pr, err := service.ViewPull(context.Background(), target, "1")
	if err != nil {
		t.Fatalf("ViewPull(via=knot) error = %v", err)
	}
	if pr.State != "merged" || pr.RoundCount != 1 || pr.SourceBranch != "feat/direct" {
		t.Fatalf("ViewPull(via=knot) = %+v", pr)
	}
	if _, commentErr := service.ViewPull(context.Background(), target, "1", app.ViewOptions{Comments: true}); commentErr == nil {
		t.Fatal("ViewPull(via=knot, Comments=true) succeeded, want Bobbin error")
	}

	merged, err := service.ListPulls(context.Background(), target, app.ListOptions{State: "merged"})
	if err != nil {
		t.Fatalf("ListPulls(state=merged) error = %v", err)
	}
	if len(merged.Items) != 1 || merged.Items[0].Title != "Merged PR" || merged.Items[0].State != "merged" {
		t.Fatalf("merged = %+v", merged.Items)
	}

	// Ascending order with limit=1 must return the oldest PR (Merged PR), matching full ascending order.
	ascAll, err := service.ListPulls(context.Background(), target, app.ListOptions{Order: "asc"})
	if err != nil {
		t.Fatalf("ListPulls(asc) error = %v", err)
	}
	ascOne, err := service.ListPulls(context.Background(), target, app.ListOptions{Order: "asc", Limit: 1})
	if err != nil {
		t.Fatalf("ListPulls(asc, limit=1) error = %v", err)
	}
	if len(ascAll.Items) != 2 || len(ascOne.Items) != 1 || ascAll.Items[0].Title != "Merged PR" || ascOne.Items[0].Title != ascAll.Items[0].Title {
		t.Fatalf("ascAll=%+v ascOne=%+v", ascAll.Items, ascOne.Items)
	}
}

func TestDirectKnotTicketRecoversOriginalCreatorFromVersions(t *testing.T) {
	const repoDID = "did:plc:g5uweck3xar3m745g43giuhr"
	const creatorDID = "did:plc:creatorcreatorcreatorcreat"
	const closerDID = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"
	issueURI := "at://" + repoDID + "/" + tangled.IssueCollection + "/7"

	history := &watchHistory{
		KnotClient: &testKnot{
			records: map[string]*atproto.GetRecordOutput{
				tangled.RepoCollection + "/self": {
					URI: "at://" + repoDID + "/" + tangled.RepoCollection + "/self",
					Value: map[string]any{
						"$type":       tangled.RepoCollection,
						"declaration": map[string]any{"owner": closerDID, "name": "tg"},
						"createdAt":   "2026-10-01T00:00:00Z",
					},
				},
				tangled.IssueCollection + "/7": {
					URI: issueURI,
					Value: map[string]any{
						"$type":         tangled.IssueCollection,
						"title":         map[string]any{"text": "Closed issue"},
						"body":          map[string]any{"text": "Body"},
						"state":         "closed",
						"createdAt":     "2026-10-01T00:00:00Z",
						"x-tngl-editor": closerDID,
					},
				},
			},
		},
		pages: map[string]*knot.RecordVersions{
			issueURI: {
				URI: issueURI,
				Versions: []knot.RecordVersion{
					{ChangeID: "chg-2", Editor: closerDID, CreatedAt: "2026-10-02T00:00:00Z"},
					{ChangeID: "chg-1", Editor: creatorDID, CreatedAt: "2026-10-01T00:00:00Z"},
				},
			},
		},
	}
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.Knot = &testKnotFactory{client: history}
	service.Resolver = stubIdentityResolver{
		byDID: map[string]*identity.Identity{
			repoDID: {
				DID: syntax.DID(repoDID),
				Services: map[string]identity.ServiceEndpoint{
					"atproto_pds":  {Type: "AtprotoPersonalDataServer", URL: "https://knot.example"},
					"tangled_knot": {Type: "TangledKnot", URL: "https://knot.example"},
				},
			},
			creatorDID: {DID: syntax.DID(creatorDID), Handle: syntax.Handle("creator.test")},
			closerDID:  {DID: syntax.DID(closerDID), Handle: syntax.Handle("closer.test")},
		},
	}
	if err := service.SetReadVia("knot"); err != nil {
		t.Fatal(err)
	}
	issue, err := service.ViewIssue(context.Background(), backend.Target{RepoDID: repoDID}, "7")
	if err != nil {
		t.Fatalf("ViewIssue(via=knot) error = %v", err)
	}
	if issue.Author.DID != creatorDID || issue.Author.Handle != "creator.test" {
		t.Fatalf("Author = %+v, want original creator %s", issue.Author, creatorDID)
	}
}

func TestRemoteGitReadsBobbinAndDirectKnot(t *testing.T) {
	const repoDID = "did:plc:g5uweck3xar3m745g43giuhr"
	const ownerDID = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"

	name := "demo"
	repoDIDCopy := repoDID
	repo := &tangled.Repo{
		OwnerDID: ownerDID,
		Value:    tangled.RepoMetadata{Name: &name, Knot: "knot.example", RepoDid: &repoDIDCopy},
	}

	bobbinView := testAppview{
		repo: repo,
		blob: []byte("hello world\n"),
		gitTree: &tangled.GitTree{
			Entries: []tangled.GitTreeEntry{
				{Name: "cmd", Mode: "0040000", Size: 0},
				{Name: "go.mod", Mode: "0100644", Size: 128, LastCommit: &tangled.GitCommit{
					Hash:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
					Message: "chore: init\n\ndetails",
				}},
			},
		},
		gitCommits: &tangled.GitCommitList{
			Commits: []tangled.GitCommit{{
				Hash:         "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				Message:      "feat: add git reads\n\nmore info",
				Author:       tangled.GitSignature{Name: "Alice", Email: "a@example.com", When: "2026-10-01T00:00:00Z"},
				ExtraHeaders: []tangled.GitExtraHeader{{Key: "change-id", Value: "kxyz123"}},
			}},
		},
		gitBranches: &tangled.GitBranchList{
			DefaultBranch: "master",
			Branches: []tangled.GitBranch{
				{Name: "master", OID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Committer: tangled.GitSignature{When: "2026-10-01T00:00:00Z"}},
				{Name: "dev", OID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
			},
		},
		gitArchive: []byte("bobbin-tar-gz"),
	}

	knotMock := &testKnot{
		records: map[string]*atproto.GetRecordOutput{
			tangled.RepoCollection + "/self": {
				URI: "at://" + repoDID + "/" + tangled.RepoCollection + "/self",
				Value: map[string]any{
					"$type":       tangled.RepoCollection,
					"declaration": map[string]any{"owner": ownerDID, "name": "demo"},
					"createdAt":   "2026-10-01T00:00:00Z",
				},
			},
		},
		gitTree: &knot.GitTree{
			Entries: []knot.GitTreeEntry{{Name: "knot.go", Mode: "0100755", Size: 99}},
		},
		gitCommits: &knot.GitCommitList{
			Commits: []knot.GitCommit{{OID: "cccccccccccccccccccccccccccccccccccccccc", Message: "knot commit"}},
		},
		gitBranches: &knot.GitBranchList{
			DefaultBranch: "main",
			Branches:      []knot.GitBranch{{Name: "main", OID: "cccccccccccccccccccccccccccccccccccccccc"}},
		},
		gitArchive: []byte("knot-zip"),
	}

	service := testService(&testPDS{}, &testGit{}, knotMock)
	service.Appview = bobbinView
	service.Resolver = stubIdentityResolver{
		byHandle: map[string]*identity.Identity{"alice.test": {DID: syntax.DID(ownerDID), Handle: syntax.Handle("alice.test")}},
		byDID: map[string]*identity.Identity{
			repoDID: {
				DID: syntax.DID(repoDID),
				Services: map[string]identity.ServiceEndpoint{
					"atproto_pds":  {Type: "AtprotoPersonalDataServer", URL: "https://knot.example"},
					"tangled_knot": {Type: "TangledKnot", URL: "https://knot.example"},
				},
			},
			ownerDID: {DID: syntax.DID(ownerDID), Handle: syntax.Handle("alice.test")},
		},
	}

	target := backend.Target{Handle: "alice.test", Repo: "demo"}

	tree, err := service.RepoTree(context.Background(), target, "master", "src")
	if err != nil {
		t.Fatalf("RepoTree(bobbin) error = %v", err)
	}
	if tree.Source != "bobbin" || len(tree.Entries) != 2 || tree.Entries[0].Kind != "directory" || tree.Entries[1].Path != "src/go.mod" || tree.Entries[1].LastCommit.Subject != "chore: init" {
		t.Fatalf("tree = %+v", tree)
	}

	blob, err := service.RepoBlob(context.Background(), target, "master", "README.md")
	if err != nil {
		t.Fatalf("RepoBlob() error = %v", err)
	}
	if blob.Encoding != "utf-8" || blob.Content != "hello world\n" {
		t.Fatalf("blob = %+v", blob)
	}

	commits, err := service.RepoCommits(context.Background(), target, "master", "", 10)
	if err != nil {
		t.Fatalf("RepoCommits(bobbin) error = %v", err)
	}
	if commits.Source != "bobbin" || len(commits.Commits) != 1 || commits.Commits[0].ChangeID != "kxyz123" || commits.Commits[0].Subject != "feat: add git reads" {
		t.Fatalf("commits = %+v", commits)
	}

	branches, err := service.RepoBranches(context.Background(), target, 10)
	if err != nil {
		t.Fatalf("RepoBranches(bobbin) error = %v", err)
	}
	if branches.Source != "bobbin" || len(branches.Branches) != 2 || !branches.Branches[0].Default || branches.Branches[1].Default {
		t.Fatalf("branches = %+v", branches)
	}

	var buf bytes.Buffer
	arch, err := service.RepoArchive(context.Background(), target, backend.GitArchiveOptions{Ref: "refs/heads/master"}, &buf)
	if err != nil {
		t.Fatalf("RepoArchive(bobbin) error = %v", err)
	}
	if arch.Source != "bobbin" || arch.Prefix != "demo-master" || buf.String() != "bobbin-tar-gz" {
		t.Fatalf("arch = %+v body=%q", arch, buf.String())
	}

	// Switch to direct Knot mode with Bobbin completely offline.
	service.Appview = &offlineWatchRepo{AppviewClient: testAppview{}}
	if err = service.SetReadVia("knot"); err != nil {
		t.Fatal(err)
	}
	didTarget := backend.Target{RepoDID: repoDID}

	knotTree, err := service.RepoTree(context.Background(), didTarget, "", "")
	if err != nil || knotTree.Source != "knot" || len(knotTree.Entries) != 1 || knotTree.Entries[0].Name != "knot.go" {
		t.Fatalf("RepoTree(knot) = (%+v, %v)", knotTree, err)
	}
	knotCommits, err := service.RepoCommits(context.Background(), didTarget, "main", "", 5)
	if err != nil || knotCommits.Source != "knot" || len(knotCommits.Commits) != 1 || knotCommits.Commits[0].OID != "cccccccccccccccccccccccccccccccccccccccc" {
		t.Fatalf("RepoCommits(knot) = (%+v, %v)", knotCommits, err)
	}
	knotBranches, err := service.RepoBranches(context.Background(), didTarget, 10)
	if err != nil || knotBranches.Source != "knot" || knotBranches.DefaultBranch != "main" {
		t.Fatalf("RepoBranches(knot) = (%+v, %v)", knotBranches, err)
	}
	buf.Reset()
	knotArch, err := service.RepoArchive(context.Background(), didTarget, backend.GitArchiveOptions{Ref: "main", Format: "zip"}, &buf)
	if err != nil || knotArch.Source != "knot" || knotArch.Format != "zip" || buf.String() != "knot-zip" {
		t.Fatalf("RepoArchive(knot) = (%+v, %v) body=%q", knotArch, err, buf.String())
	}
	if _, err := service.RepoBlob(context.Background(), didTarget, "main", "README.md"); err == nil {
		t.Fatal("RepoBlob(via=knot) succeeded, want Bobbin-required error")
	}

	// Path traversal rejected; leading/trailing spaces in git filenames preserved.
	if _, err := service.RepoTree(context.Background(), didTarget, "", "../secret"); err == nil {
		t.Fatal("accepted path traversal")
	}
	if got, err := backend.NormalizeRepoPath("notes ", false); err != nil || got != "notes " {
		t.Fatalf("normalizeRepoPath(%q) = (%q, %v), want (%q, nil)", "notes ", got, err, "notes ")
	}
}

type actorResolver struct {
	byHandle map[string]*identity.Identity
	byDID    map[string]*identity.Identity
}

func (r actorResolver) ResolveHandle(_ context.Context, handle string) (*identity.Identity, error) {
	if id, ok := r.byHandle[handle]; ok {
		return id, nil
	}
	return nil, errors.New("not found")
}

func (r actorResolver) ResolveDID(_ context.Context, did string) (*identity.Identity, error) {
	if id, ok := r.byDID[did]; ok {
		return id, nil
	}
	return nil, errors.New("not found")
}

func (r actorResolver) ResolvePDS(_ context.Context, did string) (string, error) {
	if id, ok := r.byDID[did]; ok {
		return backend.PDSURLFromIdentity(id), nil
	}
	return "", errors.New("not found")
}

func TestActorProfileActivityAndSearch(t *testing.T) {
	const did = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"
	ident := &identity.Identity{
		DID:    syntax.DID(did),
		Handle: syntax.Handle("alice.test"),
		Services: map[string]identity.ServiceEndpoint{
			"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: "https://pds.example"},
		},
	}

	service, _, _ := migrationService(t)
	service.Resolver = actorResolver{
		byHandle: map[string]*identity.Identity{"alice.test": ident},
		byDID:    map[string]*identity.Identity{did: ident},
	}
	view := service.Appview.(testAppview)
	view.profile = &tangled.ActorProfileRecord{
		URI: "at://" + did + "/org.tangled.actor.profile/self",
		CID: testCID,
		Value: tangled.ActorProfileValue{
			Labels:      &tangled.SelfLabels{Type: "com.atproto.label.defs#selfLabels", Values: []tangled.SelfLabel{{Val: "bot"}, {Val: "custom-label"}}},
			Description: "Builder",
			Location:    "NYC",
			Pronouns:    "she/her",
			Links:       []string{"https://example.com"},
		},
	}
	view.profileActivity = &tangled.ProfileActivityOutput{
		Months: []tangled.ActivityMonth{{
			Start:           "2026-10-01T00:00:00Z",
			Commits:         7,
			CommitRepoCount: 1,
		}},
	}
	view.actorMatches = []tangled.ActorMatch{{DID: did, Handle: "alice.test", URI: view.profile.URI}}
	service.Appview = view

	profile, err := service.ActorProfile(context.Background(), "@alice.test")
	if err != nil {
		t.Fatalf("ActorProfile() error = %v", err)
	}
	if !profile.HasProfile || profile.DID != did || profile.Handle != "alice.test" || profile.Description != "Builder" {
		t.Fatalf("profile = %+v", profile)
	}

	if !slices.Equal(profile.Labels, []string{"bot", "custom-label"}) {
		t.Fatalf("profile labels = %v", profile.Labels)
	}

	activity, err := service.ActorActivity(context.Background(), did, 6)
	if err != nil {
		t.Fatalf("ActorActivity() error = %v", err)
	}
	if len(activity.Months) != 1 || activity.Months[0].Commits != 7 {
		t.Fatalf("activity = %+v", activity)
	}
	if _, badErr := service.ActorActivity(context.Background(), did, 13); badErr == nil {
		t.Fatal("accepted months > 12")
	}

	search, err := service.SearchActors(context.Background(), "ali", 10)
	if err != nil {
		t.Fatalf("SearchActors() error = %v", err)
	}
	if len(search.Actors) != 1 || search.Actors[0].Handle != "alice.test" {
		t.Fatalf("search = %+v", search)
	}
	if _, badErr := service.SearchActors(context.Background(), "", 10); badErr == nil {
		t.Fatal("accepted empty search prefix")
	}
}

func TestLatestCommitRoutesAccountToPDSAndRepoToKnot(t *testing.T) {
	const accountDID = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"
	const repoDID = "did:plc:g5uweck3xar3m745g43giuhr"

	pds := &testPDS{latestCommit: &atproto.LatestCommit{CID: testCID, Rev: "3m7k6x2abc222", Time: "2026-10-01T00:00:00Z"}}
	knotClient := &testKnot{latestCommit: &atproto.LatestCommit{CID: testCID, Rev: "3m7k6x2def222", Time: "2026-10-02T00:00:00Z"}}
	service := testService(pds, &testGit{}, knotClient)

	accountIdent := &identity.Identity{
		DID:    syntax.DID(accountDID),
		Handle: syntax.Handle("alice.test"),
		Services: map[string]identity.ServiceEndpoint{
			"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: "https://pds.example"},
		},
	}
	repoIdent := &identity.Identity{
		DID: syntax.DID(repoDID),
		Services: map[string]identity.ServiceEndpoint{
			"tangled_knot": {Type: "TangledKnot", URL: "https://knot.example"},
		},
	}
	service.Resolver = actorResolver{
		byHandle: map[string]*identity.Identity{"alice.test": accountIdent},
		byDID: map[string]*identity.Identity{
			accountDID: accountIdent,
			repoDID:    repoIdent,
		},
	}

	acctCommit, err := service.LatestCommit(context.Background(), "alice.test")
	if err != nil {
		t.Fatalf("LatestCommit(account) error = %v", err)
	}
	if acctCommit.HostKind != "pds" || acctCommit.Rev != "3m7k6x2abc222" {
		t.Fatalf("acctCommit = %+v", acctCommit)
	}

	repoCommit, err := service.LatestCommit(context.Background(), repoDID)
	if err != nil {
		t.Fatalf("LatestCommit(repoDID) error = %v", err)
	}
	if repoCommit.HostKind != "knot" || repoCommit.Rev != "3m7k6x2def222" {
		t.Fatalf("repoCommit = %+v", repoCommit)
	}

	// Bare legacy repo DID (advertises only atproto_pds, no tangled_knot) routes to knot via Bobbin.
	const legacyRepoDID = "did:plc:legacyrepodid1234567890"
	legacyIdent := &identity.Identity{
		DID: syntax.DID(legacyRepoDID),
		Services: map[string]identity.ServiceEndpoint{
			"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: "https://knot.example"},
		},
	}
	service.Resolver = actorResolver{
		byHandle: map[string]*identity.Identity{"alice.test": accountIdent},
		byDID: map[string]*identity.Identity{
			accountDID:    accountIdent,
			repoDID:       repoIdent,
			legacyRepoDID: legacyIdent,
		},
	}
	name := "legacy"
	legacyDIDCopy := legacyRepoDID
	service.Appview = testAppview{
		repoByDID: &tangled.Repo{
			OwnerDID: accountDID,
			Value:    tangled.RepoMetadata{Name: &name, Knot: "knot.example", RepoDid: &legacyDIDCopy},
		},
	}
	legacyCommit, err := service.LatestCommit(context.Background(), legacyRepoDID)
	if err != nil {
		t.Fatalf("LatestCommit(legacyRepoDID) error = %v", err)
	}
	if legacyCommit.HostKind != "knot" || legacyCommit.Host != "https://knot.example" {
		t.Fatalf("legacyCommit = %+v, want hostKind=knot", legacyCommit)
	}

	// Bare account DID falls back to PDS when Bobbin returns 404 for getRepoByRepoDid.
	service.Appview = testAppview{
		repoByDIDErr: &atclient.APIError{StatusCode: http.StatusNotFound, Name: "NotFound"},
	}
	bareAcctCommit, err := service.LatestCommit(context.Background(), accountDID)
	if err != nil {
		t.Fatalf("LatestCommit(bare accountDID) error = %v", err)
	}
	if bareAcctCommit.HostKind != "pds" || bareAcctCommit.Rev != "3m7k6x2abc222" {
		t.Fatalf("bareAcctCommit = %+v, want hostKind=pds", bareAcctCommit)
	}

	// PublicOnly blocks loopback/private endpoints even when advertised in a DID doc.
	hit := false
	localServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer localServer.Close()
	localIdent := &identity.Identity{
		DID: syntax.DID(repoDID),
		Services: map[string]identity.ServiceEndpoint{
			"tangled_knot": {Type: "TangledKnot", URL: localServer.URL},
		},
	}
	service.Resolver = actorResolver{byDID: map[string]*identity.Identity{repoDID: localIdent}}
	_, err = service.LatestCommit(context.Background(), repoDID, backend.LatestCommitOptions{PublicOnly: true})
	if err == nil {
		t.Fatal("LatestCommit(PublicOnly=true) reached loopback server")
	}
	if hit {
		t.Fatal("PublicOnly request hit loopback TLS server")
	}
	if !strings.Contains(err.Error(), "unsafe network address") {
		t.Fatalf("LatestCommit(PublicOnly=true) error = %v, want dial-policy rejection", err)
	}
}

func TestCallAPIGetRepeatableFields(t *testing.T) {
	var gotReq tangled.XRPCRequest
	service := &app.Service{
		Appview: testAppview{
			xrpcHook: func(req tangled.XRPCRequest) (*tangled.XRPCResponse, error) {
				gotReq = req
				return &tangled.XRPCResponse{
					Status:      http.StatusOK,
					ContentType: "application/json",
					Body:        []byte(`{"repos":[{"name":"tg"}]}`),
				}, nil
			},
		},
	}

	result, err := service.CallAPI(context.Background(), backend.APIOptions{
		NSID:   "org.tangled.repo.getReposByRepoDids",
		Method: "GET",
		Fields: []string{
			"dids=did:plc:one",
			"dids=did:plc:two",
			"filter=a=b",
			"empty=",
		},
	})
	if err != nil {
		t.Fatalf("CallAPI() error = %v", err)
	}
	if gotReq.NSID != "org.tangled.repo.getReposByRepoDids" || gotReq.Method != http.MethodGet {
		t.Fatalf("req = %+v", gotReq)
	}
	wantQuery := []tangled.XRPCField{
		{Key: "dids", Value: "did:plc:one"},
		{Key: "dids", Value: "did:plc:two"},
		{Key: "filter", Value: "a=b"},
		{Key: "empty", Value: ""},
	}
	if !slices.Equal(gotReq.Query, wantQuery) {
		t.Fatalf("query = %+v, want %+v", gotReq.Query, wantQuery)
	}
	if result.NSID != "org.tangled.repo.getReposByRepoDids" || result.Method != http.MethodGet || result.Status != http.StatusOK {
		t.Fatalf("result = %+v", result)
	}
	if string(result.Data) != `{"repos":[{"name":"tg"}]}` {
		t.Fatalf("Data = %s", result.Data)
	}
	if result.Body != "" || result.Encoding != "" {
		t.Fatalf("unexpected non-JSON fields: encoding=%q body=%q", result.Encoding, result.Body)
	}
}

func TestCallAPIPostJSONValueCoercionAndDuplicates(t *testing.T) {
	var gotBody []byte
	service := &app.Service{
		Appview: testAppview{
			xrpcHook: func(req tangled.XRPCRequest) (*tangled.XRPCResponse, error) {
				if req.Method != http.MethodPost {
					t.Errorf("method = %q, want POST", req.Method)
				}
				gotBody = req.Body
				return &tangled.XRPCResponse{
					Status:      http.StatusOK,
					ContentType: "application/json",
					Body:        []byte(`{"data":{},"output":{"ready":true}}`),
				}, nil
			},
		},
	}

	result, err := service.CallAPI(context.Background(), backend.APIOptions{
		NSID:   "org.tangled.query.enrichResponse",
		Method: "post",
		Fields: []string{
			"xrpc=org.tangled.bobbin.getCoverage",
			`enrich=[{"type":"org.tangled.query.enrichResponse#count","source":"org.tangled.feed.star:subject"}]`,
			"limit=10",
			"bigInt=9007199254740993",
			"active=true",
			"nullable=null",
			`quoted="42"`,
			"blank=",
			"spaces=   ",
			"dup=first",
			"dup=second",
		},
	})
	if err != nil {
		t.Fatalf("CallAPI() error = %v", err)
	}
	if result.Method != http.MethodPost || result.Status != http.StatusOK {
		t.Fatalf("result = %+v", result)
	}

	// Verify exact JSON encoding, including 64-bit integer precision.
	dec := json.NewDecoder(strings.NewReader(string(gotBody)))
	dec.UseNumber()
	var parsed map[string]any
	if err := dec.Decode(&parsed); err != nil {
		t.Fatalf("decode POST body %q: %v", gotBody, err)
	}
	if parsed["xrpc"] != "org.tangled.bobbin.getCoverage" {
		t.Fatalf("xrpc = %#v", parsed["xrpc"])
	}
	if parsed["limit"] != json.Number("10") {
		t.Fatalf("limit = %#v", parsed["limit"])
	}
	if parsed["bigInt"] != json.Number("9007199254740993") {
		t.Fatalf("bigInt = %#v", parsed["bigInt"])
	}
	if active, ok := parsed["active"].(bool); !ok || !active {
		t.Fatalf("active = %#v", parsed["active"])
	}
	if val, exists := parsed["nullable"]; !exists || val != nil {
		t.Fatalf("nullable = %#v (exists=%v)", val, exists)
	}
	if parsed["quoted"] != "42" {
		t.Fatalf("quoted = %#v", parsed["quoted"])
	}
	if parsed["blank"] != "" {
		t.Fatalf("blank = %#v", parsed["blank"])
	}
	if parsed["spaces"] != "   " {
		t.Fatalf("spaces = %#v", parsed["spaces"])
	}
	if parsed["dup"] != "second" {
		t.Fatalf("dup = %#v, want last-wins 'second'", parsed["dup"])
	}
	enrichList, ok := parsed["enrich"].([]any)
	if !ok || len(enrichList) != 1 {
		t.Fatalf("enrich = %#v", parsed["enrich"])
	}
}

func TestCallAPIPostEmptyBodySendsEmptyObject(t *testing.T) {
	var gotBody []byte
	service := &app.Service{
		Appview: testAppview{
			xrpcHook: func(req tangled.XRPCRequest) (*tangled.XRPCResponse, error) {
				gotBody = req.Body
				return &tangled.XRPCResponse{Status: http.StatusNoContent}, nil
			},
		},
	}

	result, err := service.CallAPI(context.Background(), backend.APIOptions{
		NSID:   "org.tangled.query.enrichResponse",
		Method: "post",
	})
	if err != nil {
		t.Fatalf("CallAPI() error = %v", err)
	}
	if string(gotBody) != "{}" {
		t.Fatalf("body = %q, want {}", gotBody)
	}
	if result.Status != http.StatusNoContent || len(result.Data) != 0 || result.Body != "" || result.Encoding != "" {
		t.Fatalf("result = %+v", result)
	}
}

func TestCallAPIResponseVariants(t *testing.T) {
	cases := []struct {
		name         string
		contentType  string
		body         []byte
		wantData     string
		wantEncoding string
		wantBody     string
	}{
		{
			name:        "json with plus-json media type",
			contentType: "application/did+json; charset=utf-8",
			body:        []byte(`  {"id":"did:web:api.tangled.org"}  `),
			wantData:    `{"id":"did:web:api.tangled.org"}`,
		},
		{
			name:        "json without content-type header",
			contentType: "",
			body:        []byte(`[1,2,3]`),
			wantData:    `[1,2,3]`,
		},
		{
			name:         "plain text not treated as json",
			contentType:  "text/plain",
			body:         []byte(`{"literal":"text"}`),
			wantEncoding: "utf-8",
			wantBody:     `{"literal":"text"}`,
		},
		{
			name:         "binary response base64 encoded",
			contentType:  "application/octet-stream",
			body:         []byte{0x00, 0x01, 0xff, 'a'},
			wantEncoding: "base64",
			wantBody:     base64.StdEncoding.EncodeToString([]byte{0x00, 0x01, 0xff, 'a'}),
		},
		{
			name:         "malformed json falls back to utf-8 body",
			contentType:  "application/json",
			body:         []byte("not-json"),
			wantEncoding: "utf-8",
			wantBody:     "not-json",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			service := &app.Service{
				Appview: testAppview{
					xrpcHook: func(tangled.XRPCRequest) (*tangled.XRPCResponse, error) {
						return &tangled.XRPCResponse{
							Status:      http.StatusOK,
							ContentType: tc.contentType,
							Body:        tc.body,
						}, nil
					},
				},
			}
			result, err := service.CallAPI(context.Background(), backend.APIOptions{NSID: "org.tangled.bobbin.getCoverage"})
			if err != nil {
				t.Fatalf("CallAPI() error = %v", err)
			}
			if string(result.Data) != tc.wantData {
				t.Fatalf("Data = %q, want %q", result.Data, tc.wantData)
			}
			if result.Encoding != tc.wantEncoding || result.Body != tc.wantBody {
				t.Fatalf("encoding=%q body=%q, want %q %q", result.Encoding, result.Body, tc.wantEncoding, tc.wantBody)
			}
		})
	}
}

func TestCallAPIValidationErrors(t *testing.T) {
	service := &app.Service{Appview: testAppview{}}
	cases := []struct {
		name string
		opts backend.APIOptions
	}{
		{name: "empty nsid", opts: backend.APIOptions{NSID: ""}},
		{name: "path traversal nsid", opts: backend.APIOptions{NSID: "../_ready"}},
		{name: "query injection nsid", opts: backend.APIOptions{NSID: "org.tangled.bobbin.getCoverage?x=1"}},
		{name: "too few segments", opts: backend.APIOptions{NSID: "org.tangled"}},
		{name: "unsupported method", opts: backend.APIOptions{NSID: "org.tangled.bobbin.getCoverage", Method: "delete"}},
		{name: "field missing equals", opts: backend.APIOptions{NSID: "org.tangled.bobbin.getCoverage", Fields: []string{"nope"}}},
		{name: "field empty key", opts: backend.APIOptions{NSID: "org.tangled.bobbin.getCoverage", Fields: []string{"=val"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := service.CallAPI(context.Background(), tc.opts); err == nil {
				t.Fatalf("CallAPI(%+v) succeeded, want error", tc.opts)
			}
		})
	}
}

type stubJetstream struct {
	events   []tangled.JetstreamEvent
	lastOpts tangled.JetstreamOptions
	onSub    func(context.Context, tangled.JetstreamOptions, func(tangled.JetstreamEvent) error) error
}

func (j *stubJetstream) Subscribe(ctx context.Context, opts tangled.JetstreamOptions, onEvent func(tangled.JetstreamEvent) error) error {
	j.lastOpts = opts
	if j.onSub != nil {
		return j.onSub(ctx, opts, onEvent)
	}
	for _, ev := range j.events {
		if err := onEvent(ev); err != nil {
			if errors.Is(err, tangled.ErrJetstreamStop) {
				return nil
			}
			return err
		}
	}
	return nil
}

type streamResolver struct {
	byHandle map[string]*identity.Identity
	byDID    map[string]*identity.Identity
}

func (r streamResolver) ResolveHandle(_ context.Context, h string) (*identity.Identity, error) {
	if id, ok := r.byHandle[h]; ok {
		return id, nil
	}
	return nil, errors.New("not found")
}

func (r streamResolver) ResolveDID(_ context.Context, did string) (*identity.Identity, error) {
	if id, ok := r.byDID[did]; ok {
		return id, nil
	}
	return nil, errors.New("not found")
}

func (r streamResolver) ResolvePDS(context.Context, string) (string, error) {
	return "https://pds.example", nil
}

func TestStreamEventsDefaultAndActorFilter(t *testing.T) {
	const actorDID = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"
	js := &stubJetstream{
		events: []tangled.JetstreamEvent{
			{
				DID:    actorDID,
				TimeUS: 1_760_000_000_000_000,
				Kind:   "commit",
				Commit: &tangled.JetstreamCommit{
					Operation:  "create",
					Collection: tangled.FeedCommentCollection,
					RKey:       "3m7k",
					CID:        testCID,
					Record:     json.RawMessage(`{"body":{"text":"hi"}}`),
				},
			},
			{
				DID:      actorDID,
				TimeUS:   1_760_000_001_000_000,
				Kind:     "identity",
				Identity: &tangled.JetstreamIdentity{Handle: "alice.test"},
			},
			{
				DID:     actorDID,
				TimeUS:  1_760_000_002_000_000,
				Kind:    "account",
				Account: &tangled.JetstreamAccount{Active: true, Status: "active"},
			},
		},
	}

	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.Jetstream = js
	service.Resolver = streamResolver{
		byHandle: map[string]*identity.Identity{
			"alice.test": {DID: syntax.DID(actorDID), Handle: syntax.Handle("alice.test")},
		},
	}

	// Default stream with no filters subscribes to org.tangled.*.
	var got []backend.StreamEvent
	if err := service.StreamEvents(context.Background(), backend.StreamOptions{Limit: 2}, func(ev backend.StreamEvent) error {
		got = append(got, ev)
		return nil
	}); err != nil {
		t.Fatalf("StreamEvents(default) error = %v", err)
	}
	if !slices.Equal(js.lastOpts.Collections, []string{"org.tangled.*"}) {
		t.Fatalf("default collections = %v, want [org.tangled.*]", js.lastOpts.Collections)
	}
	if len(got) != 2 || got[0].Kind != "commit" || got[1].Kind != "identity" || got[1].Handle != "alice.test" {
		t.Fatalf("got = %+v", got)
	}

	// Actor + RFC3339 --since filter.
	got = nil
	err := service.StreamEvents(context.Background(), backend.StreamOptions{
		Actors: []string{"@alice.test"},
		Since:  "2026-10-01T00:00:00Z",
	}, func(ev backend.StreamEvent) error {
		got = append(got, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("StreamEvents(actor) error = %v", err)
	}
	if !slices.Equal(js.lastOpts.DIDs, []string{actorDID}) || js.lastOpts.Cursor == 0 {
		t.Fatalf("opts = %+v", js.lastOpts)
	}
	if len(got) != 3 || got[2].Active == nil || !*got[2].Active || got[2].Status != "active" {
		t.Fatalf("account event = %+v", got)
	}
}

func TestStreamEventsTicketScopingAndPrivateRepoRejection(t *testing.T) {
	const repoDID = "did:plc:g5uweck3xar3m745g43giuhr"
	const ownerDID = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"
	const editorDID = "did:plc:editor111111111111111111"
	ticketURI := "at://" + repoDID + "/" + tangled.IssueCollection + "/42"
	otherURI := "at://" + repoDID + "/" + tangled.IssueCollection + "/99"
	patchURI := "at://" + repoDID + "/" + tangled.PatchCollection + "/p1"
	patchCommentURI := "at://" + repoDID + "/" + tangled.FeedCommentCollection + "/pc1"

	js := &stubJetstream{
		events: []tangled.JetstreamEvent{
			// Matching ticket edit.
			{
				DID: repoDID, TimeUS: 100, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "update", Collection: tangled.IssueCollection, RKey: "42", CID: testCID},
			},
			// Duplicate replay at same cursor (e.g. reconnect) must be skipped and not counted toward --limit.
			{
				DID: repoDID, TimeUS: 100, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "update", Collection: tangled.IssueCollection, RKey: "42", CID: testCID},
			},
			// Unrelated ticket edit (filtered out).
			{
				DID: repoDID, TimeUS: 101, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "update", Collection: tangled.IssueCollection, RKey: "99", CID: testCID},
			},
			// Matching patch by rkey.
			{
				DID: repoDID, TimeUS: 102, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "create", Collection: tangled.PatchCollection, RKey: "p1", CID: testCID, Record: json.RawMessage(`{"ticket":"42"}`)},
			},
			// Comment targeting the patch round URI (not ticketURI directly).
			{
				DID: repoDID, TimeUS: 103, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "create", Collection: tangled.FeedCommentCollection, RKey: "pc1", CID: testCID, Record: json.RawMessage(`{"subject":{"uri":"` + patchURI + `"}}`)},
			},
			// Recordless delete of that patch comment.
			{
				DID: repoDID, TimeUS: 104, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "delete", Collection: tangled.FeedCommentCollection, RKey: "pc1"},
			},
			// Matching attestation on editor's PDS DID (NOT repoDID).
			{
				DID: editorDID, TimeUS: 105, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "create", Collection: tangled.AttestationCollection, RKey: "a1", CID: testCID, Record: json.RawMessage(`{"subject":{"uri":"` + ticketURI + `"}}`)},
			},
			// Unrelated comment (filtered out).
			{
				DID: repoDID, TimeUS: 106, Kind: "commit",
				Commit: &tangled.JetstreamCommit{Operation: "create", Collection: tangled.FeedCommentCollection, RKey: "c1", CID: testCID, Record: json.RawMessage(`{"subject":{"uri":"` + otherURI + `"}}`)},
			},
		},
	}

	name := "demo"
	repoDIDCopy := repoDID
	repo := &tangled.Repo{
		OwnerDID: ownerDID,
		Value:    tangled.RepoMetadata{Name: &name, Knot: "knot.example", RepoDid: &repoDIDCopy},
	}
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.Jetstream = js
	service.Appview = testAppview{repo: repo}
	service.Resolver = streamResolver{
		byHandle: map[string]*identity.Identity{"alice.test": {DID: syntax.DID(ownerDID), Handle: syntax.Handle("alice.test")}},
		byDID: map[string]*identity.Identity{
			repoDID: {
				DID:      syntax.DID(repoDID),
				Services: map[string]identity.ServiceEndpoint{"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: "https://knot.example"}},
			},
		},
	}

	target := backend.Target{Handle: "alice.test", Repo: "demo"}
	var matched []backend.StreamEvent
	if err := service.StreamEvents(context.Background(), backend.StreamOptions{
		Target:     &target,
		TicketRKey: "42",
	}, func(ev backend.StreamEvent) error {
		matched = append(matched, ev)
		return nil
	}); err != nil {
		t.Fatalf("StreamEvents(ticket) error = %v", err)
	}
	if len(js.lastOpts.DIDs) != 0 {
		t.Fatalf("ticket stream should not restrict wantedDids to repoDID alone, got %v", js.lastOpts.DIDs)
	}
	if len(matched) != 5 {
		t.Fatalf("matched = %d (%+v), want 5 (deduped ticket edit, patch, patch comment, comment delete, attestation)", len(matched), matched)
	}
	if matched[2].URI != patchCommentURI || matched[3].URI != patchCommentURI || matched[3].Operation != "delete" {
		t.Fatalf("patch comment + delete events = %+v", matched)
	}

	// Reconnect replay at same cursor must not consume --limit.
	var limited []backend.StreamEvent
	if err := service.StreamEvents(context.Background(), backend.StreamOptions{
		Target:     &target,
		TicketRKey: "42",
		Limit:      2,
	}, func(ev backend.StreamEvent) error {
		limited = append(limited, ev)
		return nil
	}); err != nil {
		t.Fatalf("StreamEvents(limit=2) error = %v", err)
	}
	if len(limited) != 2 || limited[0].URI != ticketURI || limited[1].URI != patchURI {
		t.Fatalf("limited = %+v, want distinct ticket edit then patch", limited)
	}

	// Private repositories are rejected.
	privateRepo := *repo
	privateRepo.Manifest.Visibility = "private"
	service.Appview = testAppview{repo: &privateRepo}
	if err := service.StreamEvents(context.Background(), backend.StreamOptions{Target: &target}, func(backend.StreamEvent) error { return nil }); err == nil {
		t.Fatal("StreamEvents(private repo) succeeded, want error")
	}
}

func TestStreamEventsCollectionShorthandsAndNoReconnect(t *testing.T) {
	js := &stubJetstream{}
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.Jetstream = js

	if err := service.StreamEvents(context.Background(), backend.StreamOptions{
		Collections: []string{
			"refs,ticket,comment",
			"Reaction, artifact, patch",
			"org.tangled.track.ticket",
			"org.tangled.key.sshKey",
			"org.tangled.graph.*",
		},
		NoReconnect: true,
	}, func(backend.StreamEvent) error { return nil }); err != nil {
		t.Fatalf("StreamEvents() error = %v", err)
	}
	want := []string{
		tangled.RefsCollection,
		tangled.IssueCollection,
		tangled.FeedCommentCollection,
		tangled.FeedReactionCollection,
		tangled.ArtifactCollection,
		tangled.PatchCollection,
		tangled.SSHKeyCollection,
		"org.tangled.graph.*",
	}
	if !slices.Equal(js.lastOpts.Collections, want) {
		t.Fatalf("collections = %v, want %v", js.lastOpts.Collections, want)
	}
	if !js.lastOpts.NoReconnect {
		t.Fatal("NoReconnect = false, want true")
	}

	for _, bad := range [][]string{
		{""},
		{"ticket,"},
		{",comment"},
		{"unknown"},
		{"refs,bogus"},
	} {
		if err := service.StreamEvents(context.Background(), backend.StreamOptions{Collections: bad}, func(backend.StreamEvent) error { return nil }); err == nil {
			t.Errorf("StreamEvents(Collections=%v) succeeded, want error", bad)
		}
	}
}

func TestStreamEventsTicketForwardsNoReconnectAndShorthands(t *testing.T) {
	const repoDID = "did:plc:g5uweck3xar3m745g43giuhr"
	const ownerDID = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"
	name := "demo"
	repoDIDCopy := repoDID
	repo := &tangled.Repo{
		OwnerDID: ownerDID,
		Value:    tangled.RepoMetadata{Name: &name, Knot: "knot.example", RepoDid: &repoDIDCopy},
	}

	js := &stubJetstream{}
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.Jetstream = js
	service.Appview = testAppview{repo: repo}
	service.Resolver = streamResolver{
		byHandle: map[string]*identity.Identity{"alice.test": {DID: syntax.DID(ownerDID), Handle: syntax.Handle("alice.test")}},
		byDID: map[string]*identity.Identity{
			repoDID: {
				DID:      syntax.DID(repoDID),
				Services: map[string]identity.ServiceEndpoint{"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: "https://knot.example"}},
			},
		},
	}

	target := backend.Target{Handle: "alice.test", Repo: "demo"}
	if err := service.StreamEvents(context.Background(), backend.StreamOptions{
		Target:      &target,
		TicketRKey:  "42",
		Collections: []string{"comment,reaction"},
		NoReconnect: true,
	}, func(backend.StreamEvent) error { return nil }); err != nil {
		t.Fatalf("StreamEvents(ticket) error = %v", err)
	}
	want := []string{tangled.FeedCommentCollection, tangled.FeedReactionCollection}
	if !slices.Equal(js.lastOpts.Collections, want) {
		t.Fatalf("ticket collections = %v, want %v", js.lastOpts.Collections, want)
	}
	if !js.lastOpts.NoReconnect {
		t.Fatal("ticket NoReconnect = false, want true")
	}
}

type blockingStreamResolver struct {
	streamResolver
}

func (blockingStreamResolver) ResolveDID(ctx context.Context, _ string) (*identity.Identity, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestStreamEventsTimeout(t *testing.T) {
	service := testService(&testPDS{}, &testGit{}, &testKnot{})

	t.Run("rejects negative timeout", func(t *testing.T) {
		service.Jetstream = &stubJetstream{}
		err := service.StreamEvents(context.Background(), backend.StreamOptions{Timeout: -time.Second}, func(backend.StreamEvent) error { return nil })
		if err == nil {
			t.Fatal("expected error for negative timeout")
		}
	})

	t.Run("returns ErrStreamTimeout on expiration", func(t *testing.T) {
		service.Jetstream = &stubJetstream{
			onSub: func(ctx context.Context, _ tangled.JetstreamOptions, _ func(tangled.JetstreamEvent) error) error {
				<-ctx.Done()
				return ctx.Err()
			},
		}
		err := service.StreamEvents(context.Background(), backend.StreamOptions{Timeout: 20 * time.Millisecond}, func(backend.StreamEvent) error { return nil })
		if !errors.Is(err, backend.ErrStreamTimeout) {
			t.Fatalf("error = %v, want ErrStreamTimeout", err)
		}
	})

	t.Run("limit reached before timeout succeeds", func(t *testing.T) {
		service.Jetstream = &stubJetstream{
			events: []tangled.JetstreamEvent{
				{
					DID:    "did:plc:ewvi7nxzyoun6zhxrhs64oiz",
					TimeUS: 100,
					Kind:   "identity",
					Identity: &tangled.JetstreamIdentity{
						Handle: "alice.test",
					},
				},
			},
		}
		var count int
		err := service.StreamEvents(context.Background(), backend.StreamOptions{
			Limit:   1,
			Timeout: time.Second,
		}, func(backend.StreamEvent) error {
			count++
			return nil
		})
		if err != nil {
			t.Fatalf("StreamEvents() error = %v", err)
		}
		if count != 1 {
			t.Fatalf("count = %d, want 1", count)
		}
	})

	t.Run("parent cancel does not report ErrStreamTimeout", func(t *testing.T) {
		service.Jetstream = &stubJetstream{
			onSub: func(ctx context.Context, _ tangled.JetstreamOptions, _ func(tangled.JetstreamEvent) error) error {
				<-ctx.Done()
				return ctx.Err()
			},
		}
		parentCtx, cancel := context.WithCancel(context.Background())
		cancel()
		err := service.StreamEvents(parentCtx, backend.StreamOptions{Timeout: time.Second}, func(backend.StreamEvent) error { return nil })
		if !errors.Is(err, context.Canceled) || errors.Is(err, backend.ErrStreamTimeout) {
			t.Fatalf("error = %v, want context.Canceled (not ErrStreamTimeout)", err)
		}
	})

	t.Run("shorter parent deadline does not report ErrStreamTimeout", func(t *testing.T) {
		service.Jetstream = &stubJetstream{
			onSub: func(ctx context.Context, _ tangled.JetstreamOptions, _ func(tangled.JetstreamEvent) error) error {
				<-ctx.Done()
				return ctx.Err()
			},
		}
		parentCtx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
		defer cancel()
		err := service.StreamEvents(parentCtx, backend.StreamOptions{Timeout: time.Second}, func(backend.StreamEvent) error { return nil })
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, backend.ErrStreamTimeout) {
			t.Fatalf("error = %v, want context.DeadlineExceeded (not ErrStreamTimeout)", err)
		}
	})

	t.Run("callback error is not masked as timeout", func(t *testing.T) {
		writeErr := errors.New("disk full")
		service.Jetstream = &stubJetstream{
			events: []tangled.JetstreamEvent{
				{
					DID:    "did:plc:ewvi7nxzyoun6zhxrhs64oiz",
					TimeUS: 100,
					Kind:   "identity",
				},
			},
		}
		err := service.StreamEvents(context.Background(), backend.StreamOptions{Timeout: time.Second}, func(backend.StreamEvent) error {
			return writeErr
		})
		if !errors.Is(err, writeErr) || errors.Is(err, backend.ErrStreamTimeout) {
			t.Fatalf("error = %v, want %v", err, writeErr)
		}
	})

	t.Run("callback DeadlineExceeded after stream deadline is not masked as timeout", func(t *testing.T) {
		var streamDone <-chan struct{}
		service.Jetstream = &stubJetstream{onSub: func(ctx context.Context, _ tangled.JetstreamOptions, emit func(tangled.JetstreamEvent) error) error {
			streamDone = ctx.Done()
			return emit(tangled.JetstreamEvent{DID: "did:plc:ewvi7nxzyoun6zhxrhs64oiz", TimeUS: 100, Kind: "identity"})
		}}
		err := service.StreamEvents(context.Background(), backend.StreamOptions{Timeout: 10 * time.Millisecond}, func(backend.StreamEvent) error {
			<-streamDone
			return context.DeadlineExceeded
		})
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, backend.ErrStreamTimeout) {
			t.Fatalf("error = %v, want context.DeadlineExceeded (not ErrStreamTimeout)", err)
		}
	})

	t.Run("DetectTarget CWD resolution obeys stream timeout", func(t *testing.T) {
		const repoDID = "did:plc:g5uweck3xar3m745g43giuhr"
		const ownerDID = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"
		name := "demo"
		repoDIDCopy := repoDID
		repo := &tangled.Repo{
			OwnerDID: ownerDID,
			Value:    tangled.RepoMetadata{Name: &name, Knot: "knot.example", RepoDid: &repoDIDCopy},
		}
		detectService := testService(&testPDS{}, &testGit{
			repoCandidates: []gitutil.RepoContext{{RepoDID: repoDID, KnotHost: "knot.example"}},
		}, &testKnot{})
		detectService.Jetstream = &stubJetstream{}
		detectService.Appview = testAppview{repo: repo}
		detectService.Resolver = blockingStreamResolver{}

		err := detectService.StreamEvents(context.Background(), backend.StreamOptions{
			DetectTarget: true,
			TicketRKey:   "42",
			Timeout:      20 * time.Millisecond,
		}, func(backend.StreamEvent) error { return nil })
		if !errors.Is(err, backend.ErrStreamTimeout) {
			t.Fatalf("error = %v, want ErrStreamTimeout", err)
		}
	})
}
