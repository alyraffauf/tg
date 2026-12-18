package scenarios

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/spindle"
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
		configure func(*app.Service, *testPDS, *testKnot)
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
			configure: func(_ *app.Service, _ *testPDS, origin *testKnot) {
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
			configure: func(_ *app.Service, _ *testPDS, origin *testKnot) {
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
			configure: func(_ *app.Service, _ *testPDS, origin *testKnot) {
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
			configure: func(_ *app.Service, _ *testPDS, origin *testKnot) {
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
			configure: func(_ *app.Service, _ *testPDS, origin *testKnot) {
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
			configure: func(_ *app.Service, _ *testPDS, origin *testKnot) {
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
			configure: func(_ *app.Service, _ *testPDS, origin *testKnot) {
				origin.legacy = true
			},
			wantErr: "social writes",
		},
		{
			name: "rejects failed capability probe",
			rkey: "ticket",
			configure: func(_ *app.Service, _ *testPDS, origin *testKnot) {
				origin.probeErr = errors.New("knot offline")
			},
			wantErr: "knot offline",
		},
		{
			name: "rejects inconsistent repository declaration",
			rkey: "ticket",
			configure: func(_ *app.Service, pds *testPDS, _ *testKnot) {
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
		view := service.Appview.(testAppview)
		view.awaitErr = errors.New("NotSettled")
		service.Appview = view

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
	service.Appview = testAppview{
		repo:   repo,
		pocket: map[string]json.RawMessage{tangled.DeclarationCollection + "/secret": decl},
	}

	result, err := service.DeleteIssue(context.Background(), backend.Target{Handle: "owner.test", Repo: "secret"}, "ticket")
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

	deadline time.Time
	hasDead  bool
}

func (a *deadlineRecordingAppview) AwaitRecord(ctx context.Context, _, _ string) error {
	deadline, ok := ctx.Deadline()
	a.hasDead = ok
	if ok {
		a.deadline = deadline
	}
	return nil
}

func TestDeleteIssueBoundsBobbinAwaitBelowDefaultCommandTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		service, _, _ := migrationService(t)
		recorder := &deadlineRecordingAppview{testAppview: service.Appview.(testAppview)}
		service.Appview = recorder

		if _, err := service.DeleteIssue(context.Background(), migrationTarget(), "ticket"); err != nil {
			t.Fatalf("DeleteIssue() error = %v", err)
		}
		if !recorder.hasDead || time.Until(recorder.deadline) != app.DeleteAwaitTimeout {
			t.Fatalf("awaitDelete deadline remaining = %v (hasDeadline=%t), want %v", time.Until(recorder.deadline), recorder.hasDead, app.DeleteAwaitTimeout)
		}
	})
}

func TestCompleteIssue(t *testing.T) {
	for _, expectedCID := range []string{"", testCID, "stale"} {
		t.Run("expectedCID="+expectedCID, func(t *testing.T) {
			service, _, origin := migrationService(t)
			result, err := service.SetIssueState(context.Background(), migrationTarget(), "ticket", "completed", expectedCID)
			if expectedCID == "stale" {
				if err == nil || len(origin.procedureMethods) != 0 {
					t.Fatalf("stale completion must fail without writing: result=%+v err=%v", result, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if result.State != "completed" || result.URI == "" || result.CID == "" {
				t.Fatalf("invalid completion receipt: %+v", result)
			}
			saved := origin.procedureInputs[0]["record"].(map[string]any)
			if saved["state"] != "completed" {
				t.Fatalf("saved state=%v", saved["state"])
			}
		})
	}
}

func TestDeletePullErasesOpenAndClosedPullsWithSwapCID(t *testing.T) {
	for _, state := range []string{"open", "closed"} {
		t.Run(state, func(t *testing.T) {
			service, pds, origin := migrationService(t)
			record := app.TicketRecord("PR", "Body", "main")
			record.State = state
			uri := "at://did:plc:repo/" + tangled.IssueCollection + "/" + lifecycleKey
			origin.records = map[string]*atproto.GetRecordOutput{
				tangled.IssueCollection + "/" + lifecycleKey: {URI: uri, CID: cidPointer(), Value: record},
			}

			result, err := service.DeletePull(context.Background(), app.DeletePullInput{
				Target:      migrationTarget(),
				Rkey:        lifecycleKey,
				ExpectedCID: testCID,
			})
			if err != nil {
				t.Fatalf("DeletePull() error = %v", err)
			}
			if result.Rkey != lifecycleKey || result.URI != uri {
				t.Fatalf("result = %+v, want rkey=%q uri=%q", result, lifecycleKey, uri)
			}
			if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.deleteRecord" {
				t.Fatalf("procedureMethods = %v", origin.procedureMethods)
			}
			input := origin.procedureInputs[0]
			if input["repo"] != "did:plc:repo" || input["collection"] != tangled.IssueCollection || input["rkey"] != lifecycleKey || input["swapRecord"] != testCID {
				t.Fatalf("deleteRecord input = %+v", input)
			}
			if len(pds.serviceAuthAudiences) != 1 || pds.serviceAuthAudiences[0] != "did:plc:repo" || pds.serviceAuthLexiconMethods[0] != "com.atproto.repo.deleteRecord" {
				t.Fatalf("service auth = audiences:%v methods:%v", pds.serviceAuthAudiences, pds.serviceAuthLexiconMethods)
			}
			if len(pds.puts) != 0 {
				t.Fatalf("deletes must not write attestations, got %+v", pds.puts)
			}
		})
	}
}

func TestDeletePullGuardsMergedPullUnlessForced(t *testing.T) {
	service, origin := lifecycleService(t, "completed")
	if _, err := service.DeletePull(context.Background(), app.DeletePullInput{
		Target: migrationTarget(),
		Rkey:   lifecycleKey,
	}); !errors.Is(err, app.ErrPullDeleteMerged) || len(origin.procedureMethods) != 0 {
		t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
	}

	result, err := service.DeletePull(context.Background(), app.DeletePullInput{
		Target: migrationTarget(),
		Rkey:   lifecycleKey,
		Force:  true,
	})
	if err != nil {
		t.Fatalf("DeletePull(force) error = %v", err)
	}
	if result.Rkey != lifecycleKey || len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.deleteRecord" {
		t.Fatalf("result=%+v writes=%v", result, origin.procedureMethods)
	}
}

func TestDeletePullRejectsInvalidRkeyIssueAndStaleCID(t *testing.T) {
	t.Run("invalid rkey", func(t *testing.T) {
		service, _, origin := migrationService(t)
		if _, err := service.DeletePull(context.Background(), app.DeletePullInput{
			Target: migrationTarget(),
			Rkey:   "bad/rkey",
		}); err == nil || len(origin.procedureMethods) != 0 {
			t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
		}
	})

	t.Run("issue ticket", func(t *testing.T) {
		service, _, origin := migrationService(t)
		uri := "at://did:plc:repo/" + tangled.IssueCollection + "/" + lifecycleKey
		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.IssueCollection + "/" + lifecycleKey: {URI: uri, CID: cidPointer(), Value: app.TicketRecord("Issue", "Body", "")},
		}
		_, err := service.DeletePull(context.Background(), app.DeletePullInput{
			Target: migrationTarget(),
			Rkey:   lifecycleKey,
		})
		if err == nil || !strings.Contains(err.Error(), "requested resource kind") || len(origin.procedureMethods) != 0 {
			t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
		}
	})

	t.Run("stale expected CID", func(t *testing.T) {
		service, origin := lifecycleService(t, "open")
		_, err := service.DeletePull(context.Background(), app.DeletePullInput{
			Target:      migrationTarget(),
			Rkey:        lifecycleKey,
			ExpectedCID: "stale-cid",
		})
		if err == nil || !strings.Contains(err.Error(), "expected CID") || len(origin.procedureMethods) != 0 {
			t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
		}
	})
}

type unauthSessions struct{ backend.SessionProvider }

func (unauthSessions) AuthenticatedPDS(context.Context) (backend.PDSClient, string, error) {
	return nil, "", backend.ErrNotAuthenticated
}

type actorSessions struct {
	backend.SessionProvider

	pds   backend.PDSClient
	actor string
}

func (s actorSessions) AuthenticatedPDS(context.Context) (backend.PDSClient, string, error) {
	return s.pds, s.actor, nil
}

func TestDeletePullBlocksLegacyBrokenClaimAndUnauthenticated(t *testing.T) {
	t.Run("legacy knot", func(t *testing.T) {
		service, _, origin := migrationService(t)
		origin.legacy = true
		if _, err := service.DeletePull(context.Background(), app.DeletePullInput{
			Target: migrationTarget(),
			Rkey:   lifecycleKey,
		}); err == nil || len(origin.procedureMethods) != 0 {
			t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
		}
	})

	t.Run("broken declaration", func(t *testing.T) {
		service, pds, origin := migrationService(t)
		pds.record = &atproto.GetRecordOutput{Value: map[string]any{"repo": "did:plc:someoneelse"}}
		if _, err := service.DeletePull(context.Background(), app.DeletePullInput{
			Target: migrationTarget(),
			Rkey:   lifecycleKey,
		}); err == nil || len(origin.procedureMethods) != 0 {
			t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
		}
	})

	t.Run("unauthenticated", func(t *testing.T) {
		service, origin := lifecycleService(t, "open")
		service.Sessions = unauthSessions{service.Sessions}
		if _, err := service.DeletePull(context.Background(), app.DeletePullInput{
			Target: migrationTarget(),
			Rkey:   lifecycleKey,
		}); !errors.Is(err, backend.ErrNotAuthenticated) || len(origin.procedureMethods) != 0 {
			t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
		}
	})
}

func TestDeletePullExplainsForbiddenAndUncertainErrors(t *testing.T) {
	t.Run("forbidden", func(t *testing.T) {
		service, origin := lifecycleService(t, "open")
		apiErr := &atclient.APIError{StatusCode: http.StatusForbidden, Name: "Forbidden", Message: "not collaborator"}
		origin.procedureErr = apiErr
		_, err := service.DeletePull(context.Background(), app.DeletePullInput{
			Target: migrationTarget(),
			Rkey:   lifecycleKey,
		})
		if !errors.Is(err, apiErr) || !strings.Contains(err.Error(), "owner or collaborator") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("invalid swap", func(t *testing.T) {
		service, origin := lifecycleService(t, "open")
		apiErr := &atclient.APIError{StatusCode: http.StatusBadRequest, Name: "InvalidSwap", Message: "cid mismatch"}
		origin.procedureErr = apiErr
		_, err := service.DeletePull(context.Background(), app.DeletePullInput{
			Target: migrationTarget(),
			Rkey:   lifecycleKey,
		})
		if !errors.Is(err, apiErr) || strings.Contains(err.Error(), "was not confirmed") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("uncertain transport error", func(t *testing.T) {
		service, origin := lifecycleService(t, "open")
		netErr := errors.New("connection reset")
		origin.procedureErr = netErr
		_, err := service.DeletePull(context.Background(), app.DeletePullInput{
			Target: migrationTarget(),
			Rkey:   lifecycleKey,
		})
		if !errors.Is(err, netErr) || !strings.Contains(err.Error(), "was not confirmed") {
			t.Fatalf("err = %v", err)
		}
	})
}

type awaitCountingAppview struct {
	testAppview

	awaitCalls int
}

func (a *awaitCountingAppview) AwaitRecord(ctx context.Context, uri, cid string) error {
	a.awaitCalls++
	return a.testAppview.AwaitRecord(ctx, uri, cid)
}

func TestDeletePullSupportsPrivateRepository(t *testing.T) {
	service, pds, origin := migrationService(t)
	view := service.Appview.(testAppview)
	view.repo = privateTestRepo()
	view.pocket = map[string]json.RawMessage{
		tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-12-03T00:00:00Z"}`),
	}
	counter := &awaitCountingAppview{testAppview: view}
	service.Appview = counter
	uri := "at://did:plc:repo/" + tangled.IssueCollection + "/" + lifecycleKey
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.IssueCollection + "/" + lifecycleKey: {URI: uri, CID: cidPointer(), Value: app.TicketRecord("Private PR", "", "main")},
	}

	result, err := service.DeletePull(context.Background(), app.DeletePullInput{
		Target: backend.Target{Handle: "owner.test", Repo: "secret"},
		Rkey:   lifecycleKey,
	})
	if err != nil {
		t.Fatalf("DeletePull(private) error = %v", err)
	}
	if result.Rkey != lifecycleKey || result.URI != uri {
		t.Fatalf("result = %+v", result)
	}
	if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.deleteRecord" {
		t.Fatalf("procedureMethods = %v", origin.procedureMethods)
	}
	if got := pds.serviceAuthLexiconMethods; len(got) == 0 || got[len(got)-1] != "com.atproto.repo.deleteRecord" {
		t.Fatalf("serviceAuthLexiconMethods = %v", got)
	}
	if counter.awaitCalls != 0 {
		t.Fatalf("private delete called Bobbin AwaitRecord %d times, want 0", counter.awaitCalls)
	}
}

func TestDeletePullSupportsPrivateRepositoryCollaborator(t *testing.T) {
	service, pds, origin := migrationService(t)
	view := service.Appview.(testAppview)
	view.repo = privateTestRepo()
	counter := &awaitCountingAppview{testAppview: view}
	service.Appview = counter
	service.Sessions = actorSessions{SessionProvider: service.Sessions, pds: pds, actor: "did:plc:collab"}
	uri := "at://did:plc:repo/" + tangled.IssueCollection + "/" + lifecycleKey
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.RepoCollection + "/self": {
			URI: "at://did:plc:repo/" + tangled.RepoCollection + "/self",
			CID: cidPointer(),
			Value: map[string]any{
				"$type":       tangled.RepoCollection,
				"declaration": map[string]any{"owner": "did:plc:owner", "name": "secret"},
				"visibility":  "private",
				"createdAt":   "2026-12-03T00:00:00Z",
			},
		},
		tangled.IssueCollection + "/" + lifecycleKey: {URI: uri, CID: cidPointer(), Value: app.TicketRecord("Private PR", "", "main")},
	}

	result, err := service.DeletePull(context.Background(), app.DeletePullInput{
		Target: backend.Target{Handle: "owner.test", Repo: "secret"},
		Rkey:   lifecycleKey,
	})
	if err != nil {
		t.Fatalf("DeletePull(private collaborator) error = %v", err)
	}
	if result.Rkey != lifecycleKey || result.URI != uri {
		t.Fatalf("result = %+v", result)
	}
	if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.deleteRecord" {
		t.Fatalf("procedureMethods = %v", origin.procedureMethods)
	}
	if counter.awaitCalls != 0 {
		t.Fatalf("private collaborator delete called Bobbin AwaitRecord %d times, want 0", counter.awaitCalls)
	}
}

func TestDeletePullSupportsDirectKnotMode(t *testing.T) {
	service, _, origin := migrationService(t)
	counter := &awaitCountingAppview{testAppview: service.Appview.(testAppview)}
	service.Appview = counter
	service.ReadVia = "knot"
	uri := "at://did:plc:repo/" + tangled.IssueCollection + "/" + lifecycleKey
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.RepoCollection + "/self": {
			URI:   "at://did:plc:repo/" + tangled.RepoCollection + "/self",
			CID:   cidPointer(),
			Value: manifestValue(),
		},
		tangled.IssueCollection + "/" + lifecycleKey: {URI: uri, CID: cidPointer(), Value: app.TicketRecord("Direct PR", "", "main")},
	}

	result, err := service.DeletePull(context.Background(), app.DeletePullInput{
		Target: backend.Target{RepoDID: "did:plc:repo"},
		Rkey:   lifecycleKey,
	})
	if err != nil {
		t.Fatalf("DeletePull(--via knot) error = %v", err)
	}
	if result.Rkey != lifecycleKey || result.URI != uri {
		t.Fatalf("result = %+v", result)
	}
	if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.deleteRecord" {
		t.Fatalf("procedureMethods = %v", origin.procedureMethods)
	}
	if counter.awaitCalls != 0 {
		t.Fatalf("--via knot delete called Bobbin AwaitRecord %d times, want 0", counter.awaitCalls)
	}
}

const lifecycleKey = "3m2zq4c6pmk2a"

// lifecycleService returns a service whose appview snapshot shows an open
// pull request while the authoritative knot record has the given state.
func lifecycleService(t *testing.T, authoritativeState string) (*app.Service, *testKnot) {
	t.Helper()
	service, _, origin := migrationService(t)
	view := service.Appview.(testAppview)
	view.ticket = &ticketList(true).Items[0]
	service.Appview = view
	record := app.TicketRecord("PR", "", "main")
	record.State = authoritativeState
	origin.records = map[string]*atproto.GetRecordOutput{tangled.IssueCollection + "/" + lifecycleKey: {URI: view.ticket.URI, CID: cidPointer(), Value: record}}
	return service, origin
}

func TestSetPullStateNeverRewritesARecordedMerge(t *testing.T) {
	for _, state := range []string{"open", "closed"} {
		t.Run(state, func(t *testing.T) {
			service, origin := lifecycleService(t, "completed")
			_, err := service.SetPullState(context.Background(), migrationTarget(), lifecycleKey, state)
			if !errors.Is(err, app.ErrPullAlreadyMerged) || len(origin.procedureMethods) != 0 {
				t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
			}
		})
	}
}

func TestPullStateChangesSwapTheCheckedRecord(t *testing.T) {
	service, origin := lifecycleService(t, "open")
	if _, err := service.SetPullState(context.Background(), migrationTarget(), lifecycleKey, "closed"); err != nil {
		t.Fatal(err)
	}
	if len(origin.procedureInputs) != 1 || origin.procedureInputs[0]["swapRecord"] != testCID {
		t.Fatalf("state change was not conditional on the checked record: %+v", origin.procedureInputs)
	}
}

func TestEditingAMergedPullKeepsItsState(t *testing.T) {
	service, origin := lifecycleService(t, "completed")
	title := "Renamed"
	if _, err := service.EditPull(context.Background(), app.EditTicketInput{Target: migrationTarget(), Rkey: lifecycleKey, Title: &title, ExpectedCID: ""}); err != nil {
		t.Fatal(err)
	}
	if state := origin.procedureInputs[0]["record"].(map[string]any)["state"]; state != "completed" {
		t.Fatalf("edit changed state to %v", state)
	}
}

func TestMarkPullMergedOnlyUpdatesStatus(t *testing.T) {
	service, origin := lifecycleService(t, "open")
	view := service.Appview.(testAppview)
	view.mergeHook = func(string, any) { t.Fatal("manual completion attempted a Git merge") }
	service.Appview = view
	result, err := service.MarkPullMerged(context.Background(), app.MarkPullMergedInput{Target: migrationTarget(), Rkey: lifecycleKey})
	if err != nil {
		t.Fatal(err)
	}
	if result.State != "merged" || result.URI == "" || result.CID == "" {
		t.Fatalf("result=%+v", result)
	}
	if len(origin.procedureInputs) != 1 {
		t.Fatalf("writes=%v", origin.procedureInputs)
	}
	update := origin.procedureInputs[0]
	if update["swapRecord"] != testCID || update["record"].(map[string]any)["state"] != "completed" {
		t.Fatalf("unconditional or incorrect state update: %v", update)
	}
}

func TestMarkPullMergedRejectsClosedCompletedOrStaleTicketsWithoutWrites(t *testing.T) {
	for _, test := range []struct{ name, state, expected string }{
		{"closed", "closed", ""},
		{"completed", "completed", ""},
		{"stale", "open", "stale"},
	} {
		t.Run(test.name, func(t *testing.T) {
			service, origin := lifecycleService(t, test.state)
			_, err := service.MarkPullMerged(context.Background(), app.MarkPullMergedInput{Target: migrationTarget(), Rkey: lifecycleKey, ExpectedCID: test.expected})
			if err == nil || len(origin.procedureMethods) != 0 {
				t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
			}
		})
	}
}

func TestMarkPullMergedReportsStatusWriteFailure(t *testing.T) {
	service, origin := lifecycleService(t, "open")
	origin.procedureErr = errors.New("write denied")
	result, err := service.MarkPullMerged(context.Background(), app.MarkPullMergedInput{Target: migrationTarget(), Rkey: lifecycleKey})
	if err == nil || result != nil || len(origin.procedureMethods) != 1 {
		t.Fatalf("result=%+v err=%v writes=%v", result, err, origin.procedureMethods)
	}
}

func TestTicketOperationsUseDirectLookupAndRejectUnexpectedRecords(t *testing.T) {
	const key = "1"
	operations := []struct {
		name string
		pull bool
		run  func(context.Context, *app.Service) error
	}{
		{"view issue", false, func(ctx context.Context, s *app.Service) error {
			_, err := s.ViewIssue(ctx, migrationTarget(), key)
			return err
		}},
		{"comment issue", false, func(ctx context.Context, s *app.Service) error {
			_, err := s.CommentIssue(ctx, migrationTarget(), key, "Comment")
			return err
		}},
		{"view pull", true, func(ctx context.Context, s *app.Service) error {
			_, err := s.ViewPull(ctx, migrationTarget(), key)
			return err
		}},
		{"comment pull", true, func(ctx context.Context, s *app.Service) error {
			_, err := s.CommentPull(ctx, migrationTarget(), key, "Comment")
			return err
		}},
		{"pull patch", true, func(ctx context.Context, s *app.Service) error {
			_, err := s.PullPatch(ctx, migrationTarget(), key)
			return err
		}},
		{"update pull", true, func(ctx context.Context, s *app.Service) error {
			_, err := s.UpdatePullRound(ctx, app.UpdatePullRoundInput{Target: migrationTarget(), Rkey: key, SourceBranch: "feature"})
			return err
		}},
		{"merge pull", true, func(ctx context.Context, s *app.Service) error {
			result, err := s.MergePull(ctx, app.MergePullInput{Target: migrationTarget(), Rkey: key})
			if err == nil && !result.StatusRecorded {
				return errors.New("merge did not complete the ticket")
			}
			return err
		}},
	}
	missing := &atclient.APIError{StatusCode: 404, Name: "NotFound"}
	for _, operation := range operations {
		for _, response := range []string{"valid", "different URI", "wrong kind", "wrong type", "malformed", "empty", "missing"} {
			t.Run(operation.name+"/"+response, func(t *testing.T) {
				service, _, origin := migrationService(t)
				item := ticketList(operation.pull).Items[0]
				item.URI = "at://did:plc:repo/" + tangled.IssueCollection + "/" + key
				var lookupErr error
				switch response {
				case "different URI":
					item.URI = strings.Replace(item.URI, "did:plc:repo", "did:plc:other", 1)
				case "wrong kind":
					item.Value = ticketList(!operation.pull).Items[0].Value
				case "wrong type":
					item.Value = json.RawMessage(`{"$type":"org.tangled.snippet.string"}`)
				case "malformed":
					item.Value = json.RawMessage(`{"title":7}`)
				case "missing":
					lookupErr = missing
				}
				view := service.Appview.(testAppview)
				lookups := 0
				view.getTicketHook = func(uri string) (*tangled.ListItem, error) {
					lookups++
					if uri != "at://did:plc:repo/"+tangled.IssueCollection+"/"+key {
						t.Errorf("unexpected lookup URI: %s", uri)
					}
					if response == "empty" {
						return nil, lookupErr
					}
					return &item, lookupErr
				}
				merged := false
				view.mergeHook = func(string, any) { merged = true }
				service.Appview = view
				origin.records = map[string]*atproto.GetRecordOutput{tangled.IssueCollection + "/" + key: {URI: item.URI, CID: cidPointer(), Value: app.TicketRecord("PR", "", "main")}}
				err := operation.run(context.Background(), service)
				if (err == nil) != (response == "valid") || lookups != 1 {
					t.Fatalf("err=%v lookups=%d", err, lookups)
				}
				if response == "missing" && !errors.Is(err, missing) {
					t.Fatalf("lost lookup error: %v", err)
				}
				if response != "valid" && (merged || len(origin.procedureMethods) != 0) {
					t.Fatalf("unexpected mutation: merged=%v methods=%v", merged, origin.procedureMethods)
				}
			})
		}
	}
}

func TestFosterReadDoesNotChangeTheAppviewSnapshot(t *testing.T) {
	service, _, origin := migrationService(t)
	service.FosterKnot = "foster.example"
	origin.legacy = true
	item := ticketList(false).Items[0]
	view := service.Appview.(testAppview)
	view.ticket = &item
	service.Appview = view
	key := backend.ExtractRKey(item.URI)
	origin.records = map[string]*atproto.GetRecordOutput{tangled.IssueCollection + "/" + key: {URI: item.URI, Value: app.TicketRecord("Foster title", "", "")}}
	first, err := service.ViewIssue(context.Background(), migrationTarget(), key)
	if err != nil || first.Title != "Foster title" || first.CID != "" {
		t.Fatalf("foster read=%+v err=%v", first, err)
	}
	origin.legacy = false
	second, err := service.ViewIssue(context.Background(), migrationTarget(), key)
	if err != nil || second.Title != "Example" || second.CID != testCID {
		t.Fatalf("upgraded read=%+v err=%v", second, err)
	}
}

func TestCommentPullDoesNotRequirePatchRounds(t *testing.T) {
	service, _, origin := migrationService(t)
	view := service.Appview.(testAppview)
	view.ticket = &ticketList(true).Items[0]
	view.patches = []tangled.Patch{}
	service.Appview = view
	_, err := service.CommentPull(context.Background(), migrationTarget(), "3m2zq4c6pmk2a", "Comment")
	if err != nil || len(origin.procedureMethods) != 1 {
		t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
	}
}

func TestMergePullRequiresTicketVersionBeforeMerging(t *testing.T) {
	for _, cid := range []string{"", "invalid"} {
		t.Run("cid="+cid, func(t *testing.T) {
			service, _, origin := migrationService(t)
			item := ticketList(true).Items[0]
			item.CID = cid
			view := service.Appview.(testAppview)
			view.ticket = &item
			view.mergeHook = func(string, any) { t.Fatal("merged without a ticket version") }
			service.Appview = view
			_, err := service.MergePull(context.Background(), app.MergePullInput{Target: migrationTarget(), Rkey: backend.ExtractRKey(item.URI)})
			if err == nil || !strings.Contains(err.Error(), "valid CID") || len(origin.procedureMethods) != 0 {
				t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
			}
		})
	}
}

func TestTicketReadRejectsInvalidKeyBeforeLookup(t *testing.T) {
	service, _, _ := migrationService(t)
	view := service.Appview.(testAppview)
	view.getTicketHook = func(string) (*tangled.ListItem, error) {
		t.Fatal("invalid record key reached the appview")
		return nil, errors.New("unexpected lookup")
	}
	service.Appview = view
	if _, err := service.ViewIssue(context.Background(), migrationTarget(), "ticket/other"); err == nil {
		t.Fatal("accepted an invalid record key")
	}
}

func TestTicketListsWarnOnWrongResourceKind(t *testing.T) {
	for _, pull := range []bool{false, true} {
		t.Run(map[bool]string{false: "issues", true: "pulls"}[pull], func(t *testing.T) {
			service, _, _ := migrationService(t)
			view := service.Appview.(testAppview)
			view.issues = ticketList(true)
			view.pulls = ticketList(false)
			service.Appview = view
			var result *backend.ItemListResult
			var err error
			if pull {
				result, err = service.ListPulls(context.Background(), migrationTarget(), app.ListOptions{})
			} else {
				result, err = service.ListIssues(context.Background(), migrationTarget(), app.ListOptions{})
			}
			if err != nil || len(result.Items) != 0 || len(result.Warnings) != 1 {
				t.Fatalf("result=%+v err=%v", result, err)
			}
		})
	}
}

func TestMergeRejectsStaleOrClosedAuthoritativeTicket(t *testing.T) {
	for _, state := range []string{"open", "closed"} {
		t.Run(state, func(t *testing.T) {
			service, _, origin := migrationService(t)
			item := ticketList(true).Items[0]
			view := service.Appview.(testAppview)
			view.ticket = &item
			view.mergeHook = func(string, any) { t.Fatal("merged a stale or closed ticket") }
			service.Appview = view
			record := app.TicketRecord("PR", "", "main")
			record.State = state
			origin.records = map[string]*atproto.GetRecordOutput{tangled.IssueCollection + "/" + backend.ExtractRKey(item.URI): {URI: item.URI, CID: cidPointer(), Value: record}}
			if state == "open" {
				item.CID = "bafyreihdwdcefgh4dqkjv67uzcmw7ojee6xedzdetojuzjevtenxquvyku"
			}
			if _, err := service.MergePull(context.Background(), app.MergePullInput{Target: migrationTarget(), Rkey: backend.ExtractRKey(item.URI)}); err == nil {
				t.Fatal("accepted stale or closed ticket")
			}
			if len(origin.procedureMethods) != 0 {
				t.Fatal("modified ticket after rejected merge")
			}
		})
	}
}

func TestPullReadsLatestPatchRound(t *testing.T) {
	first := tangled.Patch{CID: "first-round"}
	first.Value.Base.OID = "old-base"
	first.Value.Head.OID = "old-head"
	latest := tangled.Patch{CID: "latest-round"}
	latest.Value.Base.OID = "latest-base"
	latest.Value.Head.OID = "latest-head"
	for _, test := range []struct {
		name            string
		patches         []tangled.Patch
		base, head, cid string
		count           int
	}{
		{name: "no rounds", patches: []tangled.Patch{}},
		{name: "latest round without source", patches: []tangled.Patch{first, latest}, base: "latest-base", head: "latest-head", cid: "latest-round", count: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			service, _, _ := migrationService(t)
			item := ticketList(true).Items[0]
			appview := service.Appview.(testAppview)
			appview.ticket = &item
			appview.patches = test.patches
			service.Appview = appview
			result, err := service.ViewPull(context.Background(), migrationTarget(), backend.ExtractRKey(item.URI))
			if err != nil {
				t.Fatal(err)
			}
			if result.Base != test.base || result.Head != test.head || result.RoundCID != test.cid || result.RoundCount != test.count {
				t.Fatalf("view=%+v", result)
			}
			items, warnings := service.BuildItems(context.Background(), []tangled.ListItem{item}, true, backend.LabelCatalog{})
			if len(warnings) != 0 || len(items) != 1 {
				t.Fatalf("items=%+v warnings=%+v", items, warnings)
			}
			if items[0].Head != test.head || items[0].RoundCount != test.count {
				t.Fatalf("item=%+v", items[0])
			}
		})
	}
}

