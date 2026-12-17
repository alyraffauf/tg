package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

func TestListPipelinePagesFollowsCursor(t *testing.T) {
	client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{
		{Pipelines: []spindle.Pipeline{{ID: "first", Commit: "abc"}}, Cursor: "next"},
		{Pipelines: []spindle.Pipeline{{ID: "second", Commit: "def"}}},
	}}

	pipelines, err := listPipelinePages(context.Background(), client, "did:plc:repo")
	if err != nil {
		t.Fatalf("listPipelinePages() error = %v", err)
	}
	if len(pipelines) != 2 || pipelines[0].ID != "first" || pipelines[1].ID != "second" {
		t.Fatalf("listPipelinePages() = %+v", pipelines)
	}
	if len(client.cursors) != 2 || client.cursors[0] != "" || client.cursors[1] != "next" {
		t.Fatalf("cursors = %q, want [\"\" \"next\"]", client.cursors)
	}
}

func TestListPipelinePagesReturnsClientError(t *testing.T) {
	client := &testPipelineClient{err: errors.New("unavailable")}
	_, err := listPipelinePages(context.Background(), client, "did:plc:repo")
	if err == nil || err.Error() != "unavailable" {
		t.Fatalf("listPipelinePages() error = %v, want unavailable", err)
	}
}

func TestViewPipelineFetchesPipelineDirectly(t *testing.T) {
	client := &testPipelineClient{pipeline: &spindle.Pipeline{ID: "second", Repo: "did:plc:repo"}}
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
	}}}
	service.spindle = testSpindleFactory{client: client}

	found, err := service.ViewPipeline(context.Background(), Target{Handle: "owner.test", Repo: "example"}, "second")
	if err != nil {
		t.Fatalf("ViewPipeline() error = %v", err)
	}
	if found.ID != "second" {
		t.Fatalf("ViewPipeline() = %+v, want second", found)
	}
	if client.pipelineID != "second" {
		t.Fatalf("GetPipeline() ID = %q, want second", client.pipelineID)
	}
}

func TestViewPipelineRejectsPipelineFromAnotherRepository(t *testing.T) {
	client := &testPipelineClient{pipeline: &spindle.Pipeline{ID: "second", Repo: "did:plc:other"}}
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
	}}}
	service.spindle = testSpindleFactory{client: client}

	_, err := service.ViewPipeline(context.Background(), Target{Handle: "owner.test", Repo: "example"}, "second")
	if err == nil || err.Error() != "pipeline \"second\" does not belong to repository \"owner.test/example\"" {
		t.Fatalf("ViewPipeline() error = %v", err)
	}
}

func TestPipelineHasFailures(t *testing.T) {
	tests := []struct {
		name      string
		workflows []PipelineWorkflow
		want      bool
	}{
		{name: "success", workflows: []PipelineWorkflow{{Status: "success"}}, want: false},
		{name: "running", workflows: []PipelineWorkflow{{Status: "running"}}, want: false},
		{name: "failed", workflows: []PipelineWorkflow{{Status: "failed"}}, want: true},
		{name: "timeout", workflows: []PipelineWorkflow{{Status: "timeout"}}, want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := pipelineHasFailures(Pipeline{Workflows: test.workflows}); got != test.want {
				t.Fatalf("pipelineHasFailures() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestSelectCancellableWorkflows(t *testing.T) {
	workflows := []spindle.Workflow{
		{Name: "pending.yml", Status: "pending"},
		{Name: "running.yml", Status: "running"},
		{Name: "done.yml", Status: "success"},
	}
	if got := selectCancellableWorkflows(workflows, nil); !slices.Equal(got, []string{"pending.yml", "running.yml"}) {
		t.Fatalf("all cancellable workflows = %q", got)
	}
	if got := selectCancellableWorkflows(workflows, []string{"running.yml", "done.yml"}); !slices.Equal(got, []string{"running.yml"}) {
		t.Fatalf("selected cancellable workflows = %q", got)
	}
}

func TestPipelineStatusReturnsLatestPipeline(t *testing.T) {
	client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{
		Pipelines: []spindle.Pipeline{{
			ID: "latest", Commit: "abc", Workflows: []spindle.Workflow{{Status: "failed"}},
		}},
	}}}
	service := testService(&testPDS{}, &testGit{}, &testKnot{defaultBranch: &knot.DefaultBranch{Name: "main", Hash: "abc"}})
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Knot: "knot.example", Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
	}}}
	service.spindle = testSpindleFactory{client: client}

	status, err := service.PipelineStatus(context.Background(), Target{Handle: "owner.test", Repo: "example"})
	if err != nil {
		t.Fatalf("PipelineStatus() error = %v", err)
	}
	if status.Commit != "abc" || status.Pipeline.ID != "latest" || !status.HasFailures {
		t.Fatalf("PipelineStatus() = %+v", status)
	}
}

func TestPipelineStatusFindsCommitOnLaterPage(t *testing.T) {
	client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{
		{Pipelines: []spindle.Pipeline{{ID: "older", Commit: "old"}}, Cursor: "next"},
		{Pipelines: []spindle.Pipeline{{ID: "latest", Commit: "abc"}}},
	}}
	service := testService(&testPDS{}, &testGit{}, &testKnot{defaultBranch: &knot.DefaultBranch{Name: "main", Hash: "abc"}})
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Knot: "knot.example", Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
	}}}
	service.spindle = testSpindleFactory{client: client}

	status, err := service.PipelineStatus(context.Background(), Target{Handle: "owner.test", Repo: "example"})
	if err != nil {
		t.Fatalf("PipelineStatus() error = %v", err)
	}
	if status.Pipeline.ID != "latest" || !slices.Equal(client.cursors, []string{"", "next"}) {
		t.Fatalf("status=%+v cursors=%q", status, client.cursors)
	}
}

func TestListPipelinePagesRejectsRepeatedCursor(t *testing.T) {
	client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{Cursor: "same"}, {Cursor: "same"}}}
	_, err := listPipelinePages(context.Background(), client, "did:plc:repo")
	if err == nil || err.Error() != "pipeline pagination repeated cursor \"same\"" {
		t.Fatalf("listPipelinePages() error = %v", err)
	}
}

func TestCancelPipelineRejectsExplicitFinishedWorkflowBeforeAuth(t *testing.T) {
	client := &testPipelineClient{pipeline: &spindle.Pipeline{Repo: "did:plc:repo", Workflows: []spindle.Workflow{{Name: "done.yml", Status: "success"}}}}
	pds := &testPDS{}
	service := testService(pds, &testGit{}, &testKnot{})
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo")}}}
	service.spindle = testSpindleFactory{client: client}

	_, err := service.CancelPipeline(context.Background(), Target{Handle: "owner.test", Repo: "example"}, "pipeline", []string{"done.yml"})
	if err == nil || pds.serviceAuthCalls != 0 || client.cancelCalls != 0 {
		t.Fatalf("CancelPipeline() error=%v auth=%d cancel=%d", err, pds.serviceAuthCalls, client.cancelCalls)
	}
}

func TestPipelineLogsRejectsForeignPipelineBeforeSubscription(t *testing.T) {
	client := &testPipelineClient{pipeline: &spindle.Pipeline{Repo: "did:plc:foreign"}}
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo")}}}
	service.spindle = testSpindleFactory{client: client}

	_, err := service.PipelineLogs(context.Background(), Target{Handle: "owner.test", Repo: "example"}, "pipeline", nil, func(PipelineLogEvent) error { return nil })
	if err == nil || client.subscribeCalls != 0 {
		t.Fatalf("PipelineLogs() error=%v subscribe=%d", err, client.subscribeCalls)
	}
}

func TestCancelPipelineMintsSpindleToken(t *testing.T) {
	client := &testPipelineClient{pipeline: &spindle.Pipeline{Repo: "did:plc:repo", Workflows: []spindle.Workflow{
		{Name: "test.yml", Status: "pending"},
		{Name: "done.yml", Status: "success"},
	}}}
	pds := &testPDS{}
	service := testService(pds, &testGit{}, &testKnot{})
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Knot: "knot.example", Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
	}}}
	service.spindle = testSpindleFactory{client: client}

	result, err := service.CancelPipeline(context.Background(), Target{Handle: "owner.test", Repo: "example"}, "3mrvk5dbnep22", []string{"test.yml"})
	if err != nil {
		t.Fatalf("CancelPipeline() error = %v", err)
	}
	if result.Pipeline != "3mrvk5dbnep22" || len(result.Workflows) != 1 {
		t.Fatalf("CancelPipeline() = %+v", result)
	}
	if pds.serviceAuthAudiences[0] != "did:web:spindle.example" || pds.serviceAuthLexiconMethods[0] != "org.tangled.ci.cancelPipeline" {
		t.Fatalf("service auth = audience %q, method %q", pds.serviceAuthAudiences[0], pds.serviceAuthLexiconMethods[0])
	}
	if client.cancelInput.Pipeline != "3mrvk5dbnep22" || client.cancelInput.Repo != "did:plc:repo" || !slices.Equal(client.cancelInput.Workflows, []string{"test.yml"}) {
		t.Fatalf("cancel input = %+v", client.cancelInput)
	}
}

func TestTriggerPipelineUsesFullSHAWithoutGitResolution(t *testing.T) {
	commit := "0123456789abcdef0123456789abcdef01234567"
	client := &testPipelineClient{triggerOutput: &spindle.TriggerPipelineOutput{Pipelines: []string{"3mrvk5dbnep22", "3mrvk5dbnep23"}, Message: "Started verification"}}
	pds := &testPDS{}
	service := testService(pds, &testGit{}, &testKnot{})
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Knot: "knot.example", Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
	}}}
	service.spindle = testSpindleFactory{client: client}

	result, err := service.TriggerPipeline(context.Background(), Target{Handle: "owner.test", Repo: "example"}, commit, []string{"test.yml"})
	if err != nil {
		t.Fatalf("TriggerPipeline() error = %v", err)
	}
	if result.Pipeline != "3mrvk5dbnep22" || !slices.Equal(result.Pipelines, client.triggerOutput.Pipelines) || result.Message != client.triggerOutput.Message || result.Commit != commit {
		t.Fatalf("TriggerPipeline() = %+v", result)
	}
	if pds.serviceAuthLexiconMethods[0] != "org.tangled.event.notifyEvent" {
		t.Fatalf("service auth method = %q", pds.serviceAuthLexiconMethods[0])
	}
	if client.triggerInput.Event.SHA != commit || client.triggerInput.Event.Ref != "" || !slices.Equal(client.triggerInput.Event.Workflows, []string{"test.yml"}) || client.triggerInput.Repo != "did:plc:repo" {
		t.Fatalf("trigger input = %+v", client.triggerInput)
	}
}

