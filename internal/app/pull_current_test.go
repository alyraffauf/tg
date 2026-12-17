package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/internal/gitutil"
	"github.com/alyraffauf/tg/tangled"
)

func makePullListItem(repoDID, rkey, title, state string) tangled.ListItem {
	rec := ticketRecord(title, "Body", "main")
	rec.State = state
	data, err := json.Marshal(rec)
	if err != nil {
		panic(err)
	}
	return tangled.ListItem{
		URI:    "at://" + repoDID + "/" + tangled.IssueCollection + "/" + rkey,
		CID:    testCID,
		Value:  data,
		Author: "did:plc:alice",
		State:  state,
	}
}

func makePatchRound(repoDID, ticketRkey, patchRkey, sourceRepo, sourceBranch string) tangled.Patch {
	var patch tangled.Patch
	patch.URI = "at://" + repoDID + "/" + tangled.PatchCollection + "/" + patchRkey
	patch.CID = testCID
	patch.Value.Ticket = ticketRkey
	patch.Value.Base.OID = strings.Repeat("b", 40)
	patch.Value.Head.OID = strings.Repeat("1", 40)
	if sourceRepo != "" || sourceBranch != "" {
		patch.Value.Source = &struct {
			Repo   string `json:"repo"`
			Branch string `json:"branch"`
		}{
			Repo:   sourceRepo,
			Branch: sourceBranch,
		}
	}
	return patch
}

func defaultCheckoutCandidates() []gitutil.RepoContext {
	return []gitutil.RepoContext{{Handle: "owner.test", Repo: "example"}}
}

func knotTicketRecordOutput(item tangled.ListItem) *atproto.GetRecordOutput {
	var value map[string]any
	if err := json.Unmarshal(item.Value, &value); err != nil {
		panic(err)
	}
	return &atproto.GetRecordOutput{
		URI:   item.URI,
		CID:   cidPointer(),
		Value: value,
	}
}

func TestViewPullInfersCurrentBranchOpenPR(t *testing.T) {
	service, _, _ := migrationService(t)
	git := service.git.(*testGit)
	git.branch = "feat/infer"
	git.repoCandidates = defaultCheckoutCandidates()

	repoDID := "did:plc:repo"
	items := []tangled.ListItem{
		makePullListItem(repoDID, "10", "Other branch PR", "open"),
		makePullListItem(repoDID, "11", "Fork PR same branch", "open"),
		makePullListItem(repoDID, "12", "Renamed away PR", "open"),
		makePullListItem(repoDID, "13", "No patches PR", "open"),
		makePullListItem(repoDID, "14", "Missing patches PR", "open"),
		makePullListItem(repoDID, "15", "Closed PR same branch", "closed"),
		makePullListItem(repoDID, "16", "Matching PR", "open"),
	}
	patchesByURI := map[string][]tangled.Patch{
		items[0].URI: {makePatchRound(repoDID, "10", "p10", repoDID, "other")},
		items[1].URI: {makePatchRound(repoDID, "11", "p11", "did:plc:fork", "feat/infer")},
		items[2].URI: {
			makePatchRound(repoDID, "12", "p12a", repoDID, "feat/infer"),
			makePatchRound(repoDID, "12", "p12b", repoDID, "renamed-branch"),
		},
		items[3].URI: {},
		items[5].URI: {makePatchRound(repoDID, "15", "p15", repoDID, "feat/infer")},
		items[6].URI: {
			makePatchRound(repoDID, "16", "p16a", repoDID, "old-name"),
			makePatchRound(repoDID, "16", "p16b", "", "feat/infer"),
		},
	}

	var gotListOpts tangled.ListOpts
	view := service.appview.(testAppview)
	view.listPullsHook = func(opts tangled.ListOpts) (*tangled.List, error) {
		gotListOpts = opts
		return &tangled.List{Items: items}, nil
	}
	view.listPatchesHook = func(uri string) ([]tangled.Patch, error) {
		if uri == items[4].URI {
			return nil, &atclient.APIError{StatusCode: http.StatusNotFound, Name: "RecordNotFound"}
		}
		return patchesByURI[uri], nil
	}
	view.getTicketHook = func(uri string) (*tangled.ListItem, error) {
		if uri != items[6].URI {
			return nil, errors.New("unexpected ticket lookup: " + uri)
		}
		return &items[6], nil
	}
	service.appview = view

	result, err := service.ViewPull(context.Background(), migrationTarget(), "", ViewOptions{RepoDir: "/tmp/checkout"})
	if err != nil {
		t.Fatalf("ViewPull() error = %v", err)
	}
	if gotListOpts.State != "open" || gotListOpts.MaxItems != 0 {
		t.Fatalf("ListPulls opts = %+v, want open with no MaxItems cap", gotListOpts)
	}
	if git.branchDir != "/tmp/checkout" || git.detectDir != "/tmp/checkout" || git.detectBranch != "feat/infer" {
		t.Fatalf("branchDir=%q detectDir=%q detectBranch=%q, want /tmp/checkout and feat/infer", git.branchDir, git.detectDir, git.detectBranch)
	}
	if result.Rkey != "16" || result.Title != "Matching PR" || result.SourceBranch != "feat/infer" {
		t.Fatalf("ViewPull() = %+v, want rkey 16", result)
	}
}