func TestServiceResolveTicketRefAndConflictChecks(t *testing.T) {
	service, _, _ := migrationService(t)
	ownerDID := "did:plc:owner"
	repoDID := "did:plc:repo"
	otherOwnerDID := "did:plc:otherowner"
	otherRepoDID := "did:plc:otherrepo"

	service.Resolver = multiResolver{
		handles: map[string]*identity.Identity{
			"owner.test": {DID: syntax.DID(ownerDID)},
			"other.test": {DID: syntax.DID(otherOwnerDID)},
		},
		dids: map[string]*identity.Identity{
			repoDID:      repositoryIdentity(repoDID, "owner.test", "https://knot.example"),
			otherRepoDID: repositoryIdentity(otherRepoDID, "other.test", "https://knot.example"),
		},
	}
	service.Appview = ticketRefTestAppview{
		testAppview: service.Appview.(testAppview),
		repos: map[string]*tangled.Repo{
			"at://" + ownerDID + "/" + tangled.DeclarationCollection + "/demo":      testAppviewRepo(ownerDID, repoDID),
			"at://" + otherOwnerDID + "/" + tangled.DeclarationCollection + "/demo": testAppviewRepo(otherOwnerDID, otherRepoDID),
			repoDID:      testAppviewRepo(ownerDID, repoDID),
			otherRepoDID: testAppviewRepo(otherOwnerDID, otherRepoDID),
		},
	}
	service.Git = &testGit{
		detectErr: errors.New("not in a git repository"),
	}

	t.Run("URL resolves repo without CWD", func(t *testing.T) {
		target, rkey, err := service.ResolveTicketRef(context.Background(), "", "https://tangled.org/owner.test/demo/issues/42", backend.TicketKindIssue)
		if err != nil {
			t.Fatalf("ResolveTicketRef() error = %v", err)
		}
		if target != (backend.Target{Handle: "owner.test", Repo: "demo"}) || rkey != "42" {
			t.Fatalf("got (%+v, %q)", target, rkey)
		}
	})

	t.Run("AT URI resolves repo DID without CWD", func(t *testing.T) {
		target, rkey, err := service.ResolveTicketRef(context.Background(), "", "at://"+repoDID+"/org.tangled.track.ticket/99", backend.TicketKindPull)
		if err != nil {
			t.Fatalf("ResolveTicketRef() error = %v", err)
		}
		if target != (backend.Target{RepoDID: repoDID}) || rkey != "99" {
			t.Fatalf("got (%+v, %q)", target, rkey)
		}
	})

	t.Run("matching --repo and URL case-insensitively", func(t *testing.T) {
		target, rkey, err := service.ResolveTicketRef(context.Background(), "OWNER.TEST/DEMO", "https://tangled.org/owner.test/demo/pulls/12/latest", backend.TicketKindPull)
		if err != nil {
			t.Fatalf("ResolveTicketRef() error = %v", err)
		}
		if target != (backend.Target{Handle: "OWNER.TEST", Repo: "DEMO"}) || rkey != "12" {
			t.Fatalf("got (%+v, %q)", target, rkey)
		}
	})

	t.Run("matching --repo handle/repo and AT URI repo DID pins verified RepoDID", func(t *testing.T) {
		target, rkey, err := service.ResolveTicketRef(context.Background(), "owner.test/demo", "at://"+repoDID+"/org.tangled.track.ticket/42", backend.TicketKindIssue)
		if err != nil {
			t.Fatalf("ResolveTicketRef() error = %v", err)
		}
		if target != (backend.Target{Handle: "owner.test", Repo: "demo", RepoDID: repoDID}) || rkey != "42" {
			t.Fatalf("got (%+v, %q)", target, rkey)
		}
	})

	t.Run("matching --repo DID and web URL", func(t *testing.T) {
		target, rkey, err := service.ResolveTicketRef(context.Background(), repoDID, "https://tangled.org/owner.test/demo/issues/42", backend.TicketKindIssue)
		if err != nil {
			t.Fatalf("ResolveTicketRef() error = %v", err)
		}
		if target != (backend.Target{RepoDID: repoDID}) || rkey != "42" {
			t.Fatalf("got (%+v, %q)", target, rkey)
		}
	})

	t.Run("matching --repo owner DID/repo and handle web URL", func(t *testing.T) {
		target, rkey, err := service.ResolveTicketRef(context.Background(), ownerDID+"/demo", "https://tangled.org/owner.test/demo/issues/42", backend.TicketKindIssue)
		if err != nil {
			t.Fatalf("ResolveTicketRef() error = %v", err)
		}
		if target != (backend.Target{Handle: ownerDID, Repo: "demo"}) || rkey != "42" {
			t.Fatalf("got (%+v, %q)", target, rkey)
		}
	})

	t.Run("conflicting --repo name and URL name", func(t *testing.T) {
		_, _, err := service.ResolveTicketRef(context.Background(), "owner.test/other", "https://tangled.org/owner.test/demo/issues/42", backend.TicketKindIssue)
		if err == nil || !strings.Contains(err.Error(), "conflicts with issue repository") {
			t.Fatalf("error = %v, want conflict", err)
		}
	})

	t.Run("conflicting --repo owner and URL owner", func(t *testing.T) {
		_, _, err := service.ResolveTicketRef(context.Background(), "other.test/demo", "https://tangled.org/owner.test/demo/issues/42", backend.TicketKindIssue)
		if err == nil || !strings.Contains(err.Error(), "conflicts with issue repository") {
			t.Fatalf("error = %v, want conflict", err)
		}
	})

	t.Run("conflicting --repo DID and AT URI repo DID", func(t *testing.T) {
		_, _, err := service.ResolveTicketRef(context.Background(), otherRepoDID, "at://"+repoDID+"/org.tangled.track.ticket/42", backend.TicketKindPull)
		if err == nil || !strings.Contains(err.Error(), "conflicts with pull request repository") {
			t.Fatalf("error = %v, want conflict", err)
		}
	})

	t.Run("conflicting --repo handle/repo and AT URI repo DID", func(t *testing.T) {
		_, _, err := service.ResolveTicketRef(context.Background(), "other.test/demo", "at://"+repoDID+"/org.tangled.track.ticket/42", backend.TicketKindPull)
		if err == nil || !strings.Contains(err.Error(), "conflicts with pull request repository") {
			t.Fatalf("error = %v, want conflict", err)
		}
	})

	t.Run("conflicting --repo DID and web URL", func(t *testing.T) {
		_, _, err := service.ResolveTicketRef(context.Background(), otherRepoDID, "https://tangled.org/owner.test/demo/pulls/12", backend.TicketKindPull)
		if err == nil || !strings.Contains(err.Error(), "conflicts with pull request repository") {
			t.Fatalf("error = %v, want conflict", err)
		}
	})

	t.Run("plain rkey falls back to CWD error when not in git repo", func(t *testing.T) {
		_, _, err := service.ResolveTicketRef(context.Background(), "", "42", backend.TicketKindIssue)
		if err == nil || !strings.Contains(err.Error(), "not in a git repository") {
			t.Fatalf("error = %v, want CWD detection error", err)
		}
	})

	t.Run("direct knot mode reconciles --repo DID with matching and conflicting named URLs", func(t *testing.T) {
		knotService, _, origin := migrationService(t)
		knotService.ReadVia = "knot"
		knotService.Resolver = service.Resolver
		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.RepoCollection + "/self": {
				URI: "at://" + repoDID + "/" + tangled.RepoCollection + "/self",
				Value: map[string]any{
					"$type": tangled.RepoCollection,
					"declaration": map[string]any{
						"owner": ownerDID,
						"name":  "demo",
					},
					"createdAt": "2026-10-01T00:00:00Z",
				},
			},
		}

		target, rkey, err := knotService.ResolveTicketRef(context.Background(), repoDID, "https://tangled.org/owner.test/demo/issues/42", backend.TicketKindIssue)
		if err != nil {
			t.Fatalf("ResolveTicketRef(--via knot matching) error = %v", err)
		}
		if target != (backend.Target{RepoDID: repoDID}) || rkey != "42" {
			t.Fatalf("got (%+v, %q)", target, rkey)
		}

		if _, _, err = knotService.ResolveTicketRef(context.Background(), repoDID, "https://tangled.org/other.test/demo/issues/42", backend.TicketKindIssue); err == nil || !strings.Contains(err.Error(), "conflicts with issue repository") {
			t.Fatalf("ResolveTicketRef(--via knot conflicting owner) error = %v, want conflict", err)
		}

		if _, _, err = knotService.ResolveTicketRef(context.Background(), repoDID, "https://tangled.org/owner.test/other/issues/42", backend.TicketKindIssue); err == nil || !strings.Contains(err.Error(), "conflicts with issue repository") {
			t.Fatalf("ResolveTicketRef(--via knot conflicting name) error = %v, want conflict", err)
		}
	})

	t.Run("ResolveOptionalTicketRef returns nil target for plain rkey without --repo", func(t *testing.T) {
		target, rkey, err := service.ResolveOptionalTicketRef(context.Background(), "", "#12", backend.TicketKindPull)
		if err != nil {
			t.Fatalf("ResolveOptionalTicketRef() error = %v", err)
		}
		if target != nil || rkey != "12" {
			t.Fatalf("got (%+v, %q), want (nil, %q)", target, rkey, "12")
		}
	})

	t.Run("ResolveTicketRefOffline rejects mismatched repos and uses detectCWD for plain rkey", func(t *testing.T) {
		cwd := backend.Target{Handle: "owner.test", Repo: "demo"}
		target, rkey, err := backend.ResolveTicketRefOffline(context.Background(), "", "#7", backend.TicketKindIssue, func(context.Context) (backend.Target, error) {
			return cwd, nil
		})
		if err != nil || target != cwd || rkey != "7" {
			t.Fatalf("got (%+v, %q, %v)", target, rkey, err)
		}
		if _, _, err = backend.ResolveTicketRefOffline(context.Background(), "other.test/demo", "https://tangled.org/owner.test/demo/issues/7", backend.TicketKindIssue, nil); err == nil || !strings.Contains(err.Error(), "conflicts") {
			t.Fatalf("error = %v, want conflict", err)
		}
	})
}