func TestParsePipelineTriggerInputs(t *testing.T) {
	parsed, err := ParsePipelineTriggerInputs([]string{
		"ENVIRONMENT=staging",
		"EMPTY=",
		"EXPR=a=b=c",
		"TAGS=alpha,beta",
		"ENVIRONMENT=production",
	})
	if err != nil {
		t.Fatalf("ParsePipelineTriggerInputs() error = %v", err)
	}
	want := []PipelineTriggerInput{
		{Key: "ENVIRONMENT", Value: "staging"},
		{Key: "EMPTY", Value: ""},
		{Key: "EXPR", Value: "a=b=c"},
		{Key: "TAGS", Value: "alpha,beta"},
		{Key: "ENVIRONMENT", Value: "production"},
	}
	if !slices.Equal(parsed, want) {
		t.Fatalf("parsed = %+v, want %+v", parsed, want)
	}

	for _, bad := range []string{
		"NOEQUALS",
		"=supersecret",
		"   =supersecret",
		"BAD KEY=supersecret",
		"A\u00a0B=supersecret",
		"KEY\t=supersecret",
		"KEY=bad\x00supersecret",
	} {
		_, err := ParsePipelineTriggerInput(bad)
		if err == nil {
			t.Errorf("ParsePipelineTriggerInput(%q) succeeded, want error", bad)
			continue
		}
		if strings.Contains(err.Error(), "supersecret") {
			t.Errorf("ParsePipelineTriggerInput(%q) leaked value in error: %v", bad, err)
		}
	}
}

func TestTriggerPipelineExplicitRefAndRepeatableInputs(t *testing.T) {
	commit := "0123456789abcdef0123456789abcdef01234567"
	client := &testPipelineClient{triggerOutput: &spindle.TriggerPipelineOutput{Pipelines: []string{"3mrvk5dbnep22"}}}
	pds := &testPDS{}
	service := testService(pds, &testGit{}, &testKnot{})
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Knot: "knot.example", Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
	}}}
	service.spindle = testSpindleFactory{client: client}

	inputs := []PipelineTriggerInput{
		{Key: "ENVIRONMENT", Value: "staging"},
		{Key: "TAGS", Value: "a,b=c"},
		{Key: "ENVIRONMENT", Value: "prod"},
	}
	result, err := service.TriggerPipeline(
		context.Background(),
		Target{Handle: "owner.test", Repo: "example"},
		commit,
		[]string{"deploy.yml"},
		PipelineTriggerOptions{Ref: "refs/tags/v1.0.0", Inputs: inputs},
	)
	if err != nil {
		t.Fatalf("TriggerPipeline() error = %v", err)
	}
	if result.Ref != "refs/tags/v1.0.0" || !slices.Equal(result.Inputs, inputs) {
		t.Fatalf("result = %+v", result)
	}
	wantInputs := []spindle.ManualTriggerInput{
		{Key: "ENVIRONMENT", Value: "staging"},
		{Key: "TAGS", Value: "a,b=c"},
		{Key: "ENVIRONMENT", Value: "prod"},
	}
	if client.triggerInput.Event.Ref != "refs/tags/v1.0.0" || !slices.Equal(client.triggerInput.Event.Inputs, wantInputs) {
		t.Fatalf("trigger event = %+v", client.triggerInput.Event)
	}
}

func TestTriggerPipelineResolvesShortExplicitRefs(t *testing.T) {
	commit := "0123456789abcdef0123456789abcdef01234567"
	refsBody := commit + " refs/heads/main\n" +
		commit + " refs/tags/v1.0.0\n" +
		commit + " refs/heads/release\n" +
		commit + " refs/tags/release\n"
	refsRecord := &atproto.GetRecordOutput{
		URI: "at://did:plc:repo/org.tangled.git.refs/self",
		Value: map[string]any{
			"defaultBranch": "main",
			"refs":          map[string]string{"$bytes": base64.RawStdEncoding.EncodeToString([]byte(refsBody))},
		},
	}

	for _, tc := range []struct {
		name     string
		revision string
		explicit string
		wantRef  string
	}{
		{name: "short branch", revision: commit, explicit: "main", wantRef: "refs/heads/main"},
		{name: "trimmed short branch", revision: commit, explicit: " main ", wantRef: "refs/heads/main"},
		{name: "short tag", revision: commit, explicit: "v1.0.0", wantRef: "refs/tags/v1.0.0"},
		{name: "tag wins over same-named branch", revision: commit, explicit: "release", wantRef: "refs/tags/release"},
		{name: "unknown short defaults to branch", revision: commit, explicit: "feature/new", wantRef: "refs/heads/feature/new"},
		{name: "explicit overrides HEAD branch", revision: "HEAD", explicit: "v1.0.0", wantRef: "refs/tags/v1.0.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &testPipelineClient{triggerOutput: &spindle.TriggerPipelineOutput{Pipelines: []string{"p1"}}}
			pds := &testPDS{}
			knotClient := &testKnot{records: map[string]*atproto.GetRecordOutput{"org.tangled.git.refs/self": refsRecord}}
			service := testService(pds, &testGit{branch: "other", commit: commit}, knotClient)
			service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
				Knot: "knot.example", Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
			}}}
			service.spindle = testSpindleFactory{client: client}

			result, err := service.TriggerPipeline(
				context.Background(),
				Target{Handle: "owner.test", Repo: "example"},
				tc.revision,
				nil,
				PipelineTriggerOptions{Ref: tc.explicit},
			)
			if err != nil {
				t.Fatalf("TriggerPipeline() error = %v", err)
			}
			if result.Ref != tc.wantRef || client.triggerInput.Event.Ref != tc.wantRef {
				t.Fatalf("ref = %q / wire %q, want %q", result.Ref, client.triggerInput.Event.Ref, tc.wantRef)
			}
		})
	}
}

func TestTriggerPipelinePrivateRepoShortRefAuthenticatesKnotLookup(t *testing.T) {
	commit := "0123456789abcdef0123456789abcdef01234567"
	refsRecord := &atproto.GetRecordOutput{
		URI: "at://did:plc:repo/org.tangled.git.refs/self",
		Value: map[string]any{
			"defaultBranch": "main",
			"refs":          map[string]string{"$bytes": base64.RawStdEncoding.EncodeToString([]byte(commit + " refs/tags/v1.0.0\n"))},
		},
	}
	repo := privateTestRepo()
	repo.Value.Spindle = optionalString("spindle.example")
	client := &testPipelineClient{triggerOutput: &spindle.TriggerPipelineOutput{Pipelines: []string{"p1"}}}
	pds := &testPDS{}
	knotClient := &testKnot{
		capabilities: []string{"knot-repo-token-mint"},
		records:      map[string]*atproto.GetRecordOutput{"org.tangled.git.refs/self": refsRecord},
	}
	service := testService(pds, &testGit{}, knotClient)
	service.appview = testAppview{
		repo: repo,
		pocket: map[string]json.RawMessage{
			tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-12-03T00:00:00Z"}`),
		},
	}
	service.spindle = testSpindleFactory{client: client}

	result, err := service.TriggerPipeline(
		context.Background(),
		Target{Handle: "owner.test", Repo: "secret"},
		commit,
		nil,
		PipelineTriggerOptions{Ref: "v1.0.0"},
	)
	if err != nil {
		t.Fatalf("TriggerPipeline() error = %v", err)
	}
	if result.Ref != "refs/tags/v1.0.0" || client.triggerInput.Event.Ref != "refs/tags/v1.0.0" {
		t.Fatalf("ref = %q / wire %q, want refs/tags/v1.0.0", result.Ref, client.triggerInput.Event.Ref)
	}
	foundKnotAuth := false
	for i, lxm := range pds.serviceAuthLexiconMethods {
		if lxm == "com.atproto.repo.getRecord" && pds.serviceAuthAudiences[i] == "did:plc:repo" {
			foundKnotAuth = true
			break
		}
	}
	if !foundKnotAuth {
		t.Fatalf("service auth calls = aud=%v lxm=%v, want did:plc:repo / com.atproto.repo.getRecord", pds.serviceAuthAudiences, pds.serviceAuthLexiconMethods)
	}
}

func TestTriggerPipelineShortRefLookupFailurePreventsTrigger(t *testing.T) {
	commit := "0123456789abcdef0123456789abcdef01234567"
	for _, tc := range []struct {
		name      string
		knot      *testKnot
		wantError string
	}{
		{
			name:      "knot error",
			knot:      &testKnot{recordErr: errors.New("knot timed out")},
			wantError: "pass a full ref",
		},
		{
			name:      "malformed refs record",
			knot:      &testKnot{},
			wantError: "pass a full ref",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &testPipelineClient{triggerOutput: &spindle.TriggerPipelineOutput{Pipelines: []string{"p1"}}}
			pds := &testPDS{}
			service := testService(pds, &testGit{}, tc.knot)
			service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
				Knot: "knot.example", Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
			}}}
			service.spindle = testSpindleFactory{client: client}

			_, err := service.TriggerPipeline(
				context.Background(),
				Target{Handle: "owner.test", Repo: "example"},
				commit,
				nil,
				PipelineTriggerOptions{Ref: "v1.0.0"},
			)
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("error = %v, want substring %q", err, tc.wantError)
			}
			if client.triggerInput.Repo != "" || pds.serviceAuthCalls != 0 {
				t.Fatalf("trigger or spindle auth ran after lookup failure: trigger=%+v auth=%d", client.triggerInput, pds.serviceAuthCalls)
			}
		})
	}
}

