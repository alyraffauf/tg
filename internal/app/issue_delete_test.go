package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/tangled"
)

func TestDeleteIssueUsesCASAndSkipsAttestation(t *testing.T) {
	for _, expectedCID := range []string{"", testCID, "stale"} {
		t.Run("expectedCID="+expectedCID, func(t *testing.T) {
			service, pds, origin := migrationService(t)
			result, err := service.DeleteIssue(context.Background(), migrationTarget(), "ticket", expectedCID)
			if expectedCID == "stale" {
				if err == nil || !strings.Contains(err.Error(), "expected CID") {
					t.Fatalf("DeleteIssue(stale) error = %v, want expected CID error", err)
				}
				if len(origin.procedureMethods) != 0 {
					t.Fatalf("stale delete wrote procedures: %v", origin.procedureMethods)
				}
				return
			}
			if err != nil {
				t.Fatalf("DeleteIssue() error = %v", err)
			}
			wantURI := "at://did:plc:repo/" + tangled.IssueCollection + "/ticket"
			if result.Rkey != "ticket" || result.URI != wantURI || len(result.Warnings) != 0 {
				t.Fatalf("result = %+v, want rkey=ticket uri=%s no warnings", result, wantURI)
			}
			if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.deleteRecord" {
				t.Fatalf("procedures = %v, want [com.atproto.repo.deleteRecord]", origin.procedureMethods)
			}
			input := origin.procedureInputs[0]
			if input["repo"] != "did:plc:repo" || input["collection"] != tangled.IssueCollection || input["rkey"] != "ticket" || input["swapRecord"] != testCID {
				t.Fatalf("deleteRecord input = %+v", input)
			}
			if len(pds.serviceAuthAudiences) != 1 || pds.serviceAuthAudiences[0] != "did:plc:repo" || pds.serviceAuthLexiconMethods[0] != "com.atproto.repo.deleteRecord" {
				t.Fatalf("service auth = audiences=%v methods=%v", pds.serviceAuthAudiences, pds.serviceAuthLexiconMethods)
			}
			if len(pds.puts) != 0 {
				t.Fatalf("delete should not write PDS attestations: %+v", pds.puts)
			}
		})
	}
}

