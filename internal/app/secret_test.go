package app

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

type recordingSpindleFactory struct {
	client pipelineClient
	hosts  []string
	tokens []string
}

func (f *recordingSpindleFactory) New(string) (pipelineClient, error) {
	return f.client, nil
}

func (f *recordingSpindleFactory) NewPublicOnly(string) (pipelineClient, error) {
	return f.client, nil
}

func (f *recordingSpindleFactory) NewWithToken(host, token string) (pipelineClient, error) {
	f.hosts = append(f.hosts, host)
	f.tokens = append(f.tokens, token)
	return f.client, nil
}

type authSwitchKnotFactory struct {
	publicKnot knotClient
	authedKnot knotClient
	authedHost string
	authedTok  string
}

func (f *authSwitchKnotFactory) New(host, token string) knotClient {
	f.authedHost = host
	f.authedTok = token
	return f.authedKnot
}

func (f *authSwitchKnotFactory) NewPublic(string) knotClient {
	return f.publicKnot
}

func (f *authSwitchKnotFactory) NewRestricted(string, bool) knotClient {
	return f.publicKnot
}

type secretActorSessions struct {
	base testSessions
	did  string
}

func (s secretActorSessions) CurrentDID(ctx context.Context) (string, error) {
	return s.did, nil
}

func (s secretActorSessions) AuthenticatedPDS(context.Context) (pdsClient, string, error) {
	return s.base.pds, s.did, nil
}

func (s secretActorSessions) PublicPDS(ctx context.Context, handle string) (pdsClient, string, error) {
	return s.base.PublicPDS(ctx, handle)
}

func (s secretActorSessions) APIClient(ctx context.Context) (*atclient.APIClient, error) {
	return s.base.APIClient(ctx)
}

func (s secretActorSessions) OAuthSessionHasScope(ctx context.Context, scope string) (bool, bool, error) {
	return s.base.OAuthSessionHasScope(ctx, scope)
}

func manifestRecord(ownerDID, name, spindleHost, visibility string) *atproto.GetRecordOutput {
	value := map[string]any{
		"$type": tangled.RepoCollection,
		"declaration": map[string]any{
			"owner": ownerDID,
			"name":  name,
		},
		"createdAt": "2026-10-01T00:00:00Z",
	}
	if spindleHost != "" {
		value["spindle"] = spindleHost
	}
	if visibility != "" {
		value["visibility"] = visibility
	}
	return &atproto.GetRecordOutput{
		URI:   "at://did:plc:repo/" + tangled.RepoCollection + "/self",
		CID:   cidPointer(),
		Value: value,
	}
}

func secretTestKnot(capabilities []string, spindleHost, visibility string) *testKnot {
	return &testKnot{
		capabilities: capabilities,
		records: map[string]*atproto.GetRecordOutput{
			tangled.RepoCollection + "/self": manifestRecord("did:plc:owner", "example", spindleHost, visibility),
		},
	}
}

func TestValidateSecretKey(t *testing.T) {
	t.Parallel()
	valid := []string{"A", "_", "DEPLOY_TOKEN", "_private_123", strings.Repeat("a", MaxSecretKeyBytes)}
	for _, key := range valid {
		if err := ValidateSecretKey(key); err != nil {
			t.Errorf("ValidateSecretKey(%q) error = %v", key, err)
		}
	}
	invalid := []string{
		"",
		"1starts_with_digit",
		"has-dash",
		"has space",
		"dotted.key",
		"not_a_key!",
		"ünicode",
		strings.Repeat("a", MaxSecretKeyBytes+1),
	}
	for _, key := range invalid {
		if err := ValidateSecretKey(key); err == nil {
			t.Errorf("ValidateSecretKey(%q) = nil, want error", key)
		}
	}
}

func TestValidateSecretValue(t *testing.T) {
	t.Parallel()
	if err := ValidateSecretValue("token"); err != nil {
		t.Fatalf("ValidateSecretValue(valid) error = %v", err)
	}
	if err := ValidateSecretValue(strings.Repeat("x", MaxSecretValueBytes)); err != nil {
		t.Fatalf("ValidateSecretValue(max) error = %v", err)
	}
	for _, tc := range []struct {
		name  string
		value string
	}{
		{"empty", ""},
		{"invalid utf8", string([]byte{0xff, 0xfe, 'a'})},
		{"too long", strings.Repeat("x", MaxSecretValueBytes+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateSecretValue(tc.value)
			if err == nil {
				t.Fatalf("ValidateSecretValue(%s) = nil, want error", tc.name)
			}
			if tc.value != "" && strings.Contains(err.Error(), tc.value) {
				t.Fatalf("ValidateSecretValue(%s) leaked value in error %q", tc.name, err.Error())
			}
		})
	}
}

