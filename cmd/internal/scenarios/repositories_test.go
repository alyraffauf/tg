package scenarios

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/gitutil"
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

func (s collaboratorSessions) AuthenticatedPDS(context.Context) (backend.PDSClient, string, error) {
	if s.err != nil {
		return nil, "", s.err
	}
	return s.pds, s.actor, nil
}

func newCollaboratorTestService(t *testing.T) (*app.Service, *testPDS, *testKnot) {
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
	service.Resolver = collaboratorResolver{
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

		result, err := service.AddCollaborator(context.Background(), backend.Target{RepoDID: "did:plc:repo"}, "did:plc:bobcollab")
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
		res := service.Resolver.(collaboratorResolver)
		res.didErr = errors.New("plc unreachable")
		service.Resolver = res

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
		service.Sessions = collaboratorSessions{err: backend.ErrNotAuthenticated}

		if _, err := service.AddCollaborator(context.Background(), migrationTarget(), "bob.test"); !errors.Is(err, backend.ErrNotAuthenticated) {
			t.Fatalf("AddCollaborator(unauthenticated) error = %v, want ErrNotAuthenticated", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("unexpected knot calls: %v", origin.procedureMethods)
		}
	})

	t.Run("rejects non-owner caller", func(t *testing.T) {
		service, pds, origin := newCollaboratorTestService(t)
		service.Sessions = collaboratorSessions{pds: pds, actor: "did:plc:someoneelse"}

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
		view := service.Appview.(testAppview)
		repoCopy := *view.repo
		repoCopy.Manifest.Visibility = "private"
		view.repo = &repoCopy
		view.pocket = map[string]json.RawMessage{
			tangled.DeclarationCollection + "/example": json.RawMessage(`{"repo":"did:plc:repo"}`),
		}
		service.Appview = view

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
		service.Knot = splitAuthKnotFactory{public: publicKnot, authed: origin}
		view := service.Appview.(testAppview)
		view.repo = nil
		view.pocket = map[string]json.RawMessage{
			tangled.DeclarationCollection + "/example": json.RawMessage(`{"repo":"did:plc:repo"}`),
		}
		service.Appview = view

		result, err := service.AddCollaborator(context.Background(), backend.Target{RepoDID: "did:plc:repo"}, "bob.test")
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
	public backend.KnotClient
	authed backend.KnotClient
}

func (f splitAuthKnotFactory) New(string, string) backend.KnotClient {
	return f.authed
}

func (f splitAuthKnotFactory) NewPublic(string) backend.KnotClient {
	return f.public
}

func (f splitAuthKnotFactory) NewRestricted(string, bool) backend.KnotClient {
	return f.public
}

func TestEditRepoTopicsReplaceClearAndIncremental(t *testing.T) {
	emptyTopics := []string{}
	var nilTopics []string
	replaceTopics := []string{" cli ", "go", "cli", "atproto"}
	description := "Updated"

	tests := []struct {
		name        string
		initial     []any
		input       app.EditRepoInput
		wantPresent bool
		wantTopics  []string
		wantDesc    string
	}{
		{
			name:        "replace existing topics preserving order and deduplicating",
			initial:     []any{"old", "legacy"},
			input:       app.EditRepoInput{Topics: &replaceTopics},
			wantPresent: true,
			wantTopics:  []string{"cli", "go", "atproto"},
		},
		{
			name:        "clear all topics with non-nil empty slice",
			initial:     []any{"go", "cli"},
			input:       app.EditRepoInput{Topics: &emptyTopics},
			wantPresent: false,
		},
		{
			name:        "clear all topics with pointer to nil slice",
			initial:     []any{"go"},
			input:       app.EditRepoInput{Topics: &nilTopics},
			wantPresent: false,
		},
		{
			name:        "clear topics when manifest has none",
			initial:     nil,
			input:       app.EditRepoInput{Topics: &emptyTopics},
			wantPresent: false,
		},
		{
			name:        "clear topics alongside other metadata edit",
			initial:     []any{"go", "cli"},
			input:       app.EditRepoInput{Description: &description, Topics: &emptyTopics},
			wantPresent: false,
			wantDesc:    "Updated",
		},
		{
			name:        "removing last topic omits topics field",
			initial:     []any{"go"},
			input:       app.EditRepoInput{RemoveLabels: []string{"go"}},
			wantPresent: false,
		},
		{
			name:        "incremental add and remove preserves order and exact stored topics",
			initial:     []any{" go ", "go", "old", "cli"},
			input:       app.EditRepoInput{AddLabels: []string{"atproto", "go", "tangled"}, RemoveLabels: []string{"old"}},
			wantPresent: true,
			wantTopics:  []string{" go ", "go", "cli", "atproto", "tangled"},
		},
		{
			name:        "incremental remove matches exact string without rewriting spaced stored topic",
			initial:     []any{" go ", "go"},
			input:       app.EditRepoInput{RemoveLabels: []string{"go"}},
			wantPresent: true,
			wantTopics:  []string{" go "},
		},
		{
			name:        "incremental remove can remove exact spaced stored topic",
			initial:     []any{" go ", "go"},
			input:       app.EditRepoInput{RemoveLabels: []string{" go "}},
			wantPresent: true,
			wantTopics:  []string{"go"},
		},
		{
			name:        "incremental add then remove removes matching topic",
			initial:     []any{"cli"},
			input:       app.EditRepoInput{AddLabels: []string{"go"}, RemoveLabels: []string{"go"}},
			wantPresent: true,
			wantTopics:  []string{"cli"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			service, _, origin := migrationService(t)
			record := manifestValue()
			if tc.initial != nil {
				record["topics"] = tc.initial
			}
			origin.records = map[string]*atproto.GetRecordOutput{
				tangled.RepoCollection + "/self": {CID: cidPointer(), Value: record},
			}

			result, err := service.EditRepo(context.Background(), migrationTarget(), tc.input)
			if err != nil {
				t.Fatalf("EditRepo() error = %v", err)
			}
			if result.URI == "" {
				t.Fatal("EditRepo() returned empty URI")
			}
			if len(origin.procedureInputs) != 1 {
				t.Fatalf("procedureInputs = %d, want 1", len(origin.procedureInputs))
			}
			saved := origin.procedureInputs[0]["record"].(map[string]any)
			got, exists := saved["topics"]
			if exists != tc.wantPresent {
				t.Fatalf("saved topics present = %v (value=%#v), want %v", exists, got, tc.wantPresent)
			}
			if tc.wantPresent {
				want := make([]any, len(tc.wantTopics))
				for i, topic := range tc.wantTopics {
					want[i] = topic
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("saved topics = %#v, want %#v", got, want)
				}
			}
			if tc.wantDesc != "" && saved["description"] != tc.wantDesc {
				t.Fatalf("saved description = %#v, want %q", saved["description"], tc.wantDesc)
			}
		})
	}
}

func TestEditRepoTopicsValidation(t *testing.T) {
	emptyTopics := []string{}
	replaceTopics := []string{"go"}
	blankTopic := []string{"   "}
	mixedBlankTopic := []string{"go", ""}
	tooLongASCII := []string{strings.Repeat("a", app.MaxTopicBytes+1)}
	tooLongUTF8 := []string{strings.Repeat("é", app.MaxTopicBytes/2+1)}
	exactUTF8 := []string{strings.Repeat("é", app.MaxTopicBytes/2)}
	invalidUTF8 := []string{strings.Repeat("a", app.MaxTopicBytes-1) + "\xff"}

	fiftyOneTopics := make([]string, app.MaxRepoTopics+1)
	for i := range fiftyOneTopics {
		fiftyOneTopics[i] = fmt.Sprintf("topic-%02d", i)
	}
	fiftyWithDuplicates := make([]string, 0, app.MaxRepoTopics+2)
	for i := range app.MaxRepoTopics {
		fiftyWithDuplicates = append(fiftyWithDuplicates, fmt.Sprintf("topic-%02d", i))
	}
	fiftyWithDuplicates = append(fiftyWithDuplicates, "topic-00", "topic-01")

	t.Run("validation errors before write", func(t *testing.T) {
		tests := []struct {
			name    string
			input   app.EditRepoInput
			wantErr string
		}{
			{
				name:    "replace combined with add",
				input:   app.EditRepoInput{Topics: &replaceTopics, AddLabels: []string{"cli"}},
				wantErr: "cannot combine",
			},
			{
				name:    "replace combined with remove",
				input:   app.EditRepoInput{Topics: &replaceTopics, RemoveLabels: []string{"cli"}},
				wantErr: "cannot combine",
			},
			{
				name:    "clear combined with add",
				input:   app.EditRepoInput{Topics: &emptyTopics, AddLabels: []string{"cli"}},
				wantErr: "cannot combine",
			},
			{
				name:    "clear combined with remove",
				input:   app.EditRepoInput{Topics: &emptyTopics, RemoveLabels: []string{"cli"}},
				wantErr: "cannot combine",
			},
			{
				name:    "blank replace topic",
				input:   app.EditRepoInput{Topics: &blankTopic},
				wantErr: "topic cannot be empty",
			},
			{
				name:    "empty element in replace topics",
				input:   app.EditRepoInput{Topics: &mixedBlankTopic},
				wantErr: "topic cannot be empty",
			},
			{
				name:    "blank add topic",
				input:   app.EditRepoInput{AddLabels: []string{" "}},
				wantErr: "topic cannot be empty",
			},
			{
				name:    "invalid utf8 topic on replace",
				input:   app.EditRepoInput{Topics: &invalidUTF8},
				wantErr: "valid UTF-8",
			},
			{
				name:    "invalid utf8 topic on add",
				input:   app.EditRepoInput{AddLabels: invalidUTF8},
				wantErr: "valid UTF-8",
			},
			{
				name:    "ascii topic over 50 bytes",
				input:   app.EditRepoInput{Topics: &tooLongASCII},
				wantErr: "exceeds 50 bytes",
			},
			{
				name:    "multibyte utf8 topic over 50 bytes",
				input:   app.EditRepoInput{Topics: &tooLongUTF8},
				wantErr: "exceeds 50 bytes",
			},
			{
				name:    "more than 50 unique topics on replace",
				input:   app.EditRepoInput{Topics: &fiftyOneTopics},
				wantErr: "more than 50 topics",
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				service, _, origin := migrationService(t)
				_, err := service.EditRepo(context.Background(), migrationTarget(), tc.input)
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("EditRepo() error = %v, want substring %q", err, tc.wantErr)
				}
				if len(origin.procedureInputs) != 0 {
					t.Fatalf("unexpected write on validation error: %+v", origin.procedureInputs)
				}
			})
		}
	})

	t.Run("exact byte and count boundaries succeed", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			topics []string
			want   int
		}{
			{"50 utf8 bytes", exactUTF8, 1},
			{"50 unique topics after deduplication", fiftyWithDuplicates, app.MaxRepoTopics},
		} {
			t.Run(tc.name, func(t *testing.T) {
				service, _, origin := migrationService(t)
				origin.records = map[string]*atproto.GetRecordOutput{
					tangled.RepoCollection + "/self": {CID: cidPointer(), Value: manifestValue()},
				}
				topics := append([]string(nil), tc.topics...)
				if _, err := service.EditRepo(context.Background(), migrationTarget(), app.EditRepoInput{Topics: &topics}); err != nil {
					t.Fatalf("EditRepo() error = %v", err)
				}
				saved, ok := origin.procedureInputs[0]["record"].(map[string]any)["topics"].([]any)
				if !ok || len(saved) != tc.want {
					t.Fatalf("saved topics = %#v, want len %d", origin.procedureInputs[0]["record"].(map[string]any)["topics"], tc.want)
				}
			})
		}
	})

	t.Run("incremental add of 51 topics with 1 removed succeeds at 50 final topics", func(t *testing.T) {
		service, _, origin := migrationService(t)
		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.RepoCollection + "/self": {CID: cidPointer(), Value: manifestValue()},
		}

		if _, err := service.EditRepo(context.Background(), migrationTarget(), app.EditRepoInput{
			AddLabels:    fiftyOneTopics,
			RemoveLabels: []string{"topic-00"},
		}); err != nil {
			t.Fatalf("EditRepo() error = %v", err)
		}
		saved, ok := origin.procedureInputs[0]["record"].(map[string]any)["topics"].([]any)
		if !ok || len(saved) != app.MaxRepoTopics {
			t.Fatalf("saved topics = %#v, want len %d", origin.procedureInputs[0]["record"].(map[string]any)["topics"], app.MaxRepoTopics)
		}
	})

	t.Run("incremental add exceeding 50 total topics aborts before putRecord", func(t *testing.T) {
		service, _, origin := migrationService(t)
		record := manifestValue()
		existing := make([]any, app.MaxRepoTopics)
		for i := range existing {
			existing[i] = fmt.Sprintf("existing-%02d", i)
		}
		record["topics"] = existing
		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.RepoCollection + "/self": {CID: cidPointer(), Value: record},
		}

		_, err := service.EditRepo(context.Background(), migrationTarget(), app.EditRepoInput{AddLabels: []string{"overflow"}})
		if err == nil || !strings.Contains(err.Error(), "more than 50 topics") {
			t.Fatalf("EditRepo() error = %v, want max topics error", err)
		}
		if len(origin.procedureInputs) != 0 {
			t.Fatalf("unexpected putRecord when topic limit exceeded: %+v", origin.procedureInputs)
		}
	})
}