func TestDeleteIssueSafeguards(t *testing.T) {
	tests := []struct {
		name      string
		rkey      string
		configure func(*Service, *testPDS, *testKnot)
		wantErr   string
	}{
		{
			name:    "invalid record key",
			rkey:    "bad/key",
			wantErr: "invalid record key",
		},
		{
			name:    "empty record key",
			rkey:    "",
			wantErr: "invalid record key",
		},
		{
			name: "rejects pull request ticket",
			rkey: "pr1",
			configure: func(_ *Service, _ *testPDS, origin *testKnot) {
				origin.records = map[string]*atproto.GetRecordOutput{
					tangled.IssueCollection + "/pr1": {
						URI: "at://did:plc:repo/" + tangled.IssueCollection + "/pr1",
						CID: cidPointer(),
						Value: map[string]any{
							"$type":        tangled.IssueCollection,
							"title":        map[string]any{"$type": "org.tangled.markup.markdown#inline", "text": "PR"},
							"state":        "open",
							"targetBranch": "main",
							"createdAt":    "2026-10-01T00:00:00Z",
						},
					},
				}
			},
			wantErr: "not the requested resource kind",
		},
		{
			name: "rejects non-string targetBranch",
			rkey: "badbranch",
			configure: func(_ *Service, _ *testPDS, origin *testKnot) {
				origin.records = map[string]*atproto.GetRecordOutput{
					tangled.IssueCollection + "/badbranch": {
						URI: "at://did:plc:repo/" + tangled.IssueCollection + "/badbranch",
						CID: cidPointer(),
						Value: map[string]any{
							"$type":        tangled.IssueCollection,
							"title":        map[string]any{"$type": "org.tangled.markup.markdown#inline", "text": "Bad"},
							"state":        "open",
							"targetBranch": 42,
							"createdAt":    "2026-10-01T00:00:00Z",
						},
					},
				}
			},
			wantErr: "invalid targetBranch",
		},
		{
			name: "rejects non-ticket record type",
			rkey: "other",
			configure: func(_ *Service, _ *testPDS, origin *testKnot) {
				origin.records = map[string]*atproto.GetRecordOutput{
					tangled.IssueCollection + "/other": {
						URI:   "at://did:plc:repo/" + tangled.IssueCollection + "/other",
						CID:   cidPointer(),
						Value: map[string]any{"$type": "org.tangled.feed.comment"},
					},
				}
			},
			wantErr: "record is not a ticket",
		},
		{
			name: "rejects omitted URI from knot",
			rkey: "ticket",
			configure: func(_ *Service, _ *testPDS, origin *testKnot) {
				origin.records = map[string]*atproto.GetRecordOutput{
					tangled.IssueCollection + "/ticket": {
						CID:   cidPointer(),
						Value: map[string]any{"$type": tangled.IssueCollection},
					},
				}
			},
			wantErr: "missing or mismatched ticket URI",
		},
		{
			name: "rejects mismatched URI from knot",
			rkey: "ticket",
			configure: func(_ *Service, _ *testPDS, origin *testKnot) {
				origin.records = map[string]*atproto.GetRecordOutput{
					tangled.IssueCollection + "/ticket": {
						URI:   "at://did:plc:other/" + tangled.IssueCollection + "/ticket",
						CID:   cidPointer(),
						Value: map[string]any{"$type": tangled.IssueCollection},
					},
				}
			},
			wantErr: "missing or mismatched ticket URI",
		},
		{
			name: "rejects missing CID from knot",
			rkey: "ticket",
			configure: func(_ *Service, _ *testPDS, origin *testKnot) {
				origin.records = map[string]*atproto.GetRecordOutput{
					tangled.IssueCollection + "/ticket": {
						URI:   "at://did:plc:repo/" + tangled.IssueCollection + "/ticket",
						Value: map[string]any{"$type": tangled.IssueCollection},
					},
				}
			},
			wantErr: "omitted record CID",
		},
		{
			name: "rejects legacy knot",
			rkey: "ticket",
			configure: func(_ *Service, _ *testPDS, origin *testKnot) {
				origin.legacy = true
			},
			wantErr: "social writes",
		},
		{
			name: "rejects failed capability probe",
			rkey: "ticket",
			configure: func(_ *Service, _ *testPDS, origin *testKnot) {
				origin.probeErr = errors.New("knot offline")
			},
			wantErr: "knot offline",
		},
		{
			name: "rejects inconsistent repository declaration",
			rkey: "ticket",
			configure: func(_ *Service, pds *testPDS, _ *testKnot) {
				pds.record = &atproto.GetRecordOutput{Value: map[string]any{"repo": "did:plc:someoneelse"}}
			},
			wantErr: "declaration",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			service, pds, origin := migrationService(t)
			if test.configure != nil {
				test.configure(service, pds, origin)
			}
			result, err := service.DeleteIssue(context.Background(), migrationTarget(), test.rkey)
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("DeleteIssue() = (%+v, %v), want error containing %q", result, err, test.wantErr)
			}
			if len(origin.procedureMethods) != 0 {
				t.Fatalf("rejected delete called knot procedures: %v", origin.procedureMethods)
			}
		})
	}
}