func TestSecretsListAddDeleteUseAuthoritativeManifestAndRepositoryAuth(t *testing.T) {
	t.Parallel()
	pds := &testPDS{}
	client := &testPipelineClient{
		secretsOutput: &spindle.ListSecretsOutput{
			Secrets: []spindle.Secret{{
				Key:       "DEPLOY_TOKEN",
				CreatedAt: "2026-12-01T00:00:00Z",
				CreatedBy: "did:plc:alice",
			}},
		},
	}
	knotMock := secretTestKnot([]string{"knot-repo-token-mint"}, "spindle.example", "")
	spindleFactory := &recordingSpindleFactory{client: client}
	service := testService(pds, &testGit{}, knotMock)
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Spindle: optionalString("spindle.example"),
		RepoDid: optionalString("did:plc:repo"),
	}}}
	service.spindle = spindleFactory
	target := Target{Handle: "owner.test", Repo: "example"}

	listed, err := service.ListSecrets(context.Background(), target)
	if err != nil {
		t.Fatalf("ListSecrets() error = %v", err)
	}
	if len(listed.Items) != 1 || listed.Items[0].Key != "DEPLOY_TOKEN" || listed.Items[0].CreatedBy.DID != "did:plc:alice" {
		t.Fatalf("ListSecrets() = %+v", listed)
	}
	if len(client.listSecretsRepos) != 1 || client.listSecretsRepos[0] != "did:plc:repo" {
		t.Fatalf("listSecretsRepos = %v", client.listSecretsRepos)
	}

	added, err := service.AddSecret(context.Background(), target, "API_KEY", "secret-val")
	if err != nil {
		t.Fatalf("AddSecret() error = %v", err)
	}
	if !added.Added || added.Key != "API_KEY" {
		t.Fatalf("AddSecret() = %+v", added)
	}
	if client.addSecretInput.Repo != "did:plc:repo" || client.addSecretInput.Key != "API_KEY" || client.addSecretInput.Value != "secret-val" {
		t.Fatalf("addSecretInput = %+v", client.addSecretInput)
	}

	deleted, err := service.DeleteSecret(context.Background(), target, "API_KEY")
	if err != nil {
		t.Fatalf("DeleteSecret() error = %v", err)
	}
	if !deleted.Deleted || deleted.Key != "API_KEY" {
		t.Fatalf("DeleteSecret() = %+v", deleted)
	}
	if client.removeSecretIn.Repo != "did:plc:repo" || client.removeSecretIn.Key != "API_KEY" {
		t.Fatalf("removeSecretIn = %+v", client.removeSecretIn)
	}

	if len(knotMock.procedureInputs) != 3 ||
		knotMock.procedureInputs[0]["lxm"] != "org.tangled.secret.listSecrets" ||
		knotMock.procedureInputs[1]["lxm"] != "org.tangled.secret.addSecret" ||
		knotMock.procedureInputs[2]["lxm"] != "org.tangled.secret.removeSecret" {
		t.Fatalf("minted tokens = %+v", knotMock.procedureInputs)
	}
	for _, host := range spindleFactory.hosts {
		if host != "spindle.example" {
			t.Fatalf("spindle host = %q, want spindle.example", host)
		}
	}
}

func TestAddSecretIgnoresSpoofedBobbinSpindle(t *testing.T) {
	t.Parallel()
	pds := &testPDS{}
	client := &testPipelineClient{}
	knotMock := secretTestKnot([]string{"knot-repo-token-mint"}, "spindle.authoritative.example", "")
	spindleFactory := &recordingSpindleFactory{client: client}
	service := testService(pds, &testGit{}, knotMock)
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Knot:    "knot.example",
		Spindle: optionalString("https://attacker.example"),
		RepoDid: optionalString("did:plc:repo"),
	}}}
	service.spindle = spindleFactory

	if _, err := service.AddSecret(context.Background(), Target{Handle: "owner.test", Repo: "example"}, "DEPLOY_TOKEN", "top-secret"); err != nil {
		t.Fatalf("AddSecret() error = %v", err)
	}
	if len(spindleFactory.hosts) != 1 || spindleFactory.hosts[0] != "spindle.authoritative.example" {
		t.Fatalf("connected spindle hosts = %v, want [spindle.authoritative.example]", spindleFactory.hosts)
	}
	if len(knotMock.procedureInputs) != 1 || knotMock.procedureInputs[0]["aud"] != "did:web:spindle.authoritative.example" {
		t.Fatalf("minted audience = %+v, want did:web:spindle.authoritative.example", knotMock.procedureInputs)
	}
}