type changingDeclarationPDS struct {
	*testPDS

	reads int
}

func (p *changingDeclarationPDS) GetRecord(ctx context.Context, actor, collection, key string) (*atproto.GetRecordOutput, error) {
	p.reads++
	if p.reads > 1 {
		return &atproto.GetRecordOutput{CID: cidPointer(), Value: map[string]any{"repo": "did:plc:different"}}, nil
	}
	return p.testPDS.GetRecord(ctx, actor, collection, key)
}

func TestDeleteRepoRejectsChangedDeclarationBeforeDeletingAnything(t *testing.T) {
	service, pds, origin := migrationService(t)
	service.Sessions = testSessions{pds: &changingDeclarationPDS{testPDS: pds}}
	if _, err := service.DeleteRepo(context.Background(), migrationTarget()); err == nil {
		t.Fatal("deleted a changed declaration")
	}
	if len(pds.deletes) != 0 || origin.deleteCalls != 0 || pds.serviceAuthCalls != 0 {
		t.Fatalf("deletes=%v knot=%d auth=%d", pds.deletes, origin.deleteCalls, pds.serviceAuthCalls)
	}
}

func TestViewRepoExposesMetadataAndSource(t *testing.T) {
	service, _, _ := migrationService(t)
	view := service.Appview.(testAppview)
	view.stars = 73
	view.repo = &tangled.Repo{
		URI:      "at://did:plc:repo/org.tangled.repo.manifest/self",
		OwnerDID: "did:plc:owner",
		Value: tangled.RepoMetadata{
			Name:        backend.OptionalString("tg"),
			Knot:        "knot.example",
			RepoDid:     backend.OptionalString("did:plc:repo"),
			Description: backend.OptionalString("CLI"),
			Website:     backend.OptionalString("https://tg.example"),
			Spindle:     backend.OptionalString("did:web:spindle.example"),
			Topics:      []string{"go", "cli"},
			CreatedAt:   "2026-01-01T00:00:00Z",
		},
		Manifest: tangled.Manifest{
			ContributionPolicy: "members",
			Source: &tangled.ManifestSource{
				Type: "org.tangled.repo.defs#sourceExternal",
				URI:  "https://example.org/upstream.git",
			},
		},
	}
	service.Appview = view

	item, err := service.ViewRepo(context.Background(), backend.Target{RepoDID: "did:plc:repo"})
	if err != nil {
		t.Fatalf("ViewRepo() error = %v", err)
	}
	if item.Stars != 73 || item.Website != "https://tg.example" || item.Spindle != "did:web:spindle.example" || item.ContributionPolicy != "members" {
		t.Fatalf("item = %+v", item)
	}
	if !reflect.DeepEqual(item.Topics, []string{"go", "cli"}) {
		t.Fatalf("topics = %v", item.Topics)
	}
	if item.Source == nil || item.Source.Kind != "external" || item.Source.URL != "https://example.org/upstream.git" {
		t.Fatalf("source = %+v", item.Source)
	}
}