func TestViewPullInfersForkPRFromCheckoutOrExplicitSource(t *testing.T) {
	for _, explicitSource := range []bool{false, true} {
		name := "from checkout"
		if explicitSource {
			name = "from explicit source"
		}
		t.Run(name, func(t *testing.T) {
			service, _, source := publishedForkService(t)
			git := service.git.(*testGit)
			git.branch = "feature"
			if !explicitSource {
				git.repoCandidates = []gitutil.RepoContext{{Handle: "owner.test", Repo: "fork"}}
			}

			repoDID := "did:plc:repo"
			upstreamPR := makePullListItem(repoDID, "10", "Upstream feature PR", "open")
			forkPR := makePullListItem(repoDID, "11", "Fork feature PR", "open")

			view := service.appview.(testAppview)
			view.pulls = &tangled.List{Items: []tangled.ListItem{upstreamPR, forkPR}}
			view.listPatchesHook = func(uri string) ([]tangled.Patch, error) {
				switch uri {
				case upstreamPR.URI:
					return []tangled.Patch{makePatchRound(repoDID, "10", "p10", repoDID, "feature")}, nil
				case forkPR.URI:
					return []tangled.Patch{makePatchRound(repoDID, "11", "p11", "did:plc:fork", "feature")}, nil
				default:
					return nil, nil
				}
			}
			view.getTicketHook = func(uri string) (*tangled.ListItem, error) {
				if uri != forkPR.URI {
					return nil, errors.New("unexpected ticket lookup: " + uri)
				}
				return &forkPR, nil
			}
			service.appview = view

			opts := ViewOptions{RepoDir: "/tmp/fork"}
			if explicitSource {
				opts.Source = &source
			}
			result, err := service.ViewPull(context.Background(), migrationTarget(), "", opts)
			if err != nil {
				t.Fatalf("ViewPull() error = %v", err)
			}
			if result.Rkey != "11" || result.Title != "Fork feature PR" {
				t.Fatalf("ViewPull() = %+v, want fork PR 11", result)
			}
		})
	}
}