func TestTriggerPipelineRejectsInvalidRefAndInputsBeforeAuth(t *testing.T) {
	commit := "0123456789abcdef0123456789abcdef01234567"
	for _, opts := range []PipelineTriggerOptions{
		{Ref: "   "},
		{Ref: "refs/heads/"},
		{Ref: "/main"},
		{Ref: "bad ref"},
		{Ref: "bad\u00a0ref"},
		{Inputs: []PipelineTriggerInput{{Key: "", Value: "1"}}},
		{Inputs: []PipelineTriggerInput{{Key: "A=B", Value: "1"}}},
		{Inputs: []PipelineTriggerInput{{Key: "A\u00a0B", Value: "1"}}},
		{Inputs: []PipelineTriggerInput{{Key: "A", Value: "x\x00y"}}},
	} {
		pds := &testPDS{}
		service := testService(pds, &testGit{}, &testKnot{})
		if _, err := service.TriggerPipeline(context.Background(), Target{Handle: "owner.test", Repo: "example"}, commit, nil, opts); err == nil {
			t.Errorf("TriggerPipeline(%+v) succeeded, want error", opts)
		}
		if pds.serviceAuthCalls != 0 {
			t.Errorf("TriggerPipeline(%+v) made %d auth calls", opts, pds.serviceAuthCalls)
		}
	}
}

type testPipelineClient struct {
	responses         []*spindle.QueryPipelinesOutput
	cursors           []string
	queryInputs       []spindle.QueryPipelinesInput
	err               error
	cancelInput       spindle.CancelPipelineInput
	pipeline          *spindle.Pipeline
	pipelines         []*spindle.Pipeline
	getErrs           []error
	getCalls          int
	pipelineID        string
	triggerInput      spindle.TriggerPipelineInput
	triggerOutput     *spindle.TriggerPipelineOutput
	approveInput      spindle.ApprovePipelineInput
	retryInput        spindle.RetryPipelineInput
	retryOutput       *spindle.RetryPipelineOutput
	secretsOutput     *spindle.ListSecretsOutput
	listSecretsRepos  []string
	addSecretInput    spindle.AddSecretInput
	addSecretCalls    int
	removeSecretIn    spindle.RemoveSecretInput
	removeSecretCalls int
	logEvents         []spindle.PipelineLogEvent
	subscribeErr      error
	subscribeOpts     []spindle.SubscribeLogsOptions
	description       *spindle.Description
	describeErr       error
	health            *spindle.Health
	healthErr         error
	cancelCalls       int
	retryCalls        int
	subscribeCalls    int
	declaredRepos     []string
	declareErr        error
}

func (c *testPipelineClient) DeclareRepo(_ context.Context, repoDID string) error {
	c.declaredRepos = append(c.declaredRepos, repoDID)
	return c.declareErr
}

func (c *testPipelineClient) QueryLatestPipeline(_ context.Context, _ string) (*spindle.QueryPipelinesOutput, error) {
	return c.responses[0], nil
}

func (c *testPipelineClient) GetPipeline(_ context.Context, pipelineID string, _ ...string) (*spindle.Pipeline, error) {
	c.pipelineID = pipelineID
	c.getCalls++
	if len(c.getErrs) > 0 {
		err := c.getErrs[0]
		c.getErrs = c.getErrs[1:]
		if err != nil {
			return nil, err
		}
	}
	if len(c.pipelines) > 0 {
		pipeline := c.pipelines[0]
		c.pipelines = c.pipelines[1:]
		return pipeline, c.err
	}
	return c.pipeline, c.err
}

func (c *testPipelineClient) CancelPipeline(_ context.Context, input spindle.CancelPipelineInput) error {
	c.cancelCalls++
	c.cancelInput = input
	return c.err
}

func (c *testPipelineClient) TriggerPipeline(_ context.Context, input spindle.TriggerPipelineInput) (*spindle.TriggerPipelineOutput, error) {
	c.triggerInput = input
	return c.triggerOutput, c.err
}

type testSpindleFactory struct {
	client pipelineClient
}

func (f testSpindleFactory) New(string) (pipelineClient, error) {
	return f.client, nil
}

func (f testSpindleFactory) NewPublicOnly(string) (pipelineClient, error) {
	return f.client, nil
}

func (f testSpindleFactory) NewWithToken(string, string) (pipelineClient, error) {
	return f.client, nil
}

func (c *testPipelineClient) QueryPipelines(ctx context.Context, repoDID, cursor string, triggers ...string) (*spindle.QueryPipelinesOutput, error) {
	return c.QueryPipelinesWithOptions(ctx, spindle.QueryPipelinesInput{Repo: repoDID, Cursor: cursor, Triggers: triggers})
}

func (c *testPipelineClient) QueryPipelinesWithOptions(_ context.Context, input spindle.QueryPipelinesInput) (*spindle.QueryPipelinesOutput, error) {
	c.cursors = append(c.cursors, input.Cursor)
	c.queryInputs = append(c.queryInputs, input)
	if c.err != nil {
		return nil, c.err
	}
	response := c.responses[0]
	c.responses = c.responses[1:]
	return response, nil
}

func (c *testPipelineClient) QueryPipelinesByCommits(ctx context.Context, repoDID string, commits, triggers []string, cursor string) (*spindle.QueryPipelinesOutput, error) {
	return c.QueryPipelinesWithOptions(ctx, spindle.QueryPipelinesInput{Repo: repoDID, Cursor: cursor, Commits: commits, Triggers: triggers})
}

func (c *testPipelineClient) DescribeSpindle(context.Context) (*spindle.Description, error) {
	return c.description, c.describeErr
}

func (c *testPipelineClient) Health(context.Context) (*spindle.Health, error) {
	return c.health, c.healthErr
}

func (c *testPipelineClient) SubscribePipelineLogs(_ context.Context, _ string, _ []string, onEvent func(spindle.PipelineLogEvent) error, _ ...string) error {
	c.subscribeCalls++
	for _, event := range c.logEvents {
		if err := onEvent(event); err != nil {
			return err
		}
	}
	return c.subscribeErr
}

func (c *testPipelineClient) SubscribePipelineLogsWithOptions(ctx context.Context, _ string, opts spindle.SubscribeLogsOptions, onEvent func(spindle.PipelineLogEvent) error) error {
	c.subscribeOpts = append(c.subscribeOpts, opts)
	return c.SubscribePipelineLogs(ctx, "", opts.Workflows, onEvent, opts.Repo)
}

func (c *testPipelineClient) ApprovePipeline(_ context.Context, input spindle.ApprovePipelineInput) error {
	c.approveInput = input
	return c.err
}

func (c *testPipelineClient) RetryPipeline(_ context.Context, input spindle.RetryPipelineInput) (*spindle.RetryPipelineOutput, error) {
	c.retryCalls++
	c.retryInput = input
	return c.retryOutput, c.err
}

func (c *testPipelineClient) ListSecrets(_ context.Context, repoDID string) (*spindle.ListSecretsOutput, error) {
	c.listSecretsRepos = append(c.listSecretsRepos, repoDID)
	return c.secretsOutput, c.err
}

func (c *testPipelineClient) AddSecret(_ context.Context, input spindle.AddSecretInput) error {
	c.addSecretCalls++
	c.addSecretInput = input
	return c.err
}

func (c *testPipelineClient) RemoveSecret(_ context.Context, input spindle.RemoveSecretInput) error {
	c.removeSecretCalls++
	c.removeSecretIn = input
	return c.err
}

func TestPipelineApprovalAndRetryUseRepositoryAuth(t *testing.T) {
	pds := &testPDS{}
	client := &testPipelineClient{retryOutput: &spindle.RetryPipelineOutput{Pipeline: "rerun"}}
	service := testService(pds, &testGit{}, &testKnot{capabilities: []string{"knot-repo-token-mint"}})
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{Spindle: optionalString("spindle.example")}}}
	service.spindle = testSpindleFactory{client: client}
	target := Target{Handle: "owner.test", Repo: "example"}
	approved, err := service.ApprovePipeline(context.Background(), target, "blocked-pipeline")
	if err != nil || !approved.ApprovalRequested || client.approveInput.Repo != "did:plc:repo" {
		t.Fatalf("approved=%+v err=%v input=%+v", approved, err, client.approveInput)
	}
	retry, err := service.RetryPipeline(context.Background(), target, "old-pipeline", []string{"test.yml"})
	if err != nil || retry.OriginalPipeline != "old-pipeline" || retry.Pipeline != "rerun" || !slices.Equal(client.retryInput.Workflows, []string{"test.yml"}) {
		t.Fatalf("retry=%+v err=%v input=%+v", retry, err, client.retryInput)
	}
	origin := service.knot.(*testKnotFactory).client.(*testKnot)
	if origin.procedureInputs[0]["lxm"] != "org.tangled.ci.approvePipeline" || origin.procedureInputs[1]["lxm"] != "org.tangled.ci.retryPipeline" {
		t.Fatalf("tokens=%+v", origin.procedureInputs)
	}
	client.err = errors.New("access denied")
	if _, err := service.ApprovePipeline(context.Background(), target, "blocked-pipeline"); err == nil {
		t.Fatal("approval denial hidden")
	}
	if _, err := service.RetryPipeline(context.Background(), target, "old-pipeline", nil); err == nil {
		t.Fatal("retry denial hidden")
	}
}

func TestBlockedWorkflowsCanBeCancelled(t *testing.T) {
	workflows := []spindle.Workflow{{Name: "build.yml", Status: "blocked"}, {Name: "done.yml", Status: "success"}}
	if err := validateSelectedWorkflows(workflows, []string{"build.yml"}); err != nil {
		t.Fatal(err)
	}
	if got := selectCancellableWorkflows(workflows, nil); !slices.Equal(got, []string{"build.yml"}) {
		t.Fatalf("cancellable=%v", got)
	}
}