func TestListCollaboratorsResolvesAuthors(t *testing.T) {
	service, _, _ := migrationService(t)
	total := int64(1)
	view := service.Appview.(testAppview)
	view.collaborators = &tangled.CollaboratorList{
		Items: []tangled.Collaborator{{
			Subject:        "did:plc:collab",
			AddedBy:        "did:plc:owner",
			CreatedAt:      "2026-01-01T00:00:00Z",
			VerifiedAt:     "2026-01-02T00:00:00Z",
			EffectiveSince: "2026-01-02T00:00:00Z",
		}},
		Total: &total,
	}
	service.Appview = view

	result, err := service.ListCollaborators(context.Background(), backend.Target{RepoDID: "did:plc:repo"})
	if err != nil {
		t.Fatalf("ListCollaborators() error = %v", err)
	}
	if len(result.Items) != 1 || result.Items[0].Subject.DID != "did:plc:collab" || result.Items[0].AddedBy.DID != "did:plc:owner" {
		t.Fatalf("result = %+v", result)
	}
	if result.Total == nil || *result.Total != 1 {
		t.Fatalf("total = %v", result.Total)
	}
}

type customDIDSessions struct {
	testSessions

	did string
	err error
}

func (s customDIDSessions) CurrentDID(context.Context) (string, error) {
	return s.did, s.err
}

