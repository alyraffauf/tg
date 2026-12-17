package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/internal/gitutil"
	"github.com/alyraffauf/tg/tangled"
)

func testPatch(rkey, base, head, sourceRepo, sourceBranch string) tangled.Patch {
	patch := tangled.Patch{
		URI: "at://did:plc:repo/" + tangled.PatchCollection + "/" + rkey,
		CID: testCID,
	}
	patch.Value.Ticket = "3m2zq4c6pmk2a"
	patch.Value.Base.OID = base
	patch.Value.Head.OID = head
	patch.Value.CreatedAt = "2026-10-01T00:00:00Z"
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

func pullUpdateService(t *testing.T, patches []tangled.Patch) (*Service, *testKnot) {
	t.Helper()
	service, _, origin := migrationService(t)
	view := service.appview.(testAppview)
	view.ticket = &ticketList(true).Items[0]
	view.patches = patches
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.IssueCollection + "/3m2zq4c6pmk2a": {
			URI:   view.ticket.URI,
			CID:   cidPointer(),
			Value: ticketRecord("Example", "Body", "main"),
		},
	}
	service.appview = view
	return service, origin
}

func TestUpdatePullRoundAfterGuard(t *testing.T) {
	base := strings.Repeat("b", 40)
	head0 := strings.Repeat("1", 40)
	head1 := strings.Repeat("2", 40)
	head2 := strings.Repeat("3", 40)

	t.Run("matches version 0", func(t *testing.T) {
		service, origin := pullUpdateService(t, []tangled.Patch{
			testPatch("p0", base, head0, "did:plc:repo", "feature"),
		})
		view := service.appview.(testAppview)
		view.refs = map[string]map[string]string{
			"did:plc:repo": {"refs/heads/main": base, "refs/heads/feature": head1},
		}
		service.appview = view
		after := 0
		res, err := service.UpdatePullRound(t.Context(), UpdatePullRoundInput{
			Target: migrationTarget(),
			Rkey:   "3m2zq4c6pmk2a",
			After:  &after,
		})
		if err != nil {
			t.Fatalf("UpdatePullRound() error = %v", err)
		}
		if res.Version != 1 {
			t.Fatalf("Version = %d, want 1", res.Version)
		}
		if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "org.tangled.review.submitPatch" {
			t.Fatalf("writes = %v", origin.procedureMethods)
		}
	})

	t.Run("matches version 1", func(t *testing.T) {
		service, _ := pullUpdateService(t, []tangled.Patch{
			testPatch("p0", base, head0, "did:plc:repo", "feature"),
			testPatch("p1", base, head1, "did:plc:repo", "feature"),
		})
		view := service.appview.(testAppview)
		view.refs = map[string]map[string]string{
			"did:plc:repo": {"refs/heads/main": base, "refs/heads/feature": head2},
		}
		service.appview = view
		after := 1
		res, err := service.UpdatePullRound(t.Context(), UpdatePullRoundInput{
			Target: migrationTarget(),
			Rkey:   "3m2zq4c6pmk2a",
			After:  &after,
		})
		if err != nil {
			t.Fatalf("UpdatePullRound() error = %v", err)
		}
		if res.Version != 2 {
			t.Fatalf("Version = %d, want 2", res.Version)
		}
	})

	t.Run("rejects stale version without writing", func(t *testing.T) {
		service, origin := pullUpdateService(t, []tangled.Patch{
			testPatch("p0", base, head0, "did:plc:repo", "feature"),
			testPatch("p1", base, head1, "did:plc:repo", "feature"),
		})
		after := 0
		_, err := service.UpdatePullRound(t.Context(), UpdatePullRoundInput{
			Target: migrationTarget(),
			Rkey:   "3m2zq4c6pmk2a",
			Head:   head2,
			After:  &after,
		})
		var conflict *PullRoundConflictError
		if !errors.As(err, &conflict) || !conflict.HasLatest || conflict.Latest != 1 || conflict.Expected != 0 {
			t.Fatalf("err = %v, want PullRoundConflictError(latest=1, expected=0)", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected writes: %v", origin.procedureMethods)
		}
	})

	t.Run("rejects after when no patches exist", func(t *testing.T) {
		service, origin := pullUpdateService(t, []tangled.Patch{})
		after := 0
		_, err := service.UpdatePullRound(t.Context(), UpdatePullRoundInput{
			Target: migrationTarget(),
			Rkey:   "3m2zq4c6pmk2a",
			Head:   head0,
			After:  &after,
		})
		var conflict *PullRoundConflictError
		if !errors.As(err, &conflict) || conflict.HasLatest || conflict.Expected != 0 {
			t.Fatalf("err = %v, want PullRoundConflictError(hasLatest=false, expected=0)", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected writes: %v", origin.procedureMethods)
		}
	})

	t.Run("rejects negative after", func(t *testing.T) {
		service, origin := pullUpdateService(t, []tangled.Patch{})
		after := -1
		if _, err := service.UpdatePullRound(t.Context(), UpdatePullRoundInput{
			Target: migrationTarget(),
			Rkey:   "3m2zq4c6pmk2a",
			After:  &after,
		}); err == nil || !strings.Contains(err.Error(), "--after") {
			t.Fatalf("err = %v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected writes: %v", origin.procedureMethods)
		}
	})
}

func TestUpdatePullRoundExplicitRevisionsWithoutCheckout(t *testing.T) {
	for _, tc := range []struct {
		name string
		base string
		head string
	}{
		{
			name: "sha1 uppercase normalized",
			base: strings.Repeat("A", 40),
			head: strings.Repeat("F", 40),
		},
		{
			name: "sha256 full hashes",
			base: strings.Repeat("1", 64),
			head: strings.Repeat("2", 64),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, origin := pullUpdateService(t, []tangled.Patch{
				testPatch("p0", strings.Repeat("0", len(tc.base)), strings.Repeat("9", len(tc.head)), "did:plc:repo", "fix-crash"),
			})
			// Ensure no local git calls are attempted for full hashes.
			service.git = nil
			view := service.appview.(testAppview)
			view.mergeBaseHook = func([]string, string, string) {
				t.Fatal("GetMergeBase called despite explicit --base")
			}
			service.appview = view

			res, err := service.UpdatePullRound(t.Context(), UpdatePullRoundInput{
				Target: migrationTarget(),
				Rkey:   "3m2zq4c6pmk2a",
				Base:   tc.base,
				Head:   tc.head,
			})
			if err != nil {
				t.Fatalf("UpdatePullRound() error = %v", err)
			}
			if res.Version != 1 {
				t.Fatalf("Version = %d, want 1", res.Version)
			}
			patch := origin.procedureInputs[0]["patch"].(map[string]any)
			if patch["base"].(map[string]any)["oid"] != strings.ToLower(tc.base) {
				t.Fatalf("base = %+v", patch["base"])
			}
			if patch["head"].(map[string]any)["oid"] != strings.ToLower(tc.head) {
				t.Fatalf("head = %+v", patch["head"])
			}
			if patch["sourceBranch"] != "fix-crash" {
				t.Fatalf("sourceBranch = %v, want fix-crash", patch["sourceBranch"])
			}
		})
	}
}

func TestUpdatePullRoundLocalGitRevisionsAndSourceBranch(t *testing.T) {
	dir, targetTip, head := forkPullHistory(t)
	service, origin := pullUpdateService(t, []tangled.Patch{
		testPatch("p0", strings.Repeat("0", 40), strings.Repeat("9", 40), "did:plc:repo", "old-branch"),
	})
	service.git = gitutil.NewClient(io.Discard, io.Discard)
	view := service.appview.(testAppview)
	view.formatHook = func(repo, from, to string) {
		if repo != "did:plc:repo" || from != targetTip || to != head {
			t.Fatalf("formatPatch = (%s, %s, %s), want (did:plc:repo, %s, %s)", repo, from, to, targetTip, head)
		}
	}
	service.appview = view

	_, err := service.UpdatePullRound(t.Context(), UpdatePullRoundInput{
		Target:       migrationTarget(),
		RepoDir:      dir,
		Rkey:         "3m2zq4c6pmk2a",
		Base:         "HEAD~1",
		Head:         "HEAD",
		SourceBranch: "refs/heads/new-branch",
	})
	if err != nil {
		t.Fatalf("UpdatePullRound() error = %v", err)
	}
	patch := origin.procedureInputs[0]["patch"].(map[string]any)
	if patch["base"].(map[string]any)["oid"] != targetTip || patch["head"].(map[string]any)["oid"] != head {
		t.Fatalf("range = %+v", patch)
	}
	if patch["sourceBranch"] != "new-branch" {
		t.Fatalf("sourceBranch = %v, want new-branch", patch["sourceBranch"])
	}
}

func TestUpdatePullRoundSourceRepoWithoutSourceBranchOmitsBranch(t *testing.T) {
	service, origin, source := publishedForkService(t)
	base := strings.Repeat("b", 40)
	head := strings.Repeat("d", 40)
	view := service.appview.(testAppview)
	view.patches = []tangled.Patch{
		testPatch("p0", base, strings.Repeat("a", 40), "did:plc:repo", "original-branch"),
	}
	view.refs = map[string]map[string]string{
		"did:plc:repo": {"refs/heads/main": base},
	}
	var gotRepos []string
	view.mergeBaseHook = func(repos []string, _, _ string) {
		gotRepos = repos
	}
	service.appview = view

	_, err := service.UpdatePullRound(t.Context(), UpdatePullRoundInput{
		Target: migrationTarget(),
		Source: &source,
		Rkey:   "3m2zq4c6pmk2a",
		Head:   head,
	})
	if err != nil {
		t.Fatalf("UpdatePullRound() error = %v", err)
	}
	if len(gotRepos) != 2 || gotRepos[0] != "did:plc:fork" || gotRepos[1] != "did:plc:repo" {
		t.Fatalf("mergeBase repos = %v", gotRepos)
	}
	patch := origin.procedureInputs[0]["patch"].(map[string]any)
	if _, hasBranch := patch["sourceBranch"]; hasBranch {
		t.Fatalf("expected sourceBranch to be omitted when switching source repo without --source-branch: %+v", patch)
	}
	if patch["sourceRepo"] != "did:plc:fork" {
		t.Fatalf("sourceRepo = %v", patch["sourceRepo"])
	}
}

func TestUpdatePullRoundRejectsClosedMergedUnchangedAndMissingBranch(t *testing.T) {
	base := strings.Repeat("b", 40)
	head := strings.Repeat("a", 40)

	for _, state := range []string{"closed", "completed"} {
		t.Run("rejects "+state+" pull request", func(t *testing.T) {
			service, origin := pullUpdateService(t, []tangled.Patch{
				testPatch("p0", base, head, "did:plc:repo", "feature"),
			})
			ticket := ticketRecord("PR", "", "main")
			ticket.State = state
			raw, err := json.Marshal(ticket)
			if err != nil {
				t.Fatal(err)
			}
			view := service.appview.(testAppview)
			item := ticketList(true).Items[0]
			item.Value = raw
			item.State = state
			view.ticket = &item
			service.appview = view

			_, err = service.UpdatePullRound(t.Context(), UpdatePullRoundInput{
				Target: migrationTarget(),
				Rkey:   "3m2zq4c6pmk2a",
				Head:   strings.Repeat("c", 40),
			})
			if err == nil || !strings.Contains(err.Error(), "only open pull requests") {
				t.Fatalf("err = %v", err)
			}
			if len(origin.procedureMethods) != 0 {
				t.Fatalf("unexpected writes: %v", origin.procedureMethods)
			}
		})

		t.Run("rejects stale open bobbin snapshot when knot is "+state, func(t *testing.T) {
			service, origin := pullUpdateService(t, []tangled.Patch{
				testPatch("p0", base, head, "did:plc:repo", "feature"),
			})
			authoritative := ticketRecord("PR", "", "main")
			authoritative.State = state
			origin.records[tangled.IssueCollection+"/3m2zq4c6pmk2a"] = &atproto.GetRecordOutput{
				URI:   ticketList(true).Items[0].URI,
				CID:   cidPointer(),
				Value: authoritative,
			}

			_, err := service.UpdatePullRound(t.Context(), UpdatePullRoundInput{
				Target: migrationTarget(),
				Rkey:   "3m2zq4c6pmk2a",
				Head:   strings.Repeat("c", 40),
			})
			if err == nil || !strings.Contains(err.Error(), "only open pull requests") {
				t.Fatalf("err = %v", err)
			}
			if len(origin.procedureMethods) != 0 {
				t.Fatalf("unexpected writes: %v", origin.procedureMethods)
			}
		})
	}

	t.Run("rejects unchanged patch with implicit head hint", func(t *testing.T) {
		service, origin := pullUpdateService(t, []tangled.Patch{
			testPatch("p0", base, head, "did:plc:repo", "feature"),
		})
		view := service.appview.(testAppview)
		view.refs = map[string]map[string]string{
			"did:plc:repo": {"refs/heads/main": base, "refs/heads/feature": head},
		}
		service.appview = view

		_, err := service.UpdatePullRound(t.Context(), UpdatePullRoundInput{
			Target: migrationTarget(),
			Rkey:   "3m2zq4c6pmk2a",
		})
		var unchanged *PullRoundUnchangedError
		if !errors.As(err, &unchanged) || unchanged.Version != 0 || unchanged.HeadExplicit {
			t.Fatalf("err = %v, want PullRoundUnchangedError(version=0, explicit=false)", err)
		}
		if !strings.Contains(err.Error(), "--head") || len(origin.procedureMethods) != 0 {
			t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
		}
	})

	t.Run("allows source branch change with same commits", func(t *testing.T) {
		service, origin := pullUpdateService(t, []tangled.Patch{
			testPatch("p0", base, head, "did:plc:repo", "feature"),
		})
		view := service.appview.(testAppview)
		view.refs = map[string]map[string]string{
			"did:plc:repo": {"refs/heads/main": base, "refs/heads/feature-v2": head},
		}
		service.appview = view

		if _, err := service.UpdatePullRound(t.Context(), UpdatePullRoundInput{
			Target:       migrationTarget(),
			Rkey:         "3m2zq4c6pmk2a",
			SourceBranch: "feature-v2",
		}); err != nil {
			t.Fatalf("UpdatePullRound() error = %v", err)
		}
		if len(origin.procedureMethods) != 1 {
			t.Fatalf("writes = %v", origin.procedureMethods)
		}
	})

	t.Run("rejects missing source branch when head omitted", func(t *testing.T) {
		service, origin := pullUpdateService(t, []tangled.Patch{
			testPatch("p0", base, head, "", ""),
		})
		_, err := service.UpdatePullRound(t.Context(), UpdatePullRoundInput{
			Target: migrationTarget(),
			Rkey:   "3m2zq4c6pmk2a",
		})
		if err == nil || !strings.Contains(err.Error(), "--head or --source-branch") {
			t.Fatalf("err = %v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected writes: %v", origin.procedureMethods)
		}
	})

	t.Run("rejects empty base equals head range", func(t *testing.T) {
		service, origin := pullUpdateService(t, []tangled.Patch{
			testPatch("p0", base, head, "did:plc:repo", "feature"),
		})
		_, err := service.UpdatePullRound(t.Context(), UpdatePullRoundInput{
			Target: migrationTarget(),
			Rkey:   "3m2zq4c6pmk2a",
			Base:   base,
			Head:   base,
		})
		if err == nil || !strings.Contains(err.Error(), "no commits to propose") {
			t.Fatalf("err = %v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected writes: %v", origin.procedureMethods)
		}
	})

	t.Run("rejects empty formatPatch response for distinct commits", func(t *testing.T) {
		service, origin := pullUpdateService(t, []tangled.Patch{
			testPatch("p0", base, head, "did:plc:repo", "feature"),
		})
		view := service.appview.(testAppview)
		view.formatBodySet = true
		view.formatBody = nil
		service.appview = view

		_, err := service.UpdatePullRound(t.Context(), UpdatePullRoundInput{
			Target: migrationTarget(),
			Rkey:   "3m2zq4c6pmk2a",
			Base:   strings.Repeat("c", 40),
			Head:   strings.Repeat("d", 40),
		})
		if err == nil || !strings.Contains(err.Error(), "no commits to propose") {
			t.Fatalf("err = %v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected writes: %v", origin.procedureMethods)
		}
	})

	t.Run("explains mirror lag on getMergeBase RevisionNotFound", func(t *testing.T) {
		service, origin := pullUpdateService(t, []tangled.Patch{
			testPatch("p0", base, head, "did:plc:repo", "feature"),
		})
		view := service.appview.(testAppview)
		view.mergeBaseErr = &atclient.APIError{StatusCode: 404, Name: "RevisionNotFound"}
		service.appview = view
		_, err := service.UpdatePullRound(t.Context(), UpdatePullRoundInput{
			Target: migrationTarget(),
			Rkey:   "3m2zq4c6pmk2a",
			Head:   strings.Repeat("d", 40),
		})
		if err == nil || !strings.Contains(err.Error(), "mirror has not caught up") {
			t.Fatalf("err = %v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected writes: %v", origin.procedureMethods)
		}
	})
}

func TestUpdatePullRoundViaKnotUsesKnotPatchListForAfter(t *testing.T) {
	service, origin := pullUpdateService(t, nil)
	if err := service.SetReadVia("knot"); err != nil {
		t.Fatal(err)
	}
	base := strings.Repeat("b", 40)
	head0 := strings.Repeat("1", 40)
	head1 := strings.Repeat("2", 40)
	ticketRec := ticketRecord("PR", "", "main")
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.RepoCollection + "/self": {
			URI:   "at://did:plc:repo/" + tangled.RepoCollection + "/self",
			Value: manifestValue(),
		},
		tangled.IssueCollection + "/3m2zq4c6pmk2a": {
			URI:   "at://did:plc:repo/" + tangled.IssueCollection + "/3m2zq4c6pmk2a",
			CID:   cidPointer(),
			Value: ticketRec,
		},
	}
	origin.listRecordsByCollection = map[string][]atproto.RecordItem{
		tangled.PatchCollection: {
			{
				URI: "at://did:plc:repo/" + tangled.PatchCollection + "/p0",
				CID: testCID,
				Value: map[string]any{
					"$type":     tangled.PatchCollection,
					"ticket":    "3m2zq4c6pmk2a",
					"base":      map[string]any{"oid": base},
					"head":      map[string]any{"oid": head0},
					"source":    map[string]any{"repo": "did:plc:repo", "branch": "feature"},
					"createdAt": "2026-10-01T00:00:00Z",
				},
			},
		},
	}
	after := 0
	res, err := service.UpdatePullRound(context.Background(), UpdatePullRoundInput{
		Target: Target{RepoDID: "did:plc:repo"},
		Rkey:   "3m2zq4c6pmk2a",
		Base:   base,
		Head:   head1,
		After:  &after,
	})
	if err != nil {
		t.Fatalf("UpdatePullRound() error = %v", err)
	}
	if res.Version != 1 {
		t.Fatalf("Version = %d, want 1", res.Version)
	}
}