type multiResolver struct {
	handles map[string]*identity.Identity
	dids    map[string]*identity.Identity
}

func (r multiResolver) ResolveHandle(_ context.Context, handle string) (*identity.Identity, error) {
	if ident, ok := r.handles[handle]; ok {
		return ident, nil
	}
	return nil, errors.New("handle not found: " + handle)
}

func (r multiResolver) ResolveDID(_ context.Context, did string) (*identity.Identity, error) {
	if ident, ok := r.dids[did]; ok {
		return ident, nil
	}
	return nil, errors.New("did not found: " + did)
}

func (multiResolver) ResolvePDS(context.Context, string) (string, error) {
	return "https://pds.example", nil
}

type ticketRefTestAppview struct {
	testAppview

	repos map[string]*tangled.Repo
}

func (a ticketRefTestAppview) GetRepo(_ context.Context, uri string) (*tangled.Repo, error) {
	if repo, ok := a.repos[uri]; ok {
		copied := *repo
		return &copied, nil
	}
	return nil, errors.New("repo not found: " + uri)
}

func (a ticketRefTestAppview) GetRepoByDID(_ context.Context, did string) (*tangled.Repo, error) {
	if repo, ok := a.repos[did]; ok {
		copied := *repo
		return &copied, nil
	}
	return nil, errors.New("repo DID not found: " + did)
}

