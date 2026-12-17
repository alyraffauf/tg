package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/internal/gitutil"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

func TestCreatePullJJBookmarkSelectionAndStackDisambiguation(t *testing.T) {
	baseOID := strings.Repeat("b", 40)
	headOID := strings.Repeat("a", 40)

	t.Run("picks single bookmark above target branch", func(t *testing.T) {
		service, _, origin := migrationService(t)
		git := service.git.(*testGit)
		git.repoKind = gitutil.RepoKindJJ
		git.candidateBranches = []string{"feat-jj"}
		git.commits = map[string]string{"feat-jj": headOID, baseOID: baseOID}
		view := service.appview.(testAppview)
		view.refs = map[string]map[string]string{
			"did:plc:repo": {
				"refs/heads/main":    baseOID,
				"refs/heads/feat-jj": headOID,
			},
		}
		service.appview = view

		result, err := service.CreatePull(context.Background(), CreatePullInput{Target: migrationTarget(), Title: "JJ PR"})
		if err != nil {
			t.Fatalf("CreatePull() error = %v", err)
		}
		if result.Head != "feat-jj" || result.Base != "main" {
			t.Fatalf("result = %+v", result)
		}
		if !slices.Equal(git.candidateOnto, []string{baseOID}) {
			t.Fatalf("candidateOnto = %q, want [%s]", git.candidateOnto, baseOID)
		}
		if len(origin.procedureMethods) != 2 {
			t.Fatalf("writes = %v", origin.procedureMethods)
		}
	})

	t.Run("disambiguates stacked bookmarks by skipping open PR", func(t *testing.T) {
		service, _, _ := migrationService(t)
		git := service.git.(*testGit)
		git.repoKind = gitutil.RepoKindJJ
		git.candidateBranches = []string{"top", "below"}
		git.commits = map[string]string{"top": headOID, baseOID: baseOID}

		view := service.appview.(testAppview)
		view.refs = map[string]map[string]string{
			"did:plc:repo": {
				"refs/heads/main": baseOID,
				"refs/heads/top":  headOID,
			},
		}
		view.pulls = ticketList(true)
		var patch tangled.Patch
		if err := json.Unmarshal([]byte(`{"uri":"at://did:plc:repo/org.tangled.review.patch/p1","cid":"`+testCID+`","value":{"base":{"oid":"`+baseOID+`"},"head":{"oid":"`+headOID+`"},"source":{"repo":"did:plc:repo","branch":"below"}}}`), &patch); err != nil {
			t.Fatal(err)
		}
		view.patches = []tangled.Patch{patch}
		service.appview = view

		result, err := service.CreatePull(context.Background(), CreatePullInput{Target: migrationTarget(), Title: "Stacked JJ PR"})
		if err != nil {
			t.Fatalf("CreatePull() error = %v", err)
		}
		if result.Head != "top" {
			t.Fatalf("Head = %q, want top", result.Head)
		}
	})

	t.Run("rejects ambiguous stacked bookmarks without open PRs", func(t *testing.T) {
		service, _, origin := migrationService(t)
		git := service.git.(*testGit)
		git.repoKind = gitutil.RepoKindJJ
		git.candidateBranches = []string{"top", "below"}
		view := service.appview.(testAppview)
		view.pulls = &tangled.List{}
		service.appview = view

		_, err := service.CreatePull(context.Background(), CreatePullInput{Target: migrationTarget(), Title: "PR"})
		if err == nil || !strings.Contains(err.Error(), "top, below") || !strings.Contains(err.Error(), "--head") {
			t.Fatalf("CreatePull() error = %v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected writes: %v", origin.procedureMethods)
		}
	})

	t.Run("falls back to remote default branch when origin/HEAD is unset in jj", func(t *testing.T) {
		service, _, origin := migrationService(t)
		origin.defaultBranch = &knot.DefaultBranch{Name: "main", Hash: baseOID}
		git := service.git.(*testGit)
		git.repoKind = gitutil.RepoKindJJ
		git.pullBases = map[string]gitutil.PullBase{}
		git.candidateBranches = []string{"feat-jj"}
		git.commits = map[string]string{"feat-jj": headOID, baseOID: baseOID}

		view := service.appview.(testAppview)
		view.refs = map[string]map[string]string{
			"did:plc:repo": {
				"refs/heads/main":    baseOID,
				"refs/heads/feat-jj": headOID,
			},
		}
		service.appview = view

		result, err := service.CreatePull(context.Background(), CreatePullInput{Target: migrationTarget(), Title: "JJ fallback base"})
		if err != nil {
			t.Fatalf("CreatePull() error = %v", err)
		}
		if result.Base != "main" || result.Head != "feat-jj" {
			t.Fatalf("result = %+v", result)
		}
	})

	t.Run("patch lookup error during stack disambiguation refuses to guess", func(t *testing.T) {
		service, _, origin := migrationService(t)
		git := service.git.(*testGit)
		git.repoKind = gitutil.RepoKindJJ
		git.candidateBranches = []string{"upper", "lower"}
		view := service.appview.(testAppview)
		view.pulls = ticketList(true)
		view.listPatchesErr = errors.New("appview patches unavailable")
		service.appview = view

		_, err := service.CreatePull(context.Background(), CreatePullInput{Target: migrationTarget(), Title: "PR"})
		if err == nil || !strings.Contains(err.Error(), "upper, lower") || !strings.Contains(err.Error(), "--head") {
			t.Fatalf("CreatePull() error = %v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected writes: %v", origin.procedureMethods)
		}
	})

	t.Run("UpdatePullRound resolves jj head revision without requiring origin remote", func(t *testing.T) {
		nextOID := strings.Repeat("d", 40)
		service, _, origin := migrationService(t)
		git := service.git.(*testGit)
		git.repoKind = gitutil.RepoKindJJ
		git.pullBases = map[string]gitutil.PullBase{}
		git.commits = map[string]string{"@-": nextOID, "feat-jj": nextOID, baseOID: baseOID}

		view := service.appview.(testAppview)
		view.ticket = &ticketList(true).Items[0]
		view.refs = map[string]map[string]string{
			"did:plc:repo": {
				"refs/heads/main":    baseOID,
				"refs/heads/feat-jj": nextOID,
			},
		}
		var patch tangled.Patch
		if err := json.Unmarshal([]byte(`{"uri":"at://did:plc:repo/org.tangled.review.patch/p1","cid":"`+testCID+`","value":{"base":{"oid":"`+baseOID+`"},"head":{"oid":"`+headOID+`"},"source":{"repo":"did:plc:repo","branch":"feat-jj"}}}`), &patch); err != nil {
			t.Fatal(err)
		}
		view.patches = []tangled.Patch{patch}
		service.appview = view
		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.IssueCollection + "/3m2zq4c6pmk2a": {URI: view.ticket.URI, CID: cidPointer(), Value: ticketRecord("PR", "", "main")},
		}

		if _, err := service.UpdatePullRound(context.Background(), UpdatePullRoundInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Head: "@-"}); err != nil {
			t.Fatalf("UpdatePullRound() error = %v", err)
		}
	})

	t.Run("unpushed jj bookmark suggests jj git push", func(t *testing.T) {
		service, _, _ := migrationService(t)
		git := service.git.(*testGit)
		git.repoKind = gitutil.RepoKindJJ
		git.candidateBranches = []string{"feat-jj"}
		git.commits = map[string]string{"feat-jj": headOID, baseOID: baseOID}
		view := service.appview.(testAppview)
		view.refs = map[string]map[string]string{
			"did:plc:repo": {
				"refs/heads/main":    baseOID,
				"refs/heads/feat-jj": strings.Repeat("c", 40),
			},
		}
		service.appview = view

		_, err := service.CreatePull(context.Background(), CreatePullInput{Target: migrationTarget(), Title: "PR"})
		if err == nil || !strings.Contains(err.Error(), "jj git push --bookmark feat-jj") {
			t.Fatalf("CreatePull() error = %v", err)
		}
	})
}