func TestViewPullCurrentBranchErrors(t *testing.T) {
	repoDID := "did:plc:repo"
	pr1 := makePullListItem(repoDID, "21", "First PR", "open")
	pr2 := makePullListItem(repoDID, "22", "Second PR", "open")
	patchErr := errors.New("appview 500")

	tests := []struct {
		name       string
		branchErr  error
		candidates []gitutil.RepoContext
		detectErr  error
		items      []tangled.ListItem
		patches    func(string) ([]tangled.Patch, error)
		wantErr    string
		wantIs     error
	}{
		{
			name:       "detached HEAD",
			branchErr:  errors.New("no current branch (detached HEAD)"),
			candidates: defaultCheckoutCandidates(),
			wantErr:    "detached HEAD",
		},
		{
			name:      "unresolvable checkout source without --source-repo",
			detectErr: errors.New("no Tangled remote candidate found"),
			wantErr:   "pass --source-repo or a pull request record key",
		},
		{
			name: "ambiguous multi-push destination without --source-repo",
			candidates: []gitutil.RepoContext{
				{Handle: "owner.test", Repo: "example"},
				{Handle: "owner.test", Repo: "fork"},
			},
			wantErr: "resolves to multiple Tangled repositories",
		},
		{
			name:       "no open pull requests",
			candidates: defaultCheckoutCandidates(),
			items:      nil,
			wantErr:    `no open pull request for branch "feature" in owner.test/example`,
		},
		{
			name:       "multiple matching open pull requests",
			candidates: defaultCheckoutCandidates(),
			items:      []tangled.ListItem{pr1, pr2},
			patches: func(uri string) ([]tangled.Patch, error) {
				rkey := extractRKey(uri)
				return []tangled.Patch{makePatchRound(repoDID, rkey, "p"+rkey, repoDID, "feature")}, nil
			},
			wantErr: `multiple open pull requests for branch "feature" in owner.test/example: 21, 22`,
		},
		{
			name:       "patch lookup failure does not hide ambiguity",
			candidates: defaultCheckoutCandidates(),
			items:      []tangled.ListItem{pr1, pr2},
			patches: func(uri string) ([]tangled.Patch, error) {
				if uri == pr2.URI {
					return nil, patchErr
				}
				return []tangled.Patch{makePatchRound(repoDID, "21", "p21", repoDID, "feature")}, nil
			},
			wantErr: "read patches for pull request 22",
			wantIs:  patchErr,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			service, _, _ := publishedForkService(t)
			git := service.git.(*testGit)
			git.branch = "feature"
			git.branchErr = tc.branchErr
			git.repoCandidates = tc.candidates
			git.detectErr = tc.detectErr

			view := service.appview.(testAppview)
			view.pulls = &tangled.List{Items: tc.items}
			view.listPatchesHook = tc.patches
			service.appview = view

			_, err := service.ViewPull(context.Background(), migrationTarget(), "")
			if err == nil {
				t.Fatalf("ViewPull() succeeded, want error containing %q", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ViewPull() error = %q, want substring %q", err.Error(), tc.wantErr)
			}
			if tc.wantIs != nil && !errors.Is(err, tc.wantIs) {
				t.Fatalf("ViewPull() error = %v, want wrapped %v", err, tc.wantIs)
			}
		})
	}
}

func TestViewPullDirectViaKnotInfersCurrentBranch(t *testing.T) {
	const (
		repoDID  = "did:plc:directrepodirectrepodirectre"
		ownerDID = "did:plc:ownerownerownerownerownerown"
	)
	pr1URI := "at://" + repoDID + "/" + tangled.IssueCollection + "/1"
	pr2URI := "at://" + repoDID + "/" + tangled.IssueCollection + "/2"

	closedPR := map[string]any{
		"$type":         tangled.IssueCollection,
		"title":         map[string]any{"text": "Closed PR"},
		"state":         "closed",
		"targetBranch":  "master",
		"createdAt":     "2026-10-01T00:00:00Z",
		"x-tngl-editor": ownerDID,
	}
	openPR := map[string]any{
		"$type":         tangled.IssueCollection,
		"title":         map[string]any{"text": "Open Direct PR"},
		"body":          map[string]any{"text": "Details"},
		"state":         "open",
		"targetBranch":  "master",
		"createdAt":     "2026-10-05T00:00:00Z",
		"x-tngl-editor": ownerDID,
	}
	closedPatch := map[string]any{
		"$type":     tangled.PatchCollection,
		"ticket":    "1",
		"base":      map[string]any{"oid": strings.Repeat("a", 40)},
		"head":      map[string]any{"oid": strings.Repeat("b", 40)},
		"source":    map[string]any{"branch": "feat/direct"},
		"createdAt": "2026-10-01T01:00:00Z",
	}
	openPatchOld := map[string]any{
		"$type":     tangled.PatchCollection,
		"ticket":    pr2URI,
		"base":      map[string]any{"oid": strings.Repeat("a", 40)},
		"head":      map[string]any{"oid": strings.Repeat("c", 40)},
		"source":    map[string]any{"branch": "old-branch"},
		"createdAt": "2026-10-05T01:00:00Z",
	}
	openPatchLatest := map[string]any{
		"$type":     tangled.PatchCollection,
		"ticket":    "2",
		"base":      map[string]any{"oid": strings.Repeat("a", 40)},
		"head":      map[string]any{"oid": strings.Repeat("d", 40)},
		"source":    map[string]any{"repo": repoDID, "branch": "feat/direct"},
		"createdAt": "2026-10-05T02:00:00Z",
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
			tangled.IssueCollection + "/2": {
				URI:   pr2URI,
				Value: openPR,
			},
		},
		listRecordsByCollection: map[string][]atproto.RecordItem{
			tangled.IssueCollection: {
				{URI: pr2URI, CID: testCID, Value: openPR},
				{URI: pr1URI, CID: testCID, Value: closedPR},
			},
			tangled.PatchCollection: {
				{URI: "at://" + repoDID + "/" + tangled.PatchCollection + "/p1", CID: testCID, Value: closedPatch},
				{URI: "at://" + repoDID + "/" + tangled.PatchCollection + "/p2a", CID: testCID, Value: openPatchOld},
				{URI: "at://" + repoDID + "/" + tangled.PatchCollection + "/p2b", CID: testCID, Value: openPatchLatest},
			},
		},
	}

	service := testService(&testPDS{}, &testGit{
		branch:         "feat/direct",
		repoCandidates: []gitutil.RepoContext{{RepoDID: repoDID}},
	}, k)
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

	pr, err := service.ViewPull(context.Background(), Target{RepoDID: repoDID}, "")
	if err != nil {
		t.Fatalf("ViewPull(via=knot) error = %v", err)
	}
	if pr.Rkey != "2" || pr.Title != "Open Direct PR" || pr.SourceBranch != "feat/direct" || pr.RoundCount != 2 {
		t.Fatalf("ViewPull(via=knot) = %+v", pr)
	}
}