func TestPipelineRevisionAcceptsBothObjectHashFormats(t *testing.T) {
	service := testService(nil, &testGit{}, nil)
	for _, commit := range []string{strings.Repeat("a", 40), strings.Repeat("b", 64)} {
		resolved, ref, err := service.resolvePipelineRevision(context.Background(), commit)
		if err != nil || ref != "" || resolved != commit {
			t.Fatalf("commit=%s resolved=%s ref=%s err=%v", commit, resolved, ref, err)
		}
	}
	for _, invalid := range []string{strings.Repeat("a", 41), strings.Repeat("z", 64)} {
		if isFullCommitSHA(invalid) {
			t.Fatalf("accepted invalid hash=%s", invalid)
		}
	}
}

func TestPipelineLogsPreserveStepOutcome(t *testing.T) {
	client := &testPipelineClient{
		pipeline:  &spindle.Pipeline{Repo: "did:plc:repo"},
		logEvents: []spindle.PipelineLogEvent{{Type: "control", Control: &spindle.PipelineLogControl{Status: "end", Outcome: "failed", Workflow: "ci.yml"}}},
	}
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo")}}}
	service.spindle = testSpindleFactory{client: client}
	var events []PipelineLogEvent
	_, err := service.PipelineLogs(context.Background(), Target{Handle: "owner.test", Repo: "example"}, "pipeline", nil, func(event PipelineLogEvent) error { events = append(events, event); return nil })
	if err != nil || len(events) != 1 || events[0].Control.Outcome != "failed" {
		t.Fatalf("events=%+v err=%v", events, err)
	}
}

func TestListPipelinesFiltersByCommitsTriggersAndLimit(t *testing.T) {
	commitA := strings.Repeat("a", 40)
	commitB := strings.Repeat("b", 40)
	client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{
		Pipelines: []spindle.Pipeline{
			{ID: "p1", Commit: commitA, CreatedAt: "2026-10-02T00:00:00Z"},
			{ID: "p2", Commit: commitB, CreatedAt: "2026-10-01T00:00:00Z"},
		},
		Cursor: "more",
	}}}
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
	}}}
	service.spindle = testSpindleFactory{client: client}

	got, err := service.ListPipelines(context.Background(), Target{Handle: "owner.test", Repo: "example"}, PipelineListOptions{
		Commits:  []string{strings.ToUpper(commitA), commitB, commitA},
		Triggers: []string{"pr", "manual"},
		Limit:    1,
	})
	if err != nil {
		t.Fatalf("ListPipelines() error = %v", err)
	}
	if len(got) != 1 || got[0].ID != "p1" {
		t.Fatalf("got = %+v", got)
	}
	if len(client.queryInputs) != 1 {
		t.Fatalf("calls = %d, want 1", len(client.queryInputs))
	}
	input := client.queryInputs[0]
	if input.Limit != 1 || !slices.Equal(input.Commits, []string{commitA, commitB}) || !slices.Equal(input.Triggers, []string{"org.tangled.event.pullRequest", "org.tangled.ci.trigger.manual"}) {
		t.Fatalf("query input = %+v", input)
	}
}

func TestPipelineStatusesBatchesCommitsAndSelectsNewest(t *testing.T) {
	commits := make([]string, 27)
	for i := range commits {
		commits[i] = fmt.Sprintf("%040x", i+1)
	}
	client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{
		{Pipelines: []spindle.Pipeline{
			{ID: "old", Commit: commits[0], CreatedAt: "2026-10-01T00:00:00Z", Workflows: []spindle.Workflow{{Status: "failed"}}},
			{ID: "new", Commit: commits[0], CreatedAt: "2026-10-02T00:00:00Z", Workflows: []spindle.Workflow{{Status: "success"}}},
		}},
		{Pipelines: []spindle.Pipeline{
			{ID: "batch2", Commit: commits[26], CreatedAt: "2026-10-03T00:00:00Z", Workflows: []spindle.Workflow{{Status: "failed"}}},
		}},
	}}
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
	}}}
	service.spindle = testSpindleFactory{client: client}

	result, err := service.PipelineStatuses(context.Background(), Target{Handle: "owner.test", Repo: "example"}, commits)
	if err != nil {
		t.Fatalf("PipelineStatuses() error = %v", err)
	}
	if len(client.queryInputs) != 2 || len(client.queryInputs[0].Commits) != 25 || len(client.queryInputs[1].Commits) != 2 {
		t.Fatalf("batches = %+v", client.queryInputs)
	}
	if len(result.Items) != 2 || !result.HasFailures {
		t.Fatalf("result = %+v", result)
	}
	if result.Items[0].Pipeline.ID != "new" || result.Items[0].State != "success" {
		t.Fatalf("items[0] = %+v", result.Items[0])
	}
	if result.Items[1].Pipeline.ID != "batch2" || result.Items[1].State != "failed" {
		t.Fatalf("items[1] = %+v", result.Items[1])
	}
}

func TestPipelineLogsSetsLiveFlagFromWorkflowStates(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   string
		wantLive bool
	}{
		{"running", "running", true},
		{"blocked", "blocked", true},
		{"success", "success", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &testPipelineClient{
				pipeline: &spindle.Pipeline{Repo: "did:plc:repo", Workflows: []spindle.Workflow{{Status: tc.status}}},
			}
			service := testService(&testPDS{}, &testGit{}, &testKnot{})
			service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo")}}}
			service.spindle = testSpindleFactory{client: client}
			if _, err := service.PipelineLogs(context.Background(), Target{Handle: "owner.test", Repo: "example"}, "p1", nil, func(PipelineLogEvent) error { return nil }); err != nil {
				t.Fatal(err)
			}
			if len(client.subscribeOpts) != 1 || client.subscribeOpts[0].Live != tc.wantLive {
				t.Fatalf("subscribeOpts = %+v, want Live=%t", client.subscribeOpts, tc.wantLive)
			}
		})
	}
}

func TestSpindleInfoCombinesDescribeAndHealth(t *testing.T) {
	client := &testPipelineClient{
		description: &spindle.Description{
			DID:          "did:web:spindle.example",
			Version:      "0.5.0",
			Capabilities: []string{"tangled1.0"},
			Contact:      &spindle.ContactInfo{Email: "ci@example.com"},
		},
		health: &spindle.Health{Status: 200, LatencyMs: 12},
	}
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
	}}}
	service.spindle = testSpindleFactory{client: client}

	target := Target{Handle: "owner.test", Repo: "example"}
	info, err := service.SpindleInfo(context.Background(), &target, "")
	if err != nil {
		t.Fatalf("SpindleInfo() error = %v", err)
	}
	if info.DID != "did:web:spindle.example" || info.Version != "0.5.0" || !info.Healthy || info.HealthStatus != 200 || info.ContactEmail != "ci@example.com" {
		t.Fatalf("info = %+v", info)
	}
}

func TestPipelineStatusesComparesFractionalRFC3339Chronologically(t *testing.T) {
	commit := strings.Repeat("c", 40)
	client := &testPipelineClient{
		responses: []*spindle.QueryPipelinesOutput{
			{
				Pipelines: []spindle.Pipeline{
					{ID: "older", Commit: commit, CreatedAt: "2026-10-02T00:00:00Z", Workflows: []spindle.Workflow{{ID: "ci", Status: "failed"}}},
					{ID: "newer", Commit: commit, CreatedAt: "2026-10-02T00:00:00.1Z", Workflows: []spindle.Workflow{{ID: "ci", Status: "success"}}},
				},
			},
		},
	}
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
	}}}
	service.spindle = testSpindleFactory{client: client}

	result, err := service.PipelineStatuses(context.Background(), Target{Handle: "owner.test", Repo: "example"}, []string{commit})
	if err != nil {
		t.Fatalf("PipelineStatuses() error = %v", err)
	}
	if len(result.Items) != 1 || result.Items[0].Pipeline.ID != "newer" || result.HasFailures {
		t.Fatalf("result = %+v", result)
	}
}

func TestListPipelinesAppliesLimitPerCommitBatch(t *testing.T) {
	commits := make([]string, 26)
	for i := range commits {
		commits[i] = fmt.Sprintf("%040x", i+1)
	}
	client := &testPipelineClient{
		responses: []*spindle.QueryPipelinesOutput{
			{
				Pipelines: []spindle.Pipeline{{ID: "p1", Commit: commits[0], CreatedAt: "2026-10-02T00:00:00Z"}},
				Cursor:    "more-pages",
			},
			{
				Pipelines: []spindle.Pipeline{{ID: "p2", Commit: commits[25], CreatedAt: "2026-10-02T00:00:00.5Z"}},
				Cursor:    "more-pages",
			},
		},
	}
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
	}}}
	service.spindle = testSpindleFactory{client: client}

	got, err := service.ListPipelines(context.Background(), Target{Handle: "owner.test", Repo: "example"}, PipelineListOptions{
		Commits: commits,
		Limit:   1,
	})
	if err != nil {
		t.Fatalf("ListPipelines() error = %v", err)
	}
	if len(got) != 1 || got[0].ID != "p2" {
		t.Fatalf("got = %+v", got)
	}
	if len(client.queryInputs) != 2 || client.queryInputs[0].Limit != 1 || client.queryInputs[1].Limit != 1 {
		t.Fatalf("queryInputs = %+v", client.queryInputs)
	}
}

