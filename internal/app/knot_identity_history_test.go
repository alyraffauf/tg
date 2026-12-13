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

func TestRecordHistoryAttestationMatchingAndLegacyRepo(t *testing.T) {
	// Strict CID + optional change matching.
	v1 := knot.RecordVersion{ChangeID: "chg-1", Editor: "did:plc:alice", CID: "bafy-a"}
	v2 := knot.RecordVersion{ChangeID: "chg-2", Editor: "did:plc:alice", CID: "bafy-a"}
	del := knot.RecordVersion{ChangeID: "chg-del", Editor: "did:plc:alice", CID: ""}

	// Same change but wrong CID must NOT match.
	wrongCID := []parsedAttestation{{URI: "at://a/1", Editor: "did:plc:alice", SubjectCID: "bafy-other", Change: "chg-1"}}
	if got := matchVersionAttestation(v1, wrongCID); got != nil {
		t.Fatalf("matched wrong CID: %+v", got)
	}
	// Same CID but explicitly different change must NOT match.
	wrongChange := []parsedAttestation{{URI: "at://a/2", Editor: "did:plc:alice", SubjectCID: "bafy-a", Change: "chg-1"}}
	if got := matchVersionAttestation(v2, wrongChange); got != nil {
		t.Fatalf("matched wrong change ID: %+v", got)
	}
	// Absent change allows CID-only match.
	cidOnly := []parsedAttestation{{URI: "at://a/3", Editor: "did:plc:alice", SubjectCID: "bafy-a"}}
	if got := matchVersionAttestation(v2, cidOnly); got == nil || got.URI != "at://a/3" {
		t.Fatalf("expected CID-only match, got %+v", got)
	}
	// Deletion (empty CID) must never match a strongRef attestation.
	if got := matchVersionAttestation(del, cidOnly); got != nil {
		t.Fatalf("deletion matched attestation: %+v", got)
	}

	// Legacy repo DID (atproto_pds only, no tangled_knot) with manifest at self supports RecordHistory.
	const legacyRepoDID = "did:plc:g5uweck3xar3m745g43giuhr"
	const editorDID = "did:plc:ewvi7nxzyoun6zhxrhs64oiz"
	uri := "at://" + legacyRepoDID + "/org.tangled.track.ticket/1"
	history := &watchHistory{
		knotClient: &testKnot{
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
	service.knot = &testKnotFactory{client: history}
	service.resolver = stubIdentityResolver{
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
			ownerDID: {DID: syntax.DID(ownerDID), Handle: syntax.Handle("alice.test")},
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
	if _, commentErr := service.ViewPull(context.Background(), target, "1", ViewOptions{Comments: true}); commentErr == nil {
		t.Fatal("ViewPull(via=knot, Comments=true) succeeded, want Bobbin error")
	}

	merged, err := service.ListPulls(context.Background(), target, ListOptions{State: "merged"})
	if err != nil {
		t.Fatalf("ListPulls(state=merged) error = %v", err)
	}
	if len(merged.Items) != 1 || merged.Items[0].Title != "Merged PR" || merged.Items[0].State != "merged" {
		t.Fatalf("merged = %+v", merged.Items)
	}

	// Ascending order with limit=1 must return the oldest PR (Merged PR), matching full ascending order.
	ascAll, err := service.ListPulls(context.Background(), target, ListOptions{Order: "asc"})
	if err != nil {
		t.Fatalf("ListPulls(asc) error = %v", err)
	}
	ascOne, err := service.ListPulls(context.Background(), target, ListOptions{Order: "asc", Limit: 1})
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
		knotClient: &testKnot{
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
	service.knot = &testKnotFactory{client: history}
	service.resolver = stubIdentityResolver{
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
	issue, err := service.ViewIssue(context.Background(), Target{RepoDID: repoDID}, "7")
	if err != nil {
		t.Fatalf("ViewIssue(via=knot) error = %v", err)
	}
	if issue.Author.DID != creatorDID || issue.Author.Handle != "creator.test" {
		t.Fatalf("Author = %+v, want original creator %s", issue.Author, creatorDID)
	}
}
