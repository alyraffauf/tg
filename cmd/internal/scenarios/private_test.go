package scenarios

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/zalando/go-keyring"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/gitutil"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

func privateTestRepo() *tangled.Repo {
	repo := &tangled.Repo{
		URI:      "at://did:plc:repo/org.tangled.repo.manifest/self",
		OwnerDID: "did:plc:owner",
		Manifest: tangled.Manifest{
			Type:       tangled.RepoCollection,
			Visibility: "private",
			CreatedAt:  "2026-12-03T00:00:00Z",
		},
		Value: tangled.RepoMetadata{
			Name:      backend.OptionalString("secret"),
			Knot:      "knot.example",
			RepoDid:   backend.OptionalString("did:plc:repo"),
			CreatedAt: "2026-12-03T00:00:00Z",
		},
	}
	repo.Manifest.Declaration.Owner = "did:plc:owner"
	repo.Manifest.Declaration.Name = "secret"
	return repo
}

func TestCreatePrivateRepoRejectsUnsupportedKnot(t *testing.T) {
	pds := &testPDS{getErr: &atclient.APIError{StatusCode: 400, Name: "RecordNotFound"}}
	knotClient := &testKnot{capabilities: []string{knot.CapabilitySocialWrites}}
	service := testService(pds, &testGit{}, knotClient)

	_, err := service.CreateRepo(context.Background(), app.CreateRepoInput{
		Name:     "secret",
		KnotHost: "knot.old.example",
		Private:  true,
	})
	if err == nil || !strings.Contains(err.Error(), "does not support private repositories") {
		t.Fatalf("CreateRepo() error = %v, want private repo capability error", err)
	}
	if knotClient.createCalls != 0 {
		t.Fatalf("CreateRepo called knot %d times on unsupported knot", knotClient.createCalls)
	}
}

func TestCreatePrivateRepoDeclaresInPocketRefreshesLeaseAndClonesDirectly(t *testing.T) {
	pds := &testPDS{getErr: &atclient.APIError{StatusCode: 400, Name: "RecordNotFound"}}
	git := &testGit{}
	knotClient := &testKnot{capabilities: []string{knot.CapabilitySocialWrites, knot.CapabilityPrivateRepos}}
	pocket := map[string]json.RawMessage{}
	service := testService(pds, git, knotClient)
	service.Appview = testAppview{repo: privateTestRepo(), pocket: pocket}

	result, err := service.CreateRepo(context.Background(), app.CreateRepoInput{
		Name:          "secret",
		KnotHost:      "knot.priv.example",
		Private:       true,
		Clone:         true,
		CloneProtocol: "https",
	})
	if err != nil {
		t.Fatalf("CreateRepo() error = %v", err)
	}
	if !result.Private || !result.Declared || !knotClient.createInput.Private {
		t.Fatalf("result=%+v createInput=%+v", result, knotClient.createInput)
	}
	if len(pds.puts) != 0 {
		t.Fatalf("private repo wrote %d public PDS records: %+v", len(pds.puts), pds.puts)
	}
	if _, ok := pocket[tangled.DeclarationCollection+"/secret"]; !ok {
		t.Fatalf("pocket missing private declaration: %+v", pocket)
	}
	if knotClient.refreshLeaseCalls != 1 || knotClient.refreshLeaseRepos[0] != "did:plc:repo" {
		t.Fatalf("RefreshLease calls = %d repos = %v", knotClient.refreshLeaseCalls, knotClient.refreshLeaseRepos)
	}
	if len(git.clones) != 1 || git.clones[0].KnotHost != "knot.priv.example" || git.clones[0].AuthToken == "" {
		t.Fatalf("clone params = %+v", git.clones)
	}
}

func TestCreatePrivateRepoRollsBackKnotWithoutDeletingPocketOnRejection(t *testing.T) {
	pds := &testPDS{getErr: &atclient.APIError{StatusCode: 400, Name: "RecordNotFound"}}
	knotClient := &testKnot{capabilities: []string{knot.CapabilitySocialWrites, knot.CapabilityPrivateRepos}}
	var pocketDeletes []string
	service := testService(pds, &testGit{}, knotClient)
	service.Appview = testAppview{
		pocket:       map[string]json.RawMessage{},
		pocketPutErr: &atclient.APIError{StatusCode: 400, Name: "InvalidRequest", Message: "rejected"},
		pocketDeleteHook: func(collection, rkey string) {
			pocketDeletes = append(pocketDeletes, collection+"/"+rkey)
		},
	}

	_, err := service.CreateRepo(context.Background(), app.CreateRepoInput{
		Name:     "secret",
		KnotHost: "knot.priv.example",
		Private:  true,
	})
	if err == nil || !strings.Contains(err.Error(), "deleted") {
		t.Fatalf("CreateRepo() error = %v, want rollback error", err)
	}
	if knotClient.deleteCalls != 1 || knotClient.deleteInput.Repo != "did:plc:repo" {
		t.Fatalf("knot rollback delete calls = %d input = %+v", knotClient.deleteCalls, knotClient.deleteInput)
	}
	if !slices.Contains(pds.serviceAuthAudiences, "did:plc:repo") {
		t.Fatalf("expected repo-addressed rollback delete auth, got %v", pds.serviceAuthAudiences)
	}
	if len(pocketDeletes) != 0 {
		t.Fatalf("rejected put must not delete Pocket key, got deletes = %v", pocketDeletes)
	}
}

func TestDeletePrivateRepoDeletesKnotThenPocketNeverPDS(t *testing.T) {
	pds := &testPDS{}
	knotClient := &testKnot{}
	pocket := map[string]json.RawMessage{
		tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-12-03T00:00:00Z"}`),
	}
	var order []string
	service := testService(pds, &testGit{}, knotClient)
	service.Appview = testAppview{
		repo:   privateTestRepo(),
		pocket: pocket,
		pocketDeleteHook: func(collection, rkey string) {
			order = append(order, "pocket:"+collection+"/"+rkey)
		},
	}

	deleted, err := service.DeleteRepo(context.Background(), backend.Target{Handle: "owner.test", Repo: "secret"})
	if err != nil {
		t.Fatalf("DeleteRepo() error = %v", err)
	}
	if deleted.URI != "at://did:plc:repo/org.tangled.repo.manifest/self" {
		t.Fatalf("uri = %q", deleted.URI)
	}
	if knotClient.deleteCalls != 1 || knotClient.deleteInput.Repo != "did:plc:repo" {
		t.Fatalf("knot delete calls = %d input = %+v", knotClient.deleteCalls, knotClient.deleteInput)
	}
	if len(pds.deletes) != 0 {
		t.Fatalf("DeleteRepo touched public PDS: %+v", pds.deletes)
	}
	if !slices.Equal(order, []string{"pocket:" + tangled.DeclarationCollection + "/secret"}) {
		t.Fatalf("pocket delete order = %v", order)
	}
	if !slices.Contains(pds.serviceAuthAudiences, "did:plc:repo") {
		t.Fatalf("expected repo-addressed delete service auth, got %v", pds.serviceAuthAudiences)
	}
}

func TestEditRepoPublishPrivateAndRejectPublicToPrivate(t *testing.T) {
	t.Run("reject making public repo private", func(t *testing.T) {
		service := testService(&testPDS{}, &testGit{}, &testKnot{})
		vis := "private"
		_, err := service.EditRepo(context.Background(), backend.Target{Handle: "owner.test", Repo: "example"}, app.EditRepoInput{Visibility: &vis})
		if err == nil || !strings.Contains(err.Error(), "cannot make a public repository private") {
			t.Fatalf("EditRepo() error = %v, want rejection", err)
		}
	})

	t.Run("publish private repo migrates declaration from pocket to PDS", func(t *testing.T) {
		pds := &testPDS{getErr: &atclient.APIError{StatusCode: 400, Name: "RecordNotFound"}}
		knotClient := &testKnot{
			records: map[string]*atproto.GetRecordOutput{
				tangled.RepoCollection + "/self": {
					URI: "at://did:plc:repo/org.tangled.repo.manifest/self",
					CID: cidPointer(),
					Value: map[string]any{
						"$type":       tangled.RepoCollection,
						"declaration": map[string]any{"owner": "did:plc:owner", "name": "secret"},
						"visibility":  "private",
						"createdAt":   "2026-12-03T00:00:00Z",
					},
				},
			},
		}
		pocket := map[string]json.RawMessage{
			tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-12-03T00:00:00Z"}`),
		}
		var pocketDeleted bool
		service := testService(pds, &testGit{}, knotClient)
		service.Appview = testAppview{
			repo:   privateTestRepo(),
			pocket: pocket,
			pocketDeleteHook: func(collection, rkey string) {
				if collection == tangled.DeclarationCollection && rkey == "secret" {
					pocketDeleted = true
				}
			},
		}

		vis := "public"
		if _, err := service.EditRepo(context.Background(), backend.Target{Handle: "owner.test", Repo: "secret"}, app.EditRepoInput{Visibility: &vis}); err != nil {
			t.Fatalf("EditRepo(publish) error = %v", err)
		}
		if len(knotClient.procedureInputs) == 0 {
			t.Fatalf("expected manifest putRecord call")
		}
		record, _ := knotClient.procedureInputs[0]["record"].(map[string]any)
		if record["visibility"] != "public" || record["contributionPolicy"] != "anyone" {
			t.Fatalf("published manifest = %+v", record)
		}
		if len(pds.puts) != 1 || pds.puts[0].Collection != tangled.DeclarationCollection || pds.puts[0].Rkey != "secret" {
			t.Fatalf("expected public PDS declaration, got %+v", pds.puts)
		}
		if !pocketDeleted {
			t.Fatalf("expected Pocket declaration cleanup after publishing")
		}
	})

	t.Run("setting spindle on private repo declares repo on spindle", func(t *testing.T) {
		pds := &testPDS{}
		knotClient := &testKnot{
			records: map[string]*atproto.GetRecordOutput{
				tangled.RepoCollection + "/self": {
					URI: "at://did:plc:repo/org.tangled.repo.manifest/self",
					CID: cidPointer(),
					Value: map[string]any{
						"$type":       tangled.RepoCollection,
						"declaration": map[string]any{"owner": "did:plc:owner", "name": "secret"},
						"visibility":  "private",
						"createdAt":   "2026-12-03T00:00:00Z",
					},
				},
			},
		}
		spindleClient := &testPipelineClient{}
		pocket := map[string]json.RawMessage{
			tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-12-03T00:00:00Z"}`),
		}
		service := testService(pds, &testGit{}, knotClient)
		service.Resolver = testResolver{identities: map[string]*identity.Identity{
			"did:web:spindle.example": {
				DID: syntax.DID("did:web:spindle.example"),
				Services: map[string]identity.ServiceEndpoint{
					"tangled_spindle": {Type: "TangledSpindle", URL: "https://spindle.example"},
				},
			},
		}}
		service.Appview = testAppview{repo: privateTestRepo(), pocket: pocket}
		service.Spindle = testSpindleFactory{client: spindleClient}

		sp := "spindle.example"
		if _, err := service.EditRepo(context.Background(), backend.Target{Handle: "owner.test", Repo: "secret"}, app.EditRepoInput{Spindle: &sp}); err != nil {
			t.Fatalf("EditRepo(spindle) error = %v", err)
		}
		if !slices.Equal(spindleClient.declaredRepos, []string{"did:plc:repo"}) {
			t.Fatalf("DeclareRepo calls = %v, want [did:plc:repo]", spindleClient.declaredRepos)
		}
	})
}