func testAppviewRepo(ownerDID, repoDID string) *tangled.Repo {
	name := "demo"
	r := &tangled.Repo{OwnerDID: ownerDID}
	r.Value.RepoDid = &repoDID
	r.Value.Name = &name
	r.Value.Knot = "knot.example"
	return r
}

func TestViewIssueLoadsCommentsWhenRequested(t *testing.T) {
	service, _, _ := migrationService(t)
	ticketURI := "at://did:plc:repo/" + tangled.IssueCollection + "/12"
	item := listedTicket(t, "12")
	item.URI = ticketURI
	view := service.Appview.(testAppview)
	view.ticket = &item
	view.comments = []tangled.CommentView{
		{
			URI:       "at://did:plc:repo/" + tangled.FeedCommentCollection + "/c1",
			CID:       testCID,
			Subject:   tangled.StrongRef{URI: ticketURI, CID: testCID},
			Body:      tangled.Markdown{Text: "First comment"},
			Editor:    "did:plc:alice",
			CreatedAt: "2026-10-02T00:00:00Z",
		},
		{
			URI:       "at://did:plc:repo/" + tangled.FeedCommentCollection + "/c2",
			CID:       testCID,
			Subject:   tangled.StrongRef{URI: ticketURI, CID: testCID},
			ReplyTo:   &tangled.StrongRef{URI: "at://did:plc:repo/" + tangled.FeedCommentCollection + "/c1", CID: testCID},
			Body:      tangled.Markdown{Text: "Threaded reply"},
			Editor:    "did:plc:bob",
			CreatedAt: "2026-10-03T00:00:00Z",
		},
	}
	service.Appview = view

	withoutComments, err := service.ViewIssue(context.Background(), migrationTarget(), "12")
	if err != nil {
		t.Fatalf("ViewIssue() error = %v", err)
	}
	if withoutComments.Comments != nil {
		t.Fatalf("comments should be nil when not requested: %+v", withoutComments.Comments)
	}

	withComments, err := service.ViewIssue(context.Background(), migrationTarget(), "12", app.ViewOptions{Comments: true})
	if err != nil {
		t.Fatalf("ViewIssue(comments) error = %v", err)
	}
	if len(withComments.Comments) != 2 {
		t.Fatalf("comments = %+v", withComments.Comments)
	}
	if withComments.Comments[0].Rkey != "c1" || withComments.Comments[0].Body != "First comment" {
		t.Fatalf("comment[0] = %+v", withComments.Comments[0])
	}
	if withComments.Comments[1].ReplyTo != "at://did:plc:repo/"+tangled.FeedCommentCollection+"/c1" {
		t.Fatalf("comment[1].ReplyTo = %q", withComments.Comments[1].ReplyTo)
	}
}