func TestUpdatePullRoundInfersCurrentBranchSameRepoAndEmptySourceDID(t *testing.T) {
	for _, patchSourceRepo := range []string{"did:plc:repo", ""} {
		name := "explicit source repo"
		if patchSourceRepo == "" {
			name = "empty source repo falls back to target"
		}
		t.Run(name, func(t *testing.T) {
			service, _, origin := migrationService(t)
			git := service.git.(*testGit)
			git.branch = "feature"
			git.repoCandidates = defaultCheckoutCandidates()

			repoDID := "did:plc:repo"
			otherPR := makePullListItem(repoDID, "10", "Other PR", "open")
			matchingPR := makePullListItem(repoDID, "42", "Feature PR", "open")
			origin.records = map[string]*atproto.GetRecordOutput{
				tangled.IssueCollection + "/42": knotTicketRecordOutput(matchingPR),
			}

			view := service.appview.(testAppview)
			view.pulls = &tangled.List{Items: []tangled.ListItem{otherPR, matchingPR}}
			view.listPatchesHook = func(uri string) ([]tangled.Patch, error) {
				switch uri {
				case otherPR.URI:
					return []tangled.Patch{makePatchRound(repoDID, "10", "p10", repoDID, "other")}, nil
				case matchingPR.URI:
					return []tangled.Patch{makePatchRound(repoDID, "42", "p42", patchSourceRepo, "feature")}, nil
				default:
					return nil, nil
				}
			}
			view.getTicketHook = func(uri string) (*tangled.ListItem, error) {
				if uri != matchingPR.URI {
					return nil, errors.New("unexpected ticket: " + uri)
				}
				return &matchingPR, nil
			}
			service.appview = view

			result, err := service.UpdatePullRound(context.Background(), UpdatePullRoundInput{
				Target:  migrationTarget(),
				RepoDir: "/tmp/repo",
			})
			if err != nil {
				t.Fatalf("UpdatePullRound() error = %v", err)
			}
			if result.Rkey != "42" {
				t.Fatalf("result.Rkey = %q, want 42", result.Rkey)
			}
			if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "org.tangled.review.submitPatch" {
				t.Fatalf("procedureMethods = %v", origin.procedureMethods)
			}
			patch := origin.procedureInputs[0]["patch"].(map[string]any)
			if patch["ticket"] != "42" || patch["sourceRepo"] != repoDID || patch["sourceBranch"] != "feature" {
				t.Fatalf("submitted patch = %+v", patch)
			}
		})
	}
}