func TestForkPrivateRepoCrossKnotMintsUploadPackLink(t *testing.T) {
	pds := &testPDS{getErr: &atclient.APIError{StatusCode: 400, Name: "RecordNotFound"}}
	knotClient := &testKnot{
		capabilities: []string{knot.CapabilitySocialWrites, knot.CapabilityPrivateRepos, knot.CapabilityLink},
		mintLinkURL:  "https://token@knot.priv.example/did:plc:repo",
	}
	pocket := map[string]json.RawMessage{
		tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-12-03T00:00:00Z"}`),
	}
	service := testService(pds, &testGit{}, knotClient)
	service.Appview = testAppview{repo: privateTestRepo(), pocket: pocket}

	result, err := service.ForkRepoWithOptions(context.Background(), app.ForkRepoInput{
		Source:   backend.Target{Handle: "owner.test", Repo: "secret"},
		Name:     "secret-fork",
		KnotHost: "knot.other.example",
	})
	if err != nil {
		t.Fatalf("ForkRepoWithOptions() error = %v", err)
	}
	if !result.Private || !knotClient.createInput.Private {
		t.Fatalf("fork of private source was not private: result=%+v input=%+v", result, knotClient.createInput)
	}
	if knotClient.mintLinkCalls != 1 {
		t.Fatalf("MintLink calls = %d, want 1", knotClient.mintLinkCalls)
	}
	if knotClient.createInput.ExternalSource != "https://token@knot.priv.example/did:plc:repo" || knotClient.createInput.Source != "" {
		t.Fatalf("cross-knot fork source = %+v", knotClient.createInput)
	}
}

func TestClonePrivateRepoUsesKnotHostAndUploadPackToken(t *testing.T) {
	pds := &testPDS{}
	git := &testGit{}
	pocket := map[string]json.RawMessage{
		tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-12-03T00:00:00Z"}`),
	}
	service := testService(pds, git, &testKnot{})
	service.Appview = testAppview{repo: privateTestRepo(), pocket: pocket}

	_, err := service.CloneRepo(context.Background(), app.CloneRepoInput{
		Handle:   "owner.test",
		Repo:     "secret",
		Protocol: "https",
	})
	if err != nil {
		t.Fatalf("CloneRepo() error = %v", err)
	}
	if len(git.clones) != 1 || git.clones[0].KnotHost != "knot.example" || git.clones[0].AuthToken != "token" {
		t.Fatalf("clone params = %+v", git.clones)
	}
	if !slices.Contains(pds.serviceAuthLexiconMethods, "org.tangled.git.uploadPack") {
		t.Fatalf("expected uploadPack service auth, got %v", pds.serviceAuthLexiconMethods)
	}
}

func TestPrivateAttestationWritesAndRetriesInPocketNeverPDS(t *testing.T) {
	pds := &testPDS{}
	knotClient := &testKnot{}
	pocket := map[string]json.RawMessage{
		tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-12-03T00:00:00Z"}`),
	}
	service := testService(pds, &testGit{}, knotClient)
	service.AttestationDirectory = t.TempDir()
	service.Appview = testAppview{
		repo:         privateTestRepo(),
		pocket:       pocket,
		pocketPutErr: errors.New("pocket temporarily unavailable"),
	}

	// Private issue create: attestation fails to write to Pocket and gets queued.
	result, err := service.CreateIssue(context.Background(), backend.Target{Handle: "owner.test", Repo: "secret"}, "Private bug", "Body")
	if err != nil {
		t.Fatalf("CreateIssue() error = %v", err)
	}
	if len(result.Warnings) == 0 {
		t.Fatalf("expected warning when Pocket attestation failed")
	}
	if len(pds.puts) != 0 {
		t.Fatalf("private attestation leaked to public PDS: %+v", pds.puts)
	}

	// Retry when Pocket recovers: writes to Pocket, never public PDS.
	service.Appview = testAppview{repo: privateTestRepo(), pocket: pocket}
	retryResult, err := service.RetryPendingAttestations(context.Background())
	if err != nil || len(retryResult.Warnings) != 0 || retryResult.Retried != 1 || retryResult.Pending != 0 {
		t.Fatalf("RetryPendingAttestations() = %+v, %v", retryResult, err)
	}
	if len(pds.puts) != 0 {
		t.Fatalf("retried private attestation leaked to public PDS: %+v", pds.puts)
	}
	foundAttestation := false
	for k := range pocket {
		if strings.HasPrefix(k, tangled.AttestationCollection+"/") {
			foundAttestation = true
		}
	}
	if !foundAttestation {
		t.Fatalf("expected private attestation in Pocket, got keys: %+v", pocket)
	}
}

func TestCollaboratorPrivateRepoClaimVerifiedViaKnotManifest(t *testing.T) {
	pds := &testPDS{}
	knotClient := &testKnot{
		records: map[string]*atproto.GetRecordOutput{
			tangled.RepoCollection + "/self": {
				URI: "at://did:plc:repo/org.tangled.repo.manifest/self",
				CID: cidPointer(),
				Value: map[string]any{
					"$type":       tangled.RepoCollection,
					"declaration": map[string]any{"owner": "did:plc:alice", "name": "secret"},
					"visibility":  "private",
					"createdAt":   "2026-12-03T00:00:00Z",
				},
			},
		},
	}
	repo := privateTestRepo()
	repo.OwnerDID = "did:plc:alice"
	repo.Manifest.Declaration.Owner = "did:plc:alice"
	service := testService(pds, &testGit{}, knotClient)
	service.Appview = testAppview{repo: repo}

	// Current user is did:plc:owner (collaborator, not owner did:plc:alice).
	if err := service.VerifyRepositoryClaim(context.Background(), repo); err != nil {
		t.Fatalf("verifyRepositoryClaim(collaborator) error = %v", err)
	}
	if !slices.Contains(pds.serviceAuthAudiences, "did:plc:repo") || !slices.Contains(pds.serviceAuthLexiconMethods, "com.atproto.repo.getRecord") {
		t.Fatalf("expected repo-addressed getRecord auth, got aud=%v lxm=%v", pds.serviceAuthAudiences, pds.serviceAuthLexiconMethods)
	}
}

func TestPrivateSpindleReadMintsKnotRepoToken(t *testing.T) {
	pds := &testPDS{}
	knotClient := &testKnot{capabilities: []string{knot.CapabilitySocialWrites, knot.CapabilityPrivateRepos, knot.CapabilityRepoTokenMint}}
	spindleClient := &testPipelineClient{pipeline: &spindle.Pipeline{ID: "pipe-1", Repo: "did:plc:repo"}}
	repo := privateTestRepo()
	repo.Value.Spindle = backend.OptionalString("spindle.example")
	pocket := map[string]json.RawMessage{
		tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-12-03T00:00:00Z"}`),
	}
	service := testService(pds, &testGit{}, knotClient)
	service.Appview = testAppview{repo: repo, pocket: pocket}
	service.Spindle = testSpindleFactory{client: spindleClient}

	found, err := service.ViewPipeline(context.Background(), backend.Target{Handle: "owner.test", Repo: "secret"}, "pipe-1")
	if err != nil || found.ID != "pipe-1" {
		t.Fatalf("ViewPipeline() = %+v, %v", found, err)
	}
	if len(knotClient.procedureMethods) == 0 || knotClient.procedureMethods[0] != "org.tangled.repo.mintToken" {
		t.Fatalf("expected knot repo token mint, got procedures %v", knotClient.procedureMethods)
	}
	if knotClient.procedureInputs[0]["lxm"] != "org.tangled.ci.getPipeline" {
		t.Fatalf("mintToken input = %+v", knotClient.procedureInputs[0])
	}
}