func TestCommentIssueReplyToResolvesParentStrongRef(t *testing.T) {
	service, _, origin := migrationService(t)
	ticketURI := "at://did:plc:repo/" + tangled.IssueCollection + "/12"
	parentURI := "at://did:plc:repo/" + tangled.FeedCommentCollection + "/parent1"
	item := listedTicket(t, "12")
	item.URI = ticketURI
	item.CID = testCID
	view := service.Appview.(testAppview)
	view.ticket = &item
	view.comments = []tangled.CommentView{{
		URI:       parentURI,
		CID:       testCID,
		Subject:   tangled.StrongRef{URI: ticketURI, CID: testCID},
		Body:      tangled.Markdown{Text: "Parent"},
		CreatedAt: "2026-10-02T00:00:00Z",
	}}
	service.Appview = view

	if _, err := service.CommentIssue(context.Background(), migrationTarget(), "12", "Reply body", app.CommentOptions{ReplyTo: "parent1"}); err != nil {
		t.Fatalf("CommentIssue(replyTo) error = %v", err)
	}
	if len(origin.procedureInputs) != 1 {
		t.Fatalf("writes = %d, want 1", len(origin.procedureInputs))
	}
	record := origin.procedureInputs[0]["record"].(map[string]any)
	raw, err := json.Marshal(record["replyTo"])
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"$type": "com.atproto.repo.strongRef", "uri": parentURI, "cid": testCID}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("replyTo = %#v, want %#v", got, want)
	}

	if _, err := service.CommentIssue(context.Background(), migrationTarget(), "12", "Reply", app.CommentOptions{ReplyTo: "missing"}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing parent error = %v", err)
	}
}

