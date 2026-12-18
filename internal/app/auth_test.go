package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/zalando/go-keyring"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/internal/gitutil"
	"github.com/alyraffauf/tg/tangled"
)

func TestGitPushToken(t *testing.T) {
	pds := &testPDS{}
	service := testService(pds, &testGit{repoCandidates: []gitutil.RepoContext{{Handle: "owner.test", Repo: "repo"}}}, &testKnot{})
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{Knot: "knot.example", Name: optionalString("repo")}}}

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
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{Knot: "knot.example", Name: optionalString("repo")}}}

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
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{Knot: "knot.example", Name: optionalString("repo")}}}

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
	service.sessions = testSessions{pds: pds, isOAuth: true}
	service.appview = testAppview{repo: &tangled.Repo{Value: tangled.RepoMetadata{Knot: "knot.example", Name: optionalString("repo")}}}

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
		service.git = &testGit{repoCandidates: []gitutil.RepoContext{{RepoDID: "did:plc:repo", KnotHost: "knot.example:8443"}}}
		service.resolver = testResolver{identity: repositoryIdentity("did:plc:repo", "owner.test", "https://knot.example:8443")}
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
	service.git = git
	service.resolver = testResolver{identity: repositoryIdentity("did:plc:repo", "owner.test", "https://knot.example:8443")}

	result, err := service.SetupGit(context.Background(), SetupGitInput{})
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
	service.auth = atproto.NewAuthManager()
	git := &testGit{}
	service.git = git
	service.appview = testAppview{repo: &tangled.Repo{
		OwnerDID: "did:plc:owner",
		Value:    tangled.RepoMetadata{Knot: "knot1.tangled.sh", Name: optionalString("repo"), RepoDid: optionalString("did:plc:repo")},
	}}
	service.resolver = testResolver{
		identities: map[string]*identity.Identity{
			"did:plc:repo":    repositoryIdentity("did:plc:repo", "owner.test", "https://knot1.tangled.sh"),
			"alice.new.test":  {DID: aliceDID, Handle: syntax.Handle("alice.new.test")},
			aliceDID.String(): {DID: aliceDID, Handle: syntax.Handle("alice.new.test")},
		},
	}

	// Unknown account fails before mutating git config.
	_, err := service.SetupGit(ctx, SetupGitInput{
		Target:     Target{Handle: "owner.test", Repo: "repo"},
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
	result, err := service.SetupGit(ctx, SetupGitInput{
		Target:     Target{Handle: "owner.test", Repo: "repo"},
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
	if got := formatSSHPushWarning(gitutil.SSHPushRemote{Name: "origin", HasExplicitPushURL: true}, "https://tangled.org/did:plc:repo"); !strings.Contains(got, "git remote set-url --push origin https://tangled.org/did:plc:repo") {
		t.Fatalf("explicit pushurl warning = %q", got)
	}
	if got := formatSSHPushWarning(gitutil.SSHPushRemote{Name: "origin", RewrittenByInsteadOf: true}, "https://tangled.org/did:plc:repo"); !strings.Contains(got, "pushInsteadOf") {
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
		service.git = gitutil.NewClient(&bytes.Buffer{}, &bytes.Buffer{})
		service.appview = testAppview{repo: &tangled.Repo{
			OwnerDID: "did:plc:owner",
			Value:    tangled.RepoMetadata{Knot: DefaultKnot, Name: optionalString("repo"), RepoDid: optionalString("did:plc:repo")},
		}}
		service.resolver = testResolver{
			identities: map[string]*identity.Identity{
				"did:plc:repo": repositoryIdentity("did:plc:repo", "owner.test", "https://"+DefaultKnot),
			},
		}

		result, err := service.SetupGit(ctx, SetupGitInput{})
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
		service.git = gitutil.NewClient(&bytes.Buffer{}, &bytes.Buffer{})
		service.appview = testAppview{repo: &tangled.Repo{
			OwnerDID: "did:plc:owner",
			Value:    tangled.RepoMetadata{Knot: "knot.example:8443", Name: optionalString("repo"), RepoDid: optionalString("did:plc:repo")},
		}}
		service.resolver = testResolver{
			identities: map[string]*identity.Identity{
				"did:plc:repo": repositoryIdentity("did:plc:repo", "owner.test", "https://knot.example:8443"),
			},
		}

		result, err := service.SetupGit(ctx, SetupGitInput{})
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
		service.git = git
		repo := privateTestRepo()
		repo.Value.Knot = DefaultKnot
		service.appview = testAppview{
			repo: repo,
			pocket: map[string]json.RawMessage{
				tangled.DeclarationCollection + "/secret": json.RawMessage(`{"$type":"org.tangled.repo.declaration","repo":"did:plc:repo"}`),
			},
		}
		service.resolver = testResolver{
			identities: map[string]*identity.Identity{
				"did:plc:repo": repositoryIdentity("did:plc:repo", "owner.test", "https://"+DefaultKnot),
			},
		}

		result, err := service.SetupGit(ctx, SetupGitInput{Target: Target{Handle: "owner.test", Repo: "secret"}})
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
	service.git = &testGit{
		repoCandidates: []gitutil.RepoContext{{Handle: "other.test", Repo: "unrelated", KnotHost: "knot1.tangled.sh"}},
	}
	service.appview = testAppview{repo: &tangled.Repo{
		OwnerDID: "did:plc:owner",
		Value:    tangled.RepoMetadata{Knot: "knot2.example", Name: optionalString("mirror"), RepoDid: optionalString("did:plc:repo")},
	}}
	service.resolver = testResolver{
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
	service.git = &testGit{ensureRepoErr: gitutil.ErrNotGitRepository}

	_, err := service.SetupGit(context.Background(), SetupGitInput{Target: Target{Handle: "owner.test", Repo: "repo"}})
	if !errors.Is(err, gitutil.ErrNotGitRepository) {
		t.Fatalf("SetupGit() error = %v, want ErrNotGitRepository", err)
	}
}

func TestPinnedAccountInAuthStatusListAndSwitch(t *testing.T) {
	keyring.MockInit()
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
	service.auth = atproto.NewAuthManagerWithClient(pdsServer.Client())
	service.resolver = testResolver{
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