func TestUpdatePullRoundForkCheckoutWithoutSourceRepoNeverSelectsUpstreamPR(t *testing.T) {
	service, origin, _ := publishedForkService(t)
	git := service.git.(*testGit)
	git.branch = "feature"
	git.repoCandidates = []gitutil.RepoContext{{Handle: "owner.test", Repo: "fork"}}

	repoDID := "did:plc:repo"
	upstreamPR := makePullListItem(repoDID, "50", "Upstream feature PR", "open")

	view := service.appview.(testAppview)
	view.pulls = &tangled.List{Items: []tangled.ListItem{upstreamPR}}
	view.listPatchesHook = func(string) ([]tangled.Patch, error) {
		return []tangled.Patch{makePatchRound(repoDID, "50", "p50", repoDID, "feature")}, nil
	}
	service.appview = view

	_, err := service.UpdatePullRound(context.Background(), UpdatePullRoundInput{
		Target: migrationTarget(),
	})
	if err == nil || !strings.Contains(err.Error(), `no open pull request for branch "feature" from owner.test/fork in owner.test/example`) {
		t.Fatalf("UpdatePullRound() error = %v", err)
	}
	if len(origin.procedureMethods) != 0 {
		t.Fatalf("unexpected writes to upstream PR: %v", origin.procedureMethods)
	}
}

func TestUpdatePullRoundInfersCurrentBranchForFork(t *testing.T) {
	service, origin, source := publishedForkService(t)
	git := service.git.(*testGit)
	branchCalls := 0
	git.branchHook = func(string) (string, error) {
		branchCalls++
		if branchCalls == 1 {
			return "feature", nil
		}
		return "switched-branch", nil
	}
	git.commits = map[string]string{
		"upstream/main":         strings.Repeat("b", 40),
		"feature":               strings.Repeat("a", 40),
		"switched-branch":       strings.Repeat("c", 40),
		strings.Repeat("b", 40): strings.Repeat("b", 40),
	}

	repoDID := "did:plc:repo"
	sameRepoPR := makePullListItem(repoDID, "50", "Same-repo PR", "open")
	forkPR := makePullListItem(repoDID, "51", "Fork PR", "open")
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.IssueCollection + "/51": knotTicketRecordOutput(forkPR),
	}

	view := service.appview.(testAppview)
	view.pulls = &tangled.List{Items: []tangled.ListItem{sameRepoPR, forkPR}}
	view.refs = map[string]map[string]string{
		"did:plc:repo": {"refs/heads/main": strings.Repeat("b", 40)},
		"did:plc:fork": {
			"refs/heads/feature":         strings.Repeat("a", 40),
			"refs/heads/switched-branch": strings.Repeat("c", 40),
		},
	}
	view.listPatchesHook = func(uri string) ([]tangled.Patch, error) {
		switch uri {
		case sameRepoPR.URI:
			return []tangled.Patch{makePatchRound(repoDID, "50", "p50", repoDID, "feature")}, nil
		case forkPR.URI:
			return []tangled.Patch{makePatchRound(repoDID, "51", "p51", "did:plc:fork", "feature")}, nil
		default:
			return nil, nil
		}
	}
	view.getTicketHook = func(uri string) (*tangled.ListItem, error) {
		if uri != forkPR.URI {
			return nil, errors.New("unexpected ticket: " + uri)
		}
		return &forkPR, nil
	}
	service.appview = view

	result, err := service.UpdatePullRound(context.Background(), UpdatePullRoundInput{
		Target: migrationTarget(),
		Source: &source,
		Base:   "upstream/main",
	})
	if err != nil {
		t.Fatalf("UpdatePullRound() error = %v", err)
	}
	if result.Rkey != "51" {
		t.Fatalf("result.Rkey = %q, want 51", result.Rkey)
	}
	if branchCalls != 1 {
		t.Fatalf("CurrentBranch calls = %d, want 1 (inferred branch must be reused)", branchCalls)
	}
	patch := origin.procedureInputs[0]["patch"].(map[string]any)
	if patch["ticket"] != "51" || patch["sourceRepo"] != "did:plc:fork" || patch["sourceBranch"] != "feature" {
		t.Fatalf("submitted patch = %+v", patch)
	}
}