func TestViewPullExposesAllRoundsAndChecks(t *testing.T) {
	service, _, _ := migrationService(t)
	ticketURI := "at://did:plc:repo/" + tangled.IssueCollection + "/7"
	prRecord := app.TicketRecord("Feature", "Body", "master")
	rawPR, err := json.Marshal(prRecord)
	if err != nil {
		t.Fatal(err)
	}
	view := service.Appview.(testAppview)
	view.repo = &tangled.Repo{Value: tangled.RepoMetadata{
		Knot:    "knot.example",
		Spindle: backend.OptionalString("spindle.example"),
		RepoDid: backend.OptionalString("did:plc:repo"),
		Name:    backend.OptionalString("example"),
	}}
	view.ticket = &tangled.ListItem{URI: ticketURI, CID: testCID, Value: rawPR, Author: "did:plc:alice", State: "open"}
	var p1, p2 tangled.Patch
	p1.URI = "at://did:plc:repo/org.tangled.review.patch/r1"
	p1.CID = testCID
	p1.Value.Base.OID = "1111111111111111111111111111111111111111"
	p1.Value.Head.OID = "2222222222222222222222222222222222222222"
	p1.Value.CreatedAt = "2026-10-01T00:00:00Z"
	p2.URI = "at://did:plc:repo/org.tangled.review.patch/r2"
	p2.CID = testCID
	p2.Value.Base.OID = "1111111111111111111111111111111111111111"
	p2.Value.Head.OID = "3333333333333333333333333333333333333333"
	p2.Value.Editor = "did:plc:alice"
	p2.Value.CreatedAt = "2026-10-02T00:00:00Z"
	view.patches = []tangled.Patch{p1, p2}
	service.Appview = view

	pipelineClient := &testPipelineClient{responses: []*spindle.QueryPipelinesOutput{{
		Pipelines: []spindle.Pipeline{
			{ID: "unattributed", Commit: p2.Value.Head.OID, CreatedAt: "2026-10-02T03:00:00Z", Trigger: map[string]any{"$type": "org.tangled.event.pullRequest"}},
			{ID: "other-pr", Commit: p2.Value.Head.OID, CreatedAt: "2026-10-02T02:00:00Z", Trigger: map[string]any{"$type": "org.tangled.event.pullRequest", "pull": "at://did:plc:repo/org.tangled.track.ticket/999"}},
			{ID: "pipe-new", Commit: p2.Value.Head.OID, CreatedAt: "2026-10-02T01:00:00.5Z", Trigger: map[string]any{"$type": "org.tangled.event.pullRequest", "pull": ticketURI}},
			{ID: "pipe-old", Commit: p1.Value.Head.OID, CreatedAt: "2026-10-02T01:00:00Z", Trigger: map[string]any{"$type": "org.tangled.event.pullRequest", "pull": ticketURI}},
		},
	}}}
	service.Spindle = testSpindleFactory{client: pipelineClient}

	result, err := service.ViewPull(context.Background(), migrationTarget(), "7", app.ViewOptions{Checks: true})
	if err != nil {
		t.Fatalf("ViewPull() error = %v", err)
	}
	if len(result.Rounds) != 2 || result.Rounds[0].Rkey != "r1" || result.Rounds[1].Rkey != "r2" || result.Rounds[1].Editor == nil {
		t.Fatalf("rounds = %+v", result.Rounds)
	}
	if len(result.Pipelines) != 2 || result.Pipelines[0].ID != "pipe-new" || result.Pipelines[1].ID != "pipe-old" {
		t.Fatalf("pipelines = %+v", result.Pipelines)
	}
}