func TestRepoPermissionsRolesAndContributionPolicies(t *testing.T) {
	notFoundErr := &atclient.APIError{StatusCode: http.StatusBadRequest, Name: "RecordNotFound", Message: "not found"}

	t.Run("anonymous", func(t *testing.T) {
		service, _, _ := migrationService(t)
		service.Sessions = customDIDSessions{err: backend.ErrNotAuthenticated}
		perms, err := service.RepoPermissions(context.Background(), migrationTarget())
		if err != nil {
			t.Fatal(err)
		}
		if perms.Role != "anonymous" || perms.CanPush || perms.CanContribute == nil || *perms.CanContribute {
			t.Fatalf("perms = %+v", perms)
		}
	})

	t.Run("owner", func(t *testing.T) {
		service, _, _ := migrationService(t)
		service.Sessions = customDIDSessions{did: "did:plc:owner"}
		perms, err := service.RepoPermissions(context.Background(), migrationTarget())
		if err != nil {
			t.Fatal(err)
		}
		if perms.Role != "owner" || !perms.CanPush || perms.CanContribute == nil || !*perms.CanContribute {
			t.Fatalf("perms = %+v", perms)
		}
	})

	t.Run("collaborator", func(t *testing.T) {
		service, _, origin := migrationService(t)
		service.Sessions = customDIDSessions{did: "did:plc:collab"}
		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.CollaboratorCollection + "/did:plc:collab": {URI: "at://did:plc:repo/" + tangled.CollaboratorCollection + "/did:plc:collab"},
		}
		perms, err := service.RepoPermissions(context.Background(), migrationTarget())
		if err != nil {
			t.Fatal(err)
		}
		if perms.Role != "collaborator" || !perms.CanPush || perms.CanContribute == nil || !*perms.CanContribute {
			t.Fatalf("perms = %+v", perms)
		}
	})

	t.Run("reader policies", func(t *testing.T) {
		for _, tc := range []struct {
			policy string
			want   *bool
		}{
			{"anyone", new(true)},
			{"collaborators", new(false)},
			{"members", nil},
		} {
			service, _, origin := migrationService(t)
			service.Sessions = customDIDSessions{did: "did:plc:reader"}
			origin.recordErr = notFoundErr
			view := service.Appview.(testAppview)
			repoCopy := *view.repo
			repoCopy.Manifest.ContributionPolicy = tc.policy
			view.repo = &repoCopy
			service.Appview = view

			perms, err := service.RepoPermissions(context.Background(), migrationTarget())
			if err != nil {
				t.Fatalf("policy %q error = %v", tc.policy, err)
			}
			if perms.Role != "reader" || perms.CanPush || !reflect.DeepEqual(perms.CanContribute, tc.want) {
				t.Fatalf("policy %q perms = %+v, want canContribute=%v", tc.policy, perms, tc.want)
			}
		}
	})
}

func TestCreateRepoForwardsSpindleAndDefaultBranch(t *testing.T) {
	pds := &testPDS{getErr: &atclient.APIError{StatusCode: http.StatusBadRequest, Name: "RecordNotFound", Message: "missing"}}
	origin := &testKnot{}
	service := testService(pds, &testGit{}, origin)

	result, err := service.CreateRepo(context.Background(), app.CreateRepoInput{
		Name:          "demo",
		KnotHost:      "knot.example",
		Spindle:       "spindle.example",
		DefaultBranch: "main",
	})
	if err != nil {
		t.Fatalf("CreateRepo() error = %v", err)
	}
	if result.DefaultBranch != "main" {
		t.Fatalf("result = %+v", result)
	}
	if origin.createInput.Spindle != "did:web:spindle.example" || origin.createInput.DefaultBranch != "main" {
		t.Fatalf("createInput = %+v", origin.createInput)
	}

	if _, err := service.CreateRepo(context.Background(), app.CreateRepoInput{
		Name:          "demo2",
		KnotHost:      "knot.example",
		DefaultBranch: "main",
		PushPath:      ".",
	}); err == nil {
		t.Fatal("CreateRepo() accepted both PushPath and DefaultBranch")
	}
}