func TestSpindleInfoPublicOnlyBlocksLoopbackAndAllowsApproved(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/xrpc/org.tangled.spindle.describeSpindle" {
			_, _ = fmt.Fprint(w, `{"did":"did:web:spindle.local","version":"1.0.0"}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"status":"ok"}`)
	}))
	defer server.Close()

	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.spindle = productionSpindleFactory{httpClient: server.Client()}

	t.Setenv("TG_SPINDLE_ALLOW_PRIVATE", "")
	if _, err := service.SpindleInfo(context.Background(), nil, server.URL, SpindleInfoOptions{PublicOnly: true}); err == nil {
		t.Fatal("SpindleInfo(PublicOnly=true) reached loopback server")
	}
	if _, err := service.SpindleInfo(context.Background(), nil, "http://127.0.0.1:8080", SpindleInfoOptions{PublicOnly: true}); err == nil {
		t.Fatal("SpindleInfo(PublicOnly=true) allowed plaintext http")
	}

	t.Setenv("TG_SPINDLE_ALLOW_PRIVATE", server.URL)
	info, err := service.SpindleInfo(context.Background(), nil, server.URL, SpindleInfoOptions{PublicOnly: true})
	if err != nil {
		t.Fatalf("approved SpindleInfo() error = %v", err)
	}
	if !info.Healthy || info.DID != "did:web:spindle.local" {
		t.Fatalf("info = %+v", info)
	}
}

func TestPipelineStatusBranchSelectionAndFallbacks(t *testing.T) {
	mainSHA := strings.Repeat("1", 40)
	featSHA := strings.Repeat("2", 40)
	target := Target{Handle: "owner.test", Repo: "example"}

	newService := func(git *testGit, client *testPipelineClient) *Service {
		service := testService(&testPDS{}, git, &testKnot{
			gitRefs: &knot.GitRefs{
				DefaultBranch: "main",
				Refs: map[string]string{
					"refs/heads/main":    mainSHA,
					"refs/heads/feature": featSHA,
				},
			},
		})
		service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot: "knot.example", Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
		}}}
		service.spindle = testSpindleFactory{client: client}
		return service
	}

	t.Run("explicit branch checks remote branch tip", func(t *testing.T) {
		git := &testGit{branch: "main"}
		client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{
			Pipelines: []spindle.Pipeline{{ID: "p-feat", Commit: featSHA}},
		}}}
		service := newService(git, client)

		status, err := service.PipelineStatus(context.Background(), target, PipelineStatusOptions{Branch: "refs/heads/feature"})
		if err != nil {
			t.Fatalf("PipelineStatus() error = %v", err)
		}
		if status.Branch != "feature" || status.Commit != featSHA || status.Pipeline.ID != "p-feat" {
			t.Fatalf("status = %+v", status)
		}
		if git.branchCalls != 0 {
			t.Fatalf("CurrentBranch() calls = %d, want 0", git.branchCalls)
		}
		if len(client.queryInputs) != 1 || !slices.Equal(client.queryInputs[0].Commits, []string{featSHA}) {
			t.Fatalf("queryInputs = %+v", client.queryInputs)
		}
	})

	t.Run("current branch detection checks checked-out branch", func(t *testing.T) {
		git := &testGit{branch: "feature"}
		client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{
			Pipelines: []spindle.Pipeline{{ID: "p-feat", Commit: featSHA}},
		}}}
		service := newService(git, client)

		status, err := service.PipelineStatus(context.Background(), target, PipelineStatusOptions{UseCurrentBranch: true})
		if err != nil {
			t.Fatalf("PipelineStatus() error = %v", err)
		}
		if status.Branch != "feature" || status.Pipeline.ID != "p-feat" || git.branchCalls != 1 {
			t.Fatalf("status = %+v branchCalls = %d", status, git.branchCalls)
		}
	})

	t.Run("detached HEAD falls back to default branch", func(t *testing.T) {
		git := &testGit{branchErr: errors.New("no current branch (detached HEAD)")}
		client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{
			Pipelines: []spindle.Pipeline{{ID: "p-main", Commit: mainSHA}},
		}}}
		service := newService(git, client)

		status, err := service.PipelineStatus(context.Background(), target, PipelineStatusOptions{UseCurrentBranch: true})
		if err != nil {
			t.Fatalf("PipelineStatus() error = %v", err)
		}
		if status.Branch != "main" || status.Pipeline.ID != "p-main" {
			t.Fatalf("status = %+v", status)
		}
	})

	t.Run("explicit target skips current branch detection", func(t *testing.T) {
		git := &testGit{branch: "feature"}
		client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{
			Pipelines: []spindle.Pipeline{{ID: "p-main", Commit: mainSHA}},
		}}}
		service := newService(git, client)

		status, err := service.PipelineStatus(context.Background(), target)
		if err != nil {
			t.Fatalf("PipelineStatus() error = %v", err)
		}
		if status.Branch != "main" || status.Pipeline.ID != "p-main" || git.branchCalls != 0 {
			t.Fatalf("status = %+v branchCalls = %d", status, git.branchCalls)
		}
	})

	t.Run("unpushed current branch errors instead of showing default branch", func(t *testing.T) {
		git := &testGit{branch: "local-only"}
		client := &testPipelineClient{}
		service := newService(git, client)

		_, err := service.PipelineStatus(context.Background(), target, PipelineStatusOptions{UseCurrentBranch: true})
		if err == nil || !strings.Contains(err.Error(), `branch "local-only" not found`) || !strings.Contains(err.Error(), "push the branch first") {
			t.Fatalf("error = %v", err)
		}
		if len(client.queryInputs) != 0 {
			t.Fatalf("unexpected spindle queries: %+v", client.queryInputs)
		}
	})

	t.Run("missing explicit branch errors", func(t *testing.T) {
		service := newService(&testGit{}, &testPipelineClient{})
		_, err := service.PipelineStatus(context.Background(), target, PipelineStatusOptions{Branch: "missing"})
		if err == nil || !strings.Contains(err.Error(), `branch "missing" not found`) {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("invalid branch name errors before network calls", func(t *testing.T) {
		service := newService(&testGit{}, &testPipelineClient{})
		for _, bad := range []string{"   ", "refs/heads/"} {
			if _, err := service.PipelineStatus(context.Background(), target, PipelineStatusOptions{Branch: bad}); err == nil {
				t.Fatalf("Branch=%q succeeded, want error", bad)
			}
		}
	})

	t.Run("missing pipeline on named branch includes branch name", func(t *testing.T) {
		client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{Pipelines: nil}}}
		service := newService(&testGit{}, client)
		_, err := service.PipelineStatus(context.Background(), target, PipelineStatusOptions{Branch: "feature"})
		if err == nil || !strings.Contains(err.Error(), `branch "feature"`) {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("default branch without head commit errors before querying spindle", func(t *testing.T) {
		client := &testPipelineClient{}
		service := testService(&testPDS{}, &testGit{}, &testKnot{
			gitRefs: &knot.GitRefs{
				DefaultBranch: "main",
				Refs:          map[string]string{},
			},
		})
		service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot: "knot.example", Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
		}}}
		service.spindle = testSpindleFactory{client: client}

		_, err := service.PipelineStatus(context.Background(), target)
		if err == nil || !strings.Contains(err.Error(), `default branch "main" has no head commit`) {
			t.Fatalf("error = %v", err)
		}
		if len(client.queryInputs) != 0 {
			t.Fatalf("unexpected spindle queries: %+v", client.queryInputs)
		}
	})
}