func TestListIssuesRoutesSearchAndPreservesTotals(t *testing.T) {
	service, _, _ := migrationService(t)
	total := int64(14)
	view := service.Appview.(testAppview)
	var captured tangled.TicketSearchOpts
	view.searchTicketsHook = func(_ string, opts tangled.TicketSearchOpts, pull bool) (*tangled.List, error) {
		if pull {
			t.Fatal("expected pull=false")
		}
		captured = opts
		return &tangled.List{
			Items:       []tangled.ListItem{listedTicket(t, "1")},
			Total:       &total,
			StateCounts: &tangled.StateCounts{Open: 5, Closed: 6, Completed: 3},
		}, nil
	}
	service.Appview = view

	result, err := service.ListIssues(context.Background(), migrationTarget(), app.ListOptions{
		Query: "timeout",
		Since: "2026-01-01",
		Until: "2026-01-31",
		Sort:  "relevance",
		State: "open",
	})
	if err != nil {
		t.Fatalf("ListIssues() error = %v", err)
	}
	if captured.Query != "timeout" || captured.Sort != "relevance" || captured.Since != "2026-01-01T00:00:00Z" || captured.Until != "2026-01-31T23:59:59.999999999Z" {
		t.Fatalf("captured = %+v", captured)
	}
	if _, err := service.ListIssues(context.Background(), migrationTarget(), app.ListOptions{
		Since: "2026-01-01T00:00:00.500Z",
		Until: "2026-01-01T00:00:00.750Z",
	}); err != nil {
		t.Fatalf("fractional ListIssues() error = %v", err)
	}
	if captured.Since != "2026-01-01T00:00:00.5Z" || captured.Until != "2026-01-01T00:00:00.75Z" {
		t.Fatalf("fractional captured = %+v", captured)
	}
	if result.Total == nil || *result.Total != 14 {
		t.Fatalf("total = %v", result.Total)
	}
	if result.StateCounts == nil || result.StateCounts.Open != 5 || result.StateCounts.Closed != 6 || result.StateCounts.Completed != 3 {
		t.Fatalf("stateCounts = %+v", result.StateCounts)
	}

	for _, invalid := range []app.ListOptions{
		{Sort: "relevance", Order: "asc"},
		{Sort: "bogus"},
		{Since: "not-a-date"},
		{Since: "2026-05-01", Until: "2026-04-01"},
	} {
		if _, err := service.ListIssues(context.Background(), migrationTarget(), invalid); err == nil {
			t.Fatalf("ListIssues(%+v) succeeded, want error", invalid)
		}
	}
}