func TestCreateRepoForwardsWebsiteAndTopics(t *testing.T) {
	pds := &testPDS{getErr: &atclient.APIError{StatusCode: http.StatusBadRequest, Name: "RecordNotFound", Message: "missing"}}
	origin := &testKnot{}
	service := testService(pds, &testGit{}, origin)

	rawTopics := []string{"  go ", "atproto", "go", "cli"}
	_, err := service.CreateRepo(context.Background(), app.CreateRepoInput{
		Name:     "demo",
		KnotHost: "knot.example",
		Website:  "  HTTPS://example.com/demo  ",
		Topics:   rawTopics,
	})
	if err != nil {
		t.Fatalf("CreateRepo() error = %v", err)
	}
	if origin.createInput.Website != "https://example.com/demo" {
		t.Fatalf("createInput.Website = %q", origin.createInput.Website)
	}
	wantTopics := []string{"go", "atproto", "cli"}
	if !reflect.DeepEqual(origin.createInput.Topics, wantTopics) {
		t.Fatalf("createInput.Topics = %v, want %v", origin.createInput.Topics, wantTopics)
	}
	if !reflect.DeepEqual(rawTopics, []string{"  go ", "atproto", "go", "cli"}) {
		t.Fatalf("input topics slice was mutated: %v", rawTopics)
	}
}

func TestCreateRepoAllowsFiftyUniqueTopicsAfterDedup(t *testing.T) {
	pds := &testPDS{getErr: &atclient.APIError{StatusCode: http.StatusBadRequest, Name: "RecordNotFound", Message: "missing"}}
	origin := &testKnot{}
	service := testService(pds, &testGit{}, origin)

	topics := make([]string, 0, 51)
	for i := range 50 {
		topics = append(topics, fmt.Sprintf("topic-%02d", i))
	}
	topics = append(topics, "topic-00")

	if _, err := service.CreateRepo(context.Background(), app.CreateRepoInput{
		Name:     "demo",
		KnotHost: "knot.example",
		Topics:   topics,
	}); err != nil {
		t.Fatalf("CreateRepo() error = %v", err)
	}
	if len(origin.createInput.Topics) != 50 {
		t.Fatalf("len(createInput.Topics) = %d, want 50", len(origin.createInput.Topics))
	}
}

func TestInspectDefaultRemoteFiltersNonTangledAndWarnsOnStalePreference(t *testing.T) {
	t.Run("lists hosted and plausible custom-knot remotes with preferred active", func(t *testing.T) {
		git := &testGit{
			remoteInspection: gitutil.RemoteInspection{
				Preferred: []string{"upstream"},
				Remotes: []gitutil.RemoteInfo{
					{
						Name:      "upstream",
						Preferred: true,
						Candidates: []gitutil.RemoteCandidate{{
							URL: "https://tangled.org/tangled.org/core",
							Context: gitutil.RepoContext{
								Handle:          "tangled.org",
								Repo:            "core",
								PreferredRemote: "upstream",
							},
						}},
					},
					{
						Name: "origin",
						Candidates: []gitutil.RemoteCandidate{{
							URL: "git@knot.example:alice.example/core",
							Context: gitutil.RepoContext{
								KnotHost: "knot.example",
								Handle:   "alice.example",
								Repo:     "core",
							},
						}},
					},
					{
						Name: "github",
						Candidates: []gitutil.RemoteCandidate{{
							URL: "git@github.com:alyraffauf/tg.git",
							Context: gitutil.RepoContext{
								KnotHost: "github.com",
								Handle:   "alyraffauf",
								Repo:     "tg",
							},
						}},
					},
				},
			},
		}
		service := &app.Service{Git: git}
		result, err := service.InspectDefaultRemote(context.Background())
		if err != nil {
			t.Fatalf("InspectDefaultRemote() error = %v", err)
		}
		if result.Action != app.DefaultRemoteActionInspect || result.Remote != "upstream" || result.Target != "tangled.org/core" || result.Host != "tangled.org" {
			t.Fatalf("result = %+v", result)
		}
		if len(result.Candidates) != 2 {
			t.Fatalf("candidates = %+v, want 2 (github filtered out)", result.Candidates)
		}
		if !result.Candidates[0].Preferred || result.Candidates[0].Remote != "upstream" {
			t.Fatalf("candidates[0] = %+v", result.Candidates[0])
		}
		if result.Candidates[1].Preferred || result.Candidates[1].Remote != "origin" || result.Candidates[1].Host != "knot.example" {
			t.Fatalf("candidates[1] = %+v", result.Candidates[1])
		}
		if len(result.Warnings) != 0 {
			t.Fatalf("unexpected warnings: %v", result.Warnings)
		}
	})

	t.Run("empty inspect serializes candidates as empty JSON array and warns on stale preference", func(t *testing.T) {
		git := &testGit{
			remoteInspection: gitutil.RemoteInspection{
				Preferred: []string{"ghost", "extra"},
				Remotes:   nil,
			},
		}
		service := &app.Service{Git: git}
		result, err := service.InspectDefaultRemote(context.Background())
		if err != nil {
			t.Fatalf("InspectDefaultRemote() error = %v", err)
		}
		if result.Remote != "ghost" {
			t.Fatalf("Remote = %q, want ghost", result.Remote)
		}
		if len(result.Warnings) != 2 {
			t.Fatalf("warnings = %v, want 2", result.Warnings)
		}
		raw, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `"candidates":[]`) {
			t.Fatalf("json = %s, want empty candidates array", raw)
		}
	})

	t.Run("multi-URL remote prefers hosted Tangled candidate in inspect to match set and detection", func(t *testing.T) {
		git := &testGit{
			remoteInspection: gitutil.RemoteInspection{
				Preferred: []string{"upstream"},
				Remotes: []gitutil.RemoteInfo{{
					Name:      "upstream",
					Preferred: true,
					Candidates: []gitutil.RemoteCandidate{
						{
							URL: "git@wrong.example:alice.example/fork",
							Context: gitutil.RepoContext{
								KnotHost:        "wrong.example",
								Handle:          "alice.example",
								Repo:            "fork",
								PreferredRemote: "upstream",
							},
						},
						{
							URL: "https://tangled.org/alice.example/core",
							Context: gitutil.RepoContext{
								Handle:          "alice.example",
								Repo:            "core",
								PreferredRemote: "upstream",
							},
						},
					},
				}},
			},
		}
		service := &app.Service{Git: git}
		result, err := service.InspectDefaultRemote(context.Background())
		if err != nil {
			t.Fatalf("InspectDefaultRemote() error = %v", err)
		}
		if result.Target != "alice.example/core" || result.Host != "tangled.org" {
			t.Fatalf("result = %+v, want hosted target alice.example/core", result)
		}
	})

	t.Run("sanitizes credential-bearing URLs returned by git client", func(t *testing.T) {
		marker := "SYNTHETIC_MARKER"
		syntheticURL := "ssh://git:" + marker + "@tangled.org/aly.gg/tg"
		git := &testGit{
			remoteInspection: gitutil.RemoteInspection{
				Preferred: []string{"origin"},
				Remotes: []gitutil.RemoteInfo{{
					Name:      "origin",
					Preferred: true,
					Candidates: []gitutil.RemoteCandidate{{
						URL: syntheticURL,
						Context: gitutil.RepoContext{
							Handle:          "aly.gg",
							Repo:            "tg",
							PreferredRemote: "origin",
						},
					}},
				}},
			},
		}
		service := &app.Service{Git: git}
		inspected, err := service.InspectDefaultRemote(context.Background())
		if err != nil {
			t.Fatalf("InspectDefaultRemote() error = %v", err)
		}
		if inspected.URL != "ssh://tangled.org/aly.gg/tg" || inspected.Candidates[0].URL != "ssh://tangled.org/aly.gg/tg" {
			t.Fatalf("inspected = %+v, want sanitized URL", inspected)
		}

		persisted, err := service.SetDefaultRemote(context.Background(), "origin")
		if err != nil {
			t.Fatalf("SetDefaultRemote() error = %v", err)
		}
		if persisted.URL != "ssh://tangled.org/aly.gg/tg" {
			t.Fatalf("persisted = %+v, want sanitized URL", persisted)
		}
	})
}