func TestUpdatePullRoundConfirmsCreatedPatchVersionAfterConcurrentInsert(t *testing.T) {
	base := strings.Repeat("b", 40)
	head0 := strings.Repeat("1", 40)
	headConcurrent := strings.Repeat("2", 40)
	headOurs := strings.Repeat("3", 40)

	service, origin := pullUpdateService(t, nil)
	calls := 0
	view := service.appview.(testAppview)
	view.listPatchesHook = func(string) ([]tangled.Patch, error) {
		calls++
		p0 := testPatch("p0", base, head0, "did:plc:repo", "feature")
		if calls == 1 {
			return []tangled.Patch{p0}, nil
		}
		pConcurrent := testPatch("p1", base, headConcurrent, "did:plc:repo", "feature")
		pOurs := testPatch("3m2zq4c6pmk2a", base, headOurs, "did:plc:repo", "feature")
		return []tangled.Patch{p0, pConcurrent, pOurs}, nil
	}
	service.appview = view

	after := 0
	res, err := service.UpdatePullRound(t.Context(), UpdatePullRoundInput{
		Target: migrationTarget(),
		Rkey:   "3m2zq4c6pmk2a",
		Base:   base,
		Head:   headOurs,
		After:  &after,
	})
	if err != nil {
		t.Fatalf("UpdatePullRound() error = %v", err)
	}
	if len(origin.procedureMethods) != 1 || calls != 2 {
		t.Fatalf("writes=%v listCalls=%d", origin.procedureMethods, calls)
	}
	if res.Version != 2 {
		t.Fatalf("Version = %d, want 2 (actual post-write position)", res.Version)
	}
}