func TestDeleteIssueErrorsAndIndexingWarning(t *testing.T) {
	t.Run("wraps 403 forbidden with collaborator guidance", func(t *testing.T) {
		service, _, origin := migrationService(t)
		forbidden := &atclient.APIError{StatusCode: http.StatusForbidden, Name: "Forbidden", Message: "Sorry, only a collaborator can erase this ticket"}
		origin.procedureErr = forbidden

		_, err := service.DeleteIssue(context.Background(), migrationTarget(), "ticket")
		if err == nil || !strings.Contains(err.Error(), "only a repository owner or collaborator can delete an issue") {
			t.Fatalf("DeleteIssue(403) error = %v", err)
		}
		var apiErr *atclient.APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
			t.Fatalf("expected wrapped 403 APIError, got %v", err)
		}
	})

	t.Run("surfaces CAS conflict", func(t *testing.T) {
		service, _, origin := migrationService(t)
		origin.procedureErr = &atclient.APIError{StatusCode: http.StatusConflict, Name: "InvalidSwap"}

		_, err := service.DeleteIssue(context.Background(), migrationTarget(), "ticket")
		var apiErr *atclient.APIError
		if !errors.As(err, &apiErr) || apiErr.Name != "InvalidSwap" {
			t.Fatalf("DeleteIssue(409) error = %v, want InvalidSwap", err)
		}
	})

	t.Run("reports Bobbin indexing failure as non-fatal warning", func(t *testing.T) {
		service, _, origin := migrationService(t)
		view := service.appview.(testAppview)
		view.awaitErr = errors.New("NotSettled")
		service.appview = view

		result, err := service.DeleteIssue(context.Background(), migrationTarget(), "ticket")
		if err != nil {
			t.Fatalf("DeleteIssue() error = %v", err)
		}
		if len(origin.procedureMethods) != 1 || result.Rkey != "ticket" {
			t.Fatalf("result = %+v methods = %v", result, origin.procedureMethods)
		}
		if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "Bobbin has not confirmed indexing") {
			t.Fatalf("warnings = %v", result.Warnings)
		}
	})
}

func TestDeleteIssuePrivateRepository(t *testing.T) {
	pds := &testPDS{}
	origin := &testKnot{capabilities: []string{knot.CapabilitySocialWrites, knot.CapabilityPrivateRepos}}
	repo := privateTestRepo()
	repo.DeclarationURI = "at://did:plc:owner/" + tangled.DeclarationCollection + "/secret"
	decl, err := json.Marshal(map[string]any{"repo": "did:plc:repo"})
	if err != nil {
		t.Fatal(err)
	}
	service := testService(pds, &testGit{}, origin)
	service.appview = testAppview{
		repo:   repo,
		pocket: map[string]json.RawMessage{tangled.DeclarationCollection + "/secret": decl},
	}

	result, err := service.DeleteIssue(context.Background(), Target{Handle: "owner.test", Repo: "secret"}, "ticket")
	if err != nil {
		t.Fatalf("DeleteIssue(private) error = %v", err)
	}
	if result.Rkey != "ticket" || result.URI != "at://did:plc:repo/"+tangled.IssueCollection+"/ticket" {
		t.Fatalf("result = %+v", result)
	}
	if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.deleteRecord" {
		t.Fatalf("procedures = %v", origin.procedureMethods)
	}
}

type deadlineRecordingAppview struct {
	testAppview

	remaining time.Duration
	hasDead   bool
}

func (a *deadlineRecordingAppview) AwaitRecord(ctx context.Context, _, _ string) error {
	deadline, ok := ctx.Deadline()
	a.hasDead = ok
	if ok {
		a.remaining = time.Until(deadline)
	}
	return nil
}

func TestDeleteIssueBoundsBobbinAwaitBelowDefaultCommandTimeout(t *testing.T) {
	service, _, _ := migrationService(t)
	recorder := &deadlineRecordingAppview{testAppview: service.appview.(testAppview)}
	service.appview = recorder

	if _, err := service.DeleteIssue(context.Background(), migrationTarget(), "ticket"); err != nil {
		t.Fatalf("DeleteIssue() error = %v", err)
	}
	if !recorder.hasDead || recorder.remaining <= 0 || recorder.remaining > deleteAwaitTimeout {
		t.Fatalf("awaitDelete deadline remaining = %v (hasDeadline=%t), want (0, %v]", recorder.remaining, recorder.hasDead, deleteAwaitTimeout)
	}
}