func TestSetDefaultRemoteValidationAndPersistence(t *testing.T) {
	t.Run("hosted remote persists offline without appview calls", func(t *testing.T) {
		git := &testGit{
			remoteInspection: gitutil.RemoteInspection{
				Remotes: []gitutil.RemoteInfo{{
					Name: "upstream",
					Candidates: []gitutil.RemoteCandidate{{
						URL:     "git@tangled.org:tangled.org/core",
						Context: gitutil.RepoContext{Handle: "tangled.org", Repo: "core"},
					}},
				}},
			},
			setPreferredClear: []string{"origin"},
		}
		service := &app.Service{Git: git}
		result, err := service.SetDefaultRemote(context.Background(), "upstream")
		if err != nil {
			t.Fatalf("SetDefaultRemote() error = %v", err)
		}
		if git.setPreferredInput != "upstream" {
			t.Fatalf("SetPreferredRemote called with %q, want upstream", git.setPreferredInput)
		}
		if result.Action != app.DefaultRemoteActionSet || result.Remote != "upstream" || result.Target != "tangled.org/core" || result.Host != "tangled.org" {
			t.Fatalf("result = %+v", result)
		}
		if !slices.Equal(result.Cleared, []string{"origin"}) {
			t.Fatalf("Cleared = %v, want [origin]", result.Cleared)
		}
	})

	t.Run("custom knot remote is verified against repository record", func(t *testing.T) {
		service, _, _ := migrationService(t)
		view := service.Appview.(testAppview)
		view.repo = &tangled.Repo{
			URI:      "at://did:plc:repo/org.tangled.repo.manifest/self",
			OwnerDID: "did:plc:owner",
			Value: tangled.RepoMetadata{
				Name:    backend.OptionalString("tg"),
				Knot:    "knot.example",
				RepoDid: backend.OptionalString("did:plc:repo"),
			},
		}
		service.Appview = view
		git := &testGit{
			remoteInspection: gitutil.RemoteInspection{
				Remotes: []gitutil.RemoteInfo{
					{
						Name: "custom",
						Candidates: []gitutil.RemoteCandidate{{
							URL: "git@knot.example:owner.test/tg",
							Context: gitutil.RepoContext{
								KnotHost: "knot.example",
								Handle:   "owner.test",
								Repo:     "tg",
							},
						}},
					},
					{
						Name: "wrongknot",
						Candidates: []gitutil.RemoteCandidate{{
							URL: "git@other.example:owner.test/tg",
							Context: gitutil.RepoContext{
								KnotHost: "other.example",
								Handle:   "owner.test",
								Repo:     "tg",
							},
						}},
					},
					{
						Name: "github",
						Candidates: []gitutil.RemoteCandidate{{
							URL: "git@github.com:alyraffauf/tg.git",
							Context: gitutil.RepoContext{
								KnotHost: "github.com",
								Handle:   "alyraffauf",
								Repo:     "tg",
							},
						}},
					},
				},
			},
		}
		service.Git = git

		result, err := service.SetDefaultRemote(context.Background(), "custom")
		if err != nil {
			t.Fatalf("SetDefaultRemote(custom) error = %v", err)
		}
		if result.Remote != "custom" || result.Target != "owner.test/tg" || result.Host != "knot.example" {
			t.Fatalf("result = %+v", result)
		}

		if _, err := service.SetDefaultRemote(context.Background(), "wrongknot"); err == nil || !strings.Contains(err.Error(), "does not match repository record Knot") {
			t.Fatalf("SetDefaultRemote(wrongknot) error = %v, want Knot mismatch", err)
		}

		if _, err := service.SetDefaultRemote(context.Background(), "github"); err == nil || !strings.Contains(err.Error(), "not a valid ATProto handle or DID") {
			t.Fatalf("SetDefaultRemote(github) error = %v, want handle validation failure", err)
		}

		if _, err := service.SetDefaultRemote(context.Background(), "missing"); err == nil || !strings.Contains(err.Error(), `does not exist`) {
			t.Fatalf("SetDefaultRemote(missing) error = %v, want missing remote error", err)
		}
	})

	t.Run("rejects empty remote name", func(t *testing.T) {
		service := &app.Service{Git: &testGit{}}
		if _, err := service.SetDefaultRemote(context.Background(), "   "); err == nil {
			t.Fatal("expected error for blank remote name")
		}
	})

	t.Run("hosted repository DID remote is verified like TargetFromCWD", func(t *testing.T) {
		service, _, _ := migrationService(t)
		view := service.Appview.(testAppview)
		view.repo = &tangled.Repo{
			URI:      "at://did:plc:repo/org.tangled.repo.manifest/self",
			OwnerDID: "did:plc:owner",
			Value: tangled.RepoMetadata{
				Name:    backend.OptionalString("tg"),
				Knot:    "knot.example",
				RepoDid: backend.OptionalString("did:plc:repo"),
			},
		}
		service.Appview = view
		service.Git = &testGit{
			remoteInspection: gitutil.RemoteInspection{
				Remotes: []gitutil.RemoteInfo{
					{
						Name: "good-did",
						Candidates: []gitutil.RemoteCandidate{{
							URL:     "git@tangled.org:did:plc:repo",
							Context: gitutil.RepoContext{RepoDID: "did:plc:repo"},
						}},
					},
					{
						Name: "bad-did",
						Candidates: []gitutil.RemoteCandidate{{
							URL:     "git@tangled.org:did:plc:missing",
							Context: gitutil.RepoContext{RepoDID: "did:plc:missing"},
						}},
					},
				},
			},
		}

		result, err := service.SetDefaultRemote(context.Background(), "good-did")
		if err != nil {
			t.Fatalf("SetDefaultRemote(good-did) error = %v", err)
		}
		if result.Target != "owner.test/tg" || result.Host != "tangled.org" {
			t.Fatalf("result = %+v, want resolved owner.test/tg on tangled.org", result)
		}

		if _, err := service.SetDefaultRemote(context.Background(), "bad-did"); err == nil || !strings.Contains(err.Error(), "does not match a Tangled repository record") {
			t.Fatalf("SetDefaultRemote(bad-did) error = %v, want DID verification failure", err)
		}
	})
}