func TestPrivateRetryPipelineFailedMintsReadAndRetryTokens(t *testing.T) {
	pds := &testPDS{}
	knotClient := &testKnot{capabilities: []string{knot.CapabilitySocialWrites, knot.CapabilityPrivateRepos, knot.CapabilityRepoTokenMint}}
	spindleClient := &testPipelineClient{
		pipeline: &spindle.Pipeline{
			ID:   "pipe-1",
			Repo: "did:plc:repo",
			Workflows: []spindle.Workflow{
				{ID: "ci.yml", Status: "failed"},
				{ID: "ok.yml", Status: "success"},
			},
		},
		retryOutput: &spindle.RetryPipelineOutput{Pipeline: "pipe-2"},
	}
	repo := privateTestRepo()
	repo.Value.Spindle = backend.OptionalString("spindle.example")
	pocket := map[string]json.RawMessage{
		tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-12-03T00:00:00Z"}`),
	}
	service := testService(pds, &testGit{}, knotClient)
	service.Appview = testAppview{repo: repo, pocket: pocket}
	service.Spindle = testSpindleFactory{client: spindleClient}

	result, err := service.RetryPipeline(context.Background(), backend.Target{Handle: "owner.test", Repo: "secret"}, "pipe-1", nil, backend.PipelineRetryOptions{Failed: true})
	if err != nil {
		t.Fatalf("RetryPipeline(--failed) error = %v", err)
	}
	if result.Pipeline != "pipe-2" || !slices.Equal(result.Workflows, []string{"ci.yml"}) {
		t.Fatalf("result = %+v", result)
	}
	var minted []string
	for _, input := range knotClient.procedureInputs {
		if lxm, ok := input["lxm"].(string); ok {
			minted = append(minted, lxm)
		}
	}
	wantMinted := []string{"org.tangled.ci.getPipeline", "org.tangled.ci.retryPipeline"}
	if !slices.Equal(minted, wantMinted) {
		t.Fatalf("minted tokens = %v, want %v", minted, wantMinted)
	}
}

func TestPrivateRetryPipelineFailedRejectsUnverifiedClaimBeforeMintingTokens(t *testing.T) {
	pds := &testPDS{}
	knotClient := &testKnot{capabilities: []string{knot.CapabilitySocialWrites, knot.CapabilityPrivateRepos, knot.CapabilityRepoTokenMint}}
	spindleClient := &testPipelineClient{
		pipeline: &spindle.Pipeline{
			ID:        "pipe-1",
			Repo:      "did:plc:repo",
			Workflows: []spindle.Workflow{{ID: "ci.yml", Status: "failed"}},
		},
		retryOutput: &spindle.RetryPipelineOutput{Pipeline: "pipe-2"},
	}
	repo := privateTestRepo()
	repo.Value.Spindle = backend.OptionalString("spindle.example")
	pocket := map[string]json.RawMessage{
		tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:different","createdAt":"2026-12-03T00:00:00Z"}`),
	}
	service := testService(pds, &testGit{}, knotClient)
	service.Appview = testAppview{repo: repo, pocket: pocket}
	service.Spindle = testSpindleFactory{client: spindleClient}

	_, err := service.RetryPipeline(context.Background(), backend.Target{Handle: "owner.test", Repo: "secret"}, "pipe-1", nil, backend.PipelineRetryOptions{Failed: true})
	if err == nil || !strings.Contains(err.Error(), "does not point back to repository DID") {
		t.Fatalf("RetryPipeline(--failed) error = %v, want declaration mismatch", err)
	}
	if len(knotClient.procedureMethods) != 0 || spindleClient.pipelineID != "" || spindleClient.retryCalls != 0 {
		t.Fatalf("unverified private retry minted tokens=%v getPipeline=%q retryCalls=%d", knotClient.procedureMethods, spindleClient.pipelineID, spindleClient.retryCalls)
	}
}

func TestGitCredentialResolvesPrivateRepoByPath(t *testing.T) {
	pds := &testPDS{}
	git := &testGit{detectErr: errors.New("not a git repository")}
	pocket := map[string]json.RawMessage{
		tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-12-03T00:00:00Z"}`),
	}
	service := testService(pds, git, &testKnot{})
	service.Appview = testAppview{repo: privateTestRepo(), pocket: pocket}

	cred, err := service.GitCredential(context.Background(), "knot.example", "did:plc:repo.git")
	if err != nil {
		t.Fatalf("GitCredential() error = %v", err)
	}
	if !cred.MatchesRequestedHost || cred.Handle != "owner.test" || cred.Token != "token" {
		t.Fatalf("GitCredential() = %+v", cred)
	}
	if !slices.Contains(pds.serviceAuthAudiences, "did:web:knot.example") || !slices.Contains(pds.serviceAuthLexiconMethods, "org.tangled.git.receivePack") {
		t.Fatalf("expected knot receivePack auth, got aud=%v lxm=%v", pds.serviceAuthAudiences, pds.serviceAuthLexiconMethods)
	}

	// Ensure CWD detection fallback also works when path is empty.
	git.detectErr = nil
	git.repoCandidates = []gitutil.RepoContext{{RepoDID: "did:plc:repo", KnotHost: "knot.example"}}
	cred, err = service.GitCredential(context.Background(), "knot.example", "")
	if err != nil || !cred.MatchesRequestedHost || cred.Token != "token" {
		t.Fatalf("GitCredential(cwd) = %+v, %v", cred, err)
	}
}

func TestClonePrivateRepoRejectsMismatchedKnotOverride(t *testing.T) {
	pds := &testPDS{}
	git := &testGit{}
	pocket := map[string]json.RawMessage{
		tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-12-03T00:00:00Z"}`),
	}
	service := testService(pds, git, &testKnot{})
	service.Appview = testAppview{repo: privateTestRepo(), pocket: pocket}

	_, err := service.CloneRepo(context.Background(), app.CloneRepoInput{
		Handle:   "owner.test",
		Repo:     "secret",
		KnotHost: "evil.example",
		Protocol: "https",
	})
	if err == nil || !strings.Contains(err.Error(), "does not match repository's verified Knot") {
		t.Fatalf("CloneRepo() error = %v, want verified Knot mismatch", err)
	}
	if len(git.clones) != 0 || pds.serviceAuthCalls != 0 {
		t.Fatalf("mismatched Knot override ran clone=%d auth=%d", len(git.clones), pds.serviceAuthCalls)
	}
}

func TestPublishPrivateRepoResumesAfterManifestAlreadyPublic(t *testing.T) {
	pds := &testPDS{getErr: &atclient.APIError{StatusCode: 400, Name: "RecordNotFound"}}
	knotClient := &testKnot{}
	pocket := map[string]json.RawMessage{
		tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-12-03T00:00:00Z"}`),
	}
	alreadyPublic := privateTestRepo()
	alreadyPublic.Manifest.Visibility = "public"
	var pocketDeleted bool
	service := testService(pds, &testGit{}, knotClient)
	service.Appview = testAppview{
		repo:   alreadyPublic,
		pocket: pocket,
		pocketDeleteHook: func(collection, rkey string) {
			if collection == tangled.DeclarationCollection && rkey == "secret" {
				pocketDeleted = true
			}
		},
	}

	vis := "public"
	if _, err := service.EditRepo(context.Background(), backend.Target{Handle: "owner.test", Repo: "secret"}, app.EditRepoInput{Visibility: &vis}); err != nil {
		t.Fatalf("resumed EditRepo(publish) error = %v", err)
	}
	if len(knotClient.procedureInputs) != 0 {
		t.Fatalf("unexpected manifest rewrite on already-public repo: %+v", knotClient.procedureInputs)
	}
	if len(pds.puts) != 1 || pds.puts[0].Collection != tangled.DeclarationCollection || pds.puts[0].Rkey != "secret" {
		t.Fatalf("expected public PDS declaration creation, got %+v", pds.puts)
	}
	if !pocketDeleted {
		t.Fatalf("expected Pocket declaration cleanup on resumed publish")
	}
}

func TestDeletePrivateRepoRecoversDanglingPocketDeclaration(t *testing.T) {
	pds := &testPDS{}
	knotClient := &testKnot{deleteErr: &atclient.APIError{StatusCode: 404, Name: "NotFound"}}
	pocket := map[string]json.RawMessage{
		tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-12-03T00:00:00Z"}`),
	}
	var pocketDeleted bool
	service := testService(pds, &testGit{}, knotClient)
	service.Appview = testAppview{
		repoErr: &atclient.APIError{StatusCode: 404, Name: "NotFound"},
		pocket:  pocket,
		pocketDeleteHook: func(collection, rkey string) {
			if collection == tangled.DeclarationCollection && rkey == "secret" {
				pocketDeleted = true
			}
		},
	}

	deleted, err := service.DeleteRepo(context.Background(), backend.Target{Handle: "owner.test", Repo: "secret"})
	if err != nil {
		t.Fatalf("DeleteRepo(recovery) error = %v", err)
	}
	if deleted.URI != "at://did:plc:repo/org.tangled.repo.manifest/self" || !pocketDeleted {
		t.Fatalf("deleted=%+v pocketDeleted=%v", deleted, pocketDeleted)
	}
}

type peekingTestSessions struct {
	testSessions

	peekDID string
}

func (s *peekingTestSessions) CurrentDID(context.Context) (string, error) {
	if s.peekDID == "" {
		return "", backend.ErrNotAuthenticated
	}
	return s.peekDID, nil
}

func (s *peekingTestSessions) AuthenticatedPDS(context.Context) (backend.PDSClient, string, error) {
	if s.peekDID == "" {
		return nil, "", backend.ErrNotAuthenticated
	}
	return s.pds, s.peekDID, nil
}