func TestListPipelinesResolvesLocalAndRemoteRevisions(t *testing.T) {
	mainSHA := strings.Repeat("a", 40)
	headSHA := strings.Repeat("b", 40)
	remoteOnlySHA := strings.Repeat("c", 40)
	tagObjectSHA := strings.Repeat("9", 40)
	tagCommitSHA := strings.Repeat("d", 40)
	fullSHA := strings.Repeat("e", 64)
	target := Target{Handle: "owner.test", Repo: "example"}

	newService := func(git *testGit, knotClient *testKnot, client *testPipelineClient) *Service {
		service := testService(&testPDS{}, git, knotClient)
		service.appview = testAppview{
			repo: &tangled.Repo{Value: tangled.RepoMetadata{
				Knot: "knot.example", Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
			}},
			refs: map[string]map[string]string{
				"did:plc:repo": {
					"refs/tags/v1.0": tagCommitSHA,
				},
			},
		}
		service.spindle = testSpindleFactory{client: client}
		return service
	}

	t.Run("local checkout resolves revisions locally, deduplicates, and falls back to remote refs", func(t *testing.T) {
		git := &testGit{commits: map[string]string{
			"HEAD":    headSHA,
			"bbbbbbb": headSHA,
		}}
		knotClient := &testKnot{gitRefs: &knot.GitRefs{
			DefaultBranch: "main",
			Refs: map[string]string{
				"refs/heads/main":        mainSHA,
				"refs/heads/remote-only": remoteOnlySHA,
			},
		}}
		client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{
			Pipelines: []spindle.Pipeline{{ID: "p1", Commit: headSHA}},
		}}}
		service := newService(git, knotClient, client)

		got, err := service.ListPipelines(context.Background(), target, PipelineListOptions{
			Commits:     []string{strings.ToUpper(headSHA)},
			Revisions:   []string{"HEAD", "bbbbbbb", "remote-only", strings.ToUpper(fullSHA)},
			UseLocalGit: true,
		})
		if err != nil {
			t.Fatalf("ListPipelines() error = %v", err)
		}
		if len(got) != 1 || got[0].ID != "p1" {
			t.Fatalf("got = %+v", got)
		}
		wantCommits := []string{headSHA, remoteOnlySHA, fullSHA}
		if len(client.queryInputs) != 1 || !slices.Equal(client.queryInputs[0].Commits, wantCommits) {
			t.Fatalf("commits = %q, want %q", client.queryInputs[0].Commits, wantCommits)
		}
		if knotClient.gitRefsCalls != 1 {
			t.Fatalf("GetGitRefs() calls = %d, want 1", knotClient.gitRefsCalls)
		}
	})

	t.Run("explicit target resolves branches and peels annotated tags in both spellings without touching local git", func(t *testing.T) {
		git := &testGit{commits: map[string]string{"HEAD": headSHA, "main": headSHA}}
		knotClient := &testKnot{gitRefs: &knot.GitRefs{
			DefaultBranch: "main",
			Refs: map[string]string{
				"refs/heads/main": mainSHA,
				"refs/tags/v1.0":  tagObjectSHA,
			},
		}}
		client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{Pipelines: nil}}}
		service := newService(git, knotClient, client)

		_, err := service.ListPipelines(context.Background(), target, PipelineListOptions{
			Revisions:   []string{"HEAD", "main", "v1.0", "refs/tags/v1.0", "refs/heads/main"},
			UseLocalGit: false,
		})
		if err != nil {
			t.Fatalf("ListPipelines() error = %v", err)
		}
		if len(git.resolveCalls) != 0 {
			t.Fatalf("unexpected local git calls: %q", git.resolveCalls)
		}
		if knotClient.gitRefsCalls != 1 {
			t.Fatalf("GetGitRefs() calls = %d, want 1", knotClient.gitRefsCalls)
		}
		wantCommits := []string{mainSHA, tagCommitSHA}
		if !slices.Equal(client.queryInputs[0].Commits, wantCommits) {
			t.Fatalf("commits = %q, want %q", client.queryInputs[0].Commits, wantCommits)
		}
	})

	t.Run("direct knot mode peels remote annotated tags via ListCommits", func(t *testing.T) {
		knotClient := &testKnot{
			records: map[string]*atproto.GetRecordOutput{
				tangled.RepoCollection + "/self": {
					URI: "at://did:plc:repo/org.tangled.repo.manifest/self",
					Value: map[string]any{
						"$type":   tangled.RepoCollection,
						"name":    "example",
						"spindle": "spindle.example",
						"declaration": map[string]any{
							"owner": "did:plc:owner",
							"name":  "example",
						},
					},
				},
			},
			gitRefs: &knot.GitRefs{
				DefaultBranch: "main",
				Refs: map[string]string{
					"refs/heads/main": mainSHA,
					"refs/tags/v1.0":  tagObjectSHA,
				},
			},
			gitCommits: &knot.GitCommitList{
				Commits: []knot.GitCommit{{Hash: tagCommitSHA}},
			},
		}
		client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{Pipelines: nil}}}
		service := newService(&testGit{}, knotClient, client)
		service.readVia = "knot"

		_, err := service.ListPipelines(context.Background(), Target{RepoDID: "did:plc:repo"}, PipelineListOptions{
			Revisions: []string{"v1.0", "refs/tags/v1.0"},
		})
		if err != nil {
			t.Fatalf("ListPipelines() error = %v", err)
		}
		if !slices.Equal(client.queryInputs[0].Commits, []string{tagCommitSHA}) {
			t.Fatalf("commits = %q, want [%s]", client.queryInputs[0].Commits, tagCommitSHA)
		}
	})

	t.Run("tag peeling failure returns an actionable error instead of querying tag object ID", func(t *testing.T) {
		knotClient := &testKnot{gitRefs: &knot.GitRefs{
			DefaultBranch: "main",
			Refs: map[string]string{
				"refs/heads/main": mainSHA,
				"refs/tags/v1.0":  tagObjectSHA,
			},
		}}
		client := &testPipelineClient{}
		service := newService(&testGit{}, knotClient, client)
		service.appview = testAppview{
			repo: &tangled.Repo{Value: tangled.RepoMetadata{
				Knot: "knot.example", Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
			}},
			refErr: errors.New("appview unavailable"),
		}

		for _, rev := range []string{"v1.0", "refs/tags/v1.0"} {
			_, err := service.ListPipelines(context.Background(), target, PipelineListOptions{Revisions: []string{rev}})
			if err == nil || !strings.Contains(err.Error(), "resolve tag") || !strings.Contains(err.Error(), "appview unavailable") {
				t.Fatalf("rev=%q error = %v", rev, err)
			}
		}
		if len(client.queryInputs) != 0 {
			t.Fatalf("unexpected spindle queries: %+v", client.queryInputs)
		}
	})

	t.Run("checkout fallback preserves Knot/auth error for unauthorized private repository", func(t *testing.T) {
		git := &testGit{commits: map[string]string{}}
		knotClient := &testKnot{}
		service := newService(git, knotClient, &testPipelineClient{})
		service.sessions = &peekingTestSessions{}
		service.appview = testAppview{repo: &tangled.Repo{
			Value: tangled.RepoMetadata{
				Knot:    "knot.example",
				Spindle: optionalString("spindle.example"),
				RepoDid: optionalString("did:plc:repo"),
			},
			Manifest: tangled.Manifest{Visibility: "private"},
		}}

		_, err := service.ListPipelines(context.Background(), target, PipelineListOptions{
			Revisions:   []string{"remote-only"},
			UseLocalGit: true,
		})
		if err == nil || !errors.Is(err, ErrNotAuthenticated) {
			t.Fatalf("error = %v, want wrapped ErrNotAuthenticated", err)
		}
	})

	t.Run("full SHA revision skips both local git and remote refs", func(t *testing.T) {
		git := &testGit{}
		knotClient := &testKnot{}
		client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{Pipelines: nil}}}
		service := newService(git, knotClient, client)

		_, err := service.ListPipelines(context.Background(), target, PipelineListOptions{
			Revisions: []string{strings.ToUpper(fullSHA)},
		})
		if err != nil {
			t.Fatalf("ListPipelines() error = %v", err)
		}
		if len(git.resolveCalls) != 0 || knotClient.gitRefsCalls != 0 {
			t.Fatalf("resolveCalls=%q gitRefsCalls=%d, want 0", git.resolveCalls, knotClient.gitRefsCalls)
		}
		if !slices.Equal(client.queryInputs[0].Commits, []string{fullSHA}) {
			t.Fatalf("commits = %q", client.queryInputs[0].Commits)
		}
	})

	t.Run("ambiguous remote branch and tag requires full ref", func(t *testing.T) {
		knotClient := &testKnot{gitRefs: &knot.GitRefs{
			DefaultBranch: "main",
			Refs: map[string]string{
				"refs/heads/release": mainSHA,
				"refs/tags/release":  tagObjectSHA,
			},
		}}
		service := newService(&testGit{}, knotClient, &testPipelineClient{})
		_, err := service.ListPipelines(context.Background(), target, PipelineListOptions{
			Revisions: []string{"release"},
		})
		if err == nil || !strings.Contains(err.Error(), "ambiguous") {
			t.Fatalf("error = %v, want ambiguous error", err)
		}
	})

	t.Run("unknown remote revision and empty revision fail clearly", func(t *testing.T) {
		knotClient := &testKnot{gitRefs: &knot.GitRefs{
			DefaultBranch: "main",
			Refs:          map[string]string{"refs/heads/main": mainSHA},
		}}
		service := newService(&testGit{}, knotClient, &testPipelineClient{})
		if _, err := service.ListPipelines(context.Background(), target, PipelineListOptions{Revisions: []string{"  "}}); err == nil {
			t.Fatal("blank revision succeeded, want error")
		}
		_, err := service.ListPipelines(context.Background(), target, PipelineListOptions{Revisions: []string{"HEAD~1"}})
		if err == nil || !strings.Contains(err.Error(), "not found in remote refs") {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestPipelineSucceeded(t *testing.T) {
	tests := []struct {
		name      string
		workflows []PipelineWorkflow
		want      bool
	}{
		{name: "empty", workflows: nil, want: false},
		{name: "single success", workflows: []PipelineWorkflow{{ID: "build.yml", Status: "success"}}, want: true},
		{name: "multiple success", workflows: []PipelineWorkflow{{ID: "build.yml", Status: "success"}, {ID: "test.yml", Status: "success"}}, want: true},
		{name: "running", workflows: []PipelineWorkflow{{ID: "build.yml", Status: "running"}}, want: false},
		{name: "pending", workflows: []PipelineWorkflow{{ID: "build.yml", Status: "pending"}}, want: false},
		{name: "blocked", workflows: []PipelineWorkflow{{ID: "build.yml", Status: "blocked"}}, want: false},
		{name: "cancelled", workflows: []PipelineWorkflow{{ID: "build.yml", Status: "cancelled"}}, want: false},
		{name: "failed", workflows: []PipelineWorkflow{{ID: "build.yml", Status: "failed"}}, want: false},
		{name: "timeout", workflows: []PipelineWorkflow{{ID: "build.yml", Status: "timeout"}}, want: false},
		{name: "mixed success and cancelled", workflows: []PipelineWorkflow{{ID: "build.yml", Status: "success"}, {ID: "test.yml", Status: "cancelled"}}, want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := pipelineSucceeded(test.workflows); got != test.want {
				t.Fatalf("pipelineSucceeded() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestPipelineWorkflowsSucceeded(t *testing.T) {
	workflows := []PipelineWorkflow{
		{ID: "build.yml", Name: "Build", Status: "success"},
		{ID: "lint.yml", Name: "build.yml", Status: "failed"},
		{ID: "id-only.yml", Name: "", Status: "success"},
		{ID: "cancel.yml", Name: "cancel.yml", Status: "cancelled"},
	}
	tests := []struct {
		name     string
		selected []string
		want     bool
	}{
		{name: "all workflows with failure", selected: nil, want: false},
		{name: "selected by Name matches Spindle subscription semantics over ID collision", selected: []string{"build.yml"}, want: false},
		{name: "selected by Name succeeds", selected: []string{"Build"}, want: true},
		{name: "selected by ID fallback when Name empty", selected: []string{"id-only.yml"}, want: true},
		{name: "selected failed workflow by ID", selected: []string{"lint.yml"}, want: false},
		{name: "selected cancelled workflow", selected: []string{"cancel.yml"}, want: false},
		{name: "mixed selected workflows", selected: []string{"Build", "cancel.yml"}, want: false},
		{name: "unknown workflow", selected: []string{"missing.yml"}, want: false},
		{name: "empty selector", selected: []string{""}, want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := pipelineWorkflowsSucceeded(workflows, test.selected); got != test.want {
				t.Fatalf("pipelineWorkflowsSucceeded(%v) = %t, want %t", test.selected, got, test.want)
			}
		})
	}
}

func TestPipelineStatusSetsSucceededForNonSuccessStates(t *testing.T) {
	for _, tc := range []struct {
		name            string
		status          string
		wantSucceeded   bool
		wantHasFailures bool
	}{
		{name: "success", status: "success", wantSucceeded: true, wantHasFailures: false},
		{name: "running", status: "running", wantSucceeded: false, wantHasFailures: false},
		{name: "pending", status: "pending", wantSucceeded: false, wantHasFailures: false},
		{name: "blocked", status: "blocked", wantSucceeded: false, wantHasFailures: false},
		{name: "cancelled", status: "cancelled", wantSucceeded: false, wantHasFailures: false},
		{name: "failed", status: "failed", wantSucceeded: false, wantHasFailures: true},
		{name: "timeout", status: "timeout", wantSucceeded: false, wantHasFailures: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{
				Pipelines: []spindle.Pipeline{{
					ID: "latest", Commit: "abc", Workflows: []spindle.Workflow{{ID: "ci.yml", Status: tc.status}},
				}},
			}}}
			service := testService(&testPDS{}, &testGit{}, &testKnot{defaultBranch: &knot.DefaultBranch{Name: "main", Hash: "abc"}})
			service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
				Knot: "knot.example", Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
			}}}
			service.spindle = testSpindleFactory{client: client}

			status, err := service.PipelineStatus(context.Background(), Target{Handle: "owner.test", Repo: "example"})
			if err != nil {
				t.Fatalf("PipelineStatus() error = %v", err)
			}
			if status.Succeeded != tc.wantSucceeded || status.HasFailures != tc.wantHasFailures {
				t.Fatalf("status = %+v, want Succeeded=%t HasFailures=%t", status, tc.wantSucceeded, tc.wantHasFailures)
			}
		})
	}
}

