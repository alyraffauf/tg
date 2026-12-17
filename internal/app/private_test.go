package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/internal/gitutil"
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
			Name:      optionalString("secret"),
			Knot:      "knot.example",
			RepoDid:   optionalString("did:plc:repo"),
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

	_, err := service.CreateRepo(context.Background(), CreateRepoInput{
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
	service.appview = testAppview{repo: privateTestRepo(), pocket: pocket}

	result, err := service.CreateRepo(context.Background(), CreateRepoInput{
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
	service.appview = testAppview{
		pocket:       map[string]json.RawMessage{},
		pocketPutErr: &atclient.APIError{StatusCode: 400, Name: "InvalidRequest", Message: "rejected"},
		pocketDeleteHook: func(collection, rkey string) {
			pocketDeletes = append(pocketDeletes, collection+"/"+rkey)
		},
	}

	_, err := service.CreateRepo(context.Background(), CreateRepoInput{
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
	service.appview = testAppview{
		repo:   privateTestRepo(),
		pocket: pocket,
		pocketDeleteHook: func(collection, rkey string) {
			order = append(order, "pocket:"+collection+"/"+rkey)
		},
	}

	deleted, err := service.DeleteRepo(context.Background(), Target{Handle: "owner.test", Repo: "secret"})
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
		_, err := service.EditRepo(context.Background(), Target{Handle: "owner.test", Repo: "example"}, EditRepoInput{Visibility: &vis})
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
		service.appview = testAppview{
			repo:   privateTestRepo(),
			pocket: pocket,
			pocketDeleteHook: func(collection, rkey string) {
				if collection == tangled.DeclarationCollection && rkey == "secret" {
					pocketDeleted = true
				}
			},
		}

		vis := "public"
		if _, err := service.EditRepo(context.Background(), Target{Handle: "owner.test", Repo: "secret"}, EditRepoInput{Visibility: &vis}); err != nil {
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
		service.resolver = testResolver{identities: map[string]*identity.Identity{
			"did:web:spindle.example": {
				DID: syntax.DID("did:web:spindle.example"),
				Services: map[string]identity.ServiceEndpoint{
					"tangled_spindle": {Type: "TangledSpindle", URL: "https://spindle.example"},
				},
			},
		}}
		service.appview = testAppview{repo: privateTestRepo(), pocket: pocket}
		service.spindle = testSpindleFactory{client: spindleClient}

		sp := "spindle.example"
		if _, err := service.EditRepo(context.Background(), Target{Handle: "owner.test", Repo: "secret"}, EditRepoInput{Spindle: &sp}); err != nil {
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
	service.appview = testAppview{repo: privateTestRepo(), pocket: pocket}

	result, err := service.ForkRepoWithOptions(context.Background(), ForkRepoInput{
		Source:   Target{Handle: "owner.test", Repo: "secret"},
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
	service.appview = testAppview{repo: privateTestRepo(), pocket: pocket}

	_, err := service.CloneRepo(context.Background(), CloneRepoInput{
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
	service.attestationDirectory = t.TempDir()
	service.appview = testAppview{
		repo:         privateTestRepo(),
		pocket:       pocket,
		pocketPutErr: errors.New("pocket temporarily unavailable"),
	}

	// Private issue create: attestation fails to write to Pocket and gets queued.
	result, err := service.CreateIssue(context.Background(), Target{Handle: "owner.test", Repo: "secret"}, "Private bug", "Body")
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
	service.appview = testAppview{repo: privateTestRepo(), pocket: pocket}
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
	service.appview = testAppview{repo: repo}

	// Current user is did:plc:owner (collaborator, not owner did:plc:alice).
	if err := service.verifyRepositoryClaim(context.Background(), repo); err != nil {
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
	repo.Value.Spindle = optionalString("spindle.example")
	pocket := map[string]json.RawMessage{
		tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-12-03T00:00:00Z"}`),
	}
	service := testService(pds, &testGit{}, knotClient)
	service.appview = testAppview{repo: repo, pocket: pocket}
	service.spindle = testSpindleFactory{client: spindleClient}

	found, err := service.ViewPipeline(context.Background(), Target{Handle: "owner.test", Repo: "secret"}, "pipe-1")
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
	repo.Value.Spindle = optionalString("spindle.example")
	pocket := map[string]json.RawMessage{
		tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo","createdAt":"2026-12-03T00:00:00Z"}`),
	}
	service := testService(pds, &testGit{}, knotClient)
	service.appview = testAppview{repo: repo, pocket: pocket}
	service.spindle = testSpindleFactory{client: spindleClient}

	result, err := service.RetryPipeline(context.Background(), Target{Handle: "owner.test", Repo: "secret"}, "pipe-1", nil, PipelineRetryOptions{Failed: true})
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
	repo.Value.Spindle = optionalString("spindle.example")
	pocket := map[string]json.RawMessage{
		tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:different","createdAt":"2026-12-03T00:00:00Z"}`),
	}
	service := testService(pds, &testGit{}, knotClient)
	service.appview = testAppview{repo: repo, pocket: pocket}
	service.spindle = testSpindleFactory{client: spindleClient}

	_, err := service.RetryPipeline(context.Background(), Target{Handle: "owner.test", Repo: "secret"}, "pipe-1", nil, PipelineRetryOptions{Failed: true})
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
	service.appview = testAppview{repo: privateTestRepo(), pocket: pocket}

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
	service.appview = testAppview{repo: privateTestRepo(), pocket: pocket}

	_, err := service.CloneRepo(context.Background(), CloneRepoInput{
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
	service.appview = testAppview{
		repo:   alreadyPublic,
		pocket: pocket,
		pocketDeleteHook: func(collection, rkey string) {
			if collection == tangled.DeclarationCollection && rkey == "secret" {
				pocketDeleted = true
			}
		},
	}

	vis := "public"
	if _, err := service.EditRepo(context.Background(), Target{Handle: "owner.test", Repo: "secret"}, EditRepoInput{Visibility: &vis}); err != nil {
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
	service.appview = testAppview{
		repoErr: &atclient.APIError{StatusCode: 404, Name: "NotFound"},
		pocket:  pocket,
		pocketDeleteHook: func(collection, rkey string) {
			if collection == tangled.DeclarationCollection && rkey == "secret" {
				pocketDeleted = true
			}
		},
	}

	deleted, err := service.DeleteRepo(context.Background(), Target{Handle: "owner.test", Repo: "secret"})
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
		return "", ErrNotAuthenticated
	}
	return s.peekDID, nil
}

func (s *peekingTestSessions) AuthenticatedPDS(context.Context) (pdsClient, string, error) {
	if s.peekDID == "" {
		return nil, "", ErrNotAuthenticated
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
	service.appviewHost = "https://api.tangled.org"
	service.sessions = sessions

	// Missing/malformed/expired timestamps are rejected and never cached.
	for _, badExpiry := range []string{"", "not-a-time", "2020-01-01T00:00:00Z"} {
		service.appview = testAppview{viewerToken: &tangled.ViewerToken{Token: "bad-tok", ExpiresAt: badExpiry}}
		tok, err := service.viewerToken(context.Background())
		if err != nil || tok != "" {
			t.Fatalf("viewerToken(expiry=%q) = %q, %v; want empty", badExpiry, tok, err)
		}
	}

	// Valid token is cached for active DID, then ignored when account changes or logs out.
	service.appview = testAppview{viewerToken: &tangled.ViewerToken{Token: "alice-tok", ExpiresAt: "2099-01-01T00:00:00Z"}}
	tok, err := service.viewerToken(context.Background())
	if err != nil || tok != "alice-tok" {
		t.Fatalf("viewerToken(alice) = %q, %v", tok, err)
	}
	sessions.peekDID = ""
	if tok, err := service.viewerToken(context.Background()); err != nil || tok != "" {
		t.Fatalf("viewerToken(logged out) = %q, %v; want empty", tok, err)
	}
	sessions.peekDID = "did:plc:bob"
	service.appview = testAppview{viewerToken: &tangled.ViewerToken{Token: "bob-tok", ExpiresAt: "2099-01-01T00:00:00Z"}}
	if tok, err := service.viewerToken(context.Background()); err != nil || tok != "bob-tok" {
		t.Fatalf("viewerToken(bob) = %q, %v; want bob-tok", tok, err)
	}
}

func TestViewerTokenUsesIssuedAtLifetimeUnderClockSkew(t *testing.T) {
	now := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)
	pds := &testPDS{}
	sessions := &peekingTestSessions{pds: pds, peekDID: "did:plc:alice"}
	service := testService(pds, &testGit{}, &testKnot{})
	service.appviewHost = "https://api.tangled.org"
	service.sessions = sessions
	service.watchNow = func() time.Time { return now }

	// Server clock is 2 hours behind local clock, issuing a 1-hour token whose
	// expiresAt looks expired on the local wall clock.
	//nolint:gosec // synthetic test viewer token literal.
	service.appview = testAppview{viewerToken: &tangled.ViewerToken{
		Token:     "skew-behind-tok",
		IssuedAt:  now.Add(-2 * time.Hour).Format(time.RFC3339),
		ExpiresAt: now.Add(-1 * time.Hour).Format(time.RFC3339),
	}}
	tok, err := service.viewerToken(context.Background())
	if err != nil || tok != "skew-behind-tok" {
		t.Fatalf("viewerToken(server behind) = %q, %v; want skew-behind-tok", tok, err)
	}

	// Token stays cached for 58 minutes, then refreshes once within 1 minute of expiry.
	now = now.Add(58 * time.Minute)
	service.appview = testAppview{viewerToken: &tangled.ViewerToken{
		Token:     "refreshed-tok",
		IssuedAt:  now.Add(2 * time.Hour).Format(time.RFC3339),
		ExpiresAt: now.Add(3 * time.Hour).Format(time.RFC3339),
	}}
	if tok, err := service.viewerToken(context.Background()); err != nil || tok != "skew-behind-tok" {
		t.Fatalf("viewerToken(cached) = %q, %v; want skew-behind-tok", tok, err)
	}
	now = now.Add(2 * time.Minute)
	if tok, err := service.viewerToken(context.Background()); err != nil || tok != "refreshed-tok" {
		t.Fatalf("viewerToken(after expiry) = %q, %v; want refreshed-tok", tok, err)
	}

	// Malformed issuedAt or non-positive lifetime is rejected.
	service.clearViewerTokenCache()
	for _, tc := range []tangled.ViewerToken{
		{Token: "bad", IssuedAt: "not-a-time", ExpiresAt: now.Add(time.Hour).Format(time.RFC3339)},
		{Token: "bad", IssuedAt: now.Format(time.RFC3339), ExpiresAt: now.Format(time.RFC3339)},
	} {
		service.appview = testAppview{viewerToken: &tc}
		if tok, err := service.viewerToken(context.Background()); err != nil || tok != "" {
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
			view := service.appview.(testAppview)
			view.ticket = &ticketList(true).Items[0]
			service.appview = view
			origin.records = map[string]*atproto.GetRecordOutput{
				tangled.IssueCollection + "/3m2zq4c6pmk2a": {
					URI:   "at://did:plc:repo/" + tangled.IssueCollection + "/3m2zq4c6pmk2a",
					CID:   cidPointer(),
					Value: ticketRecord("PR", "", "main"),
				},
			}
			if _, err := service.MergePull(context.Background(), MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a"}); err != nil {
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
	service.sessions = sessions
	service.watchDirectory = t.TempDir()
	ticket := &tangled.ListItem{
		URI:    "at://did:plc:repo/org.tangled.track.ticket/1",
		CID:    testCID,
		Author: "did:plc:owner",
		Value:  json.RawMessage(`{"$type":"org.tangled.track.ticket","title":{"$type":"org.tangled.markup.markdown#inline","text":"Private PR"},"state":"open","targetBranch":"main","createdAt":"2026-12-03T00:00:00Z"}`),
	}
	service.appview = testAppview{repo: privateTestRepo(), ticket: ticket, pocket: pocket}

	first, err := service.WatchPullBatch(context.Background(), PullWatchInput{
		Target:    Target{Handle: "owner.test", Repo: "secret"},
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
	if _, err := service.WatchPullBatch(context.Background(), PullWatchInput{
		Target:    Target{Handle: "owner.test", Repo: "secret"},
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
	service.appview = testAppview{repoByDIDErr: &atclient.APIError{StatusCode: 404, Name: "NotFound"}, pocket: pocket}
	if _, err := service.WatchPullBatch(context.Background(), PullWatchInput{
		Target:    Target{Handle: "owner.test", Repo: "secret"},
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
