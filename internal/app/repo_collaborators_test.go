package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/tangled"
)

type collaboratorResolver struct {
	handles map[string]*identity.Identity
	dids    map[string]*identity.Identity
	didErr  error
}

func (r collaboratorResolver) ResolveHandle(_ context.Context, handle string) (*identity.Identity, error) {
	if ident, ok := r.handles[handle]; ok {
		return ident, nil
	}
	return nil, errors.New("handle not found: " + handle)
}

func (r collaboratorResolver) ResolveDID(_ context.Context, did string) (*identity.Identity, error) {
	if ident, ok := r.dids[did]; ok {
		return ident, nil
	}
	if r.didErr != nil {
		return nil, r.didErr
	}
	return repositoryIdentity(did, "owner.test", "https://knot.example"), nil
}

func (r collaboratorResolver) ResolvePDS(context.Context, string) (string, error) {
	return "https://pds.example", nil
}

type collaboratorSessions struct {
	testSessions

	actor string
	err   error
}

func (s collaboratorSessions) AuthenticatedPDS(context.Context) (pdsClient, string, error) {
	if s.err != nil {
		return nil, "", s.err
	}
	return s.pds, s.actor, nil
}

func newCollaboratorTestService(t *testing.T) (*Service, *testPDS, *testKnot) {
	t.Helper()
	service, pds, origin := migrationService(t)
	bobIdent := &identity.Identity{
		DID:    syntax.DID("did:plc:bobcollab"),
		Handle: syntax.Handle("bob.test"),
	}
	ownerIdent := &identity.Identity{
		DID:    syntax.DID("did:plc:owner"),
		Handle: syntax.Handle("owner.test"),
	}
	repoIdent := repositoryIdentity("did:plc:repo", "owner.test", "https://knot.example")
	service.resolver = collaboratorResolver{
		handles: map[string]*identity.Identity{
			"owner.test": ownerIdent,
			"bob.test":   bobIdent,
		},
		dids: map[string]*identity.Identity{
			"did:plc:owner":     ownerIdent,
			"did:plc:bobcollab": bobIdent,
			"did:plc:repo":      repoIdent,
		},
	}
	return service, pds, origin
}