func TestPipelineStatusesSucceededRequiresEveryRequestedCommitToSucceed(t *testing.T) {
	commitA := strings.Repeat("a", 40)
	commitB := strings.Repeat("b", 40)

	tests := []struct {
		name          string
		commits       []string
		pipelines     []spindle.Pipeline
		wantSucceeded bool
	}{
		{
			name:    "all commits succeeded",
			commits: []string{commitA, commitB},
			pipelines: []spindle.Pipeline{
				{ID: "p1", Commit: commitA, Workflows: []spindle.Workflow{{ID: "ci.yml", Status: "success"}}},
				{ID: "p2", Commit: commitB, Workflows: []spindle.Workflow{{ID: "ci.yml", Status: "success"}}},
			},
			wantSucceeded: true,
		},
		{
			name:    "missing pipeline for requested commit",
			commits: []string{commitA, commitB},
			pipelines: []spindle.Pipeline{
				{ID: "p1", Commit: commitA, Workflows: []spindle.Workflow{{ID: "ci.yml", Status: "success"}}},
			},
			wantSucceeded: false,
		},
		{
			name:    "one commit still running",
			commits: []string{commitA, commitB},
			pipelines: []spindle.Pipeline{
				{ID: "p1", Commit: commitA, Workflows: []spindle.Workflow{{ID: "ci.yml", Status: "success"}}},
				{ID: "p2", Commit: commitB, Workflows: []spindle.Workflow{{ID: "ci.yml", Status: "running"}}},
			},
			wantSucceeded: false,
		},
		{
			name:          "no pipelines at all",
			commits:       []string{commitA},
			pipelines:     nil,
			wantSucceeded: false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{Pipelines: test.pipelines}}}
			service := testService(&testPDS{}, &testGit{}, &testKnot{})
			service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
				Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
			}}}
			service.spindle = testSpindleFactory{client: client}

			result, err := service.PipelineStatuses(context.Background(), Target{Handle: "owner.test", Repo: "example"}, test.commits)
			if err != nil {
				t.Fatalf("PipelineStatuses() error = %v", err)
			}
			if result.Succeeded != test.wantSucceeded {
				t.Fatalf("Succeeded = %t, want %t (result=%+v)", result.Succeeded, test.wantSucceeded, result)
			}
		})
	}
}

func TestPipelineLogsCheckStatusRefreshesFinalStateAndRespectsWorkflowFilter(t *testing.T) {
	t.Run("skips refresh when CheckStatus is false", func(t *testing.T) {
		client := &testPipelineClient{
			pipeline: &spindle.Pipeline{Repo: "did:plc:repo", Workflows: []spindle.Workflow{{ID: "build.yml", Status: "failed"}}},
		}
		service := testService(&testPDS{}, &testGit{}, &testKnot{})
		service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo")}}}
		service.spindle = testSpindleFactory{client: client}

		result, err := service.PipelineLogs(context.Background(), Target{Handle: "owner.test", Repo: "example"}, "p1", nil, func(PipelineLogEvent) error { return nil })
		if err != nil {
			t.Fatalf("PipelineLogs() error = %v", err)
		}
		if client.getCalls != 1 || result.Pipeline != nil || result.Succeeded {
			t.Fatalf("getCalls=%d result=%+v", client.getCalls, result)
		}
	})

	t.Run("refreshes live pipeline from running to success", func(t *testing.T) {
		client := &testPipelineClient{
			pipelines: []*spindle.Pipeline{
				{ID: "p1", Repo: "did:plc:repo", Workflows: []spindle.Workflow{{ID: "build.yml", Status: "running"}}},
				{ID: "p1", Repo: "did:plc:repo", Workflows: []spindle.Workflow{{ID: "build.yml", Status: "success"}}},
			},
		}
		service := testService(&testPDS{}, &testGit{}, &testKnot{})
		service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo")}}}
		service.spindle = testSpindleFactory{client: client}

		result, err := service.PipelineLogs(context.Background(), Target{Handle: "owner.test", Repo: "example"}, "p1", nil, func(PipelineLogEvent) error { return nil }, PipelineLogsOptions{CheckStatus: true})
		if err != nil {
			t.Fatalf("PipelineLogs() error = %v", err)
		}
		if client.getCalls != 2 || !result.Succeeded || result.Pipeline == nil {
			t.Fatalf("getCalls=%d result=%+v", client.getCalls, result)
		}
	})

	t.Run("evaluates only selected workflows", func(t *testing.T) {
		final := &spindle.Pipeline{
			ID:   "p1",
			Repo: "did:plc:repo",
			Workflows: []spindle.Workflow{
				{ID: "build.yml", Name: "build.yml", Status: "success"},
				{ID: "lint.yml", Name: "lint.yml", Status: "cancelled"},
			},
		}
		for _, tc := range []struct {
			name          string
			workflows     []string
			wantSucceeded bool
		}{
			{name: "selected succeeded workflow", workflows: []string{"build.yml"}, wantSucceeded: true},
			{name: "selected cancelled workflow", workflows: []string{"lint.yml"}, wantSucceeded: false},
			{name: "all workflows includes cancelled", workflows: nil, wantSucceeded: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				client := &testPipelineClient{pipeline: final}
				service := testService(&testPDS{}, &testGit{}, &testKnot{})
				service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo")}}}
				service.spindle = testSpindleFactory{client: client}

				result, err := service.PipelineLogs(context.Background(), Target{Handle: "owner.test", Repo: "example"}, "p1", tc.workflows, func(PipelineLogEvent) error { return nil }, PipelineLogsOptions{CheckStatus: true})
				if err != nil {
					t.Fatalf("PipelineLogs() error = %v", err)
				}
				if result.Succeeded != tc.wantSucceeded {
					t.Fatalf("Succeeded = %t, want %t", result.Succeeded, tc.wantSucceeded)
				}
			})
		}
	})

	t.Run("propagates stream and post-stream refresh errors", func(t *testing.T) {
		streamErr := errors.New("stream broke")
		client := &testPipelineClient{
			pipeline:     &spindle.Pipeline{ID: "p1", Repo: "did:plc:repo", Workflows: []spindle.Workflow{{ID: "build.yml", Status: "success"}}},
			subscribeErr: streamErr,
		}
		service := testService(&testPDS{}, &testGit{}, &testKnot{})
		service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo")}}}
		service.spindle = testSpindleFactory{client: client}

		if _, err := service.PipelineLogs(context.Background(), Target{Handle: "owner.test", Repo: "example"}, "p1", nil, func(PipelineLogEvent) error { return nil }, PipelineLogsOptions{CheckStatus: true}); !errors.Is(err, streamErr) {
			t.Fatalf("stream err = %v, want %v", err, streamErr)
		}
		if client.getCalls != 1 {
			t.Fatalf("getCalls = %d after stream error, want 1", client.getCalls)
		}

		refreshErr := errors.New("spindle unreachable")
		client = &testPipelineClient{
			pipeline: &spindle.Pipeline{ID: "p1", Repo: "did:plc:repo", Workflows: []spindle.Workflow{{ID: "build.yml", Status: "running"}}},
			getErrs:  []error{nil, refreshErr},
		}
		service.spindle = testSpindleFactory{client: client}
		if _, err := service.PipelineLogs(context.Background(), Target{Handle: "owner.test", Repo: "example"}, "p1", nil, func(PipelineLogEvent) error { return nil }, PipelineLogsOptions{CheckStatus: true}); !errors.Is(err, refreshErr) {
			t.Fatalf("refresh err = %v, want %v", err, refreshErr)
		}
	})

	t.Run("mints fresh getPipeline token for private repo after streaming", func(t *testing.T) {
		pds := &testPDS{}
		knotClient := &testKnot{capabilities: []string{knot.CapabilitySocialWrites, knot.CapabilityPrivateRepos, knot.CapabilityRepoTokenMint}}
		client := &testPipelineClient{
			pipelines: []*spindle.Pipeline{
				{ID: "p1", Repo: "did:plc:repo", Workflows: []spindle.Workflow{{ID: "build.yml", Status: "running"}}},
				{ID: "p1", Repo: "did:plc:repo", Workflows: []spindle.Workflow{{ID: "build.yml", Status: "success"}}},
			},
		}
		repo := privateTestRepo()
		repo.Value.Spindle = optionalString("spindle.example")
		service := testService(pds, &testGit{}, knotClient)
		service.appview = testAppview{repo: repo}
		service.spindle = testSpindleFactory{client: client}

		result, err := service.PipelineLogs(context.Background(), Target{Handle: "owner.test", Repo: "secret"}, "p1", nil, func(PipelineLogEvent) error { return nil }, PipelineLogsOptions{CheckStatus: true})
		if err != nil {
			t.Fatalf("PipelineLogs() error = %v", err)
		}
		if !result.Succeeded {
			t.Fatalf("result = %+v, want Succeeded=true", result)
		}
		getPipelineMints := 0
		for _, input := range knotClient.procedureInputs {
			if input["lxm"] == "org.tangled.ci.getPipeline" {
				getPipelineMints++
			}
		}
		if getPipelineMints != 2 {
			t.Fatalf("getPipeline token mints = %d, want 2 (pre- and post-stream)", getPipelineMints)
		}
	})

	t.Run("resolves workflow selectors consistently for subscription and status check", func(t *testing.T) {
		pipeline := &spindle.Pipeline{
			ID:   "p1",
			Repo: "did:plc:repo",
			Workflows: []spindle.Workflow{
				{ID: "build-id", Name: "Build", Status: "success"},
				{ID: "lint-id", Name: "build-id", Status: "failed"},
				{ID: "only-id", Name: "Only Name", Status: "failed"},
			},
		}

		// Name match wins over another workflow's ID, matching Spindle's PrepareLogs.
		client := &testPipelineClient{pipeline: pipeline}
		service := testService(&testPDS{}, &testGit{}, &testKnot{})
		service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo")}}}
		service.spindle = testSpindleFactory{client: client}
		result, err := service.PipelineLogs(context.Background(), Target{Handle: "owner.test", Repo: "example"}, "p1", []string{"build-id"}, func(PipelineLogEvent) error { return nil }, PipelineLogsOptions{CheckStatus: true})
		if err != nil {
			t.Fatalf("PipelineLogs(name collision) error = %v", err)
		}
		if !slices.Equal(client.subscribeOpts[0].Workflows, []string{"build-id"}) || result.Succeeded {
			t.Fatalf("subscribe=%v result=%+v, want workflows=[build-id] Succeeded=false", client.subscribeOpts[0].Workflows, result)
		}

		// ID alias with no Name collision translates to the workflow's Name for both subscribe and status.
		client = &testPipelineClient{pipeline: pipeline}
		service.spindle = testSpindleFactory{client: client}
		result, err = service.PipelineLogs(context.Background(), Target{Handle: "owner.test", Repo: "example"}, "p1", []string{"only-id"}, func(PipelineLogEvent) error { return nil }, PipelineLogsOptions{CheckStatus: true})
		if err != nil {
			t.Fatalf("PipelineLogs(id alias) error = %v", err)
		}
		if !slices.Equal(client.subscribeOpts[0].Workflows, []string{"Only Name"}) || result.Succeeded {
			t.Fatalf("subscribe=%v result=%+v, want workflows=[Only Name] Succeeded=false", client.subscribeOpts[0].Workflows, result)
		}
	})
}