func (s *peekingTestSessions) PeekViewerAuthReady(context.Context) (string, error) {
	return s.peekDID, nil
}

func TestViewerTokenCacheIsolatesAccountsAndValidatesExpiry(t *testing.T) {
	pds := &testPDS{}
	sessions := &peekingTestSessions{pds: pds, peekDID: "did:plc:alice"}
	service := testService(pds, &testGit{}, &testKnot{})
	service.AppviewHost = "https://api.tangled.org"
	service.Sessions = sessions

	// Missing/malformed/expired timestamps are rejected and never cached.
	for _, badExpiry := range []string{"", "not-a-time", "2020-01-01T00:00:00Z"} {
		service.Appview = testAppview{viewerToken: &tangled.ViewerToken{Token: "bad-tok", ExpiresAt: badExpiry}}
		tok, err := service.ViewerToken(context.Background())
		if err != nil || tok != "" {
			t.Fatalf("viewerToken(expiry=%q) = %q, %v; want empty", badExpiry, tok, err)
		}
	}

	// Valid token is cached for active DID, then ignored when account changes or logs out.
	service.Appview = testAppview{viewerToken: &tangled.ViewerToken{Token: "alice-tok", ExpiresAt: "2099-01-01T00:00:00Z"}}
	tok, err := service.ViewerToken(context.Background())
	if err != nil || tok != "alice-tok" {
		t.Fatalf("viewerToken(alice) = %q, %v", tok, err)
	}
	sessions.peekDID = ""
	if tok, err := service.ViewerToken(context.Background()); err != nil || tok != "" {
		t.Fatalf("viewerToken(logged out) = %q, %v; want empty", tok, err)
	}
	sessions.peekDID = "did:plc:bob"
	service.Appview = testAppview{viewerToken: &tangled.ViewerToken{Token: "bob-tok", ExpiresAt: "2099-01-01T00:00:00Z"}}
	if tok, err := service.ViewerToken(context.Background()); err != nil || tok != "bob-tok" {
		t.Fatalf("viewerToken(bob) = %q, %v; want bob-tok", tok, err)
	}
}

func TestViewerTokenUsesIssuedAtLifetimeUnderClockSkew(t *testing.T) {
	now := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)
	pds := &testPDS{}
	sessions := &peekingTestSessions{pds: pds, peekDID: "did:plc:alice"}
	service := testService(pds, &testGit{}, &testKnot{})
	service.AppviewHost = "https://api.tangled.org"
	service.Sessions = sessions
	service.WatchNow = func() time.Time { return now }

	// Server clock is 2 hours behind local clock, issuing a 1-hour token whose
	// expiresAt looks expired on the local wall clock.
	//nolint:gosec // synthetic test viewer token literal.
	service.Appview = testAppview{viewerToken: &tangled.ViewerToken{
		Token:     "skew-behind-tok",
		IssuedAt:  now.Add(-2 * time.Hour).Format(time.RFC3339),
		ExpiresAt: now.Add(-1 * time.Hour).Format(time.RFC3339),
	}}
	tok, err := service.ViewerToken(context.Background())
	if err != nil || tok != "skew-behind-tok" {
		t.Fatalf("viewerToken(server behind) = %q, %v; want skew-behind-tok", tok, err)
	}

	// Token stays cached for 58 minutes, then refreshes once within 1 minute of expiry.
	now = now.Add(58 * time.Minute)
	service.Appview = testAppview{viewerToken: &tangled.ViewerToken{
		Token:     "refreshed-tok",
		IssuedAt:  now.Add(2 * time.Hour).Format(time.RFC3339),
		ExpiresAt: now.Add(3 * time.Hour).Format(time.RFC3339),
	}}
	if tok, err := service.ViewerToken(context.Background()); err != nil || tok != "skew-behind-tok" {
		t.Fatalf("viewerToken(cached) = %q, %v; want skew-behind-tok", tok, err)
	}
	now = now.Add(2 * time.Minute)
	if tok, err := service.ViewerToken(context.Background()); err != nil || tok != "refreshed-tok" {
		t.Fatalf("viewerToken(after expiry) = %q, %v; want refreshed-tok", tok, err)
	}

	// Malformed issuedAt or non-positive lifetime is rejected.
	service.ClearViewerTokenCache()
	for _, tc := range []tangled.ViewerToken{
		{Token: "bad", IssuedAt: "not-a-time", ExpiresAt: now.Add(time.Hour).Format(time.RFC3339)},
		{Token: "bad", IssuedAt: now.Format(time.RFC3339), ExpiresAt: now.Format(time.RFC3339)},
	} {
		service.Appview = testAppview{viewerToken: &tc}
		if tok, err := service.ViewerToken(context.Background()); err != nil || tok != "" {
			t.Fatalf("viewerToken(%+v) = %q, %v; want empty", tc, tok, err)
		}
	}
}

func TestWriteTokenAudienceFollowsRepoWriteTokensCapability(t *testing.T) {
	for _, tc := range []struct {
		name         string
		capabilities []string
		wantAudience string
	}{
		{
			name:         "legacy knot uses service DID",
			capabilities: []string{knot.CapabilitySocialWrites},
			wantAudience: "did:web:knot.example",
		},
		{
			name:         "capable knot uses repo DID",
			capabilities: []string{knot.CapabilitySocialWrites, knot.CapabilityRepoWriteTokens},
			wantAudience: "did:plc:repo",
		},
	} {
		t.Run("merge/"+tc.name, func(t *testing.T) {
			service, pds, origin := migrationService(t)
			origin.capabilities = tc.capabilities
			view := service.Appview.(testAppview)
			view.ticket = &ticketList(true).Items[0]
			service.Appview = view
			origin.records = map[string]*atproto.GetRecordOutput{
				tangled.IssueCollection + "/3m2zq4c6pmk2a": {
					URI:   "at://did:plc:repo/" + tangled.IssueCollection + "/3m2zq4c6pmk2a",
					CID:   cidPointer(),
					Value: app.TicketRecord("PR", "", "main"),
				},
			}
			if _, err := service.MergePull(context.Background(), app.MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a"}); err != nil {
				t.Fatalf("MergePull() error = %v", err)
			}
			var pushAud string
			for i, method := range pds.serviceAuthLexiconMethods {
				if method == "org.tangled.git.receivePack" {
					pushAud = pds.serviceAuthAudiences[i]
				}
			}
			if pushAud != tc.wantAudience {
				t.Fatalf("receivePack audience = %q, want %q", pushAud, tc.wantAudience)
			}
		})

		t.Run("delete/"+tc.name, func(t *testing.T) {
			service, pds, origin := migrationService(t)
			origin.capabilities = tc.capabilities
			if _, err := service.DeleteRepo(context.Background(), migrationTarget()); err != nil {
				t.Fatalf("DeleteRepo() error = %v", err)
			}
			var deleteAud string
			for i, method := range pds.serviceAuthLexiconMethods {
				if method == "org.tangled.repo.deleteRepo" {
					deleteAud = pds.serviceAuthAudiences[i]
				}
			}
			if deleteAud != tc.wantAudience {
				t.Fatalf("deleteRepo audience = %q, want %q", deleteAud, tc.wantAudience)
			}
		})
	}
}

func TestPrivateWatchRejectsReplayForDifferentAccountOrRevokedAccess(t *testing.T) {
	pds := &testPDS{}
	sessions := &peekingTestSessions{pds: pds, peekDID: "did:plc:owner"}
	pocket := map[string]json.RawMessage{
		tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-12-03T00:00:00Z"}`),
	}
	service := testService(pds, &testGit{}, &testKnot{})
	service.Sessions = sessions
	service.WatchDirectory = t.TempDir()
	ticket := &tangled.ListItem{
		URI:    "at://did:plc:repo/org.tangled.track.ticket/1",
		CID:    testCID,
		Author: "did:plc:owner",
		Value:  json.RawMessage(`{"$type":"org.tangled.track.ticket","title":{"$type":"org.tangled.markup.markdown#inline","text":"Private PR"},"state":"open","targetBranch":"main","createdAt":"2026-12-03T00:00:00Z"}`),
	}
	service.Appview = testAppview{repo: privateTestRepo(), ticket: ticket, pocket: pocket}

	first, err := service.WatchPullBatch(context.Background(), backend.PullWatchInput{
		Target:    backend.Target{Handle: "owner.test", Repo: "secret"},
		Rkey:      "1",
		Timeout:   30 * time.Second,
		Interval:  time.Second,
		MaxEvents: 1,
		MaxBytes:  1 << 20,
	})
	if err != nil || len(first.Events) != 1 {
		t.Fatalf("WatchPullBatch(initial) = %+v, %v", first, err)
	}

	// Different account must be rejected before replaying retained events.
	sessions.peekDID = "did:plc:other"
	if _, err := service.WatchPullBatch(context.Background(), backend.PullWatchInput{
		Target:    backend.Target{Handle: "owner.test", Repo: "secret"},
		Rkey:      "1",
		Cursor:    first.Cursor,
		Timeout:   30 * time.Second,
		Interval:  time.Second,
		MaxEvents: 10,
		MaxBytes:  1 << 20,
	}); err == nil || !strings.Contains(err.Error(), "another account") {
		t.Fatalf("WatchPullBatch(other account) error = %v, want account mismatch", err)
	}

	// Original viewer whose access was revoked must also be rejected before replay.
	sessions.peekDID = "did:plc:owner"
	service.Appview = testAppview{repoByDIDErr: &atclient.APIError{StatusCode: 404, Name: "NotFound"}, pocket: pocket}
	if _, err := service.WatchPullBatch(context.Background(), backend.PullWatchInput{
		Target:    backend.Target{Handle: "owner.test", Repo: "secret"},
		Rkey:      "1",
		Cursor:    first.Cursor,
		Timeout:   30 * time.Second,
		Interval:  time.Second,
		MaxEvents: 10,
		MaxBytes:  1 << 20,
	}); err == nil || !strings.Contains(err.Error(), "access check failed") {
		t.Fatalf("WatchPullBatch(revoked) error = %v, want access error", err)
	}
}