func TestUnsetDefaultRemoteAndTargetErrorHint(t *testing.T) {
	t.Run("unset reports cleared and warns on remaining external config", func(t *testing.T) {
		service := &app.Service{
			Git: &testGit{
				unsetPreferredRes: gitutil.PreferredRemoteClear{
					Cleared:   []string{"upstream"},
					Remaining: []string{"global-remote"},
				},
			},
		}
		result, err := service.UnsetDefaultRemote(context.Background())
		if err != nil {
			t.Fatalf("UnsetDefaultRemote() error = %v", err)
		}
		if result.Action != app.DefaultRemoteActionUnset || !slices.Equal(result.Cleared, []string{"upstream"}) {
			t.Fatalf("result = %+v", result)
		}
		if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "global-remote") {
			t.Fatalf("warnings = %v", result.Warnings)
		}
	})

	t.Run("TargetFromCWD names preferred remote when resolution fails", func(t *testing.T) {
		service, _, _ := migrationService(t)
		view := service.Appview.(testAppview)
		view.repo = &tangled.Repo{
			URI:      "at://did:plc:repo/org.tangled.repo.manifest/self",
			OwnerDID: "did:plc:owner",
			Value: tangled.RepoMetadata{
				Name:    backend.OptionalString("tg"),
				Knot:    "knot.example",
				RepoDid: backend.OptionalString("did:plc:repo"),
			},
		}
		service.Appview = view
		service.Git = &testGit{
			repoCandidates: []gitutil.RepoContext{{
				KnotHost:        "wrong.example",
				Handle:          "owner.test",
				Repo:            "tg",
				PreferredRemote: "upstream",
			}},
		}
		_, err := service.TargetFromCWD(context.Background())
		if err == nil || !strings.Contains(err.Error(), `preferred Git remote "upstream"`) || !strings.Contains(err.Error(), "tg repo set-default --unset") {
			t.Fatalf("TargetFromCWD() error = %v, want preferred-remote failure with unset hint", err)
		}
	})
}