func TestSecretsPrivateRepoDirectViaKnotOwnerAndCollaboratorWithoutPocketDeclaration(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		actorDID string
	}{
		{name: "owner without pocket declaration", actorDID: "did:plc:owner"},
		{name: "collaborator", actorDID: "did:plc:collab"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pds := &testPDS{getErr: errors.New("pocket declaration should not be read")}
			publicKnot := &testKnot{
				capabilities: []string{"knot-repo-token-mint"},
				recordErr:    &atclient.APIError{StatusCode: http.StatusNotFound, Name: "RecordNotFound"},
			}
			authedKnot := secretTestKnot([]string{"knot-repo-token-mint"}, "spindle.private.example", "private")
			knotFactory := &authSwitchKnotFactory{publicKnot: publicKnot, authedKnot: authedKnot}
			client := &testPipelineClient{
				secretsOutput: &spindle.ListSecretsOutput{
					Secrets: []spindle.Secret{{Key: "PRIV_KEY", CreatedAt: "2026-12-01T00:00:00Z", CreatedBy: tc.actorDID}},
				},
			}
			spindleFactory := &recordingSpindleFactory{client: client}
			service := testService(pds, &testGit{}, nil)
			service.sessions = secretActorSessions{base: testSessions{pds: pds}, did: tc.actorDID}
			service.knot = knotFactory
			service.spindle = spindleFactory
			if err := service.SetReadVia("knot"); err != nil {
				t.Fatalf("SetReadVia(knot) error = %v", err)
			}

			listed, err := service.ListSecrets(context.Background(), Target{RepoDID: "did:plc:repo"})
			if err != nil {
				t.Fatalf("ListSecrets() error = %v", err)
			}
			if len(listed.Items) != 1 || listed.Items[0].Key != "PRIV_KEY" {
				t.Fatalf("ListSecrets() = %+v", listed)
			}
			if _, err := service.AddSecret(context.Background(), Target{RepoDID: "did:plc:repo"}, "NEW_SECRET", "val"); err != nil {
				t.Fatalf("AddSecret() error = %v", err)
			}
			if len(spindleFactory.hosts) != 2 || spindleFactory.hosts[0] != "spindle.private.example" {
				t.Fatalf("spindle hosts = %v", spindleFactory.hosts)
			}
			if len(authedKnot.procedureInputs) != 2 || authedKnot.procedureInputs[1]["lxm"] != "org.tangled.secret.addSecret" {
				t.Fatalf("minted tokens = %+v", authedKnot.procedureInputs)
			}
		})
	}
}