func TestLegacyTicketTitleSurvivesFosterReadsAndStateEdits(t *testing.T) {
	service, _, origin := migrationService(t)
	raw := json.RawMessage(`{"$type":"org.tangled.track.ticket","title":"Historical title","state":"open","createdAt":"2026-10-01T00:00:00Z"}`)
	uri := "at://did:plc:repo/" + tangled.IssueCollection + "/ticket"
	view := service.Appview.(testAppview)
	view.ticket = &tangled.ListItem{URI: uri, Value: raw, Author: "did:plc:alice"}
	service.Appview = view
	service.FosterKnot = "foster.example"
	origin.legacy = true
	var value map[string]any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	origin.records = map[string]*atproto.GetRecordOutput{tangled.IssueCollection + "/ticket": {URI: uri, CID: cidPointer(), Value: value}}
	result, err := service.ViewIssue(context.Background(), migrationTarget(), "ticket")
	if err != nil || result.Title != "Historical title" || result.Author.DID != "did:plc:alice" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	origin.legacy = false
	if _, err := service.SetIssueState(context.Background(), migrationTarget(), "ticket", "closed"); err != nil {
		t.Fatal(err)
	}
	saved := origin.procedureInputs[0]["record"].(map[string]any)
	if saved["title"].(map[string]any)["text"] != "Historical title" || saved["state"] != "closed" {
		t.Fatalf("record=%+v", saved)
	}
}

func TestReadSurvivesUnavailableOwnerPDSButWriteDoesNot(t *testing.T) {
	s, pds, _ := migrationService(t)
	pds.getErr = errors.New("owner PDS offline")
	if _, err := s.ViewRepo(context.Background(), migrationTarget()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateIssue(context.Background(), migrationTarget(), "Title", ""); err == nil {
		t.Fatal("write accepted without declaration verification")
	}
}

func TestForkReportsOneImmediateStatus(t *testing.T) {
	for _, status := range []string{"fetching", "present", "partial", "failed", ""} {
		t.Run(status, func(t *testing.T) {
			s, pds, origin := migrationService(t)
			pds.getErr = &atclient.APIError{StatusCode: 404, Name: "RecordNotFound"}
			origin.importStatus = &knot.ImportStatus{Status: status, Reason: "source detail"}
			result, err := s.ForkRepo(context.Background(), migrationTarget(), "fork")
			if err != nil {
				t.Fatal(err)
			}
			if result.ImportStatus != status || origin.importCalls != 1 {
				t.Fatalf("%+v calls=%d", result, origin.importCalls)
			}
			if status != "present" && len(result.Warnings) == 0 {
				t.Fatal("missing incomplete import warning")
			}
		})
	}
	s, pds, origin := migrationService(t)
	pds.getErr = &atclient.APIError{StatusCode: 404, Name: "RecordNotFound"}
	origin.importErr = errors.New("offline")
	result, err := s.ForkRepo(context.Background(), migrationTarget(), "fork")
	if err != nil || result.URI == "" || len(result.Warnings) == 0 {
		t.Fatalf("%+v %v", result, err)
	}
}

func TestExpectedCIDRejectsBeforeMutation(t *testing.T) {
	s, _, origin := migrationService(t)
	title := "Changed"
	if _, err := s.EditIssue(context.Background(), app.EditTicketInput{Target: migrationTarget(), Rkey: "ticket", Title: &title, ExpectedCID: "stale"}); err == nil {
		t.Fatal("stale edit accepted")
	}
	if len(origin.procedureMethods) != 0 {
		t.Fatal("stale edit reached knot")
	}
}

func TestFosterViewNeverPairsNewBodyWithOldCID(t *testing.T) {
	s, _, origin := migrationService(t)
	origin.legacy = true
	s.FosterKnot = "foster.example"
	item := ticketList(false).Items[0]
	view := s.Appview.(testAppview)
	view.ticket = &item
	s.Appview = view
	key := backend.ExtractRKey(item.URI)
	origin.records = map[string]*atproto.GetRecordOutput{tangled.IssueCollection + "/" + key: {URI: item.URI, Value: app.TicketRecord("Foster version", "", "")}}
	result, err := s.ViewIssue(context.Background(), migrationTarget(), key)
	if err != nil {
		t.Fatal(err)
	}
	if result.Title != "Foster version" || result.CID != "" {
		t.Fatalf("mismatched version: %+v", result)
	}
}

func TestTicketViewRejectsMismatchedIdentity(t *testing.T) {
	s, _, _ := migrationService(t)
	item := ticketList(false).Items[0]
	view := s.Appview.(testAppview)
	view.ticket = &item
	s.Appview = view
	if _, err := s.ViewIssue(context.Background(), migrationTarget(), "another-ticket"); err == nil {
		t.Fatal("accepted a different ticket")
	}
}

func TestExpectedCIDSuccessReturnsUsableReceipt(t *testing.T) {
	s, _, _ := migrationService(t)
	title := "Changed"
	result, err := s.EditIssue(context.Background(), app.EditTicketInput{Target: migrationTarget(), Rkey: "ticket", Title: &title, ExpectedCID: testCID})
	if err != nil {
		t.Fatal(err)
	}
	if result.URI == "" || result.CID == "" {
		t.Fatalf("missing record reference: %+v", result)
	}
}

func TestEditRejectsReceiptForDifferentRecord(t *testing.T) {
	s, _, origin := migrationService(t)
	origin.receipt = knot.Receipt{URI: "at://did:plc:repo/org.tangled.track.ticket/another-ticket", CID: testCID}
	title := "Changed"
	if _, err := s.EditIssue(context.Background(), app.EditTicketInput{Target: migrationTarget(), Rkey: "ticket", Title: &title}); err == nil {
		t.Fatal("accepted receipt for a different ticket")
	}
}

func TestResolveAuthorFallsBackWhenHandleIsInvalid(t *testing.T) {
	service := testService(nil, nil, nil)
	service.Resolver = testResolver{identity: repositoryIdentity("did:plc:author", "handle.invalid", "https://knot.example")}
	author := service.ResolveAuthor(context.Background(), "did:plc:author")
	if author.Handle != "did:plc:author" || author.DID != "did:plc:author" {
		t.Fatalf("author=%+v", author)
	}
}
