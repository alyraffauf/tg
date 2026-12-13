package app

import (
	"context"
	"net/http"
	"reflect"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/tangled"
)

func TestParseTargetAcceptsBareRepositoryDID(t *testing.T) {
	target, err := ParseTarget("did:plc:repo123")
	if err != nil {
		t.Fatalf("ParseTarget() error = %v", err)
	}
	if target.RepoDID != "did:plc:repo123" || target.Handle != "" || target.Repo != "" {
		t.Fatalf("target = %+v", target)
	}
	if target.String() != "did:plc:repo123" {
		t.Fatalf("String() = %q", target.String())
	}
}

func TestViewRepoExposesMetadataAndSource(t *testing.T) {
	service, _, _ := migrationService(t)
	view := service.appview.(testAppview)
	view.repo = &tangled.Repo{
		URI:      "at://did:plc:repo/org.tangled.repo.manifest/self",
		OwnerDID: "did:plc:owner",
		Value: tangled.RepoMetadata{
			Name:        optionalString("tg"),
			Knot:        "knot.example",
			RepoDid:     optionalString("did:plc:repo"),
			Description: optionalString("CLI"),
			Website:     optionalString("https://tg.example"),
			Spindle:     optionalString("did:web:spindle.example"),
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
	service.appview = view

	item, err := service.ViewRepo(context.Background(), Target{RepoDID: "did:plc:repo"})
	if err != nil {
		t.Fatalf("ViewRepo() error = %v", err)
	}
	if item.Website != "https://tg.example" || item.Spindle != "did:web:spindle.example" || item.ContributionPolicy != "members" {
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
	view := service.appview.(testAppview)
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
	service.appview = view

	result, err := service.ListCollaborators(context.Background(), Target{RepoDID: "did:plc:repo"})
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
		service.sessions = customDIDSessions{err: ErrNotAuthenticated}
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
		service.sessions = customDIDSessions{did: "did:plc:owner"}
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
		service.sessions = customDIDSessions{did: "did:plc:collab"}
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
			service.sessions = customDIDSessions{did: "did:plc:reader"}
			origin.recordErr = notFoundErr
			view := service.appview.(testAppview)
			repoCopy := *view.repo
			repoCopy.Manifest.ContributionPolicy = tc.policy
			view.repo = &repoCopy
			service.appview = view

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

	result, err := service.CreateRepo(context.Background(), CreateRepoInput{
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

	if _, err := service.CreateRepo(context.Background(), CreateRepoInput{
		Name:          "demo2",
		KnotHost:      "knot.example",
		DefaultBranch: "main",
		PushPath:      ".",
	}); err == nil {
		t.Fatal("CreateRepo() accepted both PushPath and DefaultBranch")
	}
}

func TestRepoSourceFromManifestStripsCredentials(t *testing.T) {
	got := repoSourceFromManifest(&tangled.ManifestSource{
		Type: "org.tangled.repo.defs#sourceExternal",
		URI:  "https://" + "upload-tok:pw" + "@knot.example/did:plc:repo.git",
	})
	if got == nil || got.Kind != "external" || got.URL != "https://knot.example/did:plc:repo.git" {
		t.Fatalf("source = %+v", got)
	}
	gotUserOnly := repoSourceFromManifest(&tangled.ManifestSource{
		Type: "org.tangled.repo.defs#sourceExternal",
		URI:  "https://" + "upload-tok" + "@knot.example/did:plc:repo.git",
	})
	if gotUserOnly == nil || gotUserOnly.URL != "https://knot.example/did:plc:repo.git" {
		t.Fatalf("user-only source = %+v", gotUserOnly)
	}
}