func TestSelectFailedWorkflows(t *testing.T) {
	workflows := []spindle.Workflow{
		{ID: "ci.yml", Name: "CI", Status: "failed"},
		{ID: "lint.yml", Name: "", Status: "timeout"},
		{ID: "deploy.yml", Name: "Deploy", Status: "cancelled"},
		{ID: "ci.yml", Name: "CI duplicate", Status: "failed"},
		{ID: "ok.yml", Name: "ok.yml", Status: "success"},
		{ID: "run.yml", Name: "run.yml", Status: "running"},
		{ID: "wait.yml", Name: "wait.yml", Status: "pending"},
		{ID: "gate.yml", Name: "gate.yml", Status: "blocked"},
	}
	got, err := selectFailedWorkflows(workflows)
	if err != nil {
		t.Fatalf("selectFailedWorkflows() error = %v", err)
	}
	want := []string{"ci.yml", "lint.yml", "deploy.yml"}
	if !slices.Equal(got, want) {
		t.Fatalf("selectFailedWorkflows() = %q, want %q", got, want)
	}
}

func TestSelectFailedWorkflowsRejectsMissingID(t *testing.T) {
	_, err := selectFailedWorkflows([]spindle.Workflow{
		{ID: "ok.yml", Name: "ok.yml", Status: "success"},
		{ID: "", Name: "ok.yml", Status: "failed"},
	})
	if err == nil || !strings.Contains(err.Error(), "no ID") {
		t.Fatalf("selectFailedWorkflows() error = %v, want missing ID error", err)
	}
}

func TestRetryPipelineFailedSelectsFailedTimedOutAndCancelledWorkflows(t *testing.T) {
	pds := &testPDS{}
	client := &testPipelineClient{
		pipeline: &spindle.Pipeline{
			ID:   "old-pipeline",
			Repo: "did:plc:repo",
			Workflows: []spindle.Workflow{
				{ID: "build.yml", Name: "Build", Status: "failed"},
				{ID: "test.yml", Name: "Test", Status: "success"},
				{ID: "lint.yml", Name: "Lint", Status: "timeout"},
				{ID: "release.yml", Name: "Release", Status: "cancelled"},
				{ID: "pending.yml", Name: "Pending", Status: "pending"},
				{ID: "running.yml", Name: "Running", Status: "running"},
				{ID: "blocked.yml", Name: "Blocked", Status: "blocked"},
			},
		},
		retryOutput: &spindle.RetryPipelineOutput{Pipeline: "new-pipeline"},
	}
	service := testService(pds, &testGit{}, &testKnot{capabilities: []string{"knot-repo-token-mint"}})
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Knot: "knot.example", Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
	}}}
	service.spindle = testSpindleFactory{client: client}

	result, err := service.RetryPipeline(context.Background(), Target{Handle: "owner.test", Repo: "example"}, " old-pipeline ", nil, PipelineRetryOptions{Failed: true})
	if err != nil {
		t.Fatalf("RetryPipeline(--failed) error = %v", err)
	}
	wantWorkflows := []string{"build.yml", "lint.yml", "release.yml"}
	if result.Pipeline != "new-pipeline" || result.OriginalPipeline != "old-pipeline" || !slices.Equal(result.Workflows, wantWorkflows) {
		t.Fatalf("RetryPipeline(--failed) = %+v", result)
	}
	if client.pipelineID != "old-pipeline" {
		t.Fatalf("GetPipeline() ID = %q, want old-pipeline", client.pipelineID)
	}
	if client.retryCalls != 1 || client.retryInput.Pipeline != "old-pipeline" || client.retryInput.Repo != "did:plc:repo" || !slices.Equal(client.retryInput.Workflows, wantWorkflows) {
		t.Fatalf("retry input = %+v (calls=%d)", client.retryInput, client.retryCalls)
	}
}

func TestRetryPipelineFailedRejectsNoMatchingWorkflowsBeforeAuth(t *testing.T) {
	pds := &testPDS{}
	client := &testPipelineClient{
		pipeline: &spindle.Pipeline{
			ID:   "clean-pipeline",
			Repo: "did:plc:repo",
			Workflows: []spindle.Workflow{
				{ID: "build.yml", Status: "success"},
				{ID: "deploy.yml", Status: "running"},
				{ID: "gate.yml", Status: "blocked"},
				{ID: "queue.yml", Status: "pending"},
			},
		},
		retryOutput: &spindle.RetryPipelineOutput{Pipeline: "unexpected"},
	}
	service := testService(pds, &testGit{}, &testKnot{})
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
	}}}
	service.spindle = testSpindleFactory{client: client}

	_, err := service.RetryPipeline(context.Background(), Target{Handle: "owner.test", Repo: "example"}, "clean-pipeline", nil, PipelineRetryOptions{Failed: true})
	if err == nil || !strings.Contains(err.Error(), "no failed, timed out, or cancelled workflows") {
		t.Fatalf("RetryPipeline(--failed) error = %v", err)
	}
	if pds.serviceAuthCalls != 0 || client.retryCalls != 0 {
		t.Fatalf("unexpected auth=%d retry=%d", pds.serviceAuthCalls, client.retryCalls)
	}
}

func TestRetryPipelineFailedRejectsForeignPipelineBeforeAuth(t *testing.T) {
	pds := &testPDS{}
	client := &testPipelineClient{
		pipeline: &spindle.Pipeline{
			ID:        "foreign-pipeline",
			Repo:      "did:plc:other",
			Workflows: []spindle.Workflow{{ID: "build.yml", Status: "failed"}},
		},
	}
	service := testService(pds, &testGit{}, &testKnot{})
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Spindle: optionalString("spindle.example"), RepoDid: optionalString("did:plc:repo"),
	}}}
	service.spindle = testSpindleFactory{client: client}

	_, err := service.RetryPipeline(context.Background(), Target{Handle: "owner.test", Repo: "example"}, "foreign-pipeline", nil, PipelineRetryOptions{Failed: true})
	if err == nil || !strings.Contains(err.Error(), "does not belong to repository") {
		t.Fatalf("RetryPipeline(--failed) error = %v", err)
	}
	if pds.serviceAuthCalls != 0 || client.retryCalls != 0 {
		t.Fatalf("unexpected auth=%d retry=%d", pds.serviceAuthCalls, client.retryCalls)
	}
}

func TestRetryPipelineRejectsFailedCombinedWithWorkflows(t *testing.T) {
	client := &testPipelineClient{}
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.spindle = testSpindleFactory{client: client}

	_, err := service.RetryPipeline(context.Background(), Target{Handle: "owner.test", Repo: "example"}, "pipe-1", []string{"build.yml"}, PipelineRetryOptions{Failed: true})
	if err == nil || !strings.Contains(err.Error(), "--failed cannot be combined with --workflow") {
		t.Fatalf("RetryPipeline() error = %v", err)
	}
	if client.retryCalls != 0 {
		t.Fatalf("unexpected retryCalls = %d", client.retryCalls)
	}
}