func TestUpdatePullRoundRevalidatesInferredMatchBeforeSubmitting(t *testing.T) {
	repoDID := "did:plc:repo"
	tests := []struct {
		name          string
		rereadState   string
		rereadBranch  string
		wantErrSubstr string
	}{
		{
			name:          "ticket closed after inference",
			rereadState:   "closed",
			rereadBranch:  "feature",
			wantErrSubstr: `cannot update closed pull request`,
		},
		{
			name:          "ticket merged after inference",
			rereadState:   "completed",
			rereadBranch:  "feature",
			wantErrSubstr: `cannot update merged pull request`,
		},
		{
			name:          "latest patch changed branch after inference",
			rereadState:   "open",
			rereadBranch:  "other-branch",
			wantErrSubstr: `inferred pull request 42 no longer matches branch "feature"`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			service, _, origin := migrationService(t)
			git := service.git.(*testGit)
			git.branch = "feature"
			git.repoCandidates = defaultCheckoutCandidates()

			openPR := makePullListItem(repoDID, "42", "Feature PR", "open")
			rereadPR := makePullListItem(repoDID, "42", "Feature PR", tc.rereadState)
			origin.records = map[string]*atproto.GetRecordOutput{
				tangled.IssueCollection + "/42": knotTicketRecordOutput(rereadPR),
			}

			patchCalls := 0
			view := service.appview.(testAppview)
			view.pulls = &tangled.List{Items: []tangled.ListItem{openPR}}
			view.listPatchesHook = func(string) ([]tangled.Patch, error) {
				patchCalls++
				if patchCalls == 1 {
					return []tangled.Patch{makePatchRound(repoDID, "42", "p42a", repoDID, "feature")}, nil
				}
				return []tangled.Patch{
					makePatchRound(repoDID, "42", "p42a", repoDID, "feature"),
					makePatchRound(repoDID, "42", "p42b", repoDID, tc.rereadBranch),
				}, nil
			}
			view.getTicketHook = func(string) (*tangled.ListItem, error) {
				return &rereadPR, nil
			}
			service.appview = view

			_, err := service.UpdatePullRound(context.Background(), UpdatePullRoundInput{
				Target: migrationTarget(),
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantErrSubstr) {
				t.Fatalf("UpdatePullRound() error = %v, want substring %q", err, tc.wantErrSubstr)
			}
			if len(origin.procedureMethods) != 0 {
				t.Fatalf("unexpected writes after stale inference: %v", origin.procedureMethods)
			}
		})
	}
}

func TestUpdatePullRoundDirectViaKnotUsesKnotPatchesOverStaleBobbin(t *testing.T) {
	const (
		repoDID  = "did:plc:repo"
		ownerDID = "did:plc:owner"
	)
	prURI := "at://" + repoDID + "/" + tangled.IssueCollection + "/7"
	openPR := map[string]any{
		"$type":         tangled.IssueCollection,
		"title":         map[string]any{"text": "Direct PR"},
		"state":         "open",
		"targetBranch":  "main",
		"createdAt":     "2026-10-05T00:00:00Z",
		"x-tngl-editor": ownerDID,
	}
	knotPatch := map[string]any{
		"$type":     tangled.PatchCollection,
		"ticket":    "7",
		"base":      map[string]any{"oid": strings.Repeat("b", 40)},
		"head":      map[string]any{"oid": strings.Repeat("1", 40)},
		"source":    map[string]any{"repo": repoDID, "branch": "feat/direct"},
		"createdAt": "2026-10-05T02:00:00Z",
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
			tangled.IssueCollection + "/7": {
				URI:   prURI,
				Value: openPR,
			},
		},
		listRecordsByCollection: map[string][]atproto.RecordItem{
			tangled.IssueCollection: {
				{URI: prURI, CID: testCID, Value: openPR},
			},
			tangled.PatchCollection: {
				{URI: "at://" + repoDID + "/" + tangled.PatchCollection + "/p7", CID: testCID, Value: knotPatch},
			},
		},
	}

	git := &testGit{
		branch:         "feat/direct",
		commit:         strings.Repeat("a", 40),
		repoCandidates: []gitutil.RepoContext{{RepoDID: repoDID}},
	}
	pds := &testPDS{claims: map[string]string{"direct-repo": repoDID}}
	service := testService(pds, git, k)
	service.attestationDirectory = t.TempDir()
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
	view := service.appview.(testAppview)
	view.listPatchesHook = func(string) ([]tangled.Patch, error) {
		// Simulate divergent/stale Bobbin round that must NOT be used under --via knot.
		return []tangled.Patch{makePatchRound(repoDID, "7", "stale", repoDID, "stale-branch")}, nil
	}
	view.refs = map[string]map[string]string{
		repoDID: {
			"refs/heads/main":        strings.Repeat("b", 40),
			"refs/heads/feat/direct": strings.Repeat("a", 40),
		},
	}
	service.appview = view
	if err := service.SetReadVia("knot"); err != nil {
		t.Fatal(err)
	}

	result, err := service.UpdatePullRound(context.Background(), UpdatePullRoundInput{
		Target: Target{RepoDID: repoDID},
	})
	if err != nil {
		t.Fatalf("UpdatePullRound(via=knot) error = %v", err)
	}
	if result.Rkey != "7" {
		t.Fatalf("result.Rkey = %q, want 7", result.Rkey)
	}
	patch := k.procedureInputs[0]["patch"].(map[string]any)
	if patch["ticket"] != "7" || patch["sourceBranch"] != "feat/direct" {
		t.Fatalf("submitted patch = %+v", patch)
	}
}

