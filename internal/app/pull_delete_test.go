package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/tangled"
)

func TestDeletePullErasesOpenAndClosedPullsWithSwapCID(t *testing.T) {
	for _, state := range []string{"open", "closed"} {
		t.Run(state, func(t *testing.T) {
			service, pds, origin := migrationService(t)
			record := ticketRecord("PR", "Body", "main")
			record.State = state
			uri := "at://did:plc:repo/" + tangled.IssueCollection + "/" + lifecycleKey
			origin.records = map[string]*atproto.GetRecordOutput{
				tangled.IssueCollection + "/" + lifecycleKey: {URI: uri, CID: cidPointer(), Value: record},
			}

			result, err := service.DeletePull(context.Background(), DeletePullInput{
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
	if _, err := service.DeletePull(context.Background(), DeletePullInput{
		Target: migrationTarget(),
		Rkey:   lifecycleKey,
	}); !errors.Is(err, errPullDeleteMerged) || len(origin.procedureMethods) != 0 {
		t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
	}

	result, err := service.DeletePull(context.Background(), DeletePullInput{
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
		if _, err := service.DeletePull(context.Background(), DeletePullInput{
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
			tangled.IssueCollection + "/" + lifecycleKey: {URI: uri, CID: cidPointer(), Value: ticketRecord("Issue", "Body", "")},
		}
		_, err := service.DeletePull(context.Background(), DeletePullInput{
			Target: migrationTarget(),
			Rkey:   lifecycleKey,
		})
		if err == nil || !strings.Contains(err.Error(), "requested resource kind") || len(origin.procedureMethods) != 0 {
			t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
		}
	})

	t.Run("stale expected CID", func(t *testing.T) {
		service, origin := lifecycleService(t, "open")
		_, err := service.DeletePull(context.Background(), DeletePullInput{
			Target:      migrationTarget(),
			Rkey:        lifecycleKey,
			ExpectedCID: "stale-cid",
		})
		if err == nil || !strings.Contains(err.Error(), "expected CID") || len(origin.procedureMethods) != 0 {
			t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
		}
	})
}

type unauthSessions struct{ sessionProvider }

func (unauthSessions) AuthenticatedPDS(context.Context) (pdsClient, string, error) {
	return nil, "", ErrNotAuthenticated
}

type actorSessions struct {
	sessionProvider

	pds   pdsClient
	actor string
}

func (s actorSessions) AuthenticatedPDS(context.Context) (pdsClient, string, error) {
	return s.pds, s.actor, nil
}

func TestDeletePullBlocksLegacyBrokenClaimAndUnauthenticated(t *testing.T) {
	t.Run("legacy knot", func(t *testing.T) {
		service, _, origin := migrationService(t)
		origin.legacy = true
		if _, err := service.DeletePull(context.Background(), DeletePullInput{
			Target: migrationTarget(),
			Rkey:   lifecycleKey,
		}); err == nil || len(origin.procedureMethods) != 0 {
			t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
		}
	})

	t.Run("broken declaration", func(t *testing.T) {
		service, pds, origin := migrationService(t)
		pds.record = &atproto.GetRecordOutput{Value: map[string]any{"repo": "did:plc:someoneelse"}}
		if _, err := service.DeletePull(context.Background(), DeletePullInput{
			Target: migrationTarget(),
			Rkey:   lifecycleKey,
		}); err == nil || len(origin.procedureMethods) != 0 {
			t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
		}
	})

	t.Run("unauthenticated", func(t *testing.T) {
		service, origin := lifecycleService(t, "open")
		service.sessions = unauthSessions{service.sessions}
		if _, err := service.DeletePull(context.Background(), DeletePullInput{
			Target: migrationTarget(),
			Rkey:   lifecycleKey,
		}); !errors.Is(err, ErrNotAuthenticated) || len(origin.procedureMethods) != 0 {
			t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
		}
	})
}

func TestDeletePullExplainsForbiddenAndUncertainErrors(t *testing.T) {
	t.Run("forbidden", func(t *testing.T) {
		service, origin := lifecycleService(t, "open")
		apiErr := &atclient.APIError{StatusCode: http.StatusForbidden, Name: "Forbidden", Message: "not collaborator"}
		origin.procedureErr = apiErr
		_, err := service.DeletePull(context.Background(), DeletePullInput{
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
		_, err := service.DeletePull(context.Background(), DeletePullInput{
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
		_, err := service.DeletePull(context.Background(), DeletePullInput{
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
	view := service.appview.(testAppview)
	view.repo = privateTestRepo()
	view.pocket = map[string]json.RawMessage{
		tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-12-03T00:00:00Z"}`),
	}
	counter := &awaitCountingAppview{testAppview: view}
	service.appview = counter
	uri := "at://did:plc:repo/" + tangled.IssueCollection + "/" + lifecycleKey
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.IssueCollection + "/" + lifecycleKey: {URI: uri, CID: cidPointer(), Value: ticketRecord("Private PR", "", "main")},
	}

	result, err := service.DeletePull(context.Background(), DeletePullInput{
		Target: Target{Handle: "owner.test", Repo: "secret"},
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
	view := service.appview.(testAppview)
	view.repo = privateTestRepo()
	counter := &awaitCountingAppview{testAppview: view}
	service.appview = counter
	service.sessions = actorSessions{sessionProvider: service.sessions, pds: pds, actor: "did:plc:collab"}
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
		tangled.IssueCollection + "/" + lifecycleKey: {URI: uri, CID: cidPointer(), Value: ticketRecord("Private PR", "", "main")},
	}

	result, err := service.DeletePull(context.Background(), DeletePullInput{
		Target: Target{Handle: "owner.test", Repo: "secret"},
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
	counter := &awaitCountingAppview{testAppview: service.appview.(testAppview)}
	service.appview = counter
	service.readVia = "knot"
	uri := "at://did:plc:repo/" + tangled.IssueCollection + "/" + lifecycleKey
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.RepoCollection + "/self": {
			URI:   "at://did:plc:repo/" + tangled.RepoCollection + "/self",
			CID:   cidPointer(),
			Value: manifestValue(),
		},
		tangled.IssueCollection + "/" + lifecycleKey: {URI: uri, CID: cidPointer(), Value: ticketRecord("Direct PR", "", "main")},
	}

	result, err := service.DeletePull(context.Background(), DeletePullInput{
		Target: Target{RepoDID: "did:plc:repo"},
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
