package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/zalando/go-keyring"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/internal/app"
)

func TestAuthSetupGitCommandRegistrationAndValidation(t *testing.T) {
	root := NewRoot(&app.Service{})
	cmd, _, err := root.Find([]string{"auth", "setup-git"})
	if err != nil {
		t.Fatalf("find auth setup-git: %v", err)
	}
	if cmd.Name() != "setup-git" {
		t.Fatalf("command name = %q, want setup-git", cmd.Name())
	}
	if flag := cmd.Flags().Lookup("repo"); flag == nil || flag.Shorthand != "R" {
		t.Fatalf("repo flag = %+v, want -R/--repo", flag)
	}
	if err = cmd.ValidateArgs([]string{"extra"}); err == nil {
		t.Fatal("auth setup-git accepted a positional argument")
	}

	var stderr bytes.Buffer
	err = ExecuteWith([]string{"auth", "setup-git", "--account", ""}, nil, &bytes.Buffer{}, &stderr)
	if err == nil || !strings.Contains(err.Error(), "--account cannot be empty") {
		t.Fatalf("empty --account error = %v, stderr = %q", err, stderr.String())
	}
}

func TestRenderAuthSetupGitAndPinnedOutputs(t *testing.T) {
	result := &app.AuthSetupGitResult{ //nolint:gosec // test fixture containing Git credential config names, not secrets
		Repo:              "alice.test/project",
		Knot:              "knot1.tangled.sh",
		CredentialConfig:  "credential.https://knot1.tangled.sh.helper",
		UseHTTPPathConfig: "credential.https://knot1.tangled.sh.useHttpPath",
		Helper:            "!tg auth git-credential",
		PinnedDID:         "did:plc:alice",
		PinnedHandle:      "alice.test",
	}

	var human bytes.Buffer
	renderAuthSetupGit(&human, result)
	wantHuman := "✓ Configured Git HTTPS credentials\n" +
		"  Repository  alice.test/project\n" +
		"  Knot  knot1.tangled.sh\n" +
		"  Config  credential.https://knot1.tangled.sh.helper\n" +
		"  HTTP Path  credential.https://knot1.tangled.sh.useHttpPath = true\n" +
		"  Helper  !tg auth git-credential\n" +
		"  Pinned  alice.test\n" +
		"  Pinned DID  did:plc:alice\n" +
		"  Pin Scope  local Git config (tangled.user)\n"
	if human.String() != wantHuman {
		t.Fatalf("renderAuthSetupGit() =\n%q\nwant:\n%q", human.String(), wantHuman)
	}

	var md bytes.Buffer
	if err := renderAuthSetupGitMarkdown(&md, result); err != nil {
		t.Fatalf("renderAuthSetupGitMarkdown() error = %v", err)
	}
	for _, snippet := range []string{"Configured Git HTTPS credentials", "alice.test/project", "`knot1.tangled.sh`", "`did:plc:alice`"} {
		if !strings.Contains(md.String(), snippet) {
			t.Fatalf("markdown missing %q:\n%s", snippet, md.String())
		}
	}

	var statusOut bytes.Buffer
	renderAuthStatus(&statusOut, &app.AuthStatusResult{
		Authenticated: true,
		Status:        app.SessionStatusActive,
		Handle:        "alice.test",
		DID:           "did:plc:alice",
		Pinned:        true,
	})
	if !strings.Contains(statusOut.String(), "Pinned  .git/config (tangled.user)") {
		t.Fatalf("renderAuthStatus(pinned) = %q", statusOut.String())
	}

	var statusMD bytes.Buffer
	if err := renderAuthStatusMarkdown(&statusMD, &app.AuthStatusResult{
		Authenticated: true,
		Status:        app.SessionStatusActive,
		Handle:        "alice.test",
		DID:           "did:plc:alice",
		Pinned:        true,
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(statusMD.String(), "`tangled.user`") {
		t.Fatalf("renderAuthStatusMarkdown(pinned) = %q", statusMD.String())
	}

	var listOut bytes.Buffer
	renderAuthAccountList(&listOut, []app.AuthAccountResult{
		{Active: true, Pinned: false, Handle: "alice.test", DID: "did:plc:alice", Method: "oauth"},
		{Active: false, Pinned: true, Handle: "bob.test", DID: "did:plc:bob", Method: "password"},
	})
	if !strings.Contains(listOut.String(), "pinned") {
		t.Fatalf("renderAuthAccountList(pinned) = %q", listOut.String())
	}
}

func TestLoadConfigAccountExplicitFlag(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv("TG_ACCOUNT", "")
	tgDir := filepath.Join(cfgDir, "tg")
	if err := os.MkdirAll(tgDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tgDir, "config.toml"), []byte("account = \"config.test\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	fromFile, err := loadConfig(flagSettings{})
	if err != nil {
		t.Fatal(err)
	}
	if fromFile.Account != "config.test" || fromFile.AccountExplicit {
		t.Fatalf("fromFile = %+v, want Account=config.test AccountExplicit=false", fromFile)
	}

	t.Setenv("TG_ACCOUNT", "env.test")
	fromEnv, err := loadConfig(flagSettings{})
	if err != nil {
		t.Fatal(err)
	}
	if fromEnv.Account != "env.test" || !fromEnv.AccountExplicit {
		t.Fatalf("fromEnv = %+v, want Account=env.test AccountExplicit=true", fromEnv)
	}

	fromFlag, err := loadConfig(flagSettings{Account: "flag.test", AccountSet: true})
	if err != nil {
		t.Fatal(err)
	}
	if fromFlag.Account != "flag.test" || !fromFlag.AccountExplicit {
		t.Fatalf("fromFlag = %+v, want Account=flag.test AccountExplicit=true", fromFlag)
	}
}

func TestPinnedAccountPrecedenceEndToEnd(t *testing.T) {
	keyring.MockInit()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv("TG_ACCOUNT", "")

	ctx := context.Background()
	aliceDID := syntax.DID("did:plc:aaaabbbbccccddddeeeeffff")
	bobDID := syntax.DID("did:plc:111122223333444455556666")
	carolDID := syntax.DID("did:plc:777788889999000011112222")
	store := atproto.NewKeyringStore()
	for _, acc := range []struct {
		did    syntax.DID
		handle string
		token  string
	}{
		{aliceDID, "alice.test", "token-alice"},
		{bobDID, "bob.test", "token-bob"},
		{carolDID, "carol.test", "token-carol"},
	} {
		if err := store.SavePasswordSession(ctx, atclient.PasswordSessionData{
			AccountDID: acc.did, Host: "https://pds.example", AccessToken: acc.token,
		}); err != nil {
			t.Fatal(err)
		}
		if err := store.SetAccountHandle(acc.did.String(), acc.handle); err != nil {
			t.Fatal(err)
		}
	}

	// Set config.toml to carol.test so we verify tangled.user beats config.toml.
	tgDir := filepath.Join(cfgDir, "tg")
	if err := os.MkdirAll(tgDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tgDir, "config.toml"), []byte("account = \"carol.test\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	repoDir := t.TempDir()
	gitRun := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // test helper runs git with controlled test arguments
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	gitRun("init")
	gitRun("config", "--local", "tangled.user", bobDID.String())
	t.Chdir(repoDir)

	// 1. Pinned tangled.user (bob) beats config.toml (carol) and default (alice).
	var out, errBuf bytes.Buffer
	if err := ExecuteWith([]string{"auth", "token"}, nil, &out, &errBuf); err != nil {
		t.Fatalf("auth token (pinned) error = %v stderr=%q", err, errBuf.String())
	}
	if out.String() != "token-bob\n" {
		t.Fatalf("auth token (pinned) = %q, want token-bob", out.String())
	}

	// 2. --account flag beats tangled.user.
	out.Reset()
	errBuf.Reset()
	if err := ExecuteWith([]string{"--account", "alice.test", "auth", "token"}, nil, &out, &errBuf); err != nil {
		t.Fatalf("auth token (--account) error = %v stderr=%q", err, errBuf.String())
	}
	if out.String() != "token-alice\n" {
		t.Fatalf("auth token (--account) = %q, want token-alice", out.String())
	}

	// 3. TG_ACCOUNT env var beats tangled.user.
	t.Setenv("TG_ACCOUNT", "carol.test")
	out.Reset()
	errBuf.Reset()
	if err := ExecuteWith([]string{"auth", "token"}, nil, &out, &errBuf); err != nil {
		t.Fatalf("auth token (TG_ACCOUNT) error = %v stderr=%q", err, errBuf.String())
	}
	if out.String() != "token-carol\n" {
		t.Fatalf("auth token (TG_ACCOUNT) = %q, want token-carol", out.String())
	}
	t.Setenv("TG_ACCOUNT", "")

	// 4. auth list --json marks bob as pinned.
	out.Reset()
	errBuf.Reset()
	if err := ExecuteWith([]string{"auth", "list", "--json"}, nil, &out, &errBuf); err != nil {
		t.Fatalf("auth list --json error = %v stderr=%q", err, errBuf.String())
	}
	var accounts []app.AuthAccountResult
	if err := json.Unmarshal(out.Bytes(), &accounts); err != nil {
		t.Fatalf("unmarshal auth list: %v", err)
	}
	foundPinnedBob := false
	for _, acc := range accounts {
		if acc.DID == bobDID.String() && acc.Pinned {
			foundPinnedBob = true
		}
	}
	if !foundPinnedBob {
		t.Fatalf("auth list did not mark bob as pinned: %+v", accounts)
	}

	// 5. auth switch warns when checkout pins a different account.
	out.Reset()
	errBuf.Reset()
	if err := ExecuteWith([]string{"auth", "switch", "alice.test"}, nil, &out, &errBuf); err != nil {
		t.Fatalf("auth switch error = %v stderr=%q", err, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "tangled.user") {
		t.Fatalf("auth switch stderr = %q, want tangled.user warning", errBuf.String())
	}
}

func TestGitCredentialEmitsQuitOnErrorAndDrainsStore(t *testing.T) {
	// store/erase drain stdin and succeed.
	for _, op := range []string{"store", "erase"} {
		var out bytes.Buffer
		cmd := newAuthGitCredentialCommand(&app.Service{})
		cmd.SetIn(strings.NewReader("protocol=https\nhost=knot1.tangled.sh\nusername=a\npassword=b\n\n"))
		cmd.SetOut(&out)
		cmd.SetArgs([]string{op})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("git-credential %s error = %v", op, err)
		}
		if out.Len() != 0 {
			t.Fatalf("git-credential %s wrote %q", op, out.String())
		}
	}

	// get emits quit=1 when GitCredential returns an error.
	nonRepo := t.TempDir()
	t.Chdir(nonRepo)
	var out, errBuf bytes.Buffer
	err := ExecuteWith([]string{"auth", "git-credential", "get"}, strings.NewReader("protocol=https\nhost=knot1.tangled.sh\n\n"), &out, &errBuf)
	if err == nil {
		t.Fatal("git-credential get outside repo succeeded, want error")
	}
	if out.String() != "quit=1\n" {
		t.Fatalf("git-credential get stdout = %q, want quit=1\\n", out.String())
	}
}