func TestGitPushToken(t *testing.T) {
	pds := &testPDS{}
	service := testService(pds, &testGit{repoCandidates: []gitutil.RepoContext{{Handle: "owner.test", Repo: "repo"}}}, &testKnot{})
	service.Appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{Knot: "knot.example", Name: backend.OptionalString("repo")}}}

	credentials, err := service.GitPushToken(context.Background(), "KNOT.EXAMPLE")
	if err != nil {
		t.Fatalf("GitPushToken() error = %v", err)
	}
	if !credentials.MatchesRequestedHost {
		t.Fatal("GitPushToken() did not match the repository knot")
	}
	if credentials.Token != "token" {
		t.Fatalf("token = %q, want %q", credentials.Token, "token")
	}
	if credentials.Handle != "owner.test" {
		t.Fatalf("handle = %q, want %q", credentials.Handle, "owner.test")
	}
	if len(pds.serviceAuthAudiences) != 1 || pds.serviceAuthAudiences[0] != "did:web:knot.example" {
		t.Fatalf("audiences = %v, want [did:web:knot.example]", pds.serviceAuthAudiences)
	}
	if len(pds.serviceAuthLexiconMethods) != 1 || pds.serviceAuthLexiconMethods[0] != "org.tangled.git.receivePack" {
		t.Fatalf("lexicon methods = %v, want [org.tangled.git.receivePack]", pds.serviceAuthLexiconMethods)
	}
}

func TestGitPushTokenAcceptsHostedGitProxy(t *testing.T) {
	pds := &testPDS{}
	service := testService(pds, &testGit{repoCandidates: []gitutil.RepoContext{{Handle: "owner.test", Repo: "repo"}}}, &testKnot{})
	service.Appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{Knot: "knot.example", Name: backend.OptionalString("repo")}}}

	credentials, err := service.GitPushToken(context.Background(), gitutil.HostedGitHost)
	if err != nil {
		t.Fatalf("GitPushToken() error = %v", err)
	}
	if !credentials.MatchesRequestedHost || credentials.Token != "token" {
		t.Fatalf("GitPushToken() = %+v", credentials)
	}
	if len(pds.serviceAuthAudiences) != 1 || pds.serviceAuthAudiences[0] != "did:web:knot.example" {
		t.Fatalf("audiences = %v, want [did:web:knot.example]", pds.serviceAuthAudiences)
	}
}

func TestGitPushTokenIgnoresOtherHosts(t *testing.T) {
	pds := &testPDS{}
	service := testService(pds, &testGit{repoCandidates: []gitutil.RepoContext{{Handle: "owner.test", Repo: "repo"}}}, &testKnot{})
	service.Appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{Knot: "knot.example", Name: backend.OptionalString("repo")}}}

	credentials, err := service.GitPushToken(context.Background(), "other.example")
	if err != nil {
		t.Fatalf("GitPushToken() error = %v", err)
	}
	if credentials.MatchesRequestedHost {
		t.Fatal("GitPushToken() matched an unrelated host")
	}
	if credentials.Token != "" || credentials.Handle != "" {
		t.Fatalf("credentials = %+v, want empty", credentials)
	}
	if pds.serviceAuthCalls != 0 {
		t.Fatalf("service auth calls = %d, want 0", pds.serviceAuthCalls)
	}
}

func TestGitPushTokenReportsMissingOAuthPushScope(t *testing.T) {
	pds := &testPDS{}
	service := testService(pds, &testGit{repoCandidates: []gitutil.RepoContext{{Handle: "owner.test", Repo: "repo"}}}, &testKnot{})
	service.Sessions = testSessions{pds: pds, isOAuth: true}
	service.Appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{Knot: "knot.example", Name: backend.OptionalString("repo")}}}

	_, err := service.GitPushToken(context.Background(), "knot.example")
	if err == nil || !strings.Contains(err.Error(), `run "tg auth login" again`) {
		t.Fatalf("GitPushToken() error = %v", err)
	}
	if pds.serviceAuthCalls != 0 {
		t.Fatalf("service auth calls = %d, want 0", pds.serviceAuthCalls)
	}
}

func TestGitPushTokenPreservesHTTPSAuthority(t *testing.T) {
	for _, requested := range []string{"knot.example:8443", "knot.example"} {
		service, pds, _ := migrationService(t)
		service.Git = &testGit{repoCandidates: []gitutil.RepoContext{{RepoDID: "did:plc:repo", KnotHost: "knot.example:8443"}}}
		service.Resolver = testResolver{identity: repositoryIdentity("did:plc:repo", "owner.test", "https://knot.example:8443")}
		credentials, err := service.GitPushToken(context.Background(), requested)
		if err != nil {
			t.Fatal(err)
		}
		want := requested == "knot.example:8443"
		if credentials.MatchesRequestedHost != want {
			t.Fatalf("credentials=%+v", credentials)
		}
		if want && (len(pds.serviceAuthAudiences) != 1 || pds.serviceAuthAudiences[0] != "did:web:knot.example%3A8443") {
			t.Fatalf("auth=%v", pds.serviceAuthAudiences)
		}
		if !want && pds.serviceAuthCalls != 0 {
			t.Fatal("issued credentials for a different HTTPS port")
		}
	}
}

func TestSetupGitConfiguresHelperWithoutPinning(t *testing.T) {
	service, _, _ := migrationService(t)
	git := &testGit{repoCandidates: []gitutil.RepoContext{{RepoDID: "did:plc:repo", KnotHost: "knot.example:8443"}}}
	service.Git = git
	service.Resolver = testResolver{identity: repositoryIdentity("did:plc:repo", "owner.test", "https://knot.example:8443")}

	result, err := service.SetupGit(context.Background(), backend.SetupGitInput{})
	if err != nil {
		t.Fatalf("SetupGit() error = %v", err)
	}
	if result.Knot != "knot.example:8443" {
		t.Fatalf("Knot = %q, want %q", result.Knot, "knot.example:8443")
	}
	if result.CredentialConfig != "credential.https://knot.example:8443.helper" {
		t.Fatalf("CredentialConfig = %q", result.CredentialConfig)
	}
	if result.UseHTTPPathConfig != "credential.https://knot.example:8443.useHttpPath" {
		t.Fatalf("UseHTTPPathConfig = %q", result.UseHTTPPathConfig)
	}
	if result.Helper != gitutil.GitCredentialHelperCommand {
		t.Fatalf("Helper = %q, want %q", result.Helper, gitutil.GitCredentialHelperCommand)
	}
	if result.PinnedDID != "" || result.PinnedHandle != "" {
		t.Fatalf("unexpected pinned account: %+v", result)
	}
	if len(git.configuredAuths) != 1 || !slices.Equal(git.configuredAuths[0].CredentialHosts, []string{"knot.example:8443"}) || git.configuredAuths[0].PinnedAccount != "" {
		t.Fatalf("configuredAuths = %+v", git.configuredAuths)
	}
}