func TestAddCollaboratorByHandleAndDID(t *testing.T) {
	t.Run("by handle with leading at", func(t *testing.T) {
		service, pds, origin := newCollaboratorTestService(t)

		result, err := service.AddCollaborator(context.Background(), migrationTarget(), "@Bob.Test")
		if err != nil {
			t.Fatalf("AddCollaborator() error = %v", err)
		}
		if result.Action != "added" || result.Repo != "owner.test/example" || result.RepoDID != "did:plc:repo" {
			t.Fatalf("result = %+v", result)
		}
		if result.Subject.DID != "did:plc:bobcollab" || result.Subject.Handle != "bob.test" {
			t.Fatalf("subject = %+v", result.Subject)
		}
		wantURI := "at://did:plc:repo/" + tangled.CollaboratorCollection + "/did:plc:bobcollab"
		if result.URI != wantURI {
			t.Fatalf("uri = %q, want %q", result.URI, wantURI)
		}
		if len(pds.serviceAuthAudiences) != 1 || pds.serviceAuthAudiences[0] != "did:plc:repo" {
			t.Fatalf("serviceAuth audiences = %v", pds.serviceAuthAudiences)
		}
		if len(pds.serviceAuthLexiconMethods) != 1 || pds.serviceAuthLexiconMethods[0] != "com.atproto.repo.createRecord" {
			t.Fatalf("serviceAuth lxm = %v", pds.serviceAuthLexiconMethods)
		}
		if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.createRecord" {
			t.Fatalf("procedure methods = %v", origin.procedureMethods)
		}
		body := origin.procedureInputs[0]
		if body["repo"] != "did:plc:repo" || body["collection"] != tangled.CollaboratorCollection || body["rkey"] != "did:plc:bobcollab" {
			t.Fatalf("procedure input = %+v", body)
		}
		record, ok := body["record"].(map[string]any)
		if !ok {
			t.Fatalf("record = %#v", body["record"])
		}
		// Knot2 GrantDraft uses deny_unknown_fields: only $type and createdAt are allowed.
		if len(record) != 2 || record["$type"] != tangled.CollaboratorCollection {
			t.Fatalf("record = %+v", record)
		}
		createdAt, _ := record["createdAt"].(string)
		if _, err := syntax.ParseDatetime(createdAt); err != nil {
			t.Fatalf("invalid createdAt %q: %v", createdAt, err)
		}
		if len(pds.puts) != 0 {
			t.Fatalf("collaborator grant must not write attestations to PDS: %+v", pds.puts)
		}
	})

	t.Run("by DID with bare repo DID target", func(t *testing.T) {
		service, _, origin := newCollaboratorTestService(t)

		result, err := service.AddCollaborator(context.Background(), Target{RepoDID: "did:plc:repo"}, "did:plc:bobcollab")
		if err != nil {
			t.Fatalf("AddCollaborator() error = %v", err)
		}
		if result.Repo != "owner.test/example" || result.Subject.DID != "did:plc:bobcollab" || result.Subject.Handle != "bob.test" {
			t.Fatalf("result = %+v", result)
		}
		if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.createRecord" {
			t.Fatalf("procedure methods = %v", origin.procedureMethods)
		}
	})

	t.Run("by unresolved DID falls back to DID as handle", func(t *testing.T) {
		service, _, origin := newCollaboratorTestService(t)
		res := service.resolver.(collaboratorResolver)
		res.didErr = errors.New("plc unreachable")
		service.resolver = res

		result, err := service.AddCollaborator(context.Background(), migrationTarget(), "did:plc:unknownuser")
		if err != nil {
			t.Fatalf("AddCollaborator() error = %v", err)
		}
		if result.Subject.DID != "did:plc:unknownuser" || result.Subject.Handle != "did:plc:unknownuser" {
			t.Fatalf("subject = %+v", result.Subject)
		}
		if len(origin.procedureMethods) != 1 {
			t.Fatalf("procedure methods = %v", origin.procedureMethods)
		}
	})
}

func TestRemoveCollaborator(t *testing.T) {
	t.Run("by handle sends deleteRecord without swapRecord or attestation", func(t *testing.T) {
		service, pds, origin := newCollaboratorTestService(t)

		result, err := service.RemoveCollaborator(context.Background(), migrationTarget(), "bob.test")
		if err != nil {
			t.Fatalf("RemoveCollaborator() error = %v", err)
		}
		if result.Action != "removed" || result.Subject.DID != "did:plc:bobcollab" || result.Subject.Handle != "bob.test" {
			t.Fatalf("result = %+v", result)
		}
		if len(pds.serviceAuthLexiconMethods) != 1 || pds.serviceAuthLexiconMethods[0] != "com.atproto.repo.deleteRecord" {
			t.Fatalf("serviceAuth lxm = %v", pds.serviceAuthLexiconMethods)
		}
		if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.deleteRecord" {
			t.Fatalf("procedure methods = %v", origin.procedureMethods)
		}
		body := origin.procedureInputs[0]
		if body["repo"] != "did:plc:repo" || body["collection"] != tangled.CollaboratorCollection || body["rkey"] != "did:plc:bobcollab" {
			t.Fatalf("procedure input = %+v", body)
		}
		if _, hasSwap := body["swapRecord"]; hasSwap {
			t.Fatalf("deleteRecord must not send swapRecord for grants: %+v", body)
		}
		if _, hasSwapCommit := body["swapCommit"]; hasSwapCommit {
			t.Fatalf("deleteRecord must not send swapCommit for grants: %+v", body)
		}
		if len(pds.puts) != 0 {
			t.Fatalf("collaborator removal must not write attestations: %+v", pds.puts)
		}
	})

	t.Run("record not found returns collaborator message", func(t *testing.T) {
		service, _, origin := newCollaboratorTestService(t)
		origin.procedureErr = &atclient.APIError{StatusCode: http.StatusBadRequest, Name: "RecordNotFound", Message: "missing"}

		_, err := service.RemoveCollaborator(context.Background(), migrationTarget(), "bob.test")
		if err == nil || !strings.Contains(err.Error(), "not a collaborator") {
			t.Fatalf("error = %v, want not a collaborator", err)
		}
	})

	t.Run("generic 404 NotFound preserves knot error", func(t *testing.T) {
		service, _, origin := newCollaboratorTestService(t)
		origin.procedureErr = &atclient.APIError{
			StatusCode: http.StatusNotFound,
			Name:       "NotFound",
			Message:    "repository isn't registered on this knot",
		}

		_, err := service.RemoveCollaborator(context.Background(), migrationTarget(), "bob.test")
		if err == nil || !strings.Contains(err.Error(), "repository isn't registered on this knot") {
			t.Fatalf("error = %v, want preserved knot error", err)
		}
		if strings.Contains(err.Error(), "not a collaborator") {
			t.Fatalf("error = %v, must not misdiagnose generic NotFound as missing collaborator", err)
		}
	})
}