func TestCloneRepoFallsBackToHandleForSSH(t *testing.T) {
	gitClient := &testGit{}
	service := testService(&testPDS{}, gitClient, &testKnot{})
	service.Appview = testAppview{repoErr: errors.New("appview unavailable")}

	result, err := service.CloneRepo(context.Background(), app.CloneRepoInput{
		Protocol: "ssh", Handle: "owner.test", Repo: "repo", Destination: "repo",
	})
	if err != nil {
		t.Fatalf("CloneRepo() error = %v", err)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "handle-based remote") {
		t.Fatalf("CloneRepo() warnings = %v", result.Warnings)
	}
	if len(gitClient.clones) != 1 || gitClient.clones[0].RepoDID != "" {
		t.Fatalf("clone calls = %+v", gitClient.clones)
	}
}

func TestCloneRepoRejectsUnsupportedProtocol(t *testing.T) {
	service := testService(&testPDS{}, &testGit{}, &testKnot{})

	_, err := service.CloneRepo(context.Background(), app.CloneRepoInput{Protocol: "git", Handle: "owner.test", Repo: "repo"})
	if err == nil || err.Error() != "clone protocol must be \"ssh\" or \"https\", got \"git\"" {
		t.Fatalf("CloneRepo() error = %v", err)
	}
}

func TestCloneRepoRejectsMixedOrIncompleteIdentity(t *testing.T) {
	tests := []struct {
		name  string
		input app.CloneRepoInput
		want  string
	}{
		{
			name:  "DID and handle name",
			input: app.CloneRepoInput{Protocol: "ssh", RepoDID: "did:plc:repo", Handle: "owner.test", Repo: "repo"},
			want:  "cannot be combined",
		},
		{
			name:  "missing repository name",
			input: app.CloneRepoInput{Protocol: "ssh", Handle: "owner.test"},
			want:  "either a repository DID or both a handle and repository name",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gitClient := &testGit{}
			service := testService(&testPDS{}, gitClient, &testKnot{})
			_, err := service.CloneRepo(context.Background(), tt.input)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("CloneRepo() error = %v, want containing %q", err, tt.want)
			}
			if len(gitClient.clones) != 0 {
				t.Fatalf("clone calls = %+v, want none", gitClient.clones)
			}
		})
	}
}

func TestSearch(t *testing.T) {
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	service.Appview = testAppview{stars: 73, search: &tangled.SearchResult{Hits: []tangled.SearchHit{{
		URI:   "at://did:plc:repo/org.tangled.repo.manifest/self",
		NSID:  "org.tangled.repo.manifest",
		Score: 3.5,
		Value: map[string]any{"$type": "org.tangled.repo.manifest", "declaration": map[string]any{"owner": "did:plc:owner", "name": "example"}, "description": "Example"},
	}}}}

	got, err := service.SearchRepos(context.Background(), "example", 10)
	if err != nil {
		t.Fatalf("Search() error = %v", err)
	}
	if len(got.Items) != 1 || got.Items[0].URI != "at://did:plc:repo/org.tangled.repo.manifest/self" || got.Items[0].Stars != 73 {
		t.Fatalf("Search() = %+v", got)
	}
}

func TestSearchRejectsEmptyQuery(t *testing.T) {
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	if _, err := service.SearchRepos(context.Background(), "", 10); err == nil {
		t.Fatal("SearchRepos() accepted an empty query")
	}
}

func TestRepositoryLegacyKnotDiscoveryPreservesEndpointChecks(t *testing.T) {
	for _, test := range []struct {
		name       string
		pds        string
		git        *identity.ServiceEndpoint
		wantGitURL string
	}{
		{name: "legacy", pds: "https://knot.example", wantGitURL: "https://knot.example/did:plc:repo"},
		{name: "legacy port", pds: "https://knot.example:8443", wantGitURL: "https://knot.example:8443/did:plc:repo"},
		{name: "modern", pds: "https://knot.example", git: &identity.ServiceEndpoint{Type: "TangledKnot", URL: "https://knot.example/repo/tag"}, wantGitURL: "https://knot.example/repo/tag"},
		{name: "mismatched host", pds: "https://knot.example", git: &identity.ServiceEndpoint{Type: "TangledKnot", URL: "https://other.example/repo/tag"}},
		{name: "mismatched port", pds: "https://knot.example:8443", git: &identity.ServiceEndpoint{Type: "TangledKnot", URL: "https://knot.example/repo/tag"}},
		{name: "wrong type", pds: "https://knot.example", git: &identity.ServiceEndpoint{Type: "Other", URL: "https://knot.example"}},
		{name: "empty endpoint", pds: "https://knot.example", git: &identity.ServiceEndpoint{Type: "TangledKnot"}},
		{name: "legacy insecure endpoint", pds: "http://knot.example"},
		{name: "legacy mismatched bobbin", pds: "https://other.example"},
	} {
		t.Run(test.name, func(t *testing.T) {
			service, _, _ := migrationService(t)
			ident := repositoryIdentity("did:plc:repo", "owner.test", test.pds)
			delete(ident.Services, "tangled_knot")
			if test.git != nil {
				ident.Services["tangled_knot"] = *test.git
			}
			service.Resolver = testResolver{identity: ident}
			_, repo, err := service.ResolveRepoDID(context.Background(), "did:plc:repo", "")
			if test.wantGitURL == "" {
				if err == nil {
					t.Fatalf("accepted invalid identity: %+v", repo)
				}
			} else if err != nil || repo.GitURL != test.wantGitURL {
				t.Fatalf("repo=%+v err=%v", repo, err)
			}
		})
	}
}