func TestUpdatePullRoundInferenceFailureDoesNotWrite(t *testing.T) {
	service, _, origin := migrationService(t)
	git := service.git.(*testGit)
	git.repoCandidates = defaultCheckoutCandidates()

	view := service.appview.(testAppview)
	view.pulls = &tangled.List{}
	service.appview = view

	_, err := service.UpdatePullRound(context.Background(), UpdatePullRoundInput{
		Target: migrationTarget(),
	})
	if err == nil || !strings.Contains(err.Error(), `no open pull request for branch "feature"`) {
		t.Fatalf("UpdatePullRound() error = %v", err)
	}
	if len(origin.procedureMethods) != 0 {
		t.Fatalf("unexpected writes: %v", origin.procedureMethods)
	}
}

func TestPullWebURLInfersCurrentBranch(t *testing.T) {
	service, _, forkSource := publishedForkService(t)
	git := service.git.(*testGit)
	git.branch = "feat/web"
	git.repoCandidates = defaultCheckoutCandidates()

	repoDID := "did:plc:repo"
	forkDID := "did:plc:fork"
	sameRepoItem := makePullListItem(repoDID, "16", "Same repo PR", "open")
	forkItem := makePullListItem(repoDID, "17", "Fork PR", "open")

	view := service.appview.(testAppview)
	view.pulls = &tangled.List{Items: []tangled.ListItem{sameRepoItem, forkItem}}
	view.getTicketHook = func(uri string) (*tangled.ListItem, error) {
		switch uri {
		case sameRepoItem.URI:
			return &sameRepoItem, nil
		case forkItem.URI:
			return &forkItem, nil
		default:
			return nil, &testNotFoundError{}
		}
	}
	view.listPatchesHook = func(ticketURI string) ([]tangled.Patch, error) {
		switch ticketURI {
		case sameRepoItem.URI:
			return []tangled.Patch{makePatchRound(repoDID, "16", "p16", repoDID, "feat/web")}, nil
		case forkItem.URI:
			return []tangled.Patch{makePatchRound(repoDID, "17", "p17", forkDID, "feat/web")}, nil
		default:
			return nil, nil
		}
	}
	service.appview = view

	got, err := service.PullWebURL(context.Background(), migrationTarget(), "", ViewOptions{RepoDir: "/work"})
	if err != nil {
		t.Fatalf("PullWebURL(inferred) error = %v", err)
	}
	if got != "https://tangled.org/owner.test/example/pulls/16" {
		t.Fatalf("PullWebURL(inferred) = %q, want https://tangled.org/owner.test/example/pulls/16", got)
	}
	if git.branchDir != "/work" {
		t.Fatalf("CurrentBranch dir = %q, want /work", git.branchDir)
	}

	gotFork, err := service.PullWebURL(context.Background(), migrationTarget(), "", ViewOptions{
		RepoDir: "/work",
		Source:  &forkSource,
	})
	if err != nil {
		t.Fatalf("PullWebURL(inferred fork) error = %v", err)
	}
	if gotFork != "https://tangled.org/owner.test/example/pulls/17" {
		t.Fatalf("PullWebURL(inferred fork) = %q, want https://tangled.org/owner.test/example/pulls/17", gotFork)
	}

	if _, err := service.PullWebURL(context.Background(), migrationTarget(), ""); err == nil {
		t.Fatal("PullWebURL(empty rkey without options) succeeded, want error")
	}
}