func TestCollaboratorValidationAndGuards(t *testing.T) {
	t.Run("rejects empty user", func(t *testing.T) {
		service, _, origin := newCollaboratorTestService(t)
		for _, raw := range []string{"", "   ", "@"} {
			if _, err := service.AddCollaborator(context.Background(), migrationTarget(), raw); err == nil {
				t.Fatalf("AddCollaborator(%q) succeeded, want error", raw)
			}
			if _, err := service.RemoveCollaborator(context.Background(), migrationTarget(), raw); err == nil {
				t.Fatalf("RemoveCollaborator(%q) succeeded, want error", raw)
			}
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected knot calls: %v", origin.procedureMethods)
		}
	})

	t.Run("rejects malformed handle or DID or non-rkey DID", func(t *testing.T) {
		service, _, origin := newCollaboratorTestService(t)
		for _, bad := range []string{"not a handle", "did:invalid", "did:web:example.com%3A8080", "handle.invalid"} {
			if _, err := service.AddCollaborator(context.Background(), migrationTarget(), bad); err == nil {
				t.Fatalf("AddCollaborator(%q) succeeded, want error", bad)
			}
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected knot calls: %v", origin.procedureMethods)
		}
	})

	t.Run("rejects adding or removing repository owner", func(t *testing.T) {
		service, _, origin := newCollaboratorTestService(t)
		if _, err := service.AddCollaborator(context.Background(), migrationTarget(), "owner.test"); err == nil || !strings.Contains(err.Error(), "already the owner") {
			t.Fatalf("AddCollaborator(owner) error = %v", err)
		}
		if _, err := service.RemoveCollaborator(context.Background(), migrationTarget(), "did:plc:owner"); err == nil || !strings.Contains(err.Error(), "owner") {
			t.Fatalf("RemoveCollaborator(owner) error = %v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected knot calls: %v", origin.procedureMethods)
		}
	})

	t.Run("rejects unauthenticated caller", func(t *testing.T) {
		service, _, origin := newCollaboratorTestService(t)
		service.sessions = collaboratorSessions{err: ErrNotAuthenticated}

		if _, err := service.AddCollaborator(context.Background(), migrationTarget(), "bob.test"); !errors.Is(err, ErrNotAuthenticated) {
			t.Fatalf("AddCollaborator(unauthenticated) error = %v, want ErrNotAuthenticated", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected knot calls: %v", origin.procedureMethods)
		}
	})

	t.Run("rejects non-owner caller", func(t *testing.T) {
		service, pds, origin := newCollaboratorTestService(t)
		service.sessions = collaboratorSessions{pds: pds, actor: "did:plc:someoneelse"}

		if _, err := service.AddCollaborator(context.Background(), migrationTarget(), "bob.test"); err == nil || !strings.Contains(err.Error(), "not owned") {
			t.Fatalf("AddCollaborator(non-owner) error = %v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected knot calls: %v", origin.procedureMethods)
		}
	})

	t.Run("rejects legacy knot without social writes", func(t *testing.T) {
		service, _, origin := newCollaboratorTestService(t)
		origin.legacy = true

		if _, err := service.AddCollaborator(context.Background(), migrationTarget(), "bob.test"); err == nil || !strings.Contains(err.Error(), "social writes") {
			t.Fatalf("AddCollaborator(legacy) error = %v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected knot calls: %v", origin.procedureMethods)
		}
	})

	t.Run("preserves knot forbidden error message", func(t *testing.T) {
		service, _, origin := newCollaboratorTestService(t)
		origin.procedureErr = &atclient.APIError{
			StatusCode: http.StatusForbidden,
			Name:       "Forbidden",
			Message:    "that account is banned from this knot, so it can't be a collaborator",
		}

		_, err := service.AddCollaborator(context.Background(), migrationTarget(), "bob.test")
		if err == nil || !strings.Contains(err.Error(), "banned from this knot") {
			t.Fatalf("error = %v, want preserved knot message", err)
		}
	})

	t.Run("supports private owned repository", func(t *testing.T) {
		service, _, origin := newCollaboratorTestService(t)
		view := service.appview.(testAppview)
		repoCopy := *view.repo
		repoCopy.Manifest.Visibility = "private"
		view.repo = &repoCopy
		view.pocket = map[string]json.RawMessage{
			tangled.DeclarationCollection + "/example": json.RawMessage(`{"repo":"did:plc:repo"}`),
		}
		service.appview = view

		result, err := service.AddCollaborator(context.Background(), migrationTarget(), "bob.test")
		if err != nil {
			t.Fatalf("AddCollaborator(private) error = %v", err)
		}
		if result.Action != "added" || len(origin.procedureMethods) != 1 {
			t.Fatalf("result=%+v methods=%v", result, origin.procedureMethods)
		}
	})

	t.Run("supports private repository DID with --via knot", func(t *testing.T) {
		service, pds, origin := newCollaboratorTestService(t)
		if err := service.SetReadVia("knot"); err != nil {
			t.Fatalf("SetReadVia(knot) error = %v", err)
		}
		publicKnot := &testKnot{
			recordErr: &atclient.APIError{StatusCode: http.StatusNotFound, Name: "NotFound", Message: "private repository"},
		}
		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.RepoCollection + "/self": {
				URI: "at://did:plc:repo/" + tangled.RepoCollection + "/self",
				CID: cidPointer(),
				Value: map[string]any{
					"$type":      tangled.RepoCollection,
					"visibility": "private",
					"createdAt":  "2026-10-01T00:00:00Z",
					"declaration": map[string]any{
						"name":  "example",
						"owner": "did:plc:owner",
					},
				},
			},
		}
		service.knot = splitAuthKnotFactory{public: publicKnot, authed: origin}
		view := service.appview.(testAppview)
		view.repo = nil
		view.pocket = map[string]json.RawMessage{
			tangled.DeclarationCollection + "/example": json.RawMessage(`{"repo":"did:plc:repo"}`),
		}
		service.appview = view

		result, err := service.AddCollaborator(context.Background(), Target{RepoDID: "did:plc:repo"}, "bob.test")
		if err != nil {
			t.Fatalf("AddCollaborator(private via knot) error = %v", err)
		}
		if result.Action != "added" || result.Repo != "owner.test/example" || result.RepoDID != "did:plc:repo" {
			t.Fatalf("result = %+v", result)
		}
		if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.createRecord" {
			t.Fatalf("procedure methods = %v", origin.procedureMethods)
		}
		wantMethods := []string{"com.atproto.repo.getRecord", "com.bad-example.pocket.getRecord", "com.atproto.repo.createRecord"}
		for _, want := range wantMethods {
			if !slices.Contains(pds.serviceAuthLexiconMethods, want) {
				t.Fatalf("serviceAuth methods = %v, missing %q", pds.serviceAuthLexiconMethods, want)
			}
		}
	})
}

type splitAuthKnotFactory struct {
	public knotClient
	authed knotClient
}

func (f splitAuthKnotFactory) New(string, string) knotClient {
	return f.authed
}

func (f splitAuthKnotFactory) NewPublic(string) knotClient {
	return f.public
}

func (f splitAuthKnotFactory) NewRestricted(string, bool) knotClient {
	return f.public
}