func TestPipelineStatusBranchAndJJBookmarkDetection(t *testing.T) {
	mainOID := strings.Repeat("1", 40)
	featOID := strings.Repeat("2", 40)
	refs := map[string]string{
		"refs/heads/main": mainOID,
		"refs/heads/feat": featOID,
	}

	t.Run("detects jj bookmark above default branch", func(t *testing.T) {
		client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{
			Pipelines: []spindle.Pipeline{{ID: "p-feat", Commit: featOID, Workflows: []spindle.Workflow{{Status: "success"}}}},
		}}}
		git := &testGit{repoKind: gitutil.RepoKindJJ, candidateBranches: []string{"feat"}}
		service := testService(&testPDS{}, git, &testKnot{gitRefs: &knot.GitRefs{DefaultBranch: "main", Refs: refs}})
		service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot: "knot.example", Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
		}}}
		service.spindle = testSpindleFactory{client: client}

		status, err := service.PipelineStatus(context.Background(), Target{Handle: "owner.test", Repo: "example"}, PipelineStatusOptions{UseCurrentBranch: true})
		if err != nil {
			t.Fatalf("PipelineStatus() error = %v", err)
		}
		if status.Pipeline.ID != "p-feat" || status.Commit != featOID {
			t.Fatalf("status = %+v", status)
		}
		if !slices.Equal(git.candidateOnto, []string{"main"}) {
			t.Fatalf("candidateOnto = %q, want [main]", git.candidateOnto)
		}
	})

	t.Run("falls back to default branch when no bookmark above default", func(t *testing.T) {
		client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{
			Pipelines: []spindle.Pipeline{{ID: "p-main", Commit: mainOID}},
		}}}
		git := &testGit{repoKind: gitutil.RepoKindJJ, candidateBranches: []string{}}
		service := testService(&testPDS{}, git, &testKnot{gitRefs: &knot.GitRefs{DefaultBranch: "main", Refs: refs}})
		service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot: "knot.example", Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
		}}}
		service.spindle = testSpindleFactory{client: client}

		status, err := service.PipelineStatus(context.Background(), Target{Handle: "owner.test", Repo: "example"}, PipelineStatusOptions{UseCurrentBranch: true})
		if err != nil || status.Pipeline.ID != "p-main" {
			t.Fatalf("status = %+v, err = %v", status, err)
		}
	})

	t.Run("unpushed jj bookmark returns push hint", func(t *testing.T) {
		git := &testGit{repoKind: gitutil.RepoKindJJ, candidateBranches: []string{"local-only"}}
		service := testService(&testPDS{}, git, &testKnot{gitRefs: &knot.GitRefs{DefaultBranch: "main", Refs: refs}})
		service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot: "knot.example", Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
		}}}
		service.spindle = testSpindleFactory{client: &testPipelineClient{}}

		_, err := service.PipelineStatus(context.Background(), Target{Handle: "owner.test", Repo: "example"}, PipelineStatusOptions{UseCurrentBranch: true})
		if err == nil || !strings.Contains(err.Error(), "jj git push --bookmark local-only") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("surfaces local bookmark detection error instead of falling back", func(t *testing.T) {
		git := &testGit{repoKind: gitutil.RepoKindJJ, candidateErr: errors.New("jj is not installed")}
		service := testService(&testPDS{}, git, &testKnot{gitRefs: &knot.GitRefs{DefaultBranch: "main", Refs: refs}})
		service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot: "knot.example", Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
		}}}
		service.spindle = testSpindleFactory{client: &testPipelineClient{}}

		_, err := service.PipelineStatus(context.Background(), Target{Handle: "owner.test", Repo: "example"}, PipelineStatusOptions{UseCurrentBranch: true})
		if err == nil || !strings.Contains(err.Error(), "jj is not installed") {
			t.Fatalf("error = %v, want candidate error", err)
		}
	})

	t.Run("explicit --branch queries requested branch", func(t *testing.T) {
		client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{
			Pipelines: []spindle.Pipeline{{ID: "p-feat", Commit: featOID}},
		}}}
		service := testService(&testPDS{}, &testGit{}, &testKnot{gitRefs: &knot.GitRefs{DefaultBranch: "main", Refs: refs}})
		service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot: "knot.example", Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
		}}}
		service.spindle = testSpindleFactory{client: client}

		status, err := service.PipelineStatus(context.Background(), Target{Handle: "owner.test", Repo: "example"}, PipelineStatusOptions{Branch: "feat"})
		if err != nil || status.Pipeline.ID != "p-feat" {
			t.Fatalf("status = %+v, err = %v", status, err)
		}
	})
}