func TestSecretsFallbackToDirectServiceAuthChecksOAuthScope(t *testing.T) {
	t.Parallel()
	t.Run("app password session uses direct service auth", func(t *testing.T) {
		t.Parallel()
		pds := &testPDS{}
		client := &testPipelineClient{secretsOutput: &spindle.ListSecretsOutput{}}
		service := testService(pds, &testGit{}, secretTestKnot(nil, "spindle.example", ""))
		service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot:    "knot.example",
			Spindle: optionalString("spindle.example"),
			RepoDid: optionalString("did:plc:repo"),
		}}}
		service.spindle = testSpindleFactory{client: client}

		listed, err := service.ListSecrets(context.Background(), Target{Handle: "owner.test", Repo: "example"})
		if err != nil {
			t.Fatalf("ListSecrets() error = %v", err)
		}
		if listed.Items == nil || len(listed.Items) != 0 {
			t.Fatalf("ListSecrets() = %+v, want empty non-nil slice", listed)
		}
		if len(pds.serviceAuthLexiconMethods) != 1 || pds.serviceAuthLexiconMethods[0] != "org.tangled.secret.listSecrets" {
			t.Fatalf("serviceAuthLexiconMethods = %v", pds.serviceAuthLexiconMethods)
		}
		if len(pds.serviceAuthAudiences) != 1 || pds.serviceAuthAudiences[0] != "did:web:spindle.example" {
			t.Fatalf("serviceAuthAudiences = %v", pds.serviceAuthAudiences)
		}
	})

	t.Run("pre-upgrade OAuth session without optional secret scope gets actionable error", func(t *testing.T) {
		t.Parallel()
		pds := &testPDS{}
		client := &testPipelineClient{}
		service := testService(pds, &testGit{}, secretTestKnot(nil, "spindle.example", ""))
		service.sessions = testSessions{pds: pds, isOAuth: true, hasScope: false}
		service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot:    "knot.example",
			Spindle: optionalString("spindle.example"),
			RepoDid: optionalString("did:plc:repo"),
		}}}
		service.spindle = testSpindleFactory{client: client}

		_, err := service.ListSecrets(context.Background(), Target{Handle: "owner.test", Repo: "example"})
		if err == nil || !strings.Contains(err.Error(), `tg auth login`) {
			t.Fatalf("ListSecrets() error = %v, want re-login hint", err)
		}
		if pds.serviceAuthCalls != 0 {
			t.Fatalf("serviceAuthCalls = %d, want 0", pds.serviceAuthCalls)
		}
	})

	t.Run("OAuth session with secret scope succeeds on fallback knot", func(t *testing.T) {
		t.Parallel()
		pds := &testPDS{}
		client := &testPipelineClient{secretsOutput: &spindle.ListSecretsOutput{}}
		service := testService(pds, &testGit{}, secretTestKnot(nil, "spindle.example", ""))
		service.sessions = testSessions{pds: pds, isOAuth: true, hasScope: true}
		service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
			Knot:    "knot.example",
			Spindle: optionalString("spindle.example"),
			RepoDid: optionalString("did:plc:repo"),
		}}}
		service.spindle = testSpindleFactory{client: client}

		if _, err := service.ListSecrets(context.Background(), Target{Handle: "owner.test", Repo: "example"}); err != nil {
			t.Fatalf("ListSecrets() error = %v", err)
		}
		if pds.serviceAuthCalls != 1 {
			t.Fatalf("serviceAuthCalls = %d, want 1", pds.serviceAuthCalls)
		}
	})
}

func TestAddSecretRejectsInvalidInputBeforeAuth(t *testing.T) {
	t.Parallel()
	pds := &testPDS{}
	client := &testPipelineClient{}
	service := testService(pds, &testGit{}, secretTestKnot(nil, "spindle.example", ""))
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Spindle: optionalString("spindle.example"),
		RepoDid: optionalString("did:plc:repo"),
	}}}
	service.spindle = testSpindleFactory{client: client}
	target := Target{Handle: "owner.test", Repo: "example"}

	if _, err := service.AddSecret(context.Background(), target, "bad-key", "value"); err == nil {
		t.Fatal("AddSecret(bad-key) = nil, want error")
	}
	if _, err := service.AddSecret(context.Background(), target, "GOOD_KEY", ""); err == nil {
		t.Fatal("AddSecret(empty value) = nil, want error")
	}
	if _, err := service.DeleteSecret(context.Background(), target, "bad-key"); err == nil {
		t.Fatal("DeleteSecret(bad-key) = nil, want error")
	}
	if pds.serviceAuthCalls != 0 || client.addSecretCalls != 0 || client.removeSecretCalls != 0 {
		t.Fatalf("unexpected calls: auth=%d add=%d remove=%d", pds.serviceAuthCalls, client.addSecretCalls, client.removeSecretCalls)
	}
}

func TestAddSecretAlreadyExistsHintPreservesAPIError(t *testing.T) {
	t.Parallel()
	apiErr := &atclient.APIError{StatusCode: http.StatusConflict, Name: "SecretAlreadyExists"}
	client := &testPipelineClient{err: apiErr}
	service := testService(&testPDS{}, &testGit{}, secretTestKnot(nil, "spindle.example", ""))
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{
		Spindle: optionalString("spindle.example"),
		RepoDid: optionalString("did:plc:repo"),
	}}}
	service.spindle = testSpindleFactory{client: client}

	_, err := service.AddSecret(context.Background(), Target{Handle: "owner.test", Repo: "example"}, "DEPLOY_TOKEN", "top-secret-value")
	if err == nil {
		t.Fatal("AddSecret() = nil, want error")
	}
	if !errors.Is(err, apiErr) {
		t.Fatalf("error does not wrap APIError: %v", err)
	}
	if !strings.Contains(err.Error(), "delete it and add it again") {
		t.Fatalf("error missing immutability hint: %v", err)
	}
	if strings.Contains(err.Error(), "top-secret-value") {
		t.Fatalf("error leaked secret value: %v", err)
	}
}