func TestSetupGitPinsStoredAccountAndRejectsUnknown(t *testing.T) {
	keyring.MockInit()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	ctx := context.Background()

	aliceDID := syntax.DID("did:plc:aaaabbbbccccddddeeeeffff")
	store := atproto.NewKeyringStore()
	if err := store.SavePasswordSession(ctx, atclient.PasswordSessionData{
		AccountDID: aliceDID, Host: "https://pds.example", AccessToken: "token",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetAccountHandle(aliceDID.String(), "alice.old.test"); err != nil {
		t.Fatal(err)
	}

	service, _, _ := migrationService(t)
	service.Auth = atproto.NewAuthManager()
	git := &testGit{}
	service.Git = git
	service.Appview = testAppview{repo: &tangled.Repo{
		OwnerDID: "did:plc:owner",
		Value:    tangled.RepoMetadata{Knot: "knot1.tangled.sh", Name: backend.OptionalString("repo"), RepoDid: backend.OptionalString("did:plc:repo")},
	}}
	service.Resolver = testResolver{
		identities: map[string]*identity.Identity{
			"did:plc:repo":    repositoryIdentity("did:plc:repo", "owner.test", "https://knot1.tangled.sh"),
			"alice.new.test":  {DID: aliceDID, Handle: syntax.Handle("alice.new.test")},
			aliceDID.String(): {DID: aliceDID, Handle: syntax.Handle("alice.new.test")},
		},
	}

	// Unknown account fails before mutating git config.
	_, err := service.SetupGit(ctx, backend.SetupGitInput{
		Target:     backend.Target{Handle: "owner.test", Repo: "repo"},
		PinAccount: "missing.test",
	})
	if err == nil || !strings.Contains(err.Error(), `account "missing.test" is not logged in`) {
		t.Fatalf("SetupGit(missing) error = %v", err)
	}
	if len(git.configuredAuths) != 0 {
		t.Fatalf("SetupGit(missing) mutated git config: %+v", git.configuredAuths)
	}

	// Renamed handle resolves via resolver to the stored DID and writes the canonical DID.
	git.pushRemoteStatus = gitutil.PushRemoteStatus{SSHRemotes: []gitutil.SSHPushRemote{{Name: "origin"}}}
	result, err := service.SetupGit(ctx, backend.SetupGitInput{
		Target:     backend.Target{Handle: "owner.test", Repo: "repo"},
		PinAccount: "@alice.new.test",
	})
	if err != nil {
		t.Fatalf("SetupGit(renamed handle) error = %v", err)
	}
	if result.Repo != "owner.test/repo" {
		t.Fatalf("Repo = %q, want owner.test/repo", result.Repo)
	}
	if result.PinnedDID != aliceDID.String() || result.PinnedHandle != "alice.new.test" {
		t.Fatalf("pinned = %+v", result)
	}
	wantHosts := []string{"knot1.tangled.sh", gitutil.HostedGitHost}
	if len(git.configuredAuths) != 1 || !slices.Equal(git.configuredAuths[0].CredentialHosts, wantHosts) || git.configuredAuths[0].PinnedAccount != aliceDID.String() {
		t.Fatalf("configuredAuths = %+v, want hosts %v pinned %s", git.configuredAuths, wantHosts, aliceDID)
	}
	wantConfigs := []string{
		"credential.https://knot1.tangled.sh.helper",
		"credential.https://tangled.org.helper",
	}
	if !slices.Equal(result.CredentialConfigs, wantConfigs) {
		t.Fatalf("CredentialConfigs = %v, want %v", result.CredentialConfigs, wantConfigs)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], `remote "origin" pushes over SSH`) {
		t.Fatalf("Warnings = %v, want SSH push warning", result.Warnings)
	}
	if !strings.Contains(result.Warnings[0], "https://tangled.org/did:plc:repo") {
		t.Fatalf("SSH warning = %q, want hosted HTTPS URL example", result.Warnings[0])
	}

	// Explicit SSH pushurl recommends `git remote set-url --push`, and pushInsteadOf warns about the rewrite rule.
	if got := backend.FormatSSHPushWarning(gitutil.SSHPushRemote{Name: "origin", HasExplicitPushURL: true}, "https://tangled.org/did:plc:repo"); !strings.Contains(got, "git remote set-url --push origin https://tangled.org/did:plc:repo") {
		t.Fatalf("explicit pushurl warning = %q", got)
	}
	if got := backend.FormatSSHPushWarning(gitutil.SSHPushRemote{Name: "origin", RewrittenByInsteadOf: true}, "https://tangled.org/did:plc:repo"); !strings.Contains(got, "pushInsteadOf") {
		t.Fatalf("rewrite warning = %q", got)
	}
}

func TestSetupGitRealCheckoutURLMatchHostedAndCustomKnot(t *testing.T) {
	ctx := context.Background()
	runGit := func(t *testing.T, dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // test helper runs git with controlled test arguments
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	t.Run("default knot SSH origin configures both knot1 and tangled.org urlmatch", func(t *testing.T) {
		dir := t.TempDir()
		runGit(t, dir, "init")
		runGit(t, dir, "remote", "add", "origin", "git@tangled.org:did:plc:repo")
		t.Chdir(dir)

		service, _, _ := migrationService(t)
		service.Git = gitutil.NewClient(&bytes.Buffer{}, &bytes.Buffer{})
		service.Appview = testAppview{repo: &tangled.Repo{
			OwnerDID: "did:plc:owner",
			Value:    tangled.RepoMetadata{Knot: backend.DefaultKnot, Name: backend.OptionalString("repo"), RepoDid: backend.OptionalString("did:plc:repo")},
		}}
		service.Resolver = testResolver{
			identities: map[string]*identity.Identity{
				"did:plc:repo": repositoryIdentity("did:plc:repo", "owner.test", "https://"+backend.DefaultKnot),
			},
		}

		result, err := service.SetupGit(ctx, backend.SetupGitInput{})
		if err != nil {
			t.Fatalf("SetupGit() error = %v", err)
		}
		if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "https://tangled.org/did:plc:repo") {
			t.Fatalf("Warnings = %v, want https://tangled.org/did:plc:repo recommendation", result.Warnings)
		}
		for _, targetURL := range []string{
			"https://tangled.org/did:plc:repo",
			"https://knot1.tangled.sh/did:plc:repo",
		} {
			if got := runGit(t, dir, "config", "--get-urlmatch", "credential.helper", targetURL); got != gitutil.GitCredentialHelperCommand {
				t.Fatalf("--get-urlmatch credential.helper %s = %q, want %q", targetURL, got, gitutil.GitCredentialHelperCommand)
			}
			if got := runGit(t, dir, "config", "--get-urlmatch", "credential.useHttpPath", targetURL); got != "true" {
				t.Fatalf("--get-urlmatch credential.useHttpPath %s = %q, want true", targetURL, got)
			}
		}
	})

	t.Run("custom knot with existing hosted HTTPS remote configures both hosts", func(t *testing.T) {
		dir := t.TempDir()
		runGit(t, dir, "init")
		runGit(t, dir, "remote", "add", "origin", "https://tangled.org/did:plc:repo")
		t.Chdir(dir)

		service, _, _ := migrationService(t)
		service.Git = gitutil.NewClient(&bytes.Buffer{}, &bytes.Buffer{})
		service.Appview = testAppview{repo: &tangled.Repo{
			OwnerDID: "did:plc:owner",
			Value:    tangled.RepoMetadata{Knot: "knot.example:8443", Name: backend.OptionalString("repo"), RepoDid: backend.OptionalString("did:plc:repo")},
		}}
		service.Resolver = testResolver{
			identities: map[string]*identity.Identity{
				"did:plc:repo": repositoryIdentity("did:plc:repo", "owner.test", "https://knot.example:8443"),
			},
		}

		result, err := service.SetupGit(ctx, backend.SetupGitInput{})
		if err != nil {
			t.Fatalf("SetupGit() error = %v", err)
		}
		if len(result.Warnings) != 0 {
			t.Fatalf("unexpected warnings for HTTPS remote: %v", result.Warnings)
		}
		for _, targetURL := range []string{
			"https://tangled.org/did:plc:repo",
			"https://knot.example:8443/did:plc:repo",
		} {
			if got := runGit(t, dir, "config", "--get-urlmatch", "credential.helper", targetURL); got != gitutil.GitCredentialHelperCommand {
				t.Fatalf("--get-urlmatch credential.helper %s = %q, want %q", targetURL, got, gitutil.GitCredentialHelperCommand)
			}
			if got := runGit(t, dir, "config", "--get-urlmatch", "credential.useHttpPath", targetURL); got != "true" {
				t.Fatalf("--get-urlmatch credential.useHttpPath %s = %q, want true", targetURL, got)
			}
		}
	})

	t.Run("private repo on default knot configures direct knot only", func(t *testing.T) {
		service, _, _ := migrationService(t)
		git := &testGit{pushRemoteStatus: gitutil.PushRemoteStatus{HasKnotHTTPSPush: true}}
		service.Git = git
		repo := privateTestRepo()
		repo.Value.Knot = backend.DefaultKnot
		service.Appview = testAppview{
			repo: repo,
			pocket: map[string]json.RawMessage{
				tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo"}`),
			},
		}
		service.Resolver = testResolver{
			identities: map[string]*identity.Identity{
				"did:plc:repo": repositoryIdentity("did:plc:repo", "owner.test", "https://"+backend.DefaultKnot),
			},
		}

		result, err := service.SetupGit(ctx, backend.SetupGitInput{Target: backend.Target{Handle: "owner.test", Repo: "secret"}})
		if err != nil {
			t.Fatalf("SetupGit(private) error = %v", err)
		}
		if !slices.Equal(result.CredentialConfigs, []string{"credential.https://knot1.tangled.sh.helper"}) {
			t.Fatalf("private CredentialConfigs = %v, want knot1 only", result.CredentialConfigs)
		}
	})
}

func TestGitCredentialResolvesSecondKnotByPathWhenOriginDiffers(t *testing.T) {
	service, pds, _ := migrationService(t)
	// CWD origin points to a completely different repository on another Knot.
	service.Git = &testGit{
		repoCandidates: []gitutil.RepoContext{{Handle: "other.test", Repo: "unrelated", KnotHost: "knot1.tangled.sh"}},
	}
	service.Appview = testAppview{repo: &tangled.Repo{
		OwnerDID: "did:plc:owner",
		Value:    tangled.RepoMetadata{Knot: "knot2.example", Name: backend.OptionalString("mirror"), RepoDid: backend.OptionalString("did:plc:repo")},
	}}
	service.Resolver = testResolver{
		identities: map[string]*identity.Identity{
			"did:plc:repo": repositoryIdentity("did:plc:repo", "owner.test", "https://knot2.example"),
		},
	}

	credentials, err := service.GitCredential(context.Background(), "knot2.example", "did:plc:repo")
	if err != nil {
		t.Fatalf("GitCredential(second knot by path) error = %v", err)
	}
	if !credentials.MatchesRequestedHost || credentials.Token != "token" {
		t.Fatalf("credentials = %+v, want matched token", credentials)
	}
	if len(pds.serviceAuthAudiences) != 1 || pds.serviceAuthAudiences[0] != "did:web:knot2.example" {
		t.Fatalf("audiences = %v, want [did:web:knot2.example]", pds.serviceAuthAudiences)
	}
}

func TestSetupGitFailsOutsideGitRepository(t *testing.T) {
	service, _, _ := migrationService(t)
	service.Git = &testGit{ensureRepoErr: gitutil.ErrNotGitRepository}

	_, err := service.SetupGit(context.Background(), backend.SetupGitInput{Target: backend.Target{Handle: "owner.test", Repo: "repo"}})
	if !errors.Is(err, gitutil.ErrNotGitRepository) {
		t.Fatalf("SetupGit() error = %v, want ErrNotGitRepository", err)
	}
}

func TestPinnedAccountInAuthStatusListAndSwitch(t *testing.T) {
	keyring.MockInit()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	ctx := context.Background()

	pdsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/xrpc/com.atproto.server.getSession" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer pdsServer.Close()

	aliceDID := syntax.DID("did:plc:aaaabbbbccccddddeeeeffff")
	bobDID := syntax.DID("did:plc:111122223333444455556666")
	store := atproto.NewKeyringStore()
	for _, acc := range []struct {
		did    syntax.DID
		handle string
	}{
		{aliceDID, "alice.test"},
		{bobDID, "bob.test"},
	} {
		if err := store.SavePasswordSession(ctx, atclient.PasswordSessionData{
			AccountDID: acc.did, Host: pdsServer.URL, AccessToken: "token-" + acc.handle,
		}); err != nil {
			t.Fatal(err)
		}
		if err := store.SetAccountHandle(acc.did.String(), acc.handle); err != nil {
			t.Fatal(err)
		}
	}

	git := &testGit{pinnedAccount: bobDID.String()}
	service := testService(&testPDS{}, git, &testKnot{})
	service.Auth = atproto.NewAuthManagerWithClient(pdsServer.Client())
	service.Resolver = testResolver{
		identities: map[string]*identity.Identity{
			aliceDID.String(): {DID: aliceDID, Handle: syntax.Handle("alice.test")},
			bobDID.String():   {DID: bobDID, Handle: syntax.Handle("bob.test")},
		},
	}

	if got := service.ApplyPinnedAccount(ctx); got != bobDID.String() {
		t.Fatalf("ApplyPinnedAccount() = %q, want %q", got, bobDID)
	}

	status, err := service.AuthStatus(ctx)
	if err != nil {
		t.Fatalf("AuthStatus() error = %v", err)
	}
	if !status.Authenticated || status.DID != bobDID.String() || !status.Pinned {
		t.Fatalf("AuthStatus() = %+v, want authenticated pinned bob", status)
	}

	accounts, err := service.AuthAccounts(ctx)
	if err != nil {
		t.Fatalf("AuthAccounts() error = %v", err)
	}
	var bobPinned, alicePinned bool
	for _, item := range accounts {
		if item.DID == bobDID.String() {
			bobPinned = item.Pinned
		}
		if item.DID == aliceDID.String() {
			alicePinned = item.Pinned
		}
	}
	if !bobPinned || alicePinned {
		t.Fatalf("AuthAccounts() pinned flags = %+v", accounts)
	}

	// Switching away from the pinned account emits a warning.
	switched, err := service.SwitchAccount(ctx, "alice.test")
	if err != nil {
		t.Fatalf("SwitchAccount(alice) error = %v", err)
	}
	if len(switched.Warnings) != 1 || !strings.Contains(switched.Warnings[0], "tangled.user") {
		t.Fatalf("SwitchAccount(alice) warnings = %v, want tangled.user warning", switched.Warnings)
	}

	// Switching to the pinned account emits no warning.
	switchedBack, err := service.SwitchAccount(ctx, "bob.test")
	if err != nil {
		t.Fatalf("SwitchAccount(bob) error = %v", err)
	}
	if len(switchedBack.Warnings) != 0 {
		t.Fatalf("SwitchAccount(bob) warnings = %v, want none", switchedBack.Warnings)
	}

	// Missing pinned account surfaces PinnedAccountNotLoggedInError from AuthStatus.
	service.SetAccount("")
	service.SetPinnedAccount("did:plc:missing000000000000000000")
	_, err = service.AuthStatus(ctx)
	if _, ok := errors.AsType[*atproto.PinnedAccountNotLoggedInError](err); !ok {
		t.Fatalf("AuthStatus(missing pin) error = %v, want *PinnedAccountNotLoggedInError", err)
	}
}

type versionsTestKnot struct {
	*testKnot

	versions map[string]*knot.RecordVersions
}

func (k *versionsTestKnot) ListRecordVersions(_ context.Context, uri, _ string) (*knot.RecordVersions, error) {
	if page, ok := k.versions[uri]; ok {
		return page, nil
	}
	return &knot.RecordVersions{URI: uri}, nil
}

func TestFinishWriteFallbackChangeLookup(t *testing.T) {
	pds := &testPDS{}
	receiptURI := "at://did:plc:repo/org.tangled.track.ticket/1"
	knotClient := &versionsTestKnot{
		testKnot: &testKnot{},
		versions: map[string]*knot.RecordVersions{
			receiptURI: {
				URI: receiptURI,
				Versions: []knot.RecordVersion{
					{ChangeID: "change-newest", Editor: "did:plc:owner", CID: testCID},
					{ChangeID: "change-older", Editor: "did:plc:other", CID: testCID},
				},
			},
		},
	}
	service := testService(pds, &testGit{}, &testKnot{})
	service.Knot = &testKnotFactory{client: knotClient}
	service.AttestationDirectory = t.TempDir()

	repoDID := "did:plc:repo"
	repo := &tangled.Repo{
		OwnerDID: "did:plc:owner",
		Value:    tangled.RepoMetadata{Knot: "knot.example", RepoDid: &repoDID},
	}
	receipt := knot.Receipt{URI: receiptURI, CID: testCID}
	warnings := service.FinishWrite(context.Background(), pds, "did:plc:owner", repo, receipt)
	if len(warnings) != 0 {
		t.Fatalf("finishWrite warnings = %v, want none", warnings)
	}
	if len(pds.puts) != 1 {
		t.Fatalf("puts = %d, want 1", len(pds.puts))
	}
	record, ok := pds.puts[0].Record.(map[string]any)
	if !ok {
		t.Fatalf("record type = %T", pds.puts[0].Record)
	}
	if record["change"] != "change-newest" {
		t.Fatalf("attestation change = %v, want change-newest", record["change"])
	}

	// If the only matching CID belongs to another editor, omit change rather than misattributing it.
	pdsOther := &testPDS{}
	otherKnot := &versionsTestKnot{
		testKnot: &testKnot{},
		versions: map[string]*knot.RecordVersions{
			receiptURI: {
				URI: receiptURI,
				Versions: []knot.RecordVersion{
					{ChangeID: "change-other", Editor: "did:plc:someone-else", CID: testCID},
				},
			},
		},
	}
	service.Knot = &testKnotFactory{client: otherKnot}
	warnings = service.FinishWrite(context.Background(), pdsOther, "did:plc:owner", repo, receipt)
	if len(warnings) != 0 || len(pdsOther.puts) != 1 {
		t.Fatalf("warnings=%v puts=%d", warnings, len(pdsOther.puts))
	}
	otherRecord, ok := pdsOther.puts[0].Record.(map[string]any)
	if !ok {
		t.Fatalf("record type = %T", pdsOther.puts[0].Record)
	}
	if _, hasChange := otherRecord["change"]; hasChange {
		t.Fatalf("attestation misattributed another editor's change: %+v", otherRecord)
	}
}

func TestBobbinReadAuthProxiedSignedAndNone(t *testing.T) {
	var gotProxyHeader, gotAuthHeader, gotPath string
	pdsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotProxyHeader = r.Header.Get("Atproto-Proxy")
		gotAuthHeader = r.Header.Get("Authorization")
		gotPath = r.URL.RequestURI()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("proxied-ok"))
	}))
	defer pdsServer.Close()

	pds := &testPDS{}
	service := testService(pds, &testGit{}, &testKnot{})
	service.AppviewHost = "https://api.tangled.org"
	service.Sessions = testSessions{
		pds: pds,
		api: &atclient.APIClient{
			Client: pdsServer.Client(),
			Host:   pdsServer.URL,
			Auth:   &atclient.PasswordAuth{Session: atclient.PasswordSessionData{AccessToken: "pds-access-token", Host: pdsServer.URL}},
		},
	}

	if err := service.SetReadAuth("proxied"); err != nil {
		t.Fatalf("SetReadAuth(proxied) error = %v", err)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://api.tangled.org/xrpc/org.tangled.repo.getRepo?repo=aly.gg/tg", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Tangled-Viewer", "should-be-removed")
	resp, proxied, err := service.ProxyBobbinRead(req, syntax.NSID("org.tangled.repo.getRepo"))
	if err != nil || !proxied {
		t.Fatalf("proxyBobbinRead() = (proxied=%v, err=%v)", proxied, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "proxied-ok" {
		t.Fatalf("body = %q, want proxied-ok", string(body))
	}
	if gotProxyHeader != "did:web:api.tangled.org#tangled_bobbin" {
		t.Fatalf("Atproto-Proxy = %q, want did:web:api.tangled.org#tangled_bobbin", gotProxyHeader)
	}
	if gotAuthHeader != "Bearer pds-access-token" {
		t.Fatalf("Authorization = %q, want Bearer pds-access-token", gotAuthHeader)
	}
	if gotPath != "/xrpc/org.tangled.repo.getRepo?repo=aly.gg/tg" {
		t.Fatalf("path = %q", gotPath)
	}

	token, err := service.BobbinReadServiceToken(context.Background(), syntax.NSID("org.tangled.repo.getRepo"))
	if err != nil {
		t.Fatalf("bobbinReadServiceToken() error = %v", err)
	}
	if token == "" {
		t.Fatal("bobbinReadServiceToken() returned empty token")
	}
	if len(pds.serviceAuthAudiences) != 1 || pds.serviceAuthAudiences[0] != "did:web:api.tangled.org#tangled_bobbin" {
		t.Fatalf("serviceAuthAudiences = %v", pds.serviceAuthAudiences)
	}

	if err := service.SetReadAuth("none"); err != nil {
		t.Fatalf("SetReadAuth(none) error = %v", err)
	}
	if service.ReadAuthModeValue() != tangled.ReadAuthNone {
		t.Fatalf("mode = %q, want none", service.ReadAuthModeValue())
	}
	if err := service.SetReadAuth("bogus"); err == nil {
		t.Fatal("SetReadAuth(bogus) succeeded, want error")
	}
}

func TestRepoPermissionsRespectsAnonymousReadAuth(t *testing.T) {
	service := testService(&testPDS{}, &testGit{}, &testKnot{})
	if err := service.SetReadAuth("none"); err != nil {
		t.Fatal(err)
	}
	perms, err := service.RepoPermissions(context.Background(), migrationTarget())
	if err != nil {
		t.Fatalf("RepoPermissions(anonymous) error = %v", err)
	}
	if perms.Role != "anonymous" || perms.Viewer != "" || perms.CanPush || perms.CanContribute == nil || *perms.CanContribute {
		t.Fatalf("perms = %+v, want anonymous viewer with canPush=false, canContribute=false", perms)
	}
}

type privateHistoryKnot struct {
	testKnot

	versions *knot.RecordVersions
	listErr  error
	value    json.RawMessage
}

func (k *privateHistoryKnot) ListRecordVersions(context.Context, string, string) (*knot.RecordVersions, error) {
	if k.listErr != nil {
		return nil, k.listErr
	}
	return k.versions, nil
}

func (k *privateHistoryKnot) GetRecordVersion(context.Context, string, string) (json.RawMessage, error) {
	if k.value == nil {
		return nil, errors.New("value missing")
	}
	return k.value, nil
}

func TestPrivateDirectKnotAndRecordReadsFallbackOnHTTP400RepoNotFound(t *testing.T) {
	repoNotFound := &atclient.APIError{StatusCode: http.StatusBadRequest, Name: "RepoNotFound", Message: "couldn't find repo: did:plc:repo"}
	historyNotFound := &atclient.APIError{StatusCode: http.StatusNotFound, Name: "NotFound", Message: "No such repository on this knot"}
	ticketURI := "at://did:plc:repo/" + tangled.IssueCollection + "/1"
	manifest := &atproto.GetRecordOutput{
		URI: "at://did:plc:repo/" + tangled.RepoCollection + "/self",
		CID: cidPointer(),
		Value: map[string]any{
			"$type":       tangled.RepoCollection,
			"declaration": map[string]any{"owner": "did:plc:owner", "name": "secret"},
			"visibility":  "private",
			"createdAt":   "2026-12-18T00:00:00Z",
		},
	}
	pubKnot := &privateHistoryKnot{listErr: historyNotFound}
	pubKnot.recordErr = repoNotFound
	pubKnot.listRecordsErr = repoNotFound

	authedKnot := &privateHistoryKnot{
		versions: &knot.RecordVersions{
			URI:      ticketURI,
			Versions: []knot.RecordVersion{{ChangeID: "chg1", Editor: "did:plc:owner", CID: testCID, CreatedAt: "2026-12-18T00:00:00Z"}},
		},
		value: json.RawMessage(`{"state":"open"}`),
	}
	authedKnot.records = map[string]*atproto.GetRecordOutput{
		tangled.RepoCollection + "/self": manifest,
	}
	authedKnot.listRecords = []atproto.RecordItem{{URI: ticketURI, CID: testCID, Value: map[string]any{"state": "open"}}}
	pds := &testPDS{}
	service := testService(pds, &testGit{}, &testKnot{})
	service.Knot = splitAuthKnotFactory{public: pubKnot, authed: authedKnot}
	service.Resolver = stubIdentityResolver{
		byDID: map[string]*identity.Identity{
			"did:plc:repo": {
				DID: syntax.DID("did:plc:repo"),
				Services: map[string]identity.ServiceEndpoint{
					"atproto_pds":  {Type: "AtprotoPersonalDataServer", URL: "https://knot1.tangled.sh"},
					"tangled_knot": {Type: "TangledKnot", URL: "https://knot1.tangled.sh/repo/u654vmjp6vyhxcyy2jkiszs2qi"},
				},
			},
		},
	}

	resolved, err := service.ResolveRepoDirectViaKnot(context.Background(), backend.Target{RepoDID: "did:plc:repo"})
	if err != nil {
		t.Fatalf("ResolveRepoDirectViaKnot() error = %v", err)
	}
	if !resolved.IsPrivate() || resolved.OwnerDID != "did:plc:owner" {
		t.Fatalf("resolved = %+v, want private repo owned by did:plc:owner", resolved)
	}

	gotRecord, err := service.GetRecord(context.Background(), manifest.URI)
	if err != nil {
		t.Fatalf("GetRecord() error = %v", err)
	}
	if gotRecord.HostKind != "knot" || gotRecord.Host != "https://knot1.tangled.sh" {
		t.Fatalf("GetRecord() = %+v", gotRecord)
	}

	listed, err := service.ListRecords(context.Background(), "did:plc:repo", tangled.IssueCollection, 10, "")
	if err != nil {
		t.Fatalf("ListRecords() error = %v", err)
	}
	if len(listed.Items) != 1 || listed.Items[0].URI != ticketURI {
		t.Fatalf("ListRecords() = %+v", listed)
	}

	history, err := service.RecordHistory(context.Background(), ticketURI, backend.RecordHistoryOptions{IncludeValues: true})
	if err != nil {
		t.Fatalf("RecordHistory() error = %v", err)
	}
	if len(history.Versions) != 1 || string(history.Versions[0].Value) != `{"state":"open"}` {
		t.Fatalf("RecordHistory() = %+v", history)
	}
	for _, wantMethod := range []string{"com.atproto.repo.getRecord", "com.atproto.repo.listRecords", "org.tangled.repo.listRecordVersions", "com.atproto.sync.getBlocks"} {
		if !slices.Contains(pds.serviceAuthLexiconMethods, wantMethod) {
			t.Fatalf("missing service auth method %q in %v", wantMethod, pds.serviceAuthLexiconMethods)
		}
	}

	// Anonymous read auth must not fall back to authenticated knot reads.
	if err := service.SetReadAuth("none"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ResolveRepoDirectViaKnot(context.Background(), backend.Target{RepoDID: "did:plc:repo"}); err == nil {
		t.Fatal("ResolveRepoDirectViaKnot(anonymous) succeeded, want error")
	}
	if _, err := service.GetRecord(context.Background(), manifest.URI); err == nil {
		t.Fatal("GetRecord(anonymous) succeeded, want error")
	}
	if _, err := service.ListRecords(context.Background(), "did:plc:repo", tangled.IssueCollection, 10, ""); err == nil {
		t.Fatal("ListRecords(anonymous) succeeded, want error")
	}

	// Non-ErrNotAuthenticated authorization failures must be surfaced instead of masked as RepoNotFound.
	if err := service.SetReadAuth("viewer"); err != nil {
		t.Fatal(err)
	}
	pds.serviceAuthErr = atproto.ErrOAuthScopeMismatch
	if _, err := service.ResolveRepoDirectViaKnot(context.Background(), backend.Target{RepoDID: "did:plc:repo"}); !errors.Is(err, atproto.ErrOAuthScopeMismatch) {
		t.Fatalf("ResolveRepoDirectViaKnot(scope mismatch) err = %v, want ErrOAuthScopeMismatch", err)
	}
	if _, err := service.GetRecord(context.Background(), manifest.URI); !errors.Is(err, atproto.ErrOAuthScopeMismatch) {
		t.Fatalf("GetRecord(scope mismatch) err = %v, want ErrOAuthScopeMismatch", err)
	}
	if _, err := service.ListRecords(context.Background(), "did:plc:repo", tangled.IssueCollection, 10, ""); !errors.Is(err, atproto.ErrOAuthScopeMismatch) {
		t.Fatalf("ListRecords(scope mismatch) err = %v, want ErrOAuthScopeMismatch", err)
	}
	if _, err := service.RecordHistory(context.Background(), ticketURI); !errors.Is(err, atproto.ErrOAuthScopeMismatch) {
		t.Fatalf("RecordHistory(scope mismatch) err = %v, want ErrOAuthScopeMismatch", err)
	}

	// Unauthenticated callers preserve the original not-found error.
	pds.serviceAuthErr = nil
	service.Sessions = collaboratorSessions{err: backend.ErrNotAuthenticated}
	if _, err := service.GetRecord(context.Background(), manifest.URI); !errors.Is(err, repoNotFound) {
		t.Fatalf("GetRecord(unauthenticated) err = %v, want RepoNotFound", err)
	}

	// Ordinary account PDS DIDs without #tangled_knot must never mint service-auth tokens during RecordHistory.
	service.Sessions = testSessions{pds: pds}
	pds.serviceAuthCalls = 0
	service.Resolver = stubIdentityResolver{
		byDID: map[string]*identity.Identity{
			"did:plc:user": {
				DID: syntax.DID("did:plc:user"),
				Services: map[string]identity.ServiceEndpoint{
					"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: "https://pds.example"},
				},
			},
		},
	}
	if _, err := service.RecordHistory(context.Background(), "at://did:plc:user/app.bsky.feed.post/1"); err == nil {
		t.Fatal("RecordHistory(account PDS) succeeded, want error")
	}
	if pds.serviceAuthCalls != 0 {
		t.Fatalf("RecordHistory(account PDS) minted %d service-auth tokens, want 0", pds.serviceAuthCalls)
	}
}