func TestListPipelinesRevisionsAndTriggerPipelineJJ(t *testing.T) {
	featOID := strings.Repeat("a", 40)
	remoteOID := strings.Repeat("b", 40)

	t.Run("ListPipelines resolves local jj revision and remote branch fallback", func(t *testing.T) {
		client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{
			Pipelines: []spindle.Pipeline{{ID: "p1", Commit: featOID}},
		}}}
		git := &testGit{
			repoKind: gitutil.RepoKindJJ,
			commits:  map[string]string{"@-": featOID},
		}
		service := testService(&testPDS{}, git, &testKnot{gitRefs: &knot.GitRefs{
			DefaultBranch: "main",
			Refs:          map[string]string{"refs/heads/main": remoteOID},
		}})
		service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot: "knot.example", Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
		}}}
		service.spindle = testSpindleFactory{client: client}

		_, err := service.ListPipelines(context.Background(), Target{Handle: "owner.test", Repo: "example"}, PipelineListOptions{
			Revisions:   []string{"@-", "main"},
			UseLocalGit: true,
		})
		if err != nil {
			t.Fatalf("ListPipelines() error = %v", err)
		}
		if len(client.queryInputs) != 1 || !slices.Equal(client.queryInputs[0].Commits, []string{featOID, remoteOID}) {
			t.Fatalf("queryInputs = %+v", client.queryInputs)
		}
	})

	t.Run("ListPipelines surfaces remote ref error when local revision fails", func(t *testing.T) {
		git := &testGit{commits: map[string]string{}}
		service := testService(&testPDS{}, git, &testKnot{gitRefsErr: errors.New("knot auth denied")})
		service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot: "knot.example", Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
		}}}
		service.spindle = testSpindleFactory{client: &testPipelineClient{}}

		_, err := service.ListPipelines(context.Background(), Target{Handle: "owner.test", Repo: "example"}, PipelineListOptions{
			Revisions:   []string{"main"},
			UseLocalGit: true,
		})
		if err == nil || !strings.Contains(err.Error(), "knot auth denied") {
			t.Fatalf("ListPipelines() error = %v, want remote ref error", err)
		}
	})

	t.Run("TriggerPipeline in jj sets ref for bookmark/HEAD and omits ref for change ID", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			revision string
			wantRef  string
		}{
			{name: "HEAD with matching bookmark", revision: "HEAD", wantRef: "refs/heads/feat"},
			{name: "@- with matching bookmark", revision: "@-", wantRef: "refs/heads/feat"},
			{name: "local bookmark name", revision: "feat", wantRef: "refs/heads/feat"},
			{name: "change ID omits ref", revision: "kxyz", wantRef: ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				client := &testPipelineClient{triggerOutput: &spindle.TriggerPipelineOutput{Pipelines: []string{"p1"}}}
				git := &testGit{
					repoKind:          gitutil.RepoKindJJ,
					candidateBranches: []string{"feat"},
					commits:           map[string]string{"HEAD": featOID, "@-": featOID, "feat": featOID, "kxyz": featOID},
					pullBases:         map[string]gitutil.PullBase{"feat": {Branch: "feat", Revision: featOID}},
				}
				service := testService(&testPDS{}, git, &testKnot{})
				service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
					Knot: "knot.example", Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
				}}}
				service.spindle = testSpindleFactory{client: client}

				_, err := service.TriggerPipeline(context.Background(), Target{Handle: "owner.test", Repo: "example"}, tc.revision, nil)
				if err != nil {
					t.Fatalf("TriggerPipeline(%q) error = %v", tc.revision, err)
				}
				if client.triggerInput.Event.SHA != featOID || client.triggerInput.Event.Ref != tc.wantRef {
					t.Fatalf("event = %+v, want SHA=%s Ref=%q", client.triggerInput.Event, featOID, tc.wantRef)
				}
			})
		}
	})
}
